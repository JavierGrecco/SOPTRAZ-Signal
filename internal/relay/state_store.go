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

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	RelayStateSchemaV1       = "signal.relay-state.v1"
	MaxRelayStateBytes       = 64 << 20
	MaxNodeStoredObservations = 256
)

type relayStateFile struct {
	SchemaVersion string          `json:"schemaVersion"`
	Nodes         []RelayNodeState `json:"nodes"`
}

// RelayNodeState combines replay position and the latest validated
// observations. Keeping them in one snapshot makes sequence acceptance and
// latest-state persistence one atomic operation.
type RelayNodeState struct {
	DeviceID     string               `json:"deviceId"`
	SessionID    string               `json:"sessionId"`
	Sequence     uint64               `json:"sequence"`
	SentAt       time.Time            `json:"sentAt"`
	LastSeen     time.Time            `json:"lastSeen"`
	Observations []model.Observation  `json:"observations"`
}

type metricIdentity struct {
	product           model.Product
	adapterID         string
	measurementPath   string
	name              string
	scope             model.Scope
	scopeID           string
}

// FileRelayStateStore is a single-process local snapshot store. It atomically
// persists per-device replay position together with that device's latest
// metric observations. It is not a multi-instance database.
type FileRelayStateStore struct {
	mu        sync.Mutex
	path      string
	lockPath  string
	lockFile  *os.File
	nodes     map[string]RelayNodeState
	closed    bool
}

// OpenFileRelayStateStore opens or creates a private, single-process Relay
// snapshot. The parent directory must be private to the Relay account; on
// Windows, restrict it using filesystem ACLs.
func OpenFileRelayStateStore(path string) (*FileRelayStateStore, error) {
	if path == "" {
		return nil, errors.New("Relay state path is required")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve Relay state path: %w", err)
	}
	absolutePath = filepath.Clean(absolutePath)
	directory := filepath.Dir(absolutePath)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create Relay state directory: %w", err)
	}
	dirInfo, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect Relay state directory: %w", err)
	}
	if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Relay state parent must be a real directory, not a symlink")
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("Relay state directory must not be group- or world-writable")
	}

	lockPath := absolutePath + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, errors.New("Relay state is locked; verify no Relay process is active before removing the lock file")
		}
		return nil, fmt.Errorf("create Relay state lock: %w", err)
	}
	lockReady := false
	defer func() {
		if !lockReady {
			_ = lockFile.Close()
			_ = os.Remove(lockPath)
		}
	}()
	if err := lockFile.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("secure Relay state lock: %w", err)
	}
	if _, err := fmt.Fprintf(lockFile, "pid=%d\n", os.Getpid()); err != nil {
		return nil, fmt.Errorf("write Relay state lock: %w", err)
	}
	if err := lockFile.Sync(); err != nil {
		return nil, fmt.Errorf("sync Relay state lock: %w", err)
	}

	store := &FileRelayStateStore{
		path:     absolutePath,
		lockPath: lockPath,
		lockFile: lockFile,
		nodes:    make(map[string]RelayNodeState, MaxRelayDevices),
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	lockReady = true
	return store, nil
}

