package types

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"
)

type InfoT struct {
	Env         string `koanf:"ENV"`
	PodName     string `koanf:"POD_NAME"`
	ContainerID string `koanf:"CONTAINER_ID"`
}

func (r *InfoT) validate() {
	if r.Env == "" {
		panic("info env must not be empty")
	}
	if r.ContainerID == "" {
		panic("info container id must not be empty")
	}
}

func (r *InfoT) loadDefault() {
	if r.ContainerID == "" {
		r.ContainerID = generateContainerID()
	}
}

type ExtractHeaderT struct {
	TraceIDHeader string `koanf:"TRACE_ID_HEADER"`
	IpHeader      string `koanf:"IP_HEADER"`
}

type CorsT struct {
	Enabled        bool     `koanf:"ENABLED"`
	ExactlyOrigins []string `koanf:"EXACTLY_ORIGINS"`
	RegexOrigins   []string `koanf:"REGEX_ORIGINS"`

	compiledRegexOrigins []*regexp.Regexp
}

func (c *CorsT) validate() {
	if c.Enabled {
		if len(c.ExactlyOrigins) == 0 && len(c.RegexOrigins) == 0 {
			panic("cors config: either exactly origins or regex origins must be provided when cors is enabled")
		}
		c.compiledRegexOrigins = make([]*regexp.Regexp, 0, len(c.RegexOrigins))
		for _, pattern := range c.RegexOrigins {
			c.compiledRegexOrigins = append(c.compiledRegexOrigins, regexp.MustCompile("^(?:"+pattern+")$"))
		}
	}
}

// IsAllowedOrigin reports whether origin matches an exact allowlist entry or
// one of the (anchored) regex allowlist patterns.
func (c *CorsT) IsAllowedOrigin(origin string) bool {
	if slices.Contains(c.ExactlyOrigins, origin) {
		return true
	}
	for _, re := range c.compiledRegexOrigins {
		if re.MatchString(origin) {
			return true
		}
	}
	return false
}

/*
	ActiveConnectionT

How it works:
- Whenever a new connection is established, we create an active connection record in the database with the current timestamp as the last heartbeat time.
- The client is expected to send heartbeat messages at regular intervals (e.g. every 30 seconds) to update the last heartbeat time in the database.
- When checking for active connections, we compare the current time with the last heartbeat time. If the difference exceeds the HeartbeatCutoff, we consider the connection as dead and ignore it.
- For pending messages, when a message is sent to a user, we check the last
Known limitation:
- In some specific edge cases, it's possible that a connection is considered active (i.e. not cleaned up by the cronjob) but is actually dead (e.g. due to network issues). This is because the cleanup relies on the heartbeat cutoff, which may not be perfectly in sync with the actual connection state. To mitigate this, we can consider implementing a hybrid approach where we also check for connection liveness using Ping messages, in addition to relying on the heartbeat cutoff. This way, we can detect dead connections more proactively and reduce reliance on the cronjob to clean up old heartbeats.
*/
type ActiveConnectionT struct {
	HeartbeatCutoff time.Duration `koanf:"HEARTBEAT_CUTOFF"`
	PendingMsgTTL   time.Duration `koanf:"PENDING_MSG_TTL"`
	// MaxConnections caps concurrent WebSocket connections held by this
	// container. 0 disables the cap.
	//
	// Worth setting in production: every connection costs a file descriptor,
	// and hitting RLIMIT_NOFILE degrades the entire process — accept() starts
	// failing with EMFILE for everyone, including health checks. Rejecting past
	// a known-safe ceiling instead gives clients a clean error they can back
	// off from, and keeps the pod's existing connections serviceable. Size it
	// below the fd limit (see pkg/runtimetune) with headroom for database,
	// cache and HTTP client pools.
	MaxConnections int64 `koanf:"MAX_CONNECTIONS"`
}

func (m *ActiveConnectionT) validate() {
	if m.HeartbeatCutoff <= 0 {
		panic("active connection heartbeat cutoff must be greater than 0")
	}
	if m.MaxConnections < 0 {
		panic("active connection max connections must be greater than or equal to 0")
	}
	if m.PendingMsgTTL < m.HeartbeatCutoff {
		panic("active connection pending message ttl must be greater than heartbeat cutoff")
	}
}

