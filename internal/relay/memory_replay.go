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

// Accept validates a batch, checks its transport freshness and atomically
// advances the per-device session/sequence position.
func (g *MemoryReplayGuard) Accept(batch NodeBatch, now time.Time) error {
	if g == nil {
		return errors.New("replay guard is required")
	}
	if err := batch.Validate(); err != nil {
		return fmt.Errorf("validate Node batch: %w", err)
	}
	if err := batch.ValidateFreshness(now); err != nil {
		return fmt.Errorf("validate Node batch freshness: %w", err)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.positions == nil {
		g.positions = make(map[string]replayPosition, MaxRelayDevices)
	}

	previous, exists := g.positions[batch.DeviceID]
	if !exists {
		if len(g.positions) >= MaxRelayDevices {
			return fmt.Errorf("Relay device limit of %d reached", MaxRelayDevices)
		}
		if batch.Sequence != 1 {
			return errors.New("first batch in a session must start at sequence 1")
		}
	} else {
		if !batch.SentAt.After(previous.sentAt) {
			return errors.New("Node batch sentAt must advance beyond the last accepted batch")
		}
		if batch.SessionID == previous.sessionID {
			if batch.Sequence <= previous.sequence {
				return fmt.Errorf("Node batch sequence %d does not advance beyond %d", batch.Sequence, previous.sequence)
			}
		} else if batch.Sequence != 1 {
			return errors.New("a new Node session must start at sequence 1")
		}
	}

	g.positions[batch.DeviceID] = replayPosition{
		sessionID: batch.SessionID,
		sequence:  batch.Sequence,
		sentAt:    batch.SentAt,
	}
	return nil
}
