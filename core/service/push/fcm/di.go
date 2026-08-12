package fcm

import (
	"context"

	"github.com/samber/do/v2"

	"github.com/pipewave-dev/go-pkg/core/service/push"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

// NewDI provides the PushSender singleton.
//
// It lives in this package rather than in push/ because fcm already imports
// push (for the PushSender interface); putting the provider here means it can
// call New directly, with no registry, no init() and no blank import whose
// necessity would be invisible at the call site. Provider-agnosticism costs
// nothing to give up: PushT.validate() panics on any PUSH.PROVIDER other than
// "fcm", so a second implementation would require touching config validation
// anyway, and that is the moment to reintroduce indirection.
//
// Registered with do.Lazy like every other provider in do_packages.go, so it
// only runs when something actually invokes a PushSender.
//
// The (nil, nil) return when push is disabled is deliberate and is the whole
// contract with the mediator: a deployment with no PUSH config must start
// normally, so a disabled push must NOT be a DI error. Disabled yields a nil
// sender, and mediatorSvc.maybePush treats nil as "push disabled".
//
// An error is returned ONLY when push is explicitly ENABLED but cannot be
// built. Note the mediator's optional do.Invoke DISCARDS that error by design
// (nil == disabled is correct there), so the error alone does not stop a
// broken-but-enabled deployment from booting silently. The container closes
// that gap by resolving the sender eagerly at startup and exiting on failure
// — see VerifyPushEnabled and its caller in cmd/pipewave-server.
func NewDI(i do.Injector) (push.PushSender, error) {
	c := do.MustInvoke[configprovider.ConfigStore](i)

	cfg := c.Env().Push
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}

	return New(context.Background(), cfg.FCM.ServiceAccountJSON)
}

// VerifyPushEnabled forces the PushSender to be built when push is enabled,
// so a misconfiguration fails at startup instead of silently disabling every
// push for the life of the process.
//
// This exists because the only other consumer, the mediator, deliberately
// discards the invoke error (an absent sender is how "push disabled" is
// represented). Without an eager check, PUSH.ENABLED=true plus an unreadable
// or wrong credential file yields a container that boots healthy, logs
// nothing, and never delivers a single notification — the exact failure the
// config's own validation cannot catch, since it only checks the path is
// non-empty, never that it loads.
//
// Returns nil when push is disabled (nothing to verify) or when the sender
// builds successfully.
func VerifyPushEnabled(i do.Injector, c configprovider.ConfigStore) error {
	cfg := c.Env().Push
	if cfg == nil || !cfg.Enabled {
		return nil
	}

	sender, err := do.Invoke[push.PushSender](i)
	if err != nil {
		return err
	}
	if sender == nil {
		// Defensive: NewDI returns a non-nil sender whenever Enabled is true,
		// so this means the wiring regressed (e.g. the provider stopped being
		// registered). Better a loud startup failure than silent no-op pushes.
		return errPushEnabledButNilSender
	}
	return nil
}

// errPushEnabledButNilSender reports the wiring regression above.
var errPushEnabledButNilSender = pushWiringError("push: PUSH.ENABLED is true but no PushSender could be resolved " +
	"(the provider is not registered in the DI package)")

type pushWiringError string

func (e pushWiringError) Error() string { return string(e) }