func (m *ActiveConnectionT) loadDefault() {
	if m.HeartbeatCutoff == 0 {
		m.HeartbeatCutoff = 60 * time.Second
	}
	if m.PendingMsgTTL == 0 {
		m.PendingMsgTTL = m.HeartbeatCutoff * 2
	}
}

type PingCheckerT struct {
	PingIdleAfter time.Duration `koanf:"PING_IDLE_AFTER"`
	PongTimeout   time.Duration `koanf:"PONG_TIMEOUT"`
}

func (p *PingCheckerT) validate() {
	if p.PingIdleAfter <= 0 {
		panic("ping checker ping idle after must be greater than 0")
	}
	if p.PongTimeout <= 0 {
		panic("ping checker pong timeout must be greater than 0")
	}
}

func (p *PingCheckerT) loadDefault() {
	if p.PingIdleAfter == 0 {
		p.PingIdleAfter = 20 * time.Second
	}
	if p.PongTimeout == 0 {
		p.PongTimeout = 3 * time.Second
	}
}

type WorkerPoolT struct {
	// Workers is the number of worker goroutines. Left at 0 (the default) it
	// is derived from GOMAXPROCS, which respects the cgroup CPU quota; set it
	// explicitly only to override that.
	Workers        int `koanf:"WORKERS"`
	Buffer         int `koanf:"BUFFER"`
	UpperThreshold int `koanf:"UPPER_THRESHOLD"`
	LowerThreshold int `koanf:"LOWER_THRESHOLD"`
}

func (w *WorkerPoolT) validate() {
	if w.Workers < 0 {
		panic("worker pool workers must be greater than or equal to 0")
	}
	if w.Buffer <= 0 {
		panic("worker pool buffer must be greater than 0")
	}
	if w.UpperThreshold <= 0 {
		panic("worker pool upper threshold must be greater than 0")
	}
	if w.LowerThreshold < 0 {
		panic("worker pool lower threshold must be greater than or equal to 0")
	}
	if w.UpperThreshold <= w.LowerThreshold {
		panic("worker pool upper threshold must be greater than lower threshold")
	}
}

func (w *WorkerPoolT) loadDefault() {
	// Buffer is the queue depth in front of the workers. Sized for a burst of
	// simultaneous inbound frames across many connections: when it fills,
	// Submit drops the task rather than blocking, and the netpoll layer has to
	// re-arm and retry the read, which burns a goroutine and an epoll
	// round-trip per drop. The old default of 64 filled at a few hundred
	// active connections and turned sustained load into a retry storm.
	if w.Buffer == 0 {
		w.Buffer = 4096
	}
	// Crossing UpperThreshold marks the container unhealthy so the load
	// balancer stops sending it new connections; dropping back below
	// LowerThreshold marks it healthy again. The gap between them is
	// hysteresis — too narrow and the pod flaps in and out of the LB pool.
	// max(1, …) keeps the derived pair valid for a very small explicit Buffer:
	// at Buffer=1 the raw ratios would yield UpperThreshold=0, which validate
	// rejects.
	if w.UpperThreshold == 0 {
		w.UpperThreshold = max(1, w.Buffer*3/4)
	}
	if w.LowerThreshold == 0 {
		w.LowerThreshold = w.Buffer / 4
	}
	// Restore hysteresis if the ratios collapsed them together (small Buffer).
	if w.UpperThreshold <= w.LowerThreshold {
		w.LowerThreshold = w.UpperThreshold - 1
	}
}

