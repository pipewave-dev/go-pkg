package pipewave

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/do/v2"

	"github.com/pipewave-dev/go-pkg/core/service/push"
	"github.com/pipewave-dev/go-pkg/export/types"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

// These tests exercise the REAL injectionPackage — the same do.Package the
// container builds — and resolve push.PushSender out of it with the exact
// optional-invoke call the mediator makes
// (core/service/websocket/mediator/service/0.new.go). They exist because a
// missing registration is invisible to the compiler: do.Invoke would simply
// miss, pushSender would be nil forever, and every push would be silently
// dropped with "push requested but push is disabled".
//
// Only the PushSender provider is resolved, so the repository/queue/pubsub
// factories are never invoked (every other entry is do.Lazy) and no backing
// services are needed.

func testInjector(t *testing.T, env types.EnvType) do.Injector {
	t.Helper()
	cfg := configprovider.FromGoStruct(env)
	return do.New(injectionPackage(
		cfg,
		slog.New(slog.NewTextHandler(os.Stderr, nil)),
		// Never invoked: nothing in these tests resolves these types, and
		// every provider that would is do.Lazy.
		nil, nil, nil,
	))
}

func testEnv() types.EnvType {
	return types.EnvType{
		Info:              &types.InfoT{Env: "test"},
		AnonymousInstance: &types.AnonymousInstanceT{Secret: "test-secret"},
	}
}

// TestInjectionPackage_PushDisabled_YieldsNilSender: the default deployment.
// The mediator must get a nil sender and no panic, so push stays inert.
func TestInjectionPackage_PushDisabled_YieldsNilSender(t *testing.T) {
	i := testInjector(t, testEnv()) // no PUSH block

	sender, err := do.Invoke[push.PushSender](i)
	if err != nil {
		t.Fatalf("disabled push must not error the injector, got %v", err)
	}
	if sender != nil {
		t.Fatalf("expected nil sender with push disabled, got %#v", sender)
	}
}

// TestInjectionPackage_PushEnabled_YieldsNonNilSender is THE wiring proof:
// with PUSH.ENABLED true, resolving push.PushSender from the real container
// package returns a live sender. A real (dummy) service-account file is used
// so the fcm builder registered by the blank import in do_packages.go is the
// one actually exercised.
func TestInjectionPackage_PushEnabled_YieldsNonNilSender(t *testing.T) {
	// A structurally valid service-account JSON. firebase.NewApp only parses
	// the credential here; no network call is made until a message is sent.
	saPath := filepath.Join(t.TempDir(), "fcm-sa.json")
	const dummySA = `{
  "type": "service_account",
  "project_id": "test-project",
  "private_key_id": "abc123",
  "private_key": "-----BEGIN PRIVATE KEY-----\nMIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8wggE7AgEAAkEA0m5lyoTFvBFTJDcE\n-----END PRIVATE KEY-----\n",
  "client_email": "test@test-project.iam.gserviceaccount.com",
  "client_id": "123456789",
  "token_uri": "https://oauth2.googleapis.com/token"
}`
	if err := os.WriteFile(saPath, []byte(dummySA), 0o600); err != nil {
		t.Fatal(err)
	}

	env := testEnv()
	env.Push = &types.PushT{
		Enabled:  true,
		Provider: "fcm",
		FCM:      types.PushFCMT{ServiceAccountJSON: saPath},
	}

	sender, err := do.Invoke[push.PushSender](testInjector(t, env))
	if err != nil {
		t.Fatalf("PUSH.ENABLED=true must resolve a PushSender, got error: %v", err)
	}
	if sender == nil {
		t.Fatal("PUSH.ENABLED=true yielded a nil PushSender — the feature would be dead code")
	}

	// Sanity: it is a usable implementation, not a typed-nil that only looks
	// non-nil. Sending to zero tokens is the documented no-op fast path, so
	// this touches no network.
	if _, aErr := sender.Send(context.Background(), nil, push.PushOption{}); aErr != nil {
		t.Fatalf("expected the zero-token no-op to succeed, got %v", aErr)
	}
}
