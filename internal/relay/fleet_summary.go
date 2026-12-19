package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	DefaultFleetStaleAfter   = 90 * time.Second
	DefaultFleetOfflineAfter = 5 * time.Minute
)

// FleetFreshnessPolicy derives availability from Relay receive timestamps.
// The thresholds are intentionally separate from per-metric observation age.
type FleetFreshnessPolicy struct {
	StaleAfter   time.Duration
	OfflineAfter time.Duration
}

// DefaultFleetFreshnessPolicy returns the initial policy for 30-second Node
// polling: online through 90s, stale through 5m, and offline after 5m.
func DefaultFleetFreshnessPolicy() FleetFreshnessPolicy {
	return FleetFreshnessPolicy{
		StaleAfter:   DefaultFleetStaleAfter,
		OfflineAfter: DefaultFleetOfflineAfter,
	}
}

// BuildFleetSummary creates a read-only projection of the Relay's current
// latest-state snapshot. Node status is derived only from LastSeen; metric
// values and their original observation timestamps are copied unchanged.
// A missing LastSeen is reported as unknown, never as an online/zero reading.
func BuildFleetSummary(
	states []RelayNodeState,
	generatedAt time.Time,
	policy FleetFreshnessPolicy,
) (model.FleetSummary, error) {
	if generatedAt.IsZero() {
		return model.FleetSummary{}, errors.New("fleet generatedAt is required")
	}
	if policy.StaleAfter <= 0 || policy.OfflineAfter <= policy.StaleAfter {
		return model.FleetSummary{}, errors.New("fleet freshness policy requires 0 < staleAfter < offlineAfter")
	}
	if len(states) > MaxRelayDevices {
		return model.FleetSummary{}, fmt.Errorf("fleet exceeds %d devices", MaxRelayDevices)
	}

	generatedAt = generatedAt.UTC()
	summary := model.FleetSummary{
		SchemaVersion: model.FleetSummarySchemaV1,
		GeneratedAt:   generatedAt,
		Nodes:         make([]model.FleetNodeSummary, 0, len(states)),
	}
	seenDevices := make(map[string]struct{}, len(states))
	for index, state := range states {
		if err := validateRelayDeviceID(state.DeviceID); err != nil {
			return model.FleetSummary{}, fmt.Errorf("nodes[%d].deviceId: %w", index, err)
		}
		if _, exists := seenDevices[state.DeviceID]; exists {
			return model.FleetSummary{}, fmt.Errorf("fleet contains duplicate deviceId %q", state.DeviceID)
		}
		seenDevices[state.DeviceID] = struct{}{}

		node := model.FleetNodeSummary{
			DeviceID: state.DeviceID,
			Status:   model.FleetNodeUnknown,
			Metrics:  make([]model.FleetMetric, 0, len(state.Observations)),
			Findings: make([]model.Finding, 0),
		}
		if !state.LastSeen.IsZero() {
			lastSeen := state.LastSeen.UTC()
			if lastSeen.After(generatedAt) {
				return model.FleetSummary{}, fmt.Errorf("device %q lastSeen is after fleet generatedAt", state.DeviceID)
			}
			node.LastSeen = &lastSeen
			age := generatedAt.Sub(lastSeen)
			switch {
			case age <= policy.StaleAfter:
				node.Status = model.FleetNodeOnline
			case age <= policy.OfflineAfter:
				node.Status = model.FleetNodeStale
			default:
				node.Status = model.FleetNodeOffline
			}
		}

		metricNames := make(map[string]struct{}, len(state.Observations))
		for observationIndex, observation := range state.Observations {
			if err := observation.Validate(); err != nil {
				return model.FleetSummary{}, fmt.Errorf("device %q observation %d: %w", state.DeviceID, observationIndex, err)
			}
			if observation.Asset.DeviceID != state.DeviceID {
				return model.FleetSummary{}, fmt.Errorf(
					"device %q observation %q belongs to %q",
					state.DeviceID,
					observation.ID,
					observation.Asset.DeviceID,
				)
			}
			if observationIndex == 0 {
				node.Alias = observation.Asset.Alias
				node.Platform = observation.Asset.Platform
			} else if observation.Asset.Alias != node.Alias || observation.Asset.Platform != node.Platform {
				return model.FleetSummary{}, fmt.Errorf("device %q observations disagree on alias or platform", state.DeviceID)
			}
			if _, exists := metricNames[observation.Metric.Name]; exists {
				return model.FleetSummary{}, fmt.Errorf(
					"device %q has multiple source/scope entries for metric %q; source-qualified mapping is required",
					state.DeviceID,
					observation.Metric.Name,
				)
			}
			metricNames[observation.Metric.Name] = struct{}{}
			node.Metrics = append(node.Metrics, model.FleetMetric{
				Name:         observation.Metric.Name,
				Value:        append(json.RawMessage(nil), observation.Metric.Value...),
				Unit:         observation.Metric.Unit,
				Availability: observation.Metric.Availability,
				ObservedAt:   observation.ObservedAt,
			})
		}
		if len(node.Metrics) > 64 {
			return model.FleetSummary{}, fmt.Errorf("device %q exceeds fleet summary limit of 64 metrics", state.DeviceID)
		}
		sort.Slice(node.Metrics, func(i, j int) bool {
			return node.Metrics[i].Name < node.Metrics[j].Name
		})
		summary.Nodes = append(summary.Nodes, node)
	}

	sort.Slice(summary.Nodes, func(i, j int) bool {
		return summary.Nodes[i].DeviceID < summary.Nodes[j].DeviceID
	})
	if err := summary.Validate(); err != nil {
		return model.FleetSummary{}, fmt.Errorf("validate derived fleet summary: %w", err)
	}
	return summary, nil
}

