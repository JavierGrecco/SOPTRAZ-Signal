package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	NodeOutboxSchemaV1       = "signal.node-outbox.v1"
	MaxNodeOutboxBatches     = 1024
	MaxNodeOutboxBytes       = 32 << 20
	MaxNodeOutboxBatchBytes  = 1 << 20
	DefaultOutboxFlushBatches = 8
	DefaultOutboxSendInterval = 500 * time.Millisecond
)

var (
	ErrOutboxFull              = errors.New("Node delivery outbox is full")
	ErrOutboxDeliveryPending   = errors.New("Node delivery outbox has pending batches")
	ErrOutboxAcknowledgement  = errors.New("Node outbox acknowledgement is out of order")
)

type nodeOutboxFile struct {
	SchemaVersion string          `json:"schemaVersion"`
	DeviceID      string          `json:"deviceId"`
	Batches       []OutboxBatch   `json:"batches"`
}

// OutboxBatch is one immutable telemetry snapshot waiting for Relay delivery.
// EnqueuedAt and ID are local queue metadata; neither is sent to Relay.
type OutboxBatch struct {
	ID           string              `json:"id"`
	EnqueuedAt   time.Time           `json:"enqueuedAt"`
	Observations []model.Observation `json:"observations"`
}

// FileOutbox is a bounded, single-process durable delivery queue. It uses an
// atomic same-directory replacement and a process lock; it is not a shared
// filesystem or multi-process queue.
type FileOutbox struct {
	mu       sync.Mutex
	path     string
	lockPath string
	lockFile *os.File
	deviceID string
	batches  []OutboxBatch
	closed   bool
}

// OpenFileOutbox opens a private, per-device queue. A queue cannot be reused
// for another device ID, preventing accidental cross-device delivery.
func OpenFileOutbox(path, deviceID string) (*FileOutbox, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("Node outbox path is required")
	}
	if err := validateOutboxDeviceID(deviceID); err != nil {
		return nil, err
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve Node outbox path: %w", err)
	}
	absolutePath = filepath.Clean(absolutePath)
	directory := filepath.Dir(absolutePath)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create Node outbox directory: %w", err)
	}
	dirInfo, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect Node outbox directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Node outbox parent must be a real directory, not a symlink")
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("Node outbox directory must not be group- or world-writable")
	}

	lockPath := absolutePath + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, errors.New("Node outbox is locked; verify no Signal Node process is active before removing the lock file")
		}
		return nil, fmt.Errorf("create Node outbox lock: %w", err)
	}
	lockReady := false
	defer func() {
		if !lockReady {
			_ = lockFile.Close()
			_ = os.Remove(lockPath)
		}
	}()
	if err := lockFile.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("secure Node outbox lock: %w", err)
	}
	if _, err := fmt.Fprintf(lockFile, "pid=%d\n", os.Getpid()); err != nil {
		return nil, fmt.Errorf("write Node outbox lock: %w", err)
	}
	if err := lockFile.Sync(); err != nil {
		return nil, fmt.Errorf("sync Node outbox lock: %w", err)
	}

	outbox := &FileOutbox{
		path:     absolutePath,
		lockPath: lockPath,
		lockFile: lockFile,
		deviceID: deviceID,
		batches:  []OutboxBatch{},
	}
	if err := outbox.load(); err != nil {
		return nil, err
	}
	lockReady = true
	return outbox, nil
}

