package mediatorsvc

import (
	"context"
	"testing"
	"time"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/service/push"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

type fakePushSender struct {
	calls  int
	tokens []string
	dead   []push.DeadToken
}

func (f *fakePushSender) Send(ctx context.Context, tokens []string, p push.PushOption) ([]push.DeadToken, aerror.AError) {
	f.calls++
	f.tokens = append(f.tokens, tokens...)
	return f.dead, nil
}

type fakeDeviceStore struct {
	devices []entities.Device
	deleted []string
}

func (f *fakeDeviceStore) Upsert(ctx context.Context, d entities.Device) aerror.AError { return nil }
func (f *fakeDeviceStore) GetByUser(ctx context.Context, userID string) ([]entities.Device, aerror.AError) {
	return f.devices, nil
}
func (f *fakeDeviceStore) Delete(ctx context.Context, userID string, token string) aerror.AError {
	f.deleted = append(f.deleted, token)
	return nil
}
func (f *fakeDeviceStore) DeleteStale(ctx context.Context, before time.Time) (int, aerror.AError) {
	return 0, nil
}

// TestMaybePush_NilOption_DoesNothing proves the default is off: a caller that
// passes no push option must never trigger a send.
func TestMaybePush_NilOption_DoesNothing(t *testing.T) {
	sender := &fakePushSender{}
	m := &mediatorSvc{pushSender: sender, deviceRepo: &fakeDeviceStore{}}

	m.maybePush(context.Background(), "alice", nil)

	if sender.calls != 0 {
		t.Fatalf("no push option must mean no send, got %d calls", sender.calls)
	}
}

// TestMaybePush_PushDisabled_DoesNotPanic covers a caller asking for push on a
// deployment where push is turned off.
func TestMaybePush_PushDisabled_DoesNotPanic(t *testing.T) {
	m := &mediatorSvc{pushSender: nil, deviceRepo: nil}

	m.maybePush(context.Background(), "alice", &push.PushOption{Title: "hi", Body: "there"})
	// Reaching here without panicking is the assertion.
}

// TestMaybePush_ReapsDeadTokens proves dead tokens reported by the sender are
// removed from the store.
func TestMaybePush_ReapsDeadTokens(t *testing.T) {
	store := &fakeDeviceStore{devices: []entities.Device{{Token: "tok-dead", UserID: "alice"}}}
	sender := &fakePushSender{dead: []push.DeadToken{{Token: "tok-dead", Reason: "UNREGISTERED"}}}
	m := &mediatorSvc{pushSender: sender, deviceRepo: store}

	m.reapDeadTokens(context.Background(), "alice", sender.dead)

	if len(store.deleted) != 1 || store.deleted[0] != "tok-dead" {
		t.Fatalf("expected tok-dead to be reaped, got %v", store.deleted)
	}
}
