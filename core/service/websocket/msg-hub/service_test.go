package msghub

import (
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	workerpool "github.com/pipewave-dev/go-pkg/pkg/worker-pool"
)

func newTestHub(t *testing.T, workers, buffer int) *msgHubSvc {
	t.Helper()
	wp := workerpool.New(&workerpool.WorkerPoolCfn{
		Workers:        workers,
		Buffer:         buffer,
		UpperThreshold: workerpool.Threshold{Value: 1 << 30},
		LowerThreshold: workerpool.Threshold{Value: -1},
	})
	wp.Start()
	t.Cleanup(wp.Close)
	return &msgHubSvc{registry: make(map[string]map[string]entry), ttl: time.Hour, wp: wp}
}

func waitFor(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal(msg)
	}
}

// A session waiting to reconnect must not occupy a shared worker: the same pool
// handles inbound messages, so N disconnects used to stall N workers for the TTL.
func TestRegister_DoesNotOccupyWorkers(t *testing.T) {
	const workers = 2
	hub := newTestHub(t, workers, 64)
	for i := range workers * 4 {
		hub.Register("user-"+strconv.Itoa(i), "inst", func() {})
	}
	t.Cleanup(func() {
		for i := range workers * 4 {
			hub.Deregister("user-"+strconv.Itoa(i), "inst")
		}
	})

	ran := make(chan struct{})
	if !hub.wp.Submit(func() { close(ran) }) {
		t.Fatal("pool rejected the task")
	}
	waitFor(t, ran, "worker pool is blocked by sessions waiting to reconnect")
}

func TestRegister_ExpiryRunsOnceAndClearsRegistry(t *testing.T) {
	hub := newTestHub(t, 1, 8)
	expired := make(chan struct{})
	hub.registerWithTTL("u", "i", 10*time.Millisecond, func() { close(expired) })
	waitFor(t, expired, "onExpired was not called")
	if hub.IsRegistered("u", "i") {
		t.Fatal("session still registered after expiry")
	}
}

func TestRegister_ExpiryRunsWhenQueueIsFull(t *testing.T) {
	hub := newTestHub(t, 1, 1)
	release := make(chan struct{})
	started := make(chan struct{})
	hub.wp.Submit(func() { close(started); <-release })
	<-started
	hub.wp.Submit(func() {}) // fills the queue
	defer close(release)

	expired := make(chan struct{})
	hub.registerWithTTL("u", "i", 10*time.Millisecond, func() { close(expired) })
	waitFor(t, expired, "expiry was dropped because the pool queue was full")
}

func TestDeregisterAndReRegister_CancelPreviousExpiry(t *testing.T) {
	hub := newTestHub(t, 1, 8)
	var calls atomic.Int32
	hub.registerWithTTL("u", "i", 20*time.Millisecond, func() { calls.Add(1) })
	hub.Deregister("u", "i")
	hub.registerWithTTL("v", "i", 20*time.Millisecond, func() { calls.Add(1) })
	hub.registerWithTTL("v", "i", time.Hour, func() {})
	defer hub.Deregister("v", "i")

	time.Sleep(100 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		t.Fatalf("cancelled registrations expired %d times", n)
	}
	if !hub.IsRegistered("v", "i") {
		t.Fatal("replacement registration was removed by the old timer")
	}
}
