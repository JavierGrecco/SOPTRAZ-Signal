package relay

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

type outboxTestSender struct {
	err     error
	calls   int
	batches [][]model.Observation
}

func (s *outboxTestSender) Send(_ context.Context, observations []model.Observation) error {
	s.calls++
	s.batches = append(s.batches, cloneRelayObservations(observations))
	return s.err
}

func outboxTestSnapshot(deviceID string, now time.Time, value string) []model.Observation {
	observation := validNodeBatch(now).Observations[0]
	observation.ID = "outbox-" + value
	observation.Asset.DeviceID = deviceID
	observation.Metric.Value = json.RawMessage(value)
	observation.ObservedAt = now
	observation.CollectedAt = now
	return []model.Observation{observation}
}

func TestFileNodeOutboxPersistsAndRecoversLatestSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "node-outbox.json")
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	outbox, err := OpenFileNodeOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("OpenFileNodeOutbox() error = %v", err)
	}
	first := outboxTestSnapshot("device-01", now, "41")
	if err := outbox.Save(first); err != nil {
		t.Fatalf("Save(first) error = %v", err)
	}
	second := outboxTestSnapshot("device-01", now.Add(time.Second), "73")
	if err := outbox.Save(second); err != nil {
		t.Fatalf("Save(second) error = %v", err)
	}
	pending, exists, err := outbox.Pending()
	if err != nil || !exists {
		t.Fatalf("Pending() = %v, %v", exists, err)
	}
	if len(pending) != 1 || string(pending[0].Metric.Value) != "73" {
		t.Fatalf("pending snapshot = %#v, want only latest value 73", pending)
	}
	if err := outbox.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenFileNodeOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("reopen outbox: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	recovered, exists, err := reopened.Pending()
	if err != nil || !exists {
		t.Fatalf("recovered Pending() = %v, %v", exists, err)
	}
	if len(recovered) != 1 || string(recovered[0].Metric.Value) != "73" {
		t.Fatalf("recovered snapshot = %#v, want latest value 73", recovered)
	}
}

func TestFileNodeOutboxBindsSnapshotToDeviceAndRejectsDuplicates(t *testing.T) {
	outbox, err := OpenFileNodeOutbox(filepath.Join(t.TempDir(), "outbox.json"), "device-01")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outbox.Close() }()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	wrongDevice := outboxTestSnapshot("device-02", now, "1")
	if err := outbox.Save(wrongDevice); err == nil {
		t.Fatal("outbox accepted a snapshot for another device")
	}
	duplicate := outboxTestSnapshot("device-01", now, "1")
	copy := duplicate[0]
	copy.ID = "duplicate-id"
	duplicate = append(duplicate, copy)
	if err := outbox.Save(duplicate); err == nil {
		t.Fatal("outbox accepted duplicate metric identity")
	}
	pending, exists, err := outbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if exists || len(pending) != 0 {
		t.Fatalf("invalid snapshots changed outbox: exists=%v observations=%d", exists, len(pending))
	}
}

func TestDurableNodeRelaySenderRetainsUntilAcknowledged(t *testing.T) {
	outbox, err := OpenFileNodeOutbox(filepath.Join(t.TempDir(), "outbox.json"), "device-01")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outbox.Close() }()

	sender := &outboxTestSender{err: errors.New("Relay unavailable")}
	durable := NewDurableNodeRelaySender(sender, outbox)
	snapshot := outboxTestSnapshot("device-01", time.Now().UTC(), "42")
	if err := durable.Send(context.Background(), snapshot); !errors.Is(err, ErrNodeRelayDeliveryPending) {
		t.Fatalf("Send() error = %v, want ErrNodeRelayDeliveryPending when Relay is unavailable", err)
	}
	pending, exists, err := outbox.Pending()
	if err != nil || !exists {
		t.Fatalf("pending snapshot after send failure: exists=%v err=%v", exists, err)
	}
	if len(pending) != 1 || string(pending[0].Metric.Value) != "42" {
		t.Fatalf("pending snapshot after failure = %#v", pending)
	}

	sender.err = nil
	if err := durable.Send(context.Background(), outboxTestSnapshot("device-01", time.Now().UTC().Add(time.Second), "43")); err != nil {
		t.Fatalf("Send() after Relay recovery error = %v", err)
	}
	pending, exists, err = outbox.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if exists || len(pending) != 0 {
		t.Fatalf("outbox not cleared after successful ACK: exists=%v observations=%d", exists, len(pending))
	}
	if sender.calls != 2 {
		t.Fatalf("sender calls = %d, want 2", sender.calls)
	}
}

