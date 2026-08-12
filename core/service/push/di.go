package push

import (
	"context"

	"github.com/samber/do/v2"

	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

// SenderBuilder builds a concrete PushSender for a provider name.
//
// It exists so this package can own the enabled/disabled decision without
// importing core/service/push/fcm — fcm already imports push for the
// PushSender interface, and importing it back would be a cycle. The container
// registers the real builder (see fcm.RegisterBuilder); a deployment that
// never links an implementation simply has no builder and can only run with
// push disabled.
type SenderBuilder func(ctx context.Context, cfg BuilderConfig) (PushSender, error)

// BuilderConfig is the provider-agnostic slice of PUSH config a builder needs.
type BuilderConfig struct {
	// ServiceAccountJSON is a filesystem path to the credential file, not the
	// JSON body — env-var overrides are broken (known pkg/koanf bug), so the
	// credential must come from a mounted file.
	ServiceAccountJSON string
}

// builders maps PUSH.PROVIDER to its constructor. Written only from package
// init functions (fcm's), read only during DI, so no lock is needed.
var builders = map[string]SenderBuilder{}

// RegisterBuilder wires a provider implementation into the DI provider below.
// Intended to be called from an implementation package's init().
func RegisterBuilder(provider string, b SenderBuilder) {
	builders[provider] = b
}

// NewDI provides the PushSender singleton.
//
// Registered with do.Lazy like every other provider in do_packages.go, so it
// only runs when something actually invokes a PushSender — which is the
// mediator, via an optional do.Invoke.
//
// The (nil, nil) return when push is disabled is deliberate and is the whole
// contract with the mediator: a deployment with no PUSH config must start
// normally, so a disabled push must NOT be a DI error (that would make the
// mediator's do.Invoke fail on every boot and, worse, would fail loudly if it
// ever became a MustInvoke). Disabled yields a nil sender, and
// mediatorSvc.maybePush treats nil as "push disabled" and returns early.
//
// An error is returned ONLY when push is explicitly ENABLED but cannot be
// built — a deployment that asked for push and did not get it must fail
// loudly rather than silently never notifying anyone.
func NewDI(i do.Injector) (PushSender, error) {
	c := do.MustInvoke[configprovider.ConfigStore](i)

	cfg := c.Env().Push
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}

	build, ok := builders[cfg.Provider]
	if !ok {
		return nil, ErrUnknownProvider{Provider: cfg.Provider}
	}

	sender, err := build(context.Background(), BuilderConfig{
		ServiceAccountJSON: cfg.FCM.ServiceAccountJSON,
	})
	if err != nil {
		return nil, err
	}
	return sender, nil
}

// ErrUnknownProvider reports a PUSH.PROVIDER with no linked implementation.
// PushT.validate() already rejects unknown names at config load, so reaching
// this means the implementation package was not linked into the binary.
type ErrUnknownProvider struct {
	Provider string
}

func (e ErrUnknownProvider) Error() string {
	return "push: no sender implementation registered for PUSH.PROVIDER=" + e.Provider +
		" (is the provider package linked into the binary?)"
}
