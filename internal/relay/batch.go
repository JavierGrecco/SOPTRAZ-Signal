package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	NodeBatchSchemaV1        = "signal.node-batch.v1"
	MaxNodeBatchBytes        = 1 << 20
	MaxNodeBatchObservations = 256
	MaxRelayDevices          = 500
	NodeBatchMaxAge          = 5 * time.Minute
	NodeBatchMaxFutureSkew   = 30 * time.Second
	minSessionIDLength       = 22
	maxSessionIDLength       = 64
)

// NodeBatch is the versioned transport envelope sent by one Signal Node.
// Ingress authentication is a separate required layer. Its device identity is
// repeated in each Observation to prevent mixing data from multiple devices.
type NodeBatch struct {
	SchemaVersion string              `json:"schemaVersion"`
	DeviceID      string              `json:"deviceId"`
	SessionID     string              `json:"sessionId"`
	Sequence      uint64              `json:"sequence"`
	SentAt        time.Time           `json:"sentAt"`
	Observations  []model.Observation `json:"observations"`
}

// DecodeNodeBatch enforces a byte cap, strict JSON fields, one JSON value and
// all batch/observation invariants before returning an ingress envelope.
func DecodeNodeBatch(r io.Reader) (NodeBatch, error) {
	if r == nil {
		return NodeBatch{}, errors.New("Node batch reader is required")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxNodeBatchBytes+1))
	if err != nil {
		return NodeBatch{}, fmt.Errorf("read Node batch: %w", err)
	}
	if len(data) > MaxNodeBatchBytes {
		return NodeBatch{}, fmt.Errorf("Node batch exceeds %d bytes", MaxNodeBatchBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var batch NodeBatch
	if err := decoder.Decode(&batch); err != nil {
		return NodeBatch{}, fmt.Errorf("decode Node batch: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return NodeBatch{}, errors.New("Node batch contains multiple JSON values")
		}
		return NodeBatch{}, fmt.Errorf("Node batch has trailing data: %w", err)
	}
	if err := batch.Validate(); err != nil {
		return NodeBatch{}, err
	}
	return batch, nil
}

// Validate checks the stable envelope contract independently of wall-clock
// freshness. Call ValidateFreshness at the ingress boundary as well.
func (b NodeBatch) Validate() error {
	if b.SchemaVersion != NodeBatchSchemaV1 {
		return fmt.Errorf("unsupported Node batch schemaVersion %q", b.SchemaVersion)
	}
	if err := validateRelayDeviceID(b.DeviceID); err != nil {
		return err
	}
	if len(b.SessionID) < minSessionIDLength || len(b.SessionID) > maxSessionIDLength {
		return fmt.Errorf("sessionId must contain between %d and %d URL-safe characters", minSessionIDLength, maxSessionIDLength)
	}
	for _, char := range b.SessionID {
		if !((char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '-' || char == '_') {
			return errors.New("sessionId must contain only URL-safe letters, digits, '-' or '_'")
		}
	}
	if b.Sequence == 0 {
		return errors.New("sequence must be at least 1")
	}
	if b.SentAt.IsZero() {
		return errors.New("sentAt is required")
	}
	if b.Observations == nil {
		return errors.New("observations must be an array")
	}
	if len(b.Observations) == 0 || len(b.Observations) > MaxNodeBatchObservations {
		return fmt.Errorf("observations must contain between 1 and %d entries", MaxNodeBatchObservations)
	}

	latestAllowedObservation := b.SentAt.Add(NodeBatchMaxFutureSkew)
	seenIDs := make(map[string]struct{}, len(b.Observations))
	for index, observation := range b.Observations {
		prefix := fmt.Sprintf("observations[%d]", index)
		if err := observation.Validate(); err != nil {
			return fmt.Errorf("%s: %w", prefix, err)
		}
		if observation.Asset.DeviceID != b.DeviceID {
			return fmt.Errorf("%s.asset.deviceId does not match batch deviceId", prefix)
		}
		if _, exists := seenIDs[observation.ID]; exists {
			return fmt.Errorf("Node batch contains duplicate observation id %q", observation.ID)
		}
		seenIDs[observation.ID] = struct{}{}
		if observation.ObservedAt.After(latestAllowedObservation) ||
			observation.CollectedAt.After(latestAllowedObservation) {
			return fmt.Errorf("%s contains an observation timestamp later than sentAt plus allowed clock skew", prefix)
		}
	}
	return nil
}

// ValidateFreshness rejects a batch whose envelope timestamp is outside the
// accepted transport window. Old observations inside a fresh batch retain
// their original timestamps; they are not made fresh by transport.
func (b NodeBatch) ValidateFreshness(now time.Time) error {
	if now.IsZero() {
		return errors.New("Relay clock is required for freshness validation")
	}
	if b.SentAt.IsZero() {
		return errors.New("sentAt is required")
	}
	if b.SentAt.After(now.Add(NodeBatchMaxFutureSkew)) {
		return errors.New("Node batch sentAt is too far in the future")
	}
	if now.Sub(b.SentAt) > NodeBatchMaxAge {
		return errors.New("Node batch is too old")
	}
	return nil
}

func requireBatchField(field, value string, max int) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", field)
	}
	if len(value) > max {
		return fmt.Errorf("%s exceeds %d characters", field, max)
	}
	return nil
}

// validateRelayDeviceID restricts opaque IDs to URL-path-safe ASCII characters.
// This keeps the authenticated device ID unambiguous in the Node ingest route.
func validateRelayDeviceID(deviceID string) error {
	if err := requireBatchField("deviceId", deviceID, 128); err != nil {
		return err
	}
	for index, char := range deviceID {
		alphaNumeric := (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9')
		if !alphaNumeric && !(index > 0 && (char == '.' || char == '_' || char == '-')) {
			return errors.New("deviceId must start with an ASCII letter or digit and contain only letters, digits, '.', '_' or '-'")
		}
	}
	return nil
}
