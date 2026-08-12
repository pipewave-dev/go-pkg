package moduledelivery

import (
	"context"
	"testing"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/repository"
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
