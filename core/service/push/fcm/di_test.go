package fcm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/do/v2"

	"github.com/pipewave-dev/go-pkg/core/service/push"
	"github.com/pipewave-dev/go-pkg/export/types"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

// A structurally valid service-account JSON. firebase.NewApp only parses the
// credential; no network call happens until a message is actually sent.
const dummyServiceAccount = `{
  "type": "service_account",
  "project_id": "test-project",
  "private_key_id": "abc123",
  "private_key": "-----BEGIN PRIVATE KEY-----\nMIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8wggE7AgEAAkEA0m5lyoTFvBFTJDcE\n-----END PRIVATE KEY-----\n",
  "client_email": "test@test-project.iam.gserviceaccount.com",
  "client_id": "123456789",
  "token_uri": "https://oauth2.googleapis.com/token"
}`

func writeSA(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fcm-sa.json")
	if err := os.WriteFile(p, []byte(dummyServiceAccount), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func baseEnv() types.EnvType {
	return types.EnvType{
		Info:              &types.InfoT{Env: "test"},
		AnonymousInstance: &types.AnonymousInstanceT{Secret: "test-secret"},
	}
}

func newInjector(t *testing.T, env types.EnvType) (do.Injector, configprovider.ConfigStore) {
	t.Helper()
	cfg := configprovider.FromGoStruct(env)
	return do.New(do.Package(
		do.Eager(cfg),
		do.Lazy(NewDI),
	)), cfg
}

// TestNewDI_Disabled_YieldsNilSenderWithoutError is the contract the mediator
// depends on: a deployment with no PUSH config must resolve to a nil sender
// and NO error, so do.Invoke succeeds and maybePush's nil check disables push
// silently. If this returned an error instead, push would be
// indistinguishable from a broken container at every boot.
func TestNewDI_Disabled_YieldsNilSenderWithoutError(t *testing.T) {
	i, _ := newInjector(t, baseEnv()) // no PUSH block at all

	sender, err := do.Invoke[push.PushSender](i)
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

	i, _ := newInjector(t, env)
	sender, err := do.Invoke[push.PushSender](i)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if sender != nil {
		t.Fatalf("expected nil sender, got %#v", sender)
	}
}

// TestNewDI_Enabled_YieldsNonNilSender is the wiring proof: with
// PUSH.ENABLED true and a credential file present, resolving push.PushSender
// must produce a real, non-nil sender. Before this provider existed the type
// was registered nowhere, so the mediator's invoke always missed and the
// whole feature was dead code.
func TestNewDI_Enabled_YieldsNonNilSender(t *testing.T) {
	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: writeSA(t)},
	}

	i, _ := newInjector(t, env)
	sender, err := do.Invoke[push.PushSender](i)
	if err != nil {
		t.Fatalf("expected push to build when enabled, got %v", err)
	}
	if sender == nil {
		t.Fatal("PUSH.ENABLED=true must yield a non-nil PushSender — a nil one silently disables the feature")
	}
}

// TestNewDI_EnabledButBroken_ReturnsError: a credential path that does not
// exist must surface an error rather than a usable-looking sender.
func TestNewDI_EnabledButBroken_ReturnsError(t *testing.T) {
	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: "/nonexistent/definitely-not-here.json"},
	}

	i, _ := newInjector(t, env)
	if _, err := do.Invoke[push.PushSender](i); err == nil {
		t.Fatal("expected an error when push is enabled but the credential cannot be loaded")
	}
}

// TestVerifyPushEnabled_Disabled_NoError: a container with push off must not
// be blocked from starting.
func TestVerifyPushEnabled_Disabled_NoError(t *testing.T) {
	i, cfg := newInjector(t, baseEnv())

	if err := VerifyPushEnabled(i, cfg); err != nil {
		t.Fatalf("disabled push must not block startup, got %v", err)
	}
}

// TestVerifyPushEnabled_EnabledAndValid_NoError: a correctly configured push
// must start normally.
func TestVerifyPushEnabled_EnabledAndValid_NoError(t *testing.T) {
	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: writeSA(t)},
	}

	i, cfg := newInjector(t, env)
	if err := VerifyPushEnabled(i, cfg); err != nil {
		t.Fatalf("a valid push config must not block startup, got %v", err)
	}
}

// TestVerifyPushEnabled_EnabledButBroken_ReturnsError is THE consumer-level
// guard, and the gap the earlier round missed.
//
// The mediator resolves the sender with `pushSender, _ := do.Invoke[...]`,
// discarding the error on purpose (nil == disabled is correct there). That
// means NewDI returning an error is not, by itself, enough to stop a broken
// deployment: without this eager check the container boots healthy and never
// pushes. Testing NewDI in isolation cannot catch that — the contract breaks
// at the consumer.
func TestVerifyPushEnabled_EnabledButBroken_ReturnsError(t *testing.T) {
	env := baseEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: "/nonexistent/definitely-not-here.json"},
	}

	i, cfg := newInjector(t, env)

	// Precondition: this is exactly what the mediator does, and it swallows
	// the failure — the sender ends up nil and push silently does nothing.
	sender, _ := do.Invoke[push.PushSender](i)
	if sender != nil {
		t.Fatal("precondition failed: a broken credential should not build a sender")
	}

	// The container must therefore refuse to start.
	if err := VerifyPushEnabled(i, cfg); err == nil {
		t.Fatal("enabled-but-broken push must fail loudly at startup, " +
			"otherwise the container runs happily and never sends a notification")
	}
}
