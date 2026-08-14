package moduledelivery

import (
	"context"
	"testing"
	"time"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/repository"
	types "github.com/pipewave-dev/go-pkg/export/types"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
	"github.com/stretchr/testify/require"
)

// fakeActiveConnStore stubs repository.ActiveConnStore; only CleanUpExpiredConnections
// is exercised by these tests, everything else panics via embedding the nil interface.
type fakeActiveConnStore struct {
	repository.ActiveConnStore
	cleanUpCalled bool
}

func (f *fakeActiveConnStore) CleanUpExpiredConnections(ctx context.Context) aerror.AError {
	f.cleanUpCalled = true
	return nil
}

// fakePendingMessageRepo stubs repository.PendingMessageRepo similarly.
type fakePendingMessageRepo struct {
	repository.PendingMessageRepo
	cleanUpCalled bool
}

func (f *fakePendingMessageRepo) CleanUpExpiredPendingMessages(ctx context.Context) aerror.AError {
	f.cleanUpCalled = true
	return nil
}

// fakeDeviceStore stubs repository.DeviceStore, recording Upsert/Delete calls.
type fakeDeviceStore struct {
	repository.DeviceStore
	upserted      *entities.Device
	upsertErr     aerror.AError
	deletedUserID *string
	deletedToken  *string
	deleteErr     aerror.AError

	deleteStaleCalled bool
	deleteStaleCutoff time.Time
	deleteStaleCount  int
	deleteStaleErr    aerror.AError
}

func (f *fakeDeviceStore) DeleteStale(ctx context.Context, before time.Time) (int, aerror.AError) {
	f.deleteStaleCalled = true
	f.deleteStaleCutoff = before
	return f.deleteStaleCount, f.deleteStaleErr
}

func (f *fakeDeviceStore) Upsert(ctx context.Context, device entities.Device) aerror.AError {
	d := device
	f.upserted = &d
	return f.upsertErr
}

func (f *fakeDeviceStore) Delete(ctx context.Context, userID string, token string) aerror.AError {
	u := userID
	t := token
	f.deletedUserID = &u
	f.deletedToken = &t
	return f.deleteErr
}

// fakeAllRepository stubs repository.AllRepository, wiring in the fakes above.
type fakeAllRepository struct {
	repository.AllRepository
	activeConn *fakeActiveConnStore
	pending    *fakePendingMessageRepo
	device     *fakeDeviceStore
}

func (f *fakeAllRepository) ActiveConnStore() repository.ActiveConnStore   { return f.activeConn }
func (f *fakeAllRepository) PendingMessage() repository.PendingMessageRepo { return f.pending }
func (f *fakeAllRepository) Device() repository.DeviceStore                { return f.device }

func newFakeRepo() *fakeAllRepository {
	return &fakeAllRepository{
		activeConn: &fakeActiveConnStore{},
		pending:    &fakePendingMessageRepo{},
		device:     &fakeDeviceStore{},
	}
}

// TestServices_SetsRepo is a regression test for a bug where moduleDelivery.Services()
// built &getServices{...} without setting the repo field, leaving g.repo nil even
// though moduleDelivery.repo was populated. CleanUp dereferences g.repo, so every
// real call to POST /api/v1/maintenance/cleanup nil-panicked. This test constructs
// moduleDelivery the same way Services() receives it and asserts CleanUp completes
// without panicking, so a future omission of the repo field is caught immediately.
func TestServices_SetsRepo(t *testing.T) {
	repo := newFakeRepo()
	d := &moduleDelivery{repo: repo}

	svc := d.Services()

	require.NotPanics(t, func() {
		aErr := svc.CleanUp(context.Background())
		require.Nil(t, aErr)
	})
	require.True(t, repo.activeConn.cleanUpCalled)
	require.True(t, repo.pending.cleanUpCalled)
}

// newTestConfigStore builds a real ConfigStore and then overwrites its Push
// block. FromGoStruct runs LoadDefault(), which would fill StaleAfter with the
// 30-day default and make the zero-value cases untestable, so the block is
// replaced afterwards via the live pointer Env() hands back.
func newTestConfigStore(push *types.PushT) configprovider.ConfigStore {
	c := configprovider.FromGoStruct(types.EnvType{
		Info:              &types.InfoT{Env: "test"},
		AnonymousInstance: &types.AnonymousInstanceT{Secret: "test-secret"},
	})
	c.Env().Push = push
	return c
}

// TestCleanUp_StaleDeviceSweep_GuardsAgainstZeroStaleAfter is the safety test
// for the device sweep. The cutoff is time.Now().Add(-StaleAfter), so a zero or
// missing StaleAfter collapses the cutoff to "now" — which is later than every
// row's last_seen_at and would therefore wipe the ENTIRE devices table on the
// next cleanup tick. CleanUp must SKIP the sweep in that case, never fall back
// to a default.
func TestCleanUp_StaleDeviceSweep_GuardsAgainstZeroStaleAfter(t *testing.T) {
	tests := []struct {
		name string
		cfg  configprovider.ConfigStore
	}{
		{"nil ConfigStore", nil},
		{"nil Push block", newTestConfigStore(nil)},
		{"zero StaleAfter", newTestConfigStore(&types.PushT{})},
		{"negative StaleAfter", newTestConfigStore(&types.PushT{StaleAfter: -time.Hour})},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepo()
			g := &getServices{repo: repo, c: tt.cfg}

			aErr := g.CleanUp(context.Background())
			require.Nil(t, aErr)

			require.False(t, repo.device.deleteStaleCalled,
				"an unset/zero StaleAfter must NOT sweep devices — the cutoff would be now and delete every row")
			// The other two sweeps must still run.
			require.True(t, repo.activeConn.cleanUpCalled)
			require.True(t, repo.pending.cleanUpCalled)
		})
	}
}

