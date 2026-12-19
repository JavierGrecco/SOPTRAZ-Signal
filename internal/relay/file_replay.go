package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"
)

const (
	ReplayStateSchemaV1 = "signal.replay-state.v1"
	MaxReplayStateBytes = 1 << 20
)

type replayStateFile struct {
	SchemaVersion string              `json:"schemaVersion"`
	Positions     []replayStateRecord `json:"positions"`
}

type replayStateRecord struct {
	DeviceID  string    `json:"deviceId"`
	SessionID string    `json:"sessionId"`
	Sequence  uint64    `json:"sequence"`
	SentAt    time.Time `json:"sentAt"`
}

// FileReplayGuard persists the latest accepted sequence position for each
// device in a bounded JSON snapshot. A process-wide exclusive lock prevents
// two Relay processes from writing the same state file concurrently.
//
// The state file is replaced through a same-directory temporary file after
// its contents have been synced. This protects against ordinary process
// restarts; it is not a substitute for a transactional database on filesystems
// that do not provide reliable same-directory rename semantics.
type FileReplayGuard struct {
	mu        sync.Mutex
	path      string
	lockPath  string
	lockFile  *os.File
	positions map[string]replayPosition
	closed    bool
}

// OpenFileReplayGuard opens or creates a durable replay-state file. The parent
// directory must be private to the Relay account (not group/world writable).
// A stale .lock file is deliberately not removed automatically: an operator
// must verify that no Relay process is running before clearing one.
func OpenFileReplayGuard(path string) (*FileReplayGuard, error) {
	if path == "" {
		return nil, errors.New("replay state path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve replay state path: %w", err)
	}
	absolutePath = filepath.Clean(absolutePath)
	directory := filepath.Dir(absolutePath)

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create replay state directory: %w", err)
	}
	dirInfo, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect replay state directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("replay state parent must be a real directory, not a symlink")
	}
	// Windows ACLs are not represented by os.FileMode permissions; the
	// installation must secure the directory through its account ACL there.
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("replay state directory must not be group- or world-writable")
	}

	lockPath := absolutePath + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, errors.New("replay state is locked; verify no Relay process is active before removing the lock file")
		}
		return nil, fmt.Errorf("create replay state lock: %w", err)
	}
	lockReady := false
	defer func() {
		if !lockReady {
			_ = lockFile.Close()
			_ = os.Remove(lockPath)
		}
	}()
	if err := lockFile.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("secure replay state lock: %w", err)
	}
	if _, err := fmt.Fprintf(lockFile, "pid=%d\n", os.Getpid()); err != nil {
		return nil, fmt.Errorf("write replay state lock: %w", err)
	}
	if err := lockFile.Sync(); err != nil {
		return nil, fmt.Errorf("sync replay state lock: %w", err)
	}

	guard := &FileReplayGuard{
		path:      absolutePath,
		lockPath:  lockPath,
		lockFile:  lockFile,
		positions: make(map[string]replayPosition, MaxRelayDevices),
	}
	if err := guard.load(); err != nil {
		return nil, err
	}
	lockReady = true
	return guard, nil
}

