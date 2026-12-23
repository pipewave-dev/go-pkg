package deviceRepo_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/repository"
	deviceRepo "github.com/pipewave-dev/go-pkg/core/repository/impl-postgres/device"
	types "github.com/pipewave-dev/go-pkg/export/types"
	"github.com/pipewave-dev/go-pkg/pkg/observer/obs"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/provider/postgres"

	"github.com/stretchr/testify/require"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

// sharedTestPool is started once for the whole package and reused across
// tests: starting a Postgres container per test is slow, and the tests only
// need row-level isolation, which newTestDeviceRepo provides via TRUNCATE.
var (
	sharedTestPool     *pgxpool.Pool
	sharedTestPoolOnce sync.Once
)

// newTestDeviceRepo starts (once per test binary run) a real Postgres
// testcontainer, runs the real migrations so the devices table exists, and
// returns a repository.DeviceStore backed by it. It registers a t.Cleanup
// that truncates the devices table so tests do not see each other's rows.
func newTestDeviceRepo(t *testing.T) repository.DeviceStore {
	t.Helper()
	ctx := context.Background()

	pool := getSharedTestPool(t)

	t.Cleanup(func() {
		_, err := pool.Exec(ctx, `TRUNCATE TABLE devices`)
		require.NoError(t, err, "failed to truncate devices table between tests")
	})

	obsIns := obs.NewObservability(&obs.ObservabilityConfig{})

	cfg := configprovider.FromGoStruct(types.EnvType{
		Info:              &types.InfoT{Env: "test"},
		AnonymousInstance: &types.AnonymousInstanceT{Secret: "test-secret"},
	})

	return deviceRepo.New(cfg, pool, obsIns)
}

// getSharedTestPool starts a single Postgres testcontainer for the whole test
// binary run (package-level, guarded by sync.Once-like bool via TestMain would
// be cleaner, but a lazily-initialized package var keeps this file
// self-contained and mirrors the container-start/cleanup idiom used by
// pkg/queue/adapters/valkey/instance_test.go).
func getSharedTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	var setupErr error
	sharedTestPoolOnce.Do(func() {
		ctx := context.Background()

		container, err := tcpostgres.Run(ctx,
			"postgres:16-alpine",
			tcpostgres.WithDatabase("devicestore_test"),
			tcpostgres.WithUsername("test"),
			tcpostgres.WithPassword("test"),
			tcpostgres.BasicWaitStrategies(),
		)
		if err != nil {
			setupErr = fmt.Errorf("failed to start postgres container: %w", err)
			return
		}

		host, err := container.Host(ctx)
		if err != nil {
			setupErr = fmt.Errorf("failed to get container host: %w", err)
			return
		}

		port, err := container.MappedPort(ctx, "5432/tcp")
		if err != nil {
			setupErr = fmt.Errorf("failed to get mapped port: %w", err)
			return
		}

		pool, err := pgxpool.New(ctx, fmt.Sprintf(
			"host=%s port=%s dbname=devicestore_test user=test password=test sslmode=disable",
			host, port.Port(),
		))
		if err != nil {
			setupErr = fmt.Errorf("failed to create pgx pool: %w", err)
			return
		}

		if err := postgres.RunMigration(ctx, pool); err != nil {
			setupErr = fmt.Errorf("failed to run migrations: %w", err)
			return
		}

		sharedTestPool = pool
	})
	require.NoError(t, setupErr, "failed to set up shared postgres test pool")

	return sharedTestPool
}

// TestUpsert_SameTokenDifferentUser_ChangesOwner is the security-critical case:
// a shared browser logging out and back in as someone else re-registers the
// same FCM token. The token must change owner, leaving exactly one row, or the
// new user receives the previous user's notifications.
func TestUpsert_SameTokenDifferentUser_ChangesOwner(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	if aErr := repo.Upsert(ctx, entities.Device{
		Token: "tok-1", UserID: "alice", Platform: "web",
	}); aErr != nil {
		t.Fatalf("upsert alice: %v", aErr)
	}
	if aErr := repo.Upsert(ctx, entities.Device{
		Token: "tok-1", UserID: "bob", Platform: "web",
	}); aErr != nil {
		t.Fatalf("upsert bob: %v", aErr)
	}

	aliceDevices, aErr := repo.GetByUser(ctx, "alice")
	if aErr != nil {
		t.Fatalf("get alice: %v", aErr)
	}
	if len(aliceDevices) != 0 {
		t.Fatalf("alice must have 0 devices after bob re-registered the token, got %d", len(aliceDevices))
	}

	bobDevices, aErr := repo.GetByUser(ctx, "bob")
	if aErr != nil {
		t.Fatalf("get bob: %v", aErr)
	}
	if len(bobDevices) != 1 {
		t.Fatalf("bob must have exactly 1 device, got %d", len(bobDevices))
	}
}

