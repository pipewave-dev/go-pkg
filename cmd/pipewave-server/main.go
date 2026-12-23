package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	pipewave "github.com/pipewave-dev/go-pkg"
	"github.com/pipewave-dev/go-pkg/export/adapters"
	pubsubvalkey "github.com/pipewave-dev/go-pkg/export/adapters/pubsub/valkey"
	queuevalkey "github.com/pipewave-dev/go-pkg/export/adapters/queue/valkey"
	dynamorepo "github.com/pipewave-dev/go-pkg/export/adapters/repo/dynamodb"
	pgrepo "github.com/pipewave-dev/go-pkg/export/adapters/repo/postgresql"
	"github.com/pipewave-dev/go-pkg/pkg/metrics"
	natsjs "github.com/pipewave-dev/go-pkg/pkg/pubsub/adapters/natsjs"
	"github.com/pipewave-dev/go-pkg/pkg/runtimetune"
	"github.com/pipewave-dev/go-pkg/server/authn"
	"github.com/pipewave-dev/go-pkg/server/callback"
	serverconfig "github.com/pipewave-dev/go-pkg/server/config"
	serverfns "github.com/pipewave-dev/go-pkg/server/fns"
	"github.com/pipewave-dev/go-pkg/server/restapi"
	"github.com/pipewave-dev/go-pkg/server/webhook"
)