func (g *FileReplayGuard) load() error {
	info, err := os.Lstat(g.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect replay state file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("replay state path must be a regular file, not a symlink or special file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(g.path, 0o600); err != nil {
			return fmt.Errorf("secure replay state file permissions: %w", err)
		}
	}

	file, err := os.Open(g.path)
	if err != nil {
		return fmt.Errorf("open replay state file: %w", err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, MaxReplayStateBytes+1))
	if err != nil {
		return fmt.Errorf("read replay state file: %w", err)
	}
	if len(data) > MaxReplayStateBytes {
		return fmt.Errorf("replay state file exceeds %d bytes", MaxReplayStateBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("replay state file is empty")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var state replayStateFile
	if err := decoder.Decode(&state); err != nil {
		return fmt.Errorf("decode replay state file: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("replay state file contains multiple JSON values")
		}
		return fmt.Errorf("replay state file has trailing data: %w", err)
	}
	if state.SchemaVersion != ReplayStateSchemaV1 {
		return fmt.Errorf("unsupported replay state schemaVersion %q", state.SchemaVersion)
	}
	if state.Positions == nil {
		return errors.New("replay state positions must be an array")
	}
	if len(state.Positions) > MaxRelayDevices {
		return fmt.Errorf("replay state exceeds %d devices", MaxRelayDevices)
	}
	for index, record := range state.Positions {
		if err := requireBatchField(fmt.Sprintf("positions[%d].deviceId", index), record.DeviceID, 128); err != nil {
			return err
		}
		if len(record.SessionID) < minSessionIDLength || len(record.SessionID) > maxSessionIDLength {
			return fmt.Errorf("positions[%d].sessionId has an invalid length", index)
		}
		for _, char := range record.SessionID {
			if !((char >= 'a' && char <= 'z') ||
				(char >= 'A' && char <= 'Z') ||
				(char >= '0' && char <= '9') ||
				char == '-' || char == '_') {
				return fmt.Errorf("positions[%d].sessionId contains an invalid character", index)
			}
		}
		if record.Sequence == 0 || record.SentAt.IsZero() {
			return fmt.Errorf("positions[%d] has an invalid sequence or sentAt", index)
		}
		if _, exists := g.positions[record.DeviceID]; exists {
			return fmt.Errorf("replay state contains duplicate deviceId %q", record.DeviceID)
		}
		g.positions[record.DeviceID] = replayPosition{
			sessionID: record.SessionID,
			sequence:  record.Sequence,
			sentAt:    record.SentAt,
		}
	}
	return nil
}

// Accept validates and atomically persists the new replay position before
// updating in-memory state or returning success.
func (g *FileReplayGuard) Accept(batch NodeBatch, now time.Time) error {
	if g == nil {
		return errors.New("replay guard is required")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errors.New("replay guard is closed")
	}
	if err := validateReplayAdvance(g.positions, batch, now); err != nil {
		return err
	}

	next := make(map[string]replayPosition, len(g.positions)+1)
	for deviceID, position := range g.positions {
		next[deviceID] = position
	}
	next[batch.DeviceID] = replayPosition{
		sessionID: batch.SessionID,
		sequence:  batch.Sequence,
		sentAt:    batch.SentAt,
	}
	if err := g.persist(next); err != nil {
		return fmt.Errorf("persist replay position: %w", err)
	}
	g.positions = next
	return nil
}

func (g *FileReplayGuard) persist(positions map[string]replayPosition) error {
	if len(positions) > MaxRelayDevices {
		return fmt.Errorf("replay state exceeds %d devices", MaxRelayDevices)
	}
	records := make([]replayStateRecord, 0, len(positions))
	for deviceID, position := range positions {
		records = append(records, replayStateRecord{
			DeviceID:  deviceID,
			SessionID: position.sessionID,
			Sequence:  position.sequence,
			SentAt:    position.sentAt,
		})
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].DeviceID < records[j].DeviceID
	})
	state := replayStateFile{
		SchemaVersion: ReplayStateSchemaV1,
		Positions:     records,
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode replay state: %w", err)
	}
	if len(payload) > MaxReplayStateBytes {
		return fmt.Errorf("replay state exceeds %d bytes", MaxReplayStateBytes)
	}

	temp, err := os.CreateTemp(filepath.Dir(g.path), ".signal-replay-*.tmp")
	if err != nil {
		return fmt.Errorf("create replay state temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("secure replay state temporary file: %w", err)
	}
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write replay state temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync replay state temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close replay state temporary file: %w", err)
	}
	if err := os.Rename(tempPath, g.path); err != nil {
		return fmt.Errorf("replace replay state file: %w", err)
	}
	return nil
}

// Close releases this process's exclusive state-file lock. A leftover lock
// after an unclean process termination is intentionally fail-closed.
func (g *FileReplayGuard) Close() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	g.closed = true
	var closeErr error
	if g.lockFile != nil {
		closeErr = g.lockFile.Close()
	}
	removeErr := os.Remove(g.lockPath)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}