func (s *FileRelayStateStore) load() error {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect Relay state file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("Relay state path must be a regular file, not a symlink or special file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(s.path, 0o600); err != nil {
			return fmt.Errorf("secure Relay state file permissions: %w", err)
		}
	}

	file, err := os.Open(s.path)
	if err != nil {
		return fmt.Errorf("open Relay state file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxRelayStateBytes+1))
	if err != nil {
		return fmt.Errorf("read Relay state file: %w", err)
	}
	if len(data) > MaxRelayStateBytes {
		return fmt.Errorf("Relay state file exceeds %d bytes", MaxRelayStateBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("Relay state file is empty")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var state relayStateFile
	if err := decoder.Decode(&state); err != nil {
		return fmt.Errorf("decode Relay state file: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("Relay state file contains multiple JSON values")
		}
		return fmt.Errorf("Relay state file has trailing data: %w", err)
	}
	if state.SchemaVersion != RelayStateSchemaV1 {
		return fmt.Errorf("unsupported Relay state schemaVersion %q", state.SchemaVersion)
	}
	if state.Nodes == nil {
		return errors.New("Relay state nodes must be an array")
	}
	if len(state.Nodes) > MaxRelayDevices {
		return fmt.Errorf("Relay state exceeds %d devices", MaxRelayDevices)
	}
	for index, node := range state.Nodes {
		if err := validateStoredNode(node); err != nil {
			return fmt.Errorf("nodes[%d]: %w", index, err)
		}
		if _, exists := s.nodes[node.DeviceID]; exists {
			return fmt.Errorf("Relay state contains duplicate deviceId %q", node.DeviceID)
		}
		node.Observations = cloneObservations(node.Observations)
		s.nodes[node.DeviceID] = node
	}
	return nil
}

func validateStoredNode(node RelayNodeState) error {
	if err := requireBatchField("deviceId", node.DeviceID, 128); err != nil {
		return err
	}
	if node.LastSeen.IsZero() {
		return errors.New("lastSeen is required")
	}
	batch := NodeBatch{
		SchemaVersion: NodeBatchSchemaV1,
		DeviceID:      node.DeviceID,
		SessionID:     node.SessionID,
		Sequence:      node.Sequence,
		SentAt:        node.SentAt,
		Observations:  node.Observations,
	}
	if err := batch.Validate(); err != nil {
		return fmt.Errorf("invalid stored batch position/observations: %w", err)
	}
	if len(node.Observations) > MaxNodeStoredObservations {
		return fmt.Errorf("observations exceed %d entries", MaxNodeStoredObservations)
	}
	seenMetrics := make(map[metricIdentity]struct{}, len(node.Observations))
	for _, observation := range node.Observations {
		key := identityForMetric(observation)
		if _, exists := seenMetrics[key]; exists {
			return errors.New("duplicate metric identity in stored node observations")
		}
		seenMetrics[key] = struct{}{}
	}
	return nil
}

// Accept validates the batch, checks the current per-device replay position,
// merges its observations with the latest values, then persists the combined
// replay and telemetry state before changing the live in-memory snapshot.
func (s *FileRelayStateStore) Accept(batch NodeBatch, now time.Time) error {
	if s == nil {
		return errors.New("Relay state store is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("Relay state store is closed")
	}

	positions := make(map[string]replayPosition, len(s.nodes))
	for deviceID, node := range s.nodes {
		positions[deviceID] = replayPosition{
			sessionID: node.SessionID,
			sequence:  node.Sequence,
			sentAt:    node.SentAt,
		}
	}
	if err := validateReplayAdvance(positions, batch, now); err != nil {
		return err
	}

	observations := make(map[metricIdentity]model.Observation)
	if current, exists := s.nodes[batch.DeviceID]; exists {
		for _, observation := range current.Observations {
			observations[identityForMetric(observation)] = cloneObservation(observation)
		}
	}
	seenIncoming := make(map[metricIdentity]struct{}, len(batch.Observations))
	for _, incoming := range batch.Observations {
		key := identityForMetric(incoming)
		if _, duplicate := seenIncoming[key]; duplicate {
			return errors.New("Node batch contains duplicate metric identity")
		}
		seenIncoming[key] = struct{}{}
		current, exists := observations[key]
		if !exists {
			if len(observations) >= MaxNodeStoredObservations {
				return fmt.Errorf("stored node observations exceed %d entries", MaxNodeStoredObservations)
			}
			observations[key] = cloneObservation(incoming)
			continue
		}
		if incoming.ObservedAt.After(current.ObservedAt) ||
			(incoming.ObservedAt.Equal(current.ObservedAt) && incoming.CollectedAt.After(current.CollectedAt)) {
			observations[key] = cloneObservation(incoming)
		}
	}

	merged := make([]model.Observation, 0, len(observations))
	for _, observation := range observations {
		merged = append(merged, observation)
	}
	sort.Slice(merged, func(i, j int) bool {
		return observationLess(merged[i], merged[j])
	})
	nextNode := RelayNodeState{
		DeviceID:     batch.DeviceID,
		SessionID:    batch.SessionID,
		Sequence:     batch.Sequence,
		SentAt:       batch.SentAt,
		LastSeen:     now.UTC(),
		Observations: merged,
	}

	next := make(map[string]RelayNodeState, len(s.nodes)+1)
	for deviceID, node := range s.nodes {
		next[deviceID] = node
	}
	next[batch.DeviceID] = nextNode
	if err := s.persist(next); err != nil {
		return fmt.Errorf("persist combined replay and telemetry state: %w", err)
	}
	s.nodes = next
	return nil
}

// Snapshot returns a deterministic, defensive copy of the latest state.
func (s *FileRelayStateStore) Snapshot() ([]RelayNodeState, error) {
	if s == nil {
		return nil, errors.New("Relay state store is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("Relay state store is closed")
	}
	result := make([]RelayNodeState, 0, len(s.nodes))
	for _, node := range s.nodes {
		node.Observations = cloneObservations(node.Observations)
		result = append(result, node)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].DeviceID < result[j].DeviceID
	})
	return result, nil
}

func (s *FileRelayStateStore) persist(nodes map[string]RelayNodeState) error {
	if len(nodes) > MaxRelayDevices {
		return fmt.Errorf("Relay state exceeds %d devices", MaxRelayDevices)
	}
	ordered := make([]RelayNodeState, 0, len(nodes))
	for _, node := range nodes {
		ordered = append(ordered, node)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].DeviceID < ordered[j].DeviceID
	})
	payload, err := json.Marshal(relayStateFile{
		SchemaVersion: RelayStateSchemaV1,
		Nodes:         ordered,
	})
	if err != nil {
		return fmt.Errorf("encode Relay state: %w", err)
	}
	if len(payload) > MaxRelayStateBytes {
		return fmt.Errorf("Relay state exceeds %d bytes", MaxRelayStateBytes)
	}

	temp, err := os.CreateTemp(filepath.Dir(s.path), ".signal-relay-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create Relay state temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("secure Relay state temporary file: %w", err)
	}
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write Relay state temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("sync Relay state temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close Relay state temporary file: %w", err)
	}
	if err := os.Rename(tempPath, s.path); err != nil {
		return fmt.Errorf("replace Relay state file: %w", err)
	}
	return nil
}