type RateLimiterT struct {
	UserRate  int `koanf:"USER_RATE"`
	UserBurst int `koanf:"USER_BURST"`

	AnonymousRate  int `koanf:"ANONYMOUS_RATE"`
	AnonymousBurst int `koanf:"ANONYMOUS_BURST"`

	// ControlFrameRate/Burst limit ping frames per second, per-connection, at the
	// transport layer — independent of the application-level user/anonymous limiter —
	// so a client can't flood pong responses by flooding pings.
	ControlFrameRate  int `koanf:"CONTROL_FRAME_RATE"`
	ControlFrameBurst int `koanf:"CONTROL_FRAME_BURST"`

	// IssueTokenIPRate/Burst throttle POST /issue-tmp-token per client IP — the
	// sole mint point for anonymous InstanceIDs. Bounds how fast an attacker can
	// churn through fresh anonymous sessions even though InstanceID is no longer
	// client-chosen (see ai-feedback/06-anonymous-ratelimit-session-bypass.md).
	IssueTokenIPRate  int `koanf:"ISSUE_TOKEN_IP_RATE"`
	IssueTokenIPBurst int `koanf:"ISSUE_TOKEN_IP_BURST"`

	// DeviceIPRate/Burst throttle the client-facing device endpoints
	// (POST /api/v1/devices, DELETE /api/v1/devices/{token}) per client IP.
	// Those endpoints sit on the client listener with no admin API key in
	// front of them, and each request triggers ONE synchronous inspect_token
	// webhook to the customer's backend — so without a throttle they are an
	// amplification vector against that backend. Registering a device is a
	// rare, human-paced action, so the defaults are tighter than the
	// issue-token ones.
	DeviceIPRate  int `koanf:"DEVICE_IP_RATE"`
	DeviceIPBurst int `koanf:"DEVICE_IP_BURST"`
}

func (r *RateLimiterT) validate() {
	if r.UserRate <= 0 {
		panic("rate limiter user rate must be greater than 0")
	}
	if r.UserBurst < r.UserRate {
		panic("rate limiter user burst must be greater than or equal to user rate")
	}
	if r.AnonymousRate <= 0 {
		panic("rate limiter anonymous rate must be greater than 0")
	}
	if r.AnonymousBurst < r.AnonymousRate {
		panic("rate limiter anonymous burst must be greater than or equal to anonymous rate")
	}
	if r.ControlFrameRate <= 0 {
		panic("rate limiter control frame rate must be greater than 0")
	}
	if r.ControlFrameBurst < r.ControlFrameRate {
		panic("rate limiter control frame burst must be greater than or equal to control frame rate")
	}
	if r.IssueTokenIPRate <= 0 {
		panic("rate limiter issue-token IP rate must be greater than 0")
	}
	if r.IssueTokenIPBurst < r.IssueTokenIPRate {
		panic("rate limiter issue-token IP burst must be greater than or equal to issue-token IP rate")
	}
	if r.DeviceIPRate <= 0 {
		panic("rate limiter device IP rate must be greater than 0")
	}
	if r.DeviceIPBurst < r.DeviceIPRate {
		panic("rate limiter device IP burst must be greater than or equal to device IP rate")
	}
}

func (r *RateLimiterT) loadDefault() {
	if r.UserRate == 0 {
		r.UserRate = 30
	}
	if r.UserBurst == 0 {
		r.UserBurst = 60
	}
	if r.AnonymousRate == 0 {
		r.AnonymousRate = 5
	}
	if r.AnonymousBurst == 0 {
		r.AnonymousBurst = 10
	}
	if r.ControlFrameRate == 0 {
		r.ControlFrameRate = 5
	}
	if r.ControlFrameBurst == 0 {
		r.ControlFrameBurst = 10
	}
	if r.IssueTokenIPRate == 0 {
		r.IssueTokenIPRate = 5
	}
	if r.IssueTokenIPBurst == 0 {
		r.IssueTokenIPBurst = 20
	}
	// Deliberately tighter than the issue-token defaults: registering or
	// removing a device is a rare, human-paced action, while /issue-tmp-token
	// is on the normal connect path.
	if r.DeviceIPRate == 0 {
		r.DeviceIPRate = 2
	}
	if r.DeviceIPBurst == 0 {
		r.DeviceIPBurst = 10
	}
}