func TestFileNodeOutboxRejectsCorruptStateAndSymlink(t *testing.T) {
	cases := []string{
		"{",
		`{"schemaVersion":"signal.node-outbox.v2","deviceId":"device-01","updatedAt":"2026-12-19T12:00:00Z","observations":[]}`,
		`{"schemaVersion":"signal.node-outbox.v1","deviceId":"device-02","updatedAt":"2026-12-19T12:00:00Z","observations":[]}`,
	}
	for index, body := range cases {
		casePath := filepath.Join(t.TempDir(), "outbox.json")
		if err := os.WriteFile(casePath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenFileNodeOutbox(casePath, "device-01"); err == nil {
			t.Fatalf("OpenFileNodeOutbox() accepted corrupt case %d", index)
		}
	}
	root := t.TempDir()
	target := filepath.Join(root, "target.json")
	state := nodeOutboxFile{
		SchemaVersion: NodeOutboxSchemaV1,
		DeviceID:      "device-01",
		UpdatedAt:     time.Now().UTC(),
		Observations:  outboxTestSnapshot("device-01", time.Now().UTC(), "10"),
	}
	payload, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(target, link); err == nil {
		if outbox, err := OpenFileNodeOutbox(link, "device-01"); err == nil {
			_ = outbox.Close()
			t.Fatal("OpenFileNodeOutbox() accepted a symlink")
		}
	}
}

func TestFileNodeOutboxExclusiveLockAndPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "node-outbox.json")
	outbox, err := OpenFileNodeOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("OpenFileNodeOutbox() error = %v", err)
	}
	if _, err := OpenFileNodeOutbox(path, "device-01"); err == nil {
		t.Fatal("second process acquired an already locked Node outbox")
	}
	if err := outbox.Save(outboxTestSnapshot("device-01", time.Now().UTC(), "42")); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	if runtime.GOOS != "windows" {
		for _, item := range []struct {
			path string
			want os.FileMode
		}{
			{path: path, want: 0o600},
			{path: path + ".lock", want: 0o600},
			{path: filepath.Dir(path), want: 0o700},
		} {
			info, err := os.Stat(item.path)
			if err != nil {
				t.Fatalf("Stat(%q) error = %v", item.path, err)
			}
			if got := info.Mode().Perm(); got != item.want {
				t.Errorf("permissions for %q = %04o, want %04o", item.path, got, item.want)
			}
		}
	}

	if err := outbox.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := outbox.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if _, _, err := outbox.Pending(); err == nil {
		t.Fatal("closed Node outbox returned pending state")
	}

	reopened, err := OpenFileNodeOutbox(path, "device-01")
	if err != nil {
		t.Fatalf("reopen after lock release: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	pending, exists, err := reopened.Pending()
	if err != nil || !exists || len(pending) != 1 {
		t.Fatalf("reopened pending snapshot = (%d, %v, %v), want one snapshot", len(pending), exists, err)
	}
}

func TestDurableNodeRelaySenderDoesNotClassifyPersistenceErrorsAsPending(t *testing.T) {
	outbox, err := OpenFileNodeOutbox(filepath.Join(t.TempDir(), "outbox.json"), "device-01")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outbox.Close() }()
	sender := &outboxTestSender{}
	durable := NewDurableNodeRelaySender(sender, outbox)

	invalid := outboxTestSnapshot("device-02", time.Now().UTC(), "99")
	err = durable.Send(context.Background(), invalid)
	if err == nil {
		t.Fatal("Send() accepted a snapshot belonging to another device")
	}
	if errors.Is(err, ErrNodeRelayDeliveryPending) {
		t.Fatalf("persistence validation failure was misclassified as a network outage: %v", err)
	}
	if sender.calls != 0 {
		t.Fatalf("Relay sender was called %d times for an invalid snapshot", sender.calls)
	}
}