// Close releases the exclusive lock. A leftover lock after an unclean
// shutdown must be inspected manually before removal.
func (s *FileRelayStateStore) Close() error {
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

func identityForMetric(observation model.Observation) metricIdentity {
	return metricIdentity{
		product:         observation.Producer.Product,
		adapterID:       observation.Producer.AdapterID,
		measurementPath: observation.Producer.MeasurementPath,
		name:            observation.Metric.Name,
		scope:           observation.Metric.Scope,
		scopeID:         observation.Metric.ScopeID,
	}
}

func observationLess(left, right model.Observation) bool {
	leftKey := identityForMetric(left)
	rightKey := identityForMetric(right)
	if leftKey.product != rightKey.product {
		return leftKey.product < rightKey.product
	}
	if leftKey.adapterID != rightKey.adapterID {
		return leftKey.adapterID < rightKey.adapterID
	}
	if leftKey.measurementPath != rightKey.measurementPath {
		return leftKey.measurementPath < rightKey.measurementPath
	}
	if leftKey.name != rightKey.name {
		return leftKey.name < rightKey.name
	}
	if leftKey.scope != rightKey.scope {
		return leftKey.scope < rightKey.scope
	}
	return leftKey.scopeID < rightKey.scopeID
}

func cloneObservation(observation model.Observation) model.Observation {
	observation.Metric.Value = append(json.RawMessage(nil), observation.Metric.Value...)
	observation.Limitations = append([]string(nil), observation.Limitations...)
	if observation.Window != nil {
		window := *observation.Window
		observation.Window = &window
	}
	return observation
}

func cloneObservations(observations []model.Observation) []model.Observation {
	clone := make([]model.Observation, len(observations))
	for index, observation := range observations {
		clone[index] = cloneObservation(observation)
	}
	return clone
}
