package push

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/do/v2"

	"github.com/pipewave-dev/go-pkg/export/types"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// stubSender is a PushSender that records nothing — these tests are about DI
// resolution, not delivery.
type stubSender struct{}

func (stubSender) Send(ctx context.Context, tokens []string, p PushOption) ([]DeadToken, aerror.AError) {
	return nil, nil
}

// withBuilder installs a builder for the duration of one test, restoring the
// previous registry afterwards so tests do not leak into each other (fcm's
// init() registers a real "fcm" builder in binaries that link it).
func withBuilder(t *testing.T, provider string, b SenderBuilder) {
	t.Helper()
	prev, had := builders[provider]
	builders[provider] = b
	t.Cleanup(func() {
		if had {
			builders[provider] = prev
			return
		}
		delete(builders, provider)
	})
}

func newInjector(t *testing.T, env types.EnvType) do.Injector {
	t.Helper()
	cfg := configprovider.FromGoStruct(env)
	return do.New(do.Package(
		do.Eager(cfg),
		do.Lazy(NewDI),
	))
}

func baseEnv() types.EnvType {
	return types.EnvType{
		Info:              &types.InfoT{Env: "test"},
		AnonymousInstance: &types.AnonymousInstanceT{Secret: "test-secret"},
	}
}

// TestNewDI_Disabled_YieldsNilSenderWithoutError is the contract the mediator
// depends on: a deployment with no PUSH config must resolve to a nil sender
// and NO error, so do.Invoke succeeds and maybePush's nil check disables push
// silently. If this ever returned an error instead, push would be
// indistinguishable from a broken container at every boot.
func TestNewDI_Disabled_YieldsNilSenderWithoutError(t *testing.T) {
	i := newInjector(t, baseEnv()) // no PUSH block at all

	sender, err := do.Invoke[PushSender](i)
	if err != nil {
		t.Fatalf("disabled push must not be a DI error, got %v", err)
	}
	if sender != nil {
		t.Fatalf("expected a nil sender when push is disabled, got %#v", sender)
	}
}

// TestNewDI_ExplicitlyDisabled_YieldsNilSender covers PUSH present but off.
func TestNewDI_ExplicitlyDisabled_YieldsNilSender(t *testing.T) {
	env := baseEnv()
	env.Push = &types.PushT{Enabled: false}

	sender, err := do.Invoke[PushSender](newInjector(t, env))
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if sender != nil {
		t.Fatalf("expected nil sender, got %#v", sender)
	}
}

// TestNewDI_Enabled_YieldsNonNilSender is the wiring proof: with PUSH.ENABLED
// true and a credential file present, resolving push.PushSender out of the
// injector must produce a real, non-nil sender. Before this provider existed
// the type was registered nowhere, so this invoke always missed and the whole
// feature was dead code.
func TestNewDI_Enabled_YieldsNonNilSender(t *testing.T) {
	saPath := filepath.Join(t.TempDir(), "fcm-sa.json")
	if err := os.WriteFile(saPath, []byte(`{"type":"service_account"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotPath string
	withBuilder(t, "fcm", func(ctx context.Context, cfg BuilderConfig) (PushSender, error) {
		gotPath = cfg.ServiceAccountJSON
		return stubSender{}, nil
	})

	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: saPath},
	}

	sender, err := do.Invoke[PushSender](newInjector(t, env))
	if err != nil {
		t.Fatalf("expected push to build when enabled, got %v", err)
	}
	if sender == nil {
		t.Fatal("PUSH.ENABLED=true must yield a non-nil PushSender — a nil one silently disables the feature")
	}
	if gotPath != saPath {
		t.Fatalf("builder must receive the configured credential path, got %q want %q", gotPath, saPath)
	}
}

// TestNewDI_EnabledButBuilderFails_ReturnsError: a deployment that asked for
// push and cannot have it must fail loudly, not fall back to silently
// notifying nobody.
func TestNewDI_EnabledButBuilderFails_ReturnsError(t *testing.T) {
	buildErr := errors.New("bad credentials")
	withBuilder(t, "fcm", func(ctx context.Context, cfg BuilderConfig) (PushSender, error) {
		return nil, buildErr
	})

	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: "/nonexistent/sa.json"},
	}

	_, err := do.Invoke[PushSender](newInjector(t, env))
	if err == nil {
		t.Fatal("expected an error when push is enabled but cannot be built")
	}
	if !errors.Is(err, buildErr) {
		t.Fatalf("expected the builder's error to surface, got %v", err)
	}
}

// TestNewDI_EnabledUnknownProvider_ReturnsError guards the case where the
// implementation package was not linked into the binary.
func TestNewDI_EnabledUnknownProvider_ReturnsError(t *testing.T) {
	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: "/some/sa.json"},
	}
	// Remove any builder (including one fcm's init may have registered) so
	// this models an unlinked provider.
	prev, had := builders["fcm"]
	delete(builders, "fcm")
	t.Cleanup(func() {
		if had {
			builders["fcm"] = prev
		}
	})

	_, err := do.Invoke[PushSender](newInjector(t, env))
	if err == nil {
		t.Fatal("expected an error when no implementation is registered for the provider")
	}
	var unknown ErrUnknownProvider
	if !errors.As(err, &unknown) {
		t.Fatalf("expected ErrUnknownProvider, got %T: %v", err, err)
	}
}