// AnonymousInstanceT holds the HMAC secret used to sign/verify server-issued
// anonymous InstanceIDs (see core/service/websocket/mediator/delivery/anon_instance.go).
// Must be shared and stable across all replicas of the service, since a token
// minted by one replica must verify on whichever replica handles the next
// request. See ai-feedback/06-anonymous-ratelimit-session-bypass.md.
type AnonymousInstanceT struct {
	Secret string `koanf:"SECRET"`
}

func (a *AnonymousInstanceT) validate() {
	if a.Secret == "" {
		panic("anonymous instance secret must be set (ANONYMOUS_INSTANCE_SECRET)")
	}
}

type ValkeyT struct {
	PrimaryAddress string `koanf:"PRIMARY_ADDRESS"`
	ReplicaAddress string `koanf:"REPLICA_ADDRESS"`
	Password       string `koanf:"PASSWORD"`
	DatabaseIdx    int    `koanf:"DB_INDEX"`
}

type DynamoConfigT struct {
	CreateTables    bool         `koanf:"CREATE_TABLES"`
	Region          string       `koanf:"REGION"`
	Endpoint        *string      `koanf:"ENDPOINT"`
	Role            *string      `koanf:"ROLE"`
	Profile         *string      `koanf:"PROFILE"`
	StaticAccessKey *string      `koanf:"STATIC_ACCESS_KEY"`
	StaticSecretKey *string      `koanf:"STATIC_SECRET_KEY"`
	Tables          DynamoTables `koanf:"TABLES"`
}

// PostgresT contains PostgreSQL connection configuration
type PostgresT struct {
	CreateTables bool   `koanf:"CREATE_TABLES"`
	Host         string `koanf:"HOST"`
	Port         int    `koanf:"PORT"`
	DBName       string `koanf:"DB_NAME"`
	User         string `koanf:"USER"`
	Password     string `koanf:"PASSWORD"`
	SSLMode      string `koanf:"SSL_MODE"` // allow value: disable, require
	MaxConns     int32  `koanf:"MAX_CONNS"`
	MinConns     int32  `koanf:"MIN_CONNS"`
}

// OtelT contains OpenTelemetry configuration
type OtelT struct {
	Enabled bool `koanf:"ENABLED"`
	// Debug = -4, Info = 0, Warn = 4, Error = 8
	LogLevel            int    `koanf:"LOG_LEVEL"`
	AutoInstrumentation bool   `koanf:"AUTO_INSTRUMENTATION"`
	ExporterType        string `koanf:"EXPORTER_TYPE"`
	FilePath            string `koanf:"FILE_PATH"`
	CollectorEndpoint   string `koanf:"COLLECTOR_ENDPOINT"`
	CollectorInsecure   bool   `koanf:"COLLECTOR_INSECURE"`
}

// Validate checks if the OtelT configuration is valid
func (o *OtelT) validate() {
	if o.Enabled {
		allowExporterType := []string{"discard", "stdout", "file", "otlp-grpc", "otlp-http"}
		if !lo.Contains(allowExporterType, o.ExporterType) {
			panic("OTEL.EXPORTER_TYPE must be one of [discard, stdout, file, otlp-grpc, otlp-http]")
		}
		if o.ExporterType == "file" && o.FilePath == "" {
			panic("OTEL.FILE_PATH is required when OTEL.EXPORTER_TYPE is file")
		}
		if o.ExporterType == "otlp-grpc" && o.CollectorEndpoint == "" {
			panic("OTEL.COLLECTOR_ENDPOINT is required when OTEL.EXPORTER_TYPE is otlp-grpc")
		}
		if o.ExporterType == "otlp-http" && o.CollectorEndpoint == "" {
			panic("OTEL.COLLECTOR_ENDPOINT is required when OTEL.EXPORTER_TYPE is otlp-http")
		}
	}
}

func (o *OtelT) loadDefault() {
	if o.ExporterType == "" {
		o.ExporterType = "discard"
	}
}

