package relay

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

type replayPosition struct {
	sessionID string
	sequence  uint64
	sentAt    time.Time
}

// validateReplayAdvance checks freshness, sequence/session progression and
// the configured device cap without mutating the accepted state.
func validateReplayAdvance(positions map[string]replayPosition, batch NodeBatch, now time.Time) error {
	if err := batch.Validate(); err != nil {
		return fmt.Errorf("validate Node batch: %w", err)
	}
	if err := batch.ValidateFreshness(now); err != nil {
		return fmt.Errorf("validate Node batch freshness: %w", err)
	}

	previous, exists := positions[batch.DeviceID]
	if !exists {
		if len(positions) >= MaxRelayDevices {
			return fmt.Errorf("%w: device limit of %d reached", ErrNodeStateCapacity, MaxRelayDevices)
		}
		if batch.Sequence != 1 {
			return fmt.Errorf("%w: first batch in a session must start at sequence 1", ErrReplayRejected)
		}
		return nil
	}
	if !batch.SentAt.After(previous.sentAt) {
		return fmt.Errorf("%w: sentAt must advance beyond the last accepted batch", ErrReplayRejected)
	}
	if batch.SessionID == previous.sessionID {
		if batch.Sequence <= previous.sequence {
			return fmt.Errorf("%w: sequence %d does not advance beyond %d", ErrReplayRejected, batch.Sequence, previous.sequence)
		}
	} else if batch.Sequence != 1 {
		return fmt.Errorf("%w: a new session must start at sequence 1", ErrReplayRejected)
	}
	return nil
}

// MemoryReplayGuard is a bounded, process-local replay guard intended for
// deterministic tests and development. It is not restart-safe and must not be
// used as the production replay store.
type MemoryReplayGuard struct {
	mu        sync.Mutex
	positions map[string]replayPosition
}

// NewMemoryReplayGuard creates a replay guard capped at MaxRelayDevices.
func NewMemoryReplayGuard() *MemoryReplayGuard {
	return &MemoryReplayGuard{
		positions: make(map[string]replayPosition, MaxRelayDevices),
	}
}

// Accept validates a batch, checks its transport freshness and advances the
// per-device session/sequence position in process memory.
func (g *MemoryReplayGuard) Accept(batch NodeBatch, now time.Time) error {
	if g == nil {
		return errors.New("replay guard is required")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.positions == nil {
		g.positions = make(map[string]replayPosition, MaxRelayDevices)
	}
	if err := validateReplayAdvance(g.positions, batch, now); err != nil {
		return err
	}
	g.positions[batch.DeviceID] = replayPosition{
		sessionID: batch.SessionID,
		sequence:  batch.Sequence,
		sentAt:    batch.SentAt,
	}
	return nil
}
