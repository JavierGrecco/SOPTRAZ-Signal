package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

type outboxTestSender struct {
	fail      bool
	calls     int
	sentIDs   []string
}

func (s *outboxTestSender) Send(_ context.Context, observations []model.Observation) error {
	s.calls++
	if s.fail {
		return errors.New("Relay unavailable")
	}
	if len(observations) == 0 {
		return errors.New("empty batch reached sender")
	}
	s.sentIDs = append(s.sentIDs, observations[0].ID)
	return nil
}

func TestFileOutboxPersistsFIFOAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node", "device-01.outbox.json")
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)

	outbox, err := OpenFileOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("OpenFileOutbox() error = %v", err)
	}
	first := senderTestObservation(now)
	second := senderTestObservation(now.Add(time.Second))
	second.ID = "obs-02"
	firstID, err := outbox.Enqueue([]model.Observation{first}, now)
	if err != nil {
		t.Fatalf("Enqueue(first) error = %v", err)
	}
	secondID, err := outbox.Enqueue([]model.Observation{second}, now.Add(time.Second))
	if err != nil {
		t.Fatalf("Enqueue(second) error = %v", err)
	}
	if err := outbox.Ack(secondID); !errors.Is(err, ErrOutboxAcknowledgement) {
		t.Fatalf("Ack(out-of-order) error = %v, want ErrOutboxAcknowledgement", err)
	}
	peeked, ok, err := outbox.Peek()
	if err != nil || !ok {
		t.Fatalf("Peek() = (%v, %v, %v), want a queued batch", peeked.ID, ok, err)
	}
	if peeked.ID != firstID || peeked.Observations[0].ID != "obs-01" {
		t.Fatalf("first queued batch = %#v, want first batch", peeked)
	}
	if err := outbox.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, err := OpenFileOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("reopen FileOutbox() error = %v", err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("Close(reopened) error = %v", err)
		}
	}()
	if err := reopened.Ack(firstID); err != nil {
		t.Fatalf("Ack(first) error = %v", err)
	}
	peeked, ok, err = reopened.Peek()
	if err != nil || !ok {
		t.Fatalf("Peek(second) = (%v, %v, %v), want second queued batch", peeked.ID, ok, err)
	}
	if peeked.ID != secondID || peeked.Observations[0].ID != "obs-02" {
		t.Fatalf("second queued batch = %#v, want second batch", peeked)
	}
	if err := reopened.Ack(secondID); err != nil {
		t.Fatalf("Ack(second) error = %v", err)
	}
	pending, err := reopened.PendingCount()
	if err != nil || pending != 0 {
		t.Fatalf("PendingCount() = (%d, %v), want (0, nil)", pending, err)
	}
}

func TestFileOutboxBindsQueueToDeviceAndRejectsConcurrentOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-01.outbox.json")
	outbox, err := OpenFileOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("OpenFileOutbox() error = %v", err)
	}
	if _, err := OpenFileOutbox(path, "device-01"); err == nil {
		t.Fatal("second opener acquired an already-held outbox lock")
	}
	wrongDevice := senderTestObservation(time.Now().UTC())
	wrongDevice.Asset.DeviceID = "device-02"
	if _, err := outbox.Enqueue([]model.Observation{wrongDevice}, time.Now().UTC()); err == nil {
		t.Fatal("outbox accepted an observation belonging to another device")
	}
	if err := outbox.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := OpenFileOutbox(path, "device-02"); err == nil {
		t.Fatal("outbox file was reused for a different device")
	}
}

func TestFileOutboxRejectsCorruptState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.outbox.json")
	if err := os.WriteFile(path, []byte(`{"schemaVersion":"unexpected","deviceId":"device-01","batches":[]}`), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := OpenFileOutbox(path, "device-01"); err == nil {
		t.Fatal("corrupt/unsupported outbox state was accepted")
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed open left a stale lock behind: stat error = %v", err)
	}
}

func TestDurableOutboxSenderRetainsAndRetriesAfterRelayFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-01.outbox.json")
	outbox, err := OpenFileOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("OpenFileOutbox() error = %v", err)
	}
	defer func() {
		if err := outbox.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()

	sink := &outboxTestSender{fail: true}
	sender := &DurableOutboxSender{
		Outbox:          outbox,
		Sender:          sink,
		MaxFlushBatches: 8,
		MinSendInterval: time.Nanosecond,
	}
	now := time.Now().UTC()
	first := senderTestObservation(now)
	err = sender.Send(context.Background(), []model.Observation{first})
	if !errors.Is(err, ErrOutboxDeliveryPending) {
		t.Fatalf("Send(first) error = %v, want ErrOutboxDeliveryPending", err)
	}
	pending, countErr := outbox.PendingCount()
	if countErr != nil || pending != 1 {
		t.Fatalf("PendingCount() after outage = (%d, %v), want (1, nil)", pending, countErr)
	}

	sink.fail = false
	second := senderTestObservation(now.Add(time.Second))
	second.ID = "obs-02"
	if err := sender.Send(context.Background(), []model.Observation{second}); err != nil {
		t.Fatalf("Send(second) after recovery error = %v", err)
	}
	if sink.calls != 3 {
		t.Fatalf("Relay sender calls = %d, want 3 (failed first plus two successful FIFO sends)", sink.calls)
	}
	if len(sink.sentIDs) != 2 || sink.sentIDs[0] != "obs-01" || sink.sentIDs[1] != "obs-02" {
		t.Fatalf("delivered observation order = %v, want [obs-01 obs-02]", sink.sentIDs)
	}
	pending, countErr = outbox.PendingCount()
	if countErr != nil || pending != 0 {
		t.Fatalf("PendingCount() after recovery = (%d, %v), want (0, nil)", pending, countErr)
	}
}

func TestDurableOutboxSenderNeverDropsOnFlushLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-01.outbox.json")
	outbox, err := OpenFileOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("OpenFileOutbox() error = %v", err)
	}
	defer func() {
		if err := outbox.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	}()
	sink := &outboxTestSender{}
	sender := &DurableOutboxSender{
		Outbox:          outbox,
		Sender:          sink,
		MaxFlushBatches: 1,
		MinSendInterval: time.Nanosecond,
	}
	now := time.Now().UTC()
	if err := sender.Send(context.Background(), []model.Observation{senderTestObservation(now)}); err != nil {
		t.Fatalf("Send(first) error = %v", err)
	}
	second := senderTestObservation(now.Add(time.Second))
	second.ID = "obs-02"
	if err := sender.Send(context.Background(), []model.Observation{second}); !errors.Is(err, ErrOutboxDeliveryPending) {
		t.Fatalf("Send(second) error = %v, want pending error after bounded flush", err)
	}
	pending, err := outbox.PendingCount()
	if err != nil || pending != 1 {
		t.Fatalf("PendingCount() = (%d, %v), want one deferred batch", pending, err)
	}
	sender.MaxFlushBatches = 8
	if err := sender.Send(context.Background(), []model.Observation{second}); err != nil {
		t.Fatalf("Send(third) error = %v", err)
	}
	pending, err = outbox.PendingCount()
	if err != nil || pending != 0 {
		t.Fatalf("PendingCount() after later flush = (%d, %v), want (0, nil)", pending, err)
	}
}