// BuildFleetSummaryWithInventory joins the authenticated credential registry with
// the latest received state. Active enrolled devices without a received batch are
// represented as unknown; revoked credentials are excluded from the current fleet.
// State entries without a credential record fail closed.
func BuildFleetSummaryWithInventory(
	states []RelayNodeState,
	inventory []CredentialInfo,
	generatedAt time.Time,
	policy FleetFreshnessPolicy,
) (model.FleetSummary, error) {
	if len(inventory) > MaxRelayDevices {
		return model.FleetSummary{}, fmt.Errorf("fleet inventory exceeds %d devices", MaxRelayDevices)
	}
	credentialsByDevice := make(map[string]CredentialInfo, len(inventory))
	for index, credential := range inventory {
		if err := validateRelayDeviceID(credential.DeviceID); err != nil {
			return model.FleetSummary{}, fmt.Errorf("inventory[%d].deviceId: %w", index, err)
		}
		if credential.Generation == 0 || credential.IssuedAt.IsZero() {
			return model.FleetSummary{}, fmt.Errorf("inventory[%d] has an invalid generation or issuedAt", index)
		}
		if credential.RevokedAt != nil && credential.RevokedAt.Before(credential.IssuedAt) {
			return model.FleetSummary{}, fmt.Errorf("inventory[%d].revokedAt precedes issuedAt", index)
		}
		if _, exists := credentialsByDevice[credential.DeviceID]; exists {
			return model.FleetSummary{}, fmt.Errorf("fleet inventory contains duplicate deviceId %q", credential.DeviceID)
		}
		credentialsByDevice[credential.DeviceID] = credential
	}

	statesByDevice := make(map[string]RelayNodeState, len(states))
	for index, state := range states {
		if err := validateRelayDeviceID(state.DeviceID); err != nil {
			return model.FleetSummary{}, fmt.Errorf("states[%d].deviceId: %w", index, err)
		}
		if _, exists := statesByDevice[state.DeviceID]; exists {
			return model.FleetSummary{}, fmt.Errorf("Relay state contains duplicate deviceId %q", state.DeviceID)
		}
		if _, exists := credentialsByDevice[state.DeviceID]; !exists {
			return model.FleetSummary{}, fmt.Errorf("Relay state device %q is missing from credential inventory", state.DeviceID)
		}
		statesByDevice[state.DeviceID] = state
	}

	activeStates := make([]RelayNodeState, 0, len(inventory))
	for _, credential := range inventory {
		if credential.RevokedAt != nil {
			continue
		}
		if state, exists := statesByDevice[credential.DeviceID]; exists {
			activeStates = append(activeStates, state)
			continue
		}
		activeStates = append(activeStates, RelayNodeState{DeviceID: credential.DeviceID})
	}
	return BuildFleetSummary(activeStates, generatedAt, policy)
}

// FleetSummaryWithInventory returns a read-only fleet view joined with the
// current credential registry. It does not persist inventory or status changes.
func (s *FileRelayStateStore) FleetSummaryWithInventory(
	generatedAt time.Time,
	policy FleetFreshnessPolicy,
	inventory []CredentialInfo,
) (model.FleetSummary, error) {
	states, err := s.Snapshot()
	if err != nil {
		return model.FleetSummary{}, err
	}
	return BuildFleetSummaryWithInventory(states, inventory, generatedAt, policy)
}

// FleetSummary returns a read-only, time-derived view of the current in-memory
// store. It does not persist status transitions or mutate observation values.
func (s *FileRelayStateStore) FleetSummary(
	generatedAt time.Time,
	policy FleetFreshnessPolicy,
) (model.FleetSummary, error) {
	states, err := s.Snapshot()
	if err != nil {
		return model.FleetSummary{}, err
	}
	return BuildFleetSummary(states, generatedAt, policy)
}