// TestUpsert_SameTokenTwice_OneRow covers the page-reload case: the browser
// keeps its FCM token across reloads, so repeated registration must collapse
// into one row or the user receives duplicate notifications.
func TestUpsert_SameTokenTwice_OneRow(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	for i := 0; i < 10; i++ {
		if aErr := repo.Upsert(ctx, entities.Device{
			Token: "tok-reload", UserID: "alice", Platform: "web",
		}); aErr != nil {
			t.Fatalf("upsert #%d: %v", i, aErr)
		}
	}

	devices, aErr := repo.GetByUser(ctx, "alice")
	if aErr != nil {
		t.Fatalf("get: %v", aErr)
	}
	if len(devices) != 1 {
		t.Fatalf("10 registrations of the same token must yield 1 row, got %d", len(devices))
	}
}

// TestUpsert_ReRegistration_PreservesCreatedAt pins a CROSS-BACKEND PARITY
// CONTRACT, which is why it asserts something the SQL only expresses by
// omission.
//
// The Postgres upsert deliberately leaves created_at out of its ON CONFLICT
// SET list, so a re-registration refreshes user_id/platform/last_seen_at but
// keeps the original created_at. The DynamoDB backend then hand-reproduces
// that behavior with Set(FieldCreatedAt, IfNotExists(FieldCreatedAt, now)) —
// see core/repository/impl-dynamodb/device/exprbuilder/0.2.creator.go, whose
// comment cites the Postgres behavior as the thing it is matching.
//
// Without this test the parity is held together only by that comment: someone
// "tidying" the SQL by adding created_at = $4 to the SET list would silently
// make the two backends disagree, and nothing would fail.
func TestUpsert_ReRegistration_PreservesCreatedAt(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	const token = "tok-rereg"

	if aErr := repo.Upsert(ctx, entities.Device{
		Token: token, UserID: "alice", Platform: "web",
	}); aErr != nil {
		t.Fatalf("first upsert: %v", aErr)
	}

	devices, aErr := repo.GetByUser(ctx, "alice")
	if aErr != nil {
		t.Fatalf("get after first upsert: %v", aErr)
	}
	if len(devices) != 1 {
		t.Fatalf("expected exactly 1 device after first upsert, got %d", len(devices))
	}
	firstCreatedAt := devices[0].CreatedAt
	firstLastSeenAt := devices[0].LastSeenAt

	// Upsert stamps both columns from a Go time.Now(), so a short sleep is
	// enough to make the second write's timestamp strictly greater. Kept small
	// deliberately: this needs a measurable delta, not a realistic interval.
	time.Sleep(20 * time.Millisecond)

	// Same token, different platform — the platform change proves the other
	// columns DO get refreshed, so an unchanged created_at is a real
	// preservation rather than the whole UPDATE silently not running.
	if aErr := repo.Upsert(ctx, entities.Device{
		Token: token, UserID: "alice", Platform: "ios",
	}); aErr != nil {
		t.Fatalf("second upsert: %v", aErr)
	}

	devices, aErr = repo.GetByUser(ctx, "alice")
	if aErr != nil {
		t.Fatalf("get after second upsert: %v", aErr)
	}
	if len(devices) != 1 {
		t.Fatalf("re-registration must not create a second row, got %d", len(devices))
	}

	got := devices[0]

	if !got.CreatedAt.Equal(firstCreatedAt) {
		t.Fatalf("created_at must survive re-registration (DynamoDB's IfNotExists mirrors this): was %v, now %v",
			firstCreatedAt, got.CreatedAt)
	}
	if !got.LastSeenAt.After(firstLastSeenAt) {
		t.Fatalf("last_seen_at must advance on re-registration: was %v, now %v",
			firstLastSeenAt, got.LastSeenAt)
	}
	if got.Platform != "ios" {
		t.Fatalf("platform must be refreshed on re-registration, got %q", got.Platform)
	}
}

