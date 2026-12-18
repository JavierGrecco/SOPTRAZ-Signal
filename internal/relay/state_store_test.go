package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func TestFileRelayStateStorePersistsReplayAndObservationsTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "relay-state.json")
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	store, err := OpenFileRelayStateStore(path)
	if err != nil {
		t.Fatal(err)
	}
	first := validNodeBatch(now)
	if err := store.Accept(first, now); err != nil {
		t.Fatalf("Accept(first) error = %v", err)
	}
	second := validNodeBatch(now.Add(time.Second))
	second.Sequence = 2
	second.SentAt = now.Add(time.Second)
	second.Observations[0].ID = "obs-02"
	second.Observations[0].ObservedAt = now.Add(time.Second)
	second.Observations[0].CollectedAt = now.Add(time.Second)
	second.Observations[0].Metric.Value = json.RawMessage("55")
	if err := store.Accept(second, now.Add(time.Second)); err != nil {
		t.Fatalf("Accept(second) error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenFileRelayStateStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if err := reopened.Accept(second, now.Add(2*time.Second)); err == nil {
		t.Fatal("reopened store accepted a replayed batch")
	}
	third := validNodeBatch(now.Add(3 * time.Second))
	third.Sequence = 3
	third.Observations[0].ID = "obs-03"
	third.Observations[0].ObservedAt = now.Add(3 * time.Second)
	third.Observations[0].CollectedAt = now.Add(3 * time.Second)
	third.Observations[0].Metric.Value = json.RawMessage("61")
	if err := reopened.Accept(third, now.Add(3*time.Second)); err != nil {
		t.Fatalf("Accept(third) after restart: %v", err)
	}
	snapshot, err := reopened.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != 1 || snapshot[0].Sequence != 3 || len(snapshot[0].Observations) != 1 {
		t.Fatalf("unexpected combined state: %#v", snapshot)
	}
	if got := string(snapshot[0].Observations[0].Metric.Value); got != "61" {
		t.Fatalf("latest metric value = %s, want 61", got)
	}
}

func TestFileRelayStateStoreRejectsReplayWithoutChangingTelemetry(t *testing.T) {
	store, err := OpenFileRelayStateStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	batch := validNodeBatch(now)
	if err := store.Accept(batch, now); err != nil {
		t.Fatal(err)
	}
	before, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Accept(batch, now); err == nil {
		t.Fatal("replayed batch was accepted")
	}
	after, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if before[0].Sequence != after[0].Sequence ||
		string(before[0].Observations[0].Metric.Value) != string(after[0].Observations[0].Metric.Value) {
		t.Fatalf("state changed after replay rejection: before=%+v after=%+v", before, after)
	}
}

