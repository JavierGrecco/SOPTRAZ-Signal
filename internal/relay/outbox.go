package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	NodeOutboxSchemaV1 = "signal.node-outbox.v1"
	MaxNodeOutboxBytes = 1 << 20
)

type nodeOutboxFile struct {
	SchemaVersion string              `json:"schemaVersion"`
	DeviceID      string              `json:"deviceId"`
	UpdatedAt     time.Time           `json:"updatedAt"`
	Observations  []model.Observation `json:"observations"`
}

// FileNodeOutbox is a private, single-process durable spool for the latest
// complete observation snapshot from one Node. It deliberately coalesces
// newer snapshots instead of retaining a time series.
type FileNodeOutbox struct {
	mu           sync.Mutex
	path         string
	lockPath     string
	lockFile     *os.File
	deviceID     string
	observations []model.Observation
	updatedAt    time.Time
	closed       bool
}

// OpenFileNodeOutbox opens a private, single-process outbox bound to one
// device ID. On Windows, the parent directory must be protected by ACLs.
func OpenFileNodeOutbox(path, deviceID string) (*FileNodeOutbox, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("Node outbox path is required")
	}
	if err := validateRelayDeviceID(deviceID); err != nil {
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

	outbox := &FileNodeOutbox{
		path:     absolutePath,
		lockPath: lockPath,
		lockFile: lockFile,
		deviceID: deviceID,
	}
	if err := outbox.load(); err != nil {
		return nil, err
	}
	lockReady = true
	return outbox, nil
}

func (o *FileNodeOutbox) load() error {
	info, err := os.Lstat(o.path)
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
		if err := os.Chmod(o.path, 0o600); err != nil {
			return fmt.Errorf("secure Node outbox permissions: %w", err)
		}
	}

	file, err := os.Open(o.path)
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
	if state.DeviceID != o.deviceID {
		return errors.New("Node outbox belongs to a different device ID")
	}
	if state.UpdatedAt.IsZero() {
		return errors.New("Node outbox updatedAt is required")
	}
	if err := validateNodeOutboxObservations(o.deviceID, state.Observations); err != nil {
		return err
	}
	o.observations = cloneRelayObservations(state.Observations)
	o.updatedAt = state.UpdatedAt.UTC()
	return nil
}

// Save atomically replaces the pending snapshot. A newer snapshot coalesces
// the previous one because Relay stores latest state rather than history.
func (o *FileNodeOutbox) Save(observations []model.Observation) error {
	if o == nil {
		return errors.New("Node outbox is required")
	}
	if err := validateNodeOutboxObservations(o.deviceID, observations); err != nil {
		return err
	}
	now := time.Now().UTC()
	if now.IsZero() {
		return errors.New("Node outbox clock returned a zero time")
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return errors.New("Node outbox is closed")
	}
	next := cloneRelayObservations(observations)
	sort.Slice(next, func(i, j int) bool {
		return nodeOutboxMetricKey(next[i]) < nodeOutboxMetricKey(next[j])
	})
	if err := o.persist(next, now); err != nil {
		return fmt.Errorf("persist pending Node snapshot: %w", err)
	}
	o.observations = next
	o.updatedAt = now
	return nil
}

// Pending returns a defensive copy of the latest pending snapshot.
func (o *FileNodeOutbox) Pending() ([]model.Observation, bool, error) {
	if o == nil {
		return nil, false, errors.New("Node outbox is required")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, false, errors.New("Node outbox is closed")
	}
	if len(o.observations) == 0 {
		return nil, false, nil
	}
	return cloneRelayObservations(o.observations), true, nil
}

// Clear removes the pending file only after the Relay sender has received and
// validated an acknowledgement. A crash before Clear causes safe at-least-once
// delivery on the next process start.
func (o *FileNodeOutbox) Clear() error {
	if o == nil {
		return errors.New("Node outbox is required")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return errors.New("Node outbox is closed")
	}
	if err := os.Remove(o.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove acknowledged Node outbox snapshot: %w", err)
	}
	if err := syncNodeOutboxDirectory(filepath.Dir(o.path)); err != nil {
		return fmt.Errorf("sync Node outbox directory after clear: %w", err)
	}
	o.observations = nil
	o.updatedAt = time.Time{}
	return nil
}