// MetricsT contains Prometheus metrics configuration.
//
// Metrics are served on their own listener, separate from the client and admin
// listeners, so Prometheus can scrape without being granted admin API access.
type MetricsT struct {
	Enabled bool   `koanf:"ENABLED"`
	Port    int    `koanf:"PORT"`
	Path    string `koanf:"PATH"`
	// MsgTypeAllowlist names the app-level msg_type values that get their own
	// metric label. Anything not listed is reported as "other". Empty (the
	// default) collapses every app-level msg_type — msg_type is
	// client-controlled, so this list is what bounds label cardinality.
	MsgTypeAllowlist []string `koanf:"MSG_TYPE_ALLOWLIST"`
}

// maxMetricsMsgTypeLen must stay in sync with metrics.maxMsgTypeLen.
const maxMetricsMsgTypeLen = 32

func (m *MetricsT) validate() {
	if !m.Enabled {
		return
	}
	if m.Port <= 0 || m.Port > 65535 {
		panic("METRICS.PORT must be between 1 and 65535 when METRICS.ENABLED is true")
	}
	if !strings.HasPrefix(m.Path, "/") {
		panic("METRICS.PATH must start with '/' when METRICS.ENABLED is true")
	}
	for _, e := range m.MsgTypeAllowlist {
		if e == "" || len(e) > maxMetricsMsgTypeLen {
			panic("METRICS.MSG_TYPE_ALLOWLIST entries must be 1..32 characters")
		}
		for i := 0; i < len(e); i++ {
			if e[i] < 0x20 || e[i] > 0x7E {
				panic("METRICS.MSG_TYPE_ALLOWLIST entries must be printable ASCII")
			}
		}
	}
}

func (m *MetricsT) loadDefault() {
	if m.Port == 0 {
		m.Port = 9090
	}
	if m.Path == "" {
		m.Path = "/metrics"
	}
}

// ValidateForTest exposes validate() to the types_test package.
func (m *MetricsT) ValidateForTest() { m.validate() }

// LoadDefaultForTest exposes loadDefault() to the types_test package.
func (m *MetricsT) LoadDefaultForTest() { m.loadDefault() }

// PushT configures outbound push notifications.
//
// Disabled by default: with ENABLED false, a caller passing a push option is
// ignored (and logged), so existing deployments behave exactly as before.
type PushT struct {
	Enabled  bool     `koanf:"ENABLED"`
	Provider string   `koanf:"PROVIDER"`
	FCM      PushFCMT `koanf:"FCM"`
	// StaleAfter bounds how long an unseen device registration is kept.
	// Google treats a registration inactive for a month as stale.
	StaleAfter time.Duration `koanf:"STALE_AFTER"`
}

type PushFCMT struct {
	// ServiceAccountJSON is a filesystem path, not the JSON body: env-var
	// overrides are currently broken (known pkg/koanf bug, see README.md), so
	// the credential must come from a mounted file.
	ServiceAccountJSON string `koanf:"SERVICE_ACCOUNT_JSON"`
}

func (p *PushT) loadDefault() {
	if p.Provider == "" {
		p.Provider = "fcm"
	}
	if p.StaleAfter == 0 {
		p.StaleAfter = 30 * 24 * time.Hour
	}
}

func (p *PushT) validate() {
	if !p.Enabled {
		return
	}
	if p.Provider != "fcm" {
		panic("PUSH.PROVIDER must be \"fcm\" when PUSH.ENABLED is true")
	}
	if p.FCM.ServiceAccountJSON == "" {
		panic("PUSH.FCM.SERVICE_ACCOUNT_JSON is required when PUSH.ENABLED is true")
	}
}

// DynamoTables contains DynamoDB table name configurations
type DynamoTables struct {
	ActiveConnection string `koanf:"ACTIVE_CONNECTION"`
	User             string `koanf:"USER"`
	PendingMessage   string `koanf:"PENDING_MESSAGE"`
	Device           string `koanf:"DEVICE"`
}

func (t *DynamoTables) loadDefault() {
	// Device is defaulted because it was added after the existing deployments
	// wrote their config: an unset name would otherwise reach DynamoDB as an
	// empty table name and fail every device call at runtime, including the
	// startup migration. The other table names predate this and are left
	// alone, so their existing config keeps deciding.
	if t.Device == "" {
		t.Device = "devices"
	}
}