func TestGetByUser_NoDevices_ReturnsEmptyNotError(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	devices, aErr := repo.GetByUser(ctx, "nobody")
	if aErr != nil {
		t.Fatalf("a user with no devices must not be an error, got %v", aErr)
	}
	if len(devices) != 0 {
		t.Fatalf("expected 0 devices, got %d", len(devices))
	}
}

func TestDelete_NonexistentToken_NotAnError(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	if aErr := repo.Delete(ctx, "alice", "never-existed"); aErr != nil {
		t.Fatalf("deleting a nonexistent token must be a no-op, got %v", aErr)
	}
}

// TestDelete_OwnToken_Removed proves the ownership-scoped Delete still
// performs a real deletion for the actual owner.
func TestDelete_OwnToken_Removed(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	if aErr := repo.Upsert(ctx, entities.Device{
		Token: "alices-token", UserID: "alice", Platform: "web",
	}); aErr != nil {
		t.Fatalf("upsert: %v", aErr)
	}

	if aErr := repo.Delete(ctx, "alice", "alices-token"); aErr != nil {
		t.Fatalf("alice deleting her own token: %v", aErr)
	}

	devices, aErr := repo.GetByUser(ctx, "alice")
	if aErr != nil {
		t.Fatalf("get alice: %v", aErr)
	}
	if len(devices) != 0 {
		t.Fatalf("expected alice's token to be removed, still has %d devices", len(devices))
	}
}

// TestDelete_OtherUsersToken_NotDeleted is the ownership security assertion:
// alice must not be able to delete bob's device by supplying his token. This
// asserts the row was NOT touched (bob still has his device), not merely
// that the call returned without error.
func TestDelete_OtherUsersToken_NotDeleted(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	if aErr := repo.Upsert(ctx, entities.Device{
		Token: "bobs-secret-fcm-token", UserID: "bob", Platform: "web",
	}); aErr != nil {
		t.Fatalf("upsert bob's device: %v", aErr)
	}

	// alice tries to delete bob's token. Must be a no-op success, not an
	// error, and must not touch bob's row.
	if aErr := repo.Delete(ctx, "alice", "bobs-secret-fcm-token"); aErr != nil {
		t.Fatalf("delete must be a no-op success even when the token belongs to someone else, got %v", aErr)
	}

	bobDevices, aErr := repo.GetByUser(ctx, "bob")
	if aErr != nil {
		t.Fatalf("get bob: %v", aErr)
	}
	if len(bobDevices) != 1 {
		t.Fatalf("bob's device must survive alice's attempt to delete it by token, got %d devices", len(bobDevices))
	}
	if bobDevices[0].Token != "bobs-secret-fcm-token" {
		t.Fatalf("expected bob's token to remain bobs-secret-fcm-token, got %q", bobDevices[0].Token)
	}
}

func TestDeleteStale_RemovesOnlyOldRows(t *testing.T) {
	ctx := context.Background()
	repo := newTestDeviceRepo(t)

	if aErr := repo.Upsert(ctx, entities.Device{
		Token: "tok-fresh", UserID: "alice", Platform: "web",
	}); aErr != nil {
		t.Fatalf("upsert: %v", aErr)
	}

	// Nothing is older than an hour ago, so nothing should be deleted.
	deleted, aErr := repo.DeleteStale(ctx, time.Now().Add(-time.Hour))
	if aErr != nil {
		t.Fatalf("delete stale: %v", aErr)
	}
	if deleted != 0 {
		t.Fatalf("expected 0 deleted, got %d", deleted)
	}

	// Everything is older than an hour from now.
	deleted, aErr = repo.DeleteStale(ctx, time.Now().Add(time.Hour))
	if aErr != nil {
		t.Fatalf("delete stale: %v", aErr)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 deleted, got %d", deleted)
	}
}