func main() {
	// Before anything opens a socket or spawns a worker: align GOMAXPROCS with
	// the cgroup CPU quota and raise the fd limit, then log both so the
	// connection ceiling this process is running under is on the record.
	runtimetune.Apply().Log()

	configFlag := flag.String("config", "config.yaml", "comma-separated list of YAML config files (later override earlier)")
	flag.Parse()
	files := strings.Split(*configFlag, ",")

	srvCfg, err := serverconfig.Load(files)
	if err != nil {
		fatal("load server config", err)
	}

	// Held in a variable (rather than inlined) because the core config it
	// parses — RATE_LIMITER, EXTRACT_HEADER — is also needed below to
	// configure the device endpoint's throttle. ModuleDelivery exposes no
	// Env() accessor, and loading the YAML a second time would risk the two
	// copies drifting.
	coreCfg := pipewave.ConfigFromYAML(files)

	pw := pipewave.New(pipewave.PipewaveConfig{
		ConfigStore:       coreCfg,
		RepositoryFactory: repoAdapter(srvCfg.Repository),
		QueueFactory:      queuevalkey.QueueValkey,
		PubsubFactory:     pubsubvalkey.PubsubValkey,
	})

	// Fail loudly when push is enabled but cannot be built.
	//
	// The mediator resolves the PushSender through an OPTIONAL do.Invoke and
	// discards the error, because a missing sender is exactly how "push is
	// disabled" is represented there. Without this eager check, PUSH.ENABLED
	// with a typo'd or unreadable credential path produces a container that
	// boots healthy, logs nothing, and silently never pushes — config
	// validation only checks the path is non-empty, never that it loads.
	// This is a no-op when push is disabled.
	if v, ok := pw.(interface{ VerifyPushEnabled() error }); ok {
		if pushErr := v.VerifyPushEnabled(); pushErr != nil {
			fatal("init push sender", pushErr)
		}
	}

	rootCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	var signer *webhook.Signer
	if srvCfg.Callbacks.Signature.Mode == serverconfig.SignatureModeEnabled {
		signer, err = webhook.LoadOrGenerateSigner(srvCfg.Callbacks.Signature.SigningKeyFile)
		if err != nil {
			fatal("init webhook signer", err)
		}
	}
	sender := webhook.NewSender(srvCfg.Callbacks.BaseURL, signer)
	if obs, ok := pw.CallbackObserver().(webhook.CallObserver); ok {
		sender.SetObserver(obs)
	}

	asyncBackoff := webhook.DefaultBackoff
	if len(srvCfg.Callbacks.AsyncBackoff) > 0 {
		asyncBackoff = srvCfg.Callbacks.AsyncBackoff
	}
	var asyncTransport callback.AsyncTransport
	switch srvCfg.Callbacks.Transport {
	case serverconfig.TransportPubsub:
		nc, npErr := natsjs.New(&natsjs.Config{
			URL:           srvCfg.Callbacks.Pubsub.URL,
			Stream:        srvCfg.Callbacks.Pubsub.Stream,
			SubjectPrefix: srvCfg.Callbacks.Pubsub.SubjectPrefix,
		})
		if npErr != nil {
			fatal("init callback pubsub transport", npErr)
		}
		pubsubTransport := callback.NewPubsubTransport(nc, srvCfg.Callbacks.Pubsub.SubjectPrefix)
		if obs, ok := pw.CallbackObserver().(webhook.CallObserver); ok {
			pubsubTransport.SetObserver(obs)
		}
		asyncTransport = pubsubTransport
		slog.Info("[pipewave-server] async callbacks via pubsub",
			"driver", srvCfg.Callbacks.Pubsub.Driver, "url", srvCfg.Callbacks.Pubsub.URL)
	default:
		asyncTransport = webhook.NewAsyncDispatcher(sender, srvCfg.Callbacks.AsyncRetryMax, asyncBackoff)
	}

	breaker := webhook.NewCircuitBreaker(srvCfg.Callbacks.Breaker.Threshold, srvCfg.Callbacks.Breaker.Cooldown)
	if cm, ok := pw.CallbackObserver().(*metrics.CallbackMetrics); ok {
		if gaugeErr := cm.RegisterBreakerGauge(breaker); gaugeErr != nil {
			slog.Warn("metrics: register breaker gauge failed", "error", gaugeErr)
		}
	}
	syncCaller := webhook.NewSyncCaller(sender, breaker,
		srvCfg.Callbacks.SyncRetry.Max, srvCfg.Callbacks.SyncRetry.Backoff)

	var unhealthyDueToBackend atomic.Bool
	onUnhealthy := func() {
		slog.Error("[pipewave-server] backend unhealthy (log-only)")
	}
	if srvCfg.Callbacks.UnhealthyAction == serverconfig.UnhealthyActionShutdown {
		onUnhealthy = func() {
			slog.Error("[pipewave-server] backend unhealthy — initiating shutdown")
			unhealthyDueToBackend.Store(true)
			stopSignals() // cancel rootCtx → reuse the graceful shutdown path
		}
	}
	monitor := webhook.NewHealthMonitor(onUnhealthy)

	var pinger *webhook.Pinger
	if srvCfg.Callbacks.Ping.Enabled {
		pingURL := srvCfg.Callbacks.BaseURL + srvCfg.Callbacks.Ping.Path
		pingSender := webhook.NewSender(pingURL, signer)
		if obs, ok := pw.CallbackObserver().(webhook.CallObserver); ok {
			pingSender.SetObserver(obs)
		}
		pinger = webhook.NewPinger(pingSender, srvCfg.Callbacks.Ping.Timeout, srvCfg.Callbacks.Ping.FailThreshold)
		if srvCfg.Callbacks.Ping.BootCheck {
			bootCtx, cancel := context.WithTimeout(rootCtx, srvCfg.Callbacks.Ping.Timeout)
			err := pinger.Ping(bootCtx)
			cancel()
			if err != nil {
				fatal("callback ping", err)
			}
			slog.Info("[pipewave-server] callback ping OK")
		}
	}

	fnsCfg := serverfns.Config{
		HandleMessageMode:    srvCfg.Callbacks.HandleMessage.Mode,
		HandleMessageTimeout: srvCfg.Callbacks.HandleMessage.Timeout,
		SyncTimeout:          srvCfg.Callbacks.SyncTimeout,
	}

	if srvCfg.Auth.Mode == serverconfig.AuthModeJWT {
		inspector, err := authn.NewJWTInspector(rootCtx, authn.JWTConfig{
			JWKSURL:          srvCfg.Auth.JWT.JWKSURL,
			PublicKeyPEMFile: srvCfg.Auth.JWT.PublicKeyPEMFile,
			UserIDClaim:      srvCfg.Auth.JWT.UserIDClaim,
			MetadataClaims:   srvCfg.Auth.JWT.MetadataClaims,
		})
		if err != nil {
			fatal("init jwt inspector", err)
		}
		fnsCfg.InspectTokenOverride = inspector.InspectToken
	}

	fns := serverfns.New(syncCaller, asyncTransport, fnsCfg)
	pw.SetFns(fns)

	if err := pw.RunMigration(); err != nil {
		fatal("run migration", err)
	}

	// Device registration is CLIENT-facing: it authenticates with the end
	// user's own token via InspectToken, so it must sit on the client
	// listener, NOT behind the admin listener's shared Bearer API key (an end
	// user must never hold that key). Mounting onto pw.Mux() works because
	// the core registers "/" as a catch-all and Go 1.22+ ServeMux gives the
	// more specific "/api/v1/devices" patterns precedence — asserted by
	// TestClientMux_DeviceRoutesWinOverCatchAll rather than assumed.
	//
	// fns.InspectToken is the same func /issue-tmp-token uses (it is what
	// SetFns just installed as c.Env().Fns). NewDeviceMux panics on a nil
	// one, which is the intended fail-closed behaviour for an endpoint with
	// no API key in front of it.
	coreEnv := coreCfg.Env()
	deviceMux := restapi.NewDeviceMux(pw.Services(), fns.InspectToken, restapi.DeviceMuxConfig{
		IPRate:   coreEnv.RateLimiter.DeviceIPRate,
		IPBurst:  coreEnv.RateLimiter.DeviceIPBurst,
		IPHeader: coreEnv.ExtractHeader.IpHeader,
	})
	//
	// pw.WsMiddlewares wraps the device mux in the SAME chain the core applies
	// to its "/" catch-all (trace-ID propagation + CORS). It is required, not
	// decorative: a more specific pattern wins over "/", so mounting the
	// device mux bare would silently drop both. Without CORS no cross-origin
	// browser page could register a device at all — and this endpoint exists
	// to be called from a browser. Chaining CORS OUTSIDE deviceMux also
	// answers the OPTIONS preflight (corsMiddleware returns 204 before the
	// inner mux sees it), which deviceMux itself cannot do: it registers only
	// POST and DELETE, so an OPTIONS would otherwise get a bare 405 with no
	// Access-Control-Allow-Origin.
	clientMux := pw.Mux()
	wrappedDeviceMux := pw.WsMiddlewares(deviceMux)
	clientMux.Handle("/api/v1/devices", wrappedDeviceMux)
	clientMux.Handle("/api/v1/devices/", wrappedDeviceMux)

	clientSrv := &http.Server{Addr: srvCfg.ClientAddr, Handler: clientMux}
	muxCfg := restapi.MuxConfig{APIKeys: srvCfg.APIKeys}
	if signer != nil {
		muxCfg.PublicKey = signer.PublicKey()
	}
	// /healthz phản ánh CẢ sức khoẻ backend (Pinger/breaker, Class-1) LẪN
	// sức khoẻ callback transport (Class-2). Ở webhook mode, Healthcheck
	// luôn trả nil nên vế thứ hai không đổi gì; ở pubsub mode, NATS mất
	// kết nối sẽ khiến /healthz trả 503.
	transportHealthy := callback.HealthyFunc(asyncTransport)
	muxCfg.ExtraHealthy = func() bool { return monitor.IsHealthy() && transportHealthy() }
	adminSrv := &http.Server{Addr: srvCfg.AdminAddr, Handler: restapi.NewAdminMux(pw, muxCfg)}

	go serve("client", clientSrv)
	go serve("admin", adminSrv)

	go func() {
		// Log, never fatal: a metrics listener that cannot bind must not take
		// the server down.
		if metricsErr := pw.ServeMetrics(); metricsErr != nil {
			slog.Error("[pipewave-server] metrics listener stopped", "error", metricsErr)
		}
	}()

	if pinger != nil {
		go pinger.Run(rootCtx, srvCfg.Callbacks.Ping.Interval, monitor.SetHealthy,
			func() { monitor.SetUnhealthy("ping failed >= threshold") })
	}
	if srvCfg.Callbacks.BreakerOpenShutdown > 0 {
		go webhook.WatchBreakerOpen(rootCtx, breaker, srvCfg.Callbacks.BreakerOpenShutdown, monitor)
	}

	<-rootCtx.Done()
	slog.Info("[pipewave-server] shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = adminSrv.Shutdown(shutdownCtx)
	_ = clientSrv.Shutdown(shutdownCtx)
	_ = pw.ShutdownMetrics(shutdownCtx)
	pw.Shutdown()
	asyncTransport.Shutdown(shutdownCtx)
	slog.Info("[pipewave-server] bye")

	if unhealthyDueToBackend.Load() {
		os.Exit(1)
	}
}

func repoAdapter(name string) adapters.RepositoryAdapter {
	if name == serverconfig.RepositoryDynamoDB {
		return dynamorepo.DynamoRepo
	}
	return pgrepo.PostgresRepo
}

func serve(name string, srv *http.Server) {
	slog.Info("[pipewave-server] listening", "listener", name, "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fatal(name+" listener", err)
	}
}

func fatal(what string, err error) {
	slog.Error("[pipewave-server] fatal: "+what, "error", err)
	os.Exit(1)
}