// TestCleanUp_StaleDeviceSweep_UsesConfiguredCutoff proves the sweep does run
// with a sane cutoff when StaleAfter is configured.
func TestCleanUp_StaleDeviceSweep_UsesConfiguredCutoff(t *testing.T) {
	repo := newFakeRepo()
	repo.device.deleteStaleCount = 3
	staleAfter := 30 * 24 * time.Hour
	g := &getServices{repo: repo, c: newTestConfigStore(&types.PushT{StaleAfter: staleAfter})}

	before := time.Now()
	aErr := g.CleanUp(context.Background())
	after := time.Now()

	require.Nil(t, aErr)
	require.True(t, repo.device.deleteStaleCalled)

	// cutoff must be ~staleAfter in the past, bracketed by the call window.
	require.False(t, repo.device.deleteStaleCutoff.Before(before.Add(-staleAfter)),
		"cutoff %v is older than expected", repo.device.deleteStaleCutoff)
	require.False(t, repo.device.deleteStaleCutoff.After(after.Add(-staleAfter)),
		"cutoff %v is newer than expected", repo.device.deleteStaleCutoff)
}

// TestCleanUp_StaleDeviceSweep_ErrorAggregated checks the third sweep joins the
// same non-nil-only aggregation as the other two.
func TestCleanUp_StaleDeviceSweep_ErrorAggregated(t *testing.T) {
	repo := newFakeRepo()
	repo.device.deleteStaleErr = aerror.New(context.Background(), aerror.ErrUnexpectedDatabase, nil)
	g := &getServices{repo: repo, c: newTestConfigStore(&types.PushT{StaleAfter: time.Hour})}

	aErr := g.CleanUp(context.Background())
	require.NotNil(t, aErr, "a failing device sweep must surface as an error")
	require.True(t, repo.device.deleteStaleCalled)
}

func TestGetServices_RegisterDevice(t *testing.T) {
	repo := newFakeRepo()
	g := &getServices{repo: repo}

	aErr := g.RegisterDevice(context.Background(), "user-1", "token-1", "ios")
	require.Nil(t, aErr)
	require.NotNil(t, repo.device.upserted)
	require.Equal(t, "user-1", repo.device.upserted.UserID)
	require.Equal(t, "token-1", repo.device.upserted.Token)
	require.Equal(t, "ios", repo.device.upserted.Platform)
}

func TestGetServices_RegisterDevice_Validation(t *testing.T) {
	tests := []struct {
		name     string
		userID   string
		token    string
		platform string
		wantCode aerror.ErrorCode
	}{
		{"empty userID", "", "token-1", "ios", aerror.ErrValidateRequired},
		{"empty token", "user-1", "", "ios", aerror.ErrValidateRequired},
		{"invalid platform", "user-1", "token-1", "windows-phone", aerror.ErrValidateOneOf},
		{"empty platform", "user-1", "token-1", "", aerror.ErrValidateOneOf},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepo()
			g := &getServices{repo: repo}

			aErr := g.RegisterDevice(context.Background(), tt.userID, tt.token, tt.platform)
			require.NotNil(t, aErr)
			require.Equal(t, tt.wantCode, aErr.ErrorCode())
			require.Nil(t, repo.device.upserted, "invalid input must not reach the store")
		})
	}
}

func TestGetServices_RegisterDevice_AllValidPlatforms(t *testing.T) {
	for _, platform := range []string{"web", "ios", "android"} {
		t.Run(platform, func(t *testing.T) {
			repo := newFakeRepo()
			g := &getServices{repo: repo}

			aErr := g.RegisterDevice(context.Background(), "user-1", "token-1", platform)
			require.Nil(t, aErr)
			require.NotNil(t, repo.device.upserted)
		})
	}
}

func TestGetServices_UnregisterDevice(t *testing.T) {
	repo := newFakeRepo()
	g := &getServices{repo: repo}

	aErr := g.UnregisterDevice(context.Background(), "user-1", "token-1")
	require.Nil(t, aErr)
	require.NotNil(t, repo.device.deletedToken)
	require.Equal(t, "user-1", *repo.device.deletedUserID)
	require.Equal(t, "token-1", *repo.device.deletedToken)
}

func TestGetServices_UnregisterDevice_Validation(t *testing.T) {
	tests := []struct {
		name   string
		userID string
		token  string
	}{
		{"empty userID", "", "token-1"},
		{"empty token", "user-1", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeRepo()
			g := &getServices{repo: repo}

			aErr := g.UnregisterDevice(context.Background(), tt.userID, tt.token)
			require.NotNil(t, aErr)
			require.Equal(t, aerror.ErrValidateRequired, aErr.ErrorCode())
			require.Nil(t, repo.device.deletedToken, "invalid input must not reach the store")
		})
	}
}