func (o *FileNodeOutbox) persist(observations []model.Observation, updatedAt time.Time) error {
	payload, err := json.Marshal(nodeOutboxFile{
		SchemaVersion: NodeOutboxSchemaV1,
		DeviceID:      o.deviceID,
		UpdatedAt:     updatedAt.UTC(),
		Observations:  observations,
	})
	if err != nil {
		return fmt.Errorf("encode Node outbox: %w", err)
	}
	if len(payload) > MaxNodeOutboxBytes {
		return fmt.Errorf("Node outbox exceeds %d bytes", MaxNodeOutboxBytes)
	}

	temp, err := os.CreateTemp(filepath.Dir(o.path), ".signal-node-outbox-*.tmp")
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
	if err := os.Rename(tempPath, o.path); err != nil {
		return fmt.Errorf("replace Node outbox file: %w", err)
	}
	return syncNodeOutboxDirectory(filepath.Dir(o.path))
}

func syncNodeOutboxDirectory(directory string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func (o *FileNodeOutbox) Close() error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	o.closed = true
	var closeErr error
	if o.lockFile != nil {
		closeErr = o.lockFile.Close()
	}
	removeErr := os.Remove(o.lockPath)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

func validateNodeOutboxObservations(deviceID string, observations []model.Observation) error {
	if err := validateRelayDeviceID(deviceID); err != nil {
		return err
	}
	if observations == nil || len(observations) == 0 || len(observations) > MaxNodeBatchObservations {
		return fmt.Errorf("Node outbox observations must contain between 1 and %d entries", MaxNodeBatchObservations)
	}
	seenIDs := make(map[string]struct{}, len(observations))
	seenMetrics := make(map[string]struct{}, len(observations))
	for index, observation := range observations {
		if err := observation.Validate(); err != nil {
			return fmt.Errorf("Node outbox observations[%d]: %w", index, err)
		}
		if observation.Asset.DeviceID != deviceID {
			return fmt.Errorf("Node outbox observations[%d].asset.deviceId does not match outbox deviceId", index)
		}
		if _, exists := seenIDs[observation.ID]; exists {
			return fmt.Errorf("Node outbox contains duplicate observation id %q", observation.ID)
		}
		seenIDs[observation.ID] = struct{}{}
		metricKey := nodeOutboxMetricKey(observation)
		if _, exists := seenMetrics[metricKey]; exists {
			return fmt.Errorf("Node outbox contains duplicate metric identity %q", observation.Metric.Name)
		}
		seenMetrics[metricKey] = struct{}{}
	}
	return nil
}

func nodeOutboxMetricKey(observation model.Observation) string {
	return string(observation.Producer.Product) + "\x00" +
		observation.Producer.AdapterID + "\x00" +
		observation.Producer.MeasurementPath + "\x00" +
		observation.Metric.Name + "\x00" +
		string(observation.Metric.Scope) + "\x00" +
		observation.Metric.ScopeID
}

// NodeBatchSender is implemented by NodeRelayClient and makes the durable
// sender independently testable without a live network.
// ErrNodeRelayDeliveryPending marks a transport failure after the snapshot was
// safely written to the durable outbox. Callers may continue collecting; file
// persistence or acknowledgement-cleanup errors must remain fatal.
var ErrNodeRelayDeliveryPending = errors.New("latest Node snapshot remains queued pending Relay acknowledgement")

type NodeBatchSender interface {
	Send(context.Context, []model.Observation) error
}

// DurableNodeRelaySender writes a complete snapshot to disk before sending.
// It clears the outbox only after the underlying sender validates the Relay ACK.
type DurableNodeRelaySender struct {
	Sender NodeBatchSender
	Outbox *FileNodeOutbox
}

func NewDurableNodeRelaySender(sender NodeBatchSender, outbox *FileNodeOutbox) *DurableNodeRelaySender {
	return &DurableNodeRelaySender{Sender: sender, Outbox: outbox}
}

func (s *DurableNodeRelaySender) Send(ctx context.Context, observations []model.Observation) error {
	if s == nil || s.Sender == nil || s.Outbox == nil {
		return errors.New("durable Node Relay sender requires a sender and outbox")
	}
	if ctx == nil {
		return errors.New("durable Node Relay sender requires a context")
	}
	if err := s.Outbox.Save(observations); err != nil {
		return fmt.Errorf("persist Node snapshot before Relay send: %w", err)
	}
	pending, exists, err := s.Outbox.Pending()
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("Node outbox has no pending snapshot after save")
	}
	if err := s.Sender.Send(ctx, pending); err != nil {
		return fmt.Errorf("%w: %v", ErrNodeRelayDeliveryPending, err)
	}
	if err := s.Outbox.Clear(); err != nil {
		return fmt.Errorf("Relay acknowledged the snapshot but the durable outbox could not be cleared: %w", err)
	}
	return nil
}
