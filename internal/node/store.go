package node

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const MaxStoredObservations = 256

// Store retains the latest accepted observation for each device, producer
// adapter and metric. It is intentionally in-memory and bounded.
type Store struct {
	mu     sync.RWMutex
	latest map[string]model.Observation
}

func NewStore() *Store {
	return &Store{latest: make(map[string]model.Observation)}
}

// Apply validates a complete batch before changing the store. Older samples
// cannot overwrite newer ones, and a failed batch is never partially applied.
func (s *Store) Apply(observations []model.Observation) error {
	if s == nil {
		return errors.New("node store is nil")
	}
	if len(observations) == 0 {
		return errors.New("observation batch is empty")
	}
	if len(observations) > MaxStoredObservations {
		return fmt.Errorf("observation batch exceeds %d items", MaxStoredObservations)
	}

	batch := make(map[string]model.Observation, len(observations))
	for index, observation := range observations {
		if err := observation.Validate(); err != nil {
			return fmt.Errorf("observation %d is invalid: %w", index, err)
		}
		key := observationKey(observation)
		if _, exists := batch[key]; exists {
			return fmt.Errorf("observation batch contains duplicate metric key %q", observation.Metric.Name)
		}
		batch[key] = cloneObservation(observation)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	newKeys := 0
	for key, observation := range batch {
		previous, exists := s.latest[key]
		if !exists {
			newKeys++
			continue
		}
		if observation.ObservedAt.Before(previous.ObservedAt) ||
			(observation.ObservedAt.Equal(previous.ObservedAt) && observation.CollectedAt.Before(previous.CollectedAt)) {
			return fmt.Errorf("stale observation for metric %q cannot replace a newer sample", observation.Metric.Name)
		}
	}
	if len(s.latest)+newKeys > MaxStoredObservations {
		return fmt.Errorf("node store capacity of %d observations would be exceeded", MaxStoredObservations)
	}

	for key, observation := range batch {
		s.latest[key] = cloneObservation(observation)
	}
	return nil
}

// Snapshot returns a stable, sorted copy of the current in-memory state.
func (s *Store) Snapshot() []model.Observation {
	if s == nil {
		return nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]model.Observation, 0, len(s.latest))
	for _, observation := range s.latest {
		result = append(result, cloneObservation(observation))
	}
	sort.Slice(result, func(i, j int) bool {
		left := observationKey(result[i])
		right := observationKey(result[j])
		return strings.Compare(left, right) < 0
	})
	return result
}

func observationKey(observation model.Observation) string {
	return string(observation.Producer.Product) + "\x00" +
		observation.Asset.DeviceID + "\x00" +
		observation.Producer.AdapterID + "\x00" +
		observation.Metric.Name
}

func cloneObservation(observation model.Observation) model.Observation {
	observation.Metric.Value = append(observation.Metric.Value[:0:0], observation.Metric.Value...)
	observation.Limitations = append(observation.Limitations[:0:0], observation.Limitations...)
	if observation.Window != nil {
		window := *observation.Window
		observation.Window = &window
	}
	return observation
}