func (s *FileOutbox) load() error {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Node outbox file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Node outbox path must be a regular file, not a symlink or special file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(s.path, 0o600); err != nil {
			return fmt.Errorf("secure Node outbox file permissions: %w", err)
		}
	}

	file, err := os.Open(s.path)
	if err != nil {
		return fmt.Errorf("open Node outbox file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxNodeOutboxBytes+1))
	if err != nil {
		return fmt.Errorf("read Node outbox file: %w", err)
	}
	if len(data) > MaxNodeOutboxBytes {
		return fmt.Errorf("Node outbox exceeds %d bytes", MaxNodeOutboxBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("Node outbox file is empty")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var state nodeOutboxFile
	if err := decoder.Decode(&state); err != nil {
		return fmt.Errorf("decode Node outbox: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("Node outbox contains multiple JSON values")
		}
		return fmt.Errorf("Node outbox has trailing data: %w", err)
	}
	if state.SchemaVersion != NodeOutboxSchemaV1 {
		return fmt.Errorf("unsupported Node outbox schemaVersion %q", state.SchemaVersion)
	}
	if state.DeviceID != s.deviceID {
		return errors.New("Node outbox deviceId does not match this Node")
	}
	if state.Batches == nil {
		return errors.New("Node outbox batches must be an array")
	}
	if len(state.Batches) > MaxNodeOutboxBatches {
		return fmt.Errorf("Node outbox exceeds %d batches", MaxNodeOutboxBatches)
	}
	seenIDs := make(map[string]struct{}, len(state.Batches))
	for index, batch := range state.Batches {
		if err := validateOutboxBatch(s.deviceID, batch); err != nil {
			return fmt.Errorf("batches[%d]: %w", index, err)
		}
		if _, exists := seenIDs[batch.ID]; exists {
			return fmt.Errorf("Node outbox contains duplicate batch id %q", batch.ID)
		}
		seenIDs[batch.ID] = struct{}{}
		state.Batches[index] = cloneOutboxBatch(batch)
	}
	s.batches = state.Batches
	return nil
}

// Enqueue persists a complete observation snapshot before returning its ID.
// It never drops or overwrites older queued batches when capacity is reached.
func (s *FileOutbox) Enqueue(observations []model.Observation, now time.Time) (string, error) {
	if s == nil {
		return "", errors.New("Node outbox is required")
	}
	if now.IsZero() {
		return "", errors.New("Node outbox enqueue time is required")
	}
	batch := OutboxBatch{
		ID:           newOutboxBatchID(),
		EnqueuedAt:   now.UTC(),
		Observations: cloneOutboxObservations(observations),
	}
	if batch.ID == "" {
		return "", errors.New("generate Node outbox batch ID")
	}
	if err := validateOutboxBatch(s.deviceID, batch); err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("Node outbox is closed")
	}
	if len(s.batches) >= MaxNodeOutboxBatches {
		return "", fmt.Errorf("%w: maximum %d batches", ErrOutboxFull, MaxNodeOutboxBatches)
	}
	next := make([]OutboxBatch, 0, len(s.batches)+1)
	for _, queued := range s.batches {
		next = append(next, cloneOutboxBatch(queued))
	}
	next = append(next, batch)
	if err := s.persist(next); err != nil {
		return "", fmt.Errorf("persist Node outbox batch: %w", err)
	}
	s.batches = next
	return batch.ID, nil
}

// Peek returns the oldest queued batch without removing it.
func (s *FileOutbox) Peek() (OutboxBatch, bool, error) {
	if s == nil {
		return OutboxBatch{}, false, errors.New("Node outbox is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return OutboxBatch{}, false, errors.New("Node outbox is closed")
	}
	if len(s.batches) == 0 {
		return OutboxBatch{}, false, nil
	}
	return cloneOutboxBatch(s.batches[0]), true, nil
}

// Ack removes only the oldest batch and only when its ID matches. A failed
// acknowledgement leaves the batch in place, producing at-least-once delivery.
func (s *FileOutbox) Ack(batchID string) error {
	if s == nil {
		return errors.New("Node outbox is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("Node outbox is closed")
	}
	if len(s.batches) == 0 || s.batches[0].ID != batchID {
		return ErrOutboxAcknowledgement
	}
	next := make([]OutboxBatch, len(s.batches)-1)
	for index := 1; index < len(s.batches); index++ {
		next[index-1] = cloneOutboxBatch(s.batches[index])
	}
	if err := s.persist(next); err != nil {
		return fmt.Errorf("persist Node outbox acknowledgement: %w", err)
	}
	s.batches = next
	return nil
}

func (s *FileOutbox) PendingCount() (int, error) {
	if s == nil {
		return 0, errors.New("Node outbox is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, errors.New("Node outbox is closed")
	}
	return len(s.batches), nil
}

func (s *FileOutbox) persist(batches []OutboxBatch) error {
	if len(batches) > MaxNodeOutboxBatches {
		return fmt.Errorf("%w: maximum %d batches", ErrOutboxFull, MaxNodeOutboxBatches)
	}
	payload, err := json.Marshal(nodeOutboxFile{
		SchemaVersion: NodeOutboxSchemaV1,
		DeviceID:      s.deviceID,
		Batches:       batches,
	})
	if err != nil {
		return fmt.Errorf("encode Node outbox: %w", err)
	}
	if len(payload) > MaxNodeOutboxBytes {
		return fmt.Errorf("%w: maximum %d bytes", ErrOutboxFull, MaxNodeOutboxBytes)
	}
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".signal-node-outbox-*.tmp")
	if err != nil {
		return fmt.Errorf("create Node outbox temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("secure Node outbox temporary file: %w", err)
	}
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write Node outbox temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync Node outbox temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close Node outbox temporary file: %w", err)
	}
	if err := os.Rename(tempPath, s.path); err != nil {
		return fmt.Errorf("replace Node outbox file: %w", err)
	}
	if runtime.GOOS != "windows" {
		directory, err := os.Open(filepath.Dir(s.path))
		if err != nil {
			return fmt.Errorf("open Node outbox directory for sync: %w", err)
		}
		syncErr := directory.Sync()
		closeErr := directory.Close()
		if syncErr != nil {
			return fmt.Errorf("sync Node outbox directory: %w", syncErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close Node outbox directory: %w", closeErr)
		}
	}
	return nil
}

// Close releases the exclusive lock. A stale lock after an unclean shutdown
// must be inspected manually before removal.
func (s *FileOutbox) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var closeErr error
	if s.lockFile != nil {
		closeErr = s.lockFile.Close()
	}
	removeErr := os.Remove(s.lockPath)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

// DurableOutboxSender persists each new snapshot before attempting delivery.
// It sends in FIFO order, at a bounded rate, and removes a queued batch only
// after the Relay sender returns success.
type DurableOutboxSender struct {
	Outbox           *FileOutbox
	Sender           FrameSender
	MaxFlushBatches  int
	MinSendInterval  time.Duration

	mu       sync.Mutex
	lastSend time.Time
}

func (s *DurableOutboxSender) Send(ctx context.Context, observations []model.Observation) error {
	if s == nil || s.Outbox == nil || s.Sender == nil {
		return errors.New("durable Node outbox sender is not configured")
	}
	if ctx == nil {
		return errors.New("durable Node outbox send context is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := s.Outbox.Enqueue(observations, time.Now().UTC()); err != nil {
		return fmt.Errorf("persist Node delivery queue: %w", err)
	}

	maxFlush := s.MaxFlushBatches
	if maxFlush <= 0 || maxFlush > MaxNodeOutboxBatches {
		maxFlush = DefaultOutboxFlushBatches
	}
	minInterval := s.MinSendInterval
	if minInterval <= 0 {
		minInterval = DefaultOutboxSendInterval
	}

	for delivered := 0; delivered < maxFlush; delivered++ {
		batch, ok, err := s.Outbox.Peek()
		if err != nil {
			return fmt.Errorf("read Node delivery queue: %w", err)
		}
		if !ok {
			return nil
		}
		if !s.lastSend.IsZero() {
			delay := time.Until(s.lastSend.Add(minInterval))
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return fmt.Errorf("%w: %v", ErrOutboxDeliveryPending, ctx.Err())
				case <-timer.C:
				}
			}
		}
		if err := s.Sender.Send(ctx, batch.Observations); err != nil {
			return fmt.Errorf("%w: %v", ErrOutboxDeliveryPending, err)
		}
		if err := s.Outbox.Ack(batch.ID); err != nil {
			return fmt.Errorf("acknowledge delivered Node batch: %w", err)
		}
		s.lastSend = time.Now()
	}
	pending, err := s.Outbox.PendingCount()
	if err != nil {
		return fmt.Errorf("count pending Node batches: %w", err)
	}
	if pending > 0 {
		return fmt.Errorf("%w: %d batches remain after bounded flush", ErrOutboxDeliveryPending, pending)
	}
	return nil
}

func validateOutboxBatch(deviceID string, batch OutboxBatch) error {
	if !validOutboxID(batch.ID) {
		return errors.New("batch id is invalid")
	}
	if batch.EnqueuedAt.IsZero() {
		return errors.New("enqueuedAt is required")
	}
	if err := validateOutboxObservations(deviceID, batch.Observations); err != nil {
		return err
	}
	encoded, err := json.Marshal(batch.Observations)
	if err != nil {
		return fmt.Errorf("encode observations: %w", err)
	}
	if len(encoded) > MaxNodeOutboxBatchBytes {
		return fmt.Errorf("observations exceed %d bytes", MaxNodeOutboxBatchBytes)
	}
	return nil
}

func validateOutboxObservations(deviceID string, observations []model.Observation) error {
	if len(observations) == 0 || len(observations) > 256 {
		return errors.New("Node outbox batch must contain between 1 and 256 observations")
	}
	seenIDs := make(map[string]struct{}, len(observations))
	seenMetrics := make(map[string]struct{}, len(observations))
	for index, observation := range observations {
		if err := observation.Validate(); err != nil {
			return fmt.Errorf("observations[%d]: %w", index, err)
		}
		if observation.Asset.DeviceID != deviceID {
			return errors.New("Node outbox observation deviceId does not match queue deviceId")
		}
		if _, exists := seenIDs[observation.ID]; exists {
			return fmt.Errorf("Node outbox contains duplicate observation id %q", observation.ID)
		}
		seenIDs[observation.ID] = struct{}{}
		key := strings.Join([]string{
			string(observation.Producer.Product),
			observation.Producer.AdapterID,
			observation.Producer.MeasurementPath,
			observation.Metric.Name,
			string(observation.Metric.Scope),
			observation.Metric.ScopeID,
		}, "\x00")
		if _, exists := seenMetrics[key]; exists {
			return fmt.Errorf("Node outbox contains duplicate metric identity %q", observation.Metric.Name)
		}
		seenMetrics[key] = struct{}{}
	}
	return nil
}

func validateOutboxDeviceID(deviceID string) error {
	if strings.TrimSpace(deviceID) == "" || len(deviceID) > 128 {
		return errors.New("Node outbox deviceId is required and limited to 128 characters")
	}
	for index, char := range deviceID {
		alphaNumeric := (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9')
		if !alphaNumeric && !(index > 0 && (char == '.' || char == '_' || char == '-')) {
			return errors.New("Node outbox deviceId must be URL-safe ASCII")
		}
	}
	return nil
}

func validOutboxID(id string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	return err == nil && len(raw) == 16 && base64.RawURLEncoding.EncodeToString(raw) == id
}

func newOutboxBatchID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func cloneOutboxObservations(observations []model.Observation) []model.Observation {
	result := make([]model.Observation, len(observations))
	for index, observation := range observations {
		result[index] = cloneObservation(observation)
	}
	return result
}

func cloneOutboxBatch(batch OutboxBatch) OutboxBatch {
	batch.Observations = cloneOutboxObservations(batch.Observations)
	return batch
}

// CloseIdleConnections on the underlying HTTP sender remains the caller's
// responsibility; the outbox owns only the local queue file.
func (s *DurableOutboxSender) Close() error {
	if s == nil || s.Outbox == nil {
		return nil
	}
	return s.Outbox.Close()
}