func TestFileRelayStateStorePreservesNewestMeasurement(t *testing.T) {
	store, err := OpenFileRelayStateStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	first := validNodeBatch(now)
	if err := store.Accept(first, now); err != nil {
		t.Fatal(err)
	}
	second := validNodeBatch(now.Add(time.Second))
	second.Sequence = 2
	second.SentAt = now.Add(time.Second)
	second.Observations[0].ID = "obs-older"
	second.Observations[0].Metric.Value = json.RawMessage("11")
	second.Observations[0].ObservedAt = now.Add(-time.Second)
	second.Observations[0].CollectedAt = now.Add(-time.Second)
	if err := store.Accept(second, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(snapshot[0].Observations[0].Metric.Value); got != "42" {
		t.Fatalf("stale metric overwrote newer value: got %s", got)
	}
	if snapshot[0].Sequence != 2 {
		t.Fatalf("replay sequence = %d, want 2", snapshot[0].Sequence)
	}
}

func TestFileRelayStateStoreSnapshotIsDefensive(t *testing.T) {
	store, err := OpenFileRelayStateStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if err := store.Accept(validNodeBatch(now), now); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	snapshot[0].Observations[0].Metric.Value[0] = '9'
	snapshot[0].Observations[0].Limitations = append(snapshot[0].Observations[0].Limitations, "mutated")
	again, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if string(again[0].Observations[0].Metric.Value) != "42" ||
		len(again[0].Observations[0].Limitations) != 0 {
		t.Fatalf("caller mutation changed stored snapshot: %+v", again[0].Observations[0])
	}
}

func TestFileRelayStateStoreRejectsDuplicateMetricIdentityInBatch(t *testing.T) {
	store, err := OpenFileRelayStateStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	batch := validNodeBatch(now)
	duplicate := batch.Observations[0]
	duplicate.ID = "obs-duplicate"
	batch.Observations = append(batch.Observations, duplicate)
	if err := store.Accept(batch, now); err == nil {
		t.Fatal("duplicate metric identity was accepted")
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != 0 {
		t.Fatalf("partial state committed after duplicate metric rejection: %#v", snapshot)
	}
}

func TestFileRelayStateStoreRejectsOversizedStateAndSymlinks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", MaxRelayStateBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileRelayStateStore(path); err == nil {
		t.Fatal("oversized state file was accepted")
	}

	root := t.TempDir()
	target := filepath.Join(root, "target.json")
	if err := os.WriteFile(target, []byte(`{"schemaVersion":"signal.relay-state.v1","nodes":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(target, link); err == nil {
		if _, err := OpenFileRelayStateStore(link); err == nil {
			t.Fatal("symlink state path was accepted")
		}
	}
}

func TestFileRelayStateStoreRejectsCorruptSnapshot(t *testing.T) {
	cases := []string{
		"{",
		`{"schemaVersion":"signal.relay-state.v2","nodes":[]}`,
		`{"schemaVersion":"signal.relay-state.v1","nodes":null}`,
		`{"schemaVersion":"signal.relay-state.v1","nodes":[{"deviceId":"device-01","sessionId":"short","sequence":1,"sentAt":"2026-12-18T12:00:00Z","lastSeen":"2026-12-18T12:00:00Z","observations":[]}]}`,
		`{"schemaVersion":"signal.relay-state.v1","nodes":[{"deviceId":"device-01","sessionId":"0123456789abcdefghijklmnopqrstuv","sequence":1,"sentAt":"2026-12-18T12:00:00Z","lastSeen":"2026-12-18T12:00:00Z","observations":null}]}`,
	}
	for index, body := range cases {
		path := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenFileRelayStateStore(path); err == nil {
			t.Fatalf("corrupt state case %d was accepted", index)
		}
	}
}

func TestFileRelayStateStoreConcurrentDevicesAndCapacity(t *testing.T) {
	store, err := OpenFileRelayStateStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	const workers = 20
	var wait sync.WaitGroup
	errorsFound := make(chan error, workers)
	for index := 0; index < workers; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			deviceID := fmt.Sprintf("device-%02d", index)
			batch := validNodeBatch(now.Add(time.Duration(index) * time.Millisecond))
			batch.DeviceID = deviceID
			batch.Observations[0].Asset.DeviceID = deviceID
			if err := store.Accept(batch, now.Add(time.Duration(index)*time.Millisecond)); err != nil {
				errorsFound <- err
			}
		}(index)
	}
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Errorf("Accept() concurrent device error = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenFileRelayStateStore(filepath.Join(filepath.Dir(store.path), filepath.Base(store.path)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	snapshot, err := reopened.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != workers {
		t.Fatalf("persisted nodes = %d, want %d", len(snapshot), workers)
	}
}

func TestFileRelayStateStoreExclusiveLockAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	store, err := OpenFileRelayStateStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileRelayStateStore(path); err == nil {
		_ = store.Close()
		t.Fatal("second state store acquired existing lock")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Accept(validNodeBatch(time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)), time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("closed store accepted a batch")
	}
}

func TestFileRelayStateStoreRejectsWorldWritableDirectoryOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows access is controlled through filesystem ACLs")
	}
	dir := filepath.Join(t.TempDir(), "public")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileRelayStateStore(filepath.Join(dir, "state.json")); err == nil {
		t.Fatal("world-writable parent directory was accepted")
	}
}

func TestFileRelayStateStoreRejectsFullObservationSetWithoutPartialWrite(t *testing.T) {
	store, err := OpenFileRelayStateStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	batch := validNodeBatch(now)
	batch.Observations = make([]model.Observation, MaxNodeStoredObservations)
	for index := range batch.Observations {
		observation := batch.Observations[0]
		observation.ID = fmt.Sprintf("obs-%03d", index)
		observation.Metric.Name = fmt.Sprintf("metric.%03d", index)
		observation.Metric.Value = json.RawMessage("1")
		batch.Observations[index] = observation
	}
	if err := store.Accept(batch, now); err != nil {
		t.Fatal(err)
	}
	next := validNodeBatch(now.Add(time.Second))
	next.Sequence = 2
	next.SentAt = now.Add(time.Second)
	next.Observations[0].ID = "obs-new"
	next.Observations[0].Metric.Name = "metric.overflow"
	if err := store.Accept(next, now.Add(time.Second)); err == nil {
		t.Fatal("state accepted more than the per-node observation cap")
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot[0].Sequence != 1 || len(snapshot[0].Observations) != MaxNodeStoredObservations {
		t.Fatalf("partial state committed after capacity failure: sequence=%d observations=%d", snapshot[0].Sequence, len(snapshot[0].Observations))
	}
}
