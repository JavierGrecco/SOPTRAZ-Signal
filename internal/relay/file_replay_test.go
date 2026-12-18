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
)

func TestFileReplayGuardPersistsSequenceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "replay.json")
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	first, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatalf("OpenFileReplayGuard() error = %v", err)
	}
	batch := validNodeBatch(now)
	if err := first.Accept(batch, now); err != nil {
		t.Fatalf("Accept(first) error = %v", err)
	}
	next := validNodeBatch(now.Add(time.Second))
	next.Sequence = 2
	if err := first.Accept(next, now.Add(time.Second)); err != nil {
		t.Fatalf("Accept(second) error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatalf("reopen state error = %v", err)
	}
	defer func() { _ = reopened.Close() }()

	if err := reopened.Accept(next, now.Add(2*time.Second)); err == nil {
		t.Fatal("reopened guard accepted a replayed batch")
	}
	third := validNodeBatch(now.Add(3 * time.Second))
	third.Sequence = 3
	if err := reopened.Accept(third, now.Add(3*time.Second)); err != nil {
		t.Fatalf("reopened guard rejected next sequence: %v", err)
	}
}

func TestFileReplayGuardRequiresExclusiveLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	first, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()

	if _, err := OpenFileReplayGuard(path); err == nil {
		t.Fatal("second process acquired an already-held replay state lock")
	}
}

func TestFileReplayGuardRejectsCorruptOrUnknownState(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: `{"schemaVersion":`},
		{name: "unknown field", body: `{"schemaVersion":"signal.replay-state.v1","positions":[],"unexpected":true}`},
		{name: "wrong schema", body: `{"schemaVersion":"signal.replay-state.v2","positions":[]}`},
		{name: "duplicate device", body: `{"schemaVersion":"signal.replay-state.v1","positions":[{"deviceId":"device-01","sessionId":"0123456789abcdefghijkl","sequence":1,"sentAt":"2026-12-18T12:00:00Z"},{"deviceId":"device-01","sessionId":"0123456789abcdefghijkl","sequence":2,"sentAt":"2026-12-18T12:00:01Z"}]}`},
		{name: "invalid sequence", body: `{"schemaVersion":"signal.replay-state.v1","positions":[{"deviceId":"device-01","sessionId":"0123456789abcdefghijkl","sequence":0,"sentAt":"2026-12-18T12:00:00Z"}]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "replay.json")
			if err := os.WriteFile(path, []byte(test.body), 0o600); err != nil {
				t.Fatal(err)
			}
			guard, err := OpenFileReplayGuard(path)
			if err == nil {
				_ = guard.Close()
				t.Fatal("OpenFileReplayGuard() accepted corrupt state")
			}
		})
	}
}

func TestFileReplayGuardRejectsOversizedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", MaxReplayStateBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileReplayGuard(path); err == nil {
		t.Fatal("OpenFileReplayGuard() accepted oversized state")
	}
}

func TestFileReplayGuardRejectsSymlinksAndWritableDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target.json")
	if err := os.WriteFile(target, []byte(`{"schemaVersion":"signal.replay-state.v1","positions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(target, link); err == nil {
		if _, err := OpenFileReplayGuard(link); err == nil {
			t.Fatal("OpenFileReplayGuard() accepted a symlink state path")
		}
	}

	if runtime.GOOS != "windows" {
		dir := filepath.Join(root, "writable")
		if err := os.Mkdir(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenFileReplayGuard(filepath.Join(dir, "replay.json")); err == nil {
			t.Fatal("OpenFileReplayGuard() accepted a group/world-writable directory")
		}
	}
}

func TestFileReplayGuardDoesNotAdvanceStateForStaleOrInvalidBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	guard, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	stale := validNodeBatch(now.Add(-NodeBatchMaxAge - time.Second))
	if err := guard.Accept(stale, now); err == nil {
		t.Fatal("stale batch was accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file exists after rejected batch, stat error = %v", err)
	}

	valid := validNodeBatch(now)
	if err := guard.Accept(valid, now); err != nil {
		t.Fatalf("valid batch was rejected: %v", err)
	}
}

func TestFileReplayGuardAtomicallyReplacesExistingState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	guard, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for sequence := uint64(1); sequence <= 4; sequence++ {
		batch := validNodeBatch(now.Add(time.Duration(sequence) * time.Second))
		batch.Sequence = sequence
		if err := guard.Accept(batch, now.Add(time.Duration(sequence)*time.Second)); err != nil {
			t.Fatalf("Accept(sequence=%d) error = %v", sequence, err)
		}
	}
}

func TestFileReplayGuardConcurrentDevicesPersistWithoutLostUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	guard, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	const workers = 24
	var wait sync.WaitGroup
	errs := make(chan error, workers)
	for index := 0; index < workers; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			deviceID := fmt.Sprintf("device-%02d", index)
			batch := validNodeBatch(now.Add(time.Duration(index) * time.Millisecond))
			batch.DeviceID = deviceID
			batch.Observations[0].Asset.DeviceID = deviceID
			if err := guard.Accept(batch, now.Add(time.Duration(index)*time.Millisecond)); err != nil {
				errs <- err
			}
		}(index)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent Accept() error = %v", err)
	}
	if err := guard.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatalf("reopen concurrent state: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	stateBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state replayStateFile
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Positions) != workers {
		t.Fatalf("persisted device positions = %d, want %d", len(state.Positions), workers)
	}
}

func TestFileReplayGuardCloseIsIdempotentAndRejectsWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	guard, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.Close(); err != nil {
		t.Fatal(err)
	}
	if err := guard.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if err := guard.Accept(validNodeBatch(now), now); err == nil {
		t.Fatal("closed replay guard accepted a batch")
	}
}

func TestFileReplayGuardCapsDevices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	guard, err := OpenFileReplayGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for index := 0; index < MaxRelayDevices; index++ {
		deviceID := fmt.Sprintf("device-%03d", index)
		batch := validNodeBatch(now.Add(time.Duration(index) * time.Millisecond))
		batch.DeviceID = deviceID
		batch.Observations[0].Asset.DeviceID = deviceID
		if err := guard.Accept(batch, now.Add(time.Duration(index)*time.Millisecond)); err != nil {
			t.Fatalf("Accept(%s) error = %v", deviceID, err)
		}
	}
	last := validNodeBatch(now.Add(time.Second))
	last.DeviceID = "device-over-limit"
	last.Observations[0].Asset.DeviceID = last.DeviceID
	if err := guard.Accept(last, now.Add(time.Second)); err == nil {
		t.Fatal("FileReplayGuard accepted a device beyond the cap")
	}
}
