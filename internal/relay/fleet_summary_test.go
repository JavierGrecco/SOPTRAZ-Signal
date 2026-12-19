package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func fleetProjectionState(deviceID string, lastSeen time.Time, observations ...model.Observation) RelayNodeState {
	return RelayNodeState{
		DeviceID:     deviceID,
		SessionID:    "0123456789abcdefghijklmnopqrstuv",
		Sequence:     1,
		SentAt:       time.Date(2026, 12, 19, 11, 59, 0, 0, time.UTC),
		LastSeen:     lastSeen,
		Observations: cloneObservations(observations),
	}
}

func fleetProjectionObservation(deviceID, id, metricName string, value string, availability model.Availability, observedAt time.Time) model.Observation {
	observation := validNodeBatch(observedAt).Observations[0]
	observation.ID = id
	observation.Asset.DeviceID = deviceID
	observation.Metric.Name = metricName
	observation.Metric.Value = json.RawMessage(value)
	observation.Metric.Availability = availability
	observation.ObservedAt = observedAt
	observation.CollectedAt = observedAt
	return observation
}

func TestBuildFleetSummaryDerivesHealthWithoutChangingMetricValues(t *testing.T) {
	generatedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	observedAt := generatedAt.Add(-20 * time.Second)
	unavailable := fleetProjectionObservation(
		"node-online", "obs-memory", "system.memory.used_bytes", "null",
		model.AvailabilityUnknown, observedAt,
	)
	available := fleetProjectionObservation(
		"node-online", "obs-cpu", "system.cpu.utilization", "73.5",
		model.AvailabilityAvailable, observedAt,
	)

	states := []RelayNodeState{
		fleetProjectionState("node-stale", generatedAt.Add(-2*time.Minute),
			fleetProjectionObservation("node-stale", "obs-stale", "system.cpu.utilization", "12", model.AvailabilityAvailable, observedAt)),
		fleetProjectionState("node-unknown", time.Time{}),
		fleetProjectionState("node-offline", generatedAt.Add(-6*time.Minute)),
		fleetProjectionState("node-online", generatedAt.Add(-30*time.Second), unavailable, available),
	}
	summary, err := BuildFleetSummary(states, generatedAt, DefaultFleetFreshnessPolicy())
	if err != nil {
		t.Fatalf("BuildFleetSummary() error = %v", err)
	}
	if err := summary.Validate(); err != nil {
		t.Fatalf("derived summary is invalid: %v", err)
	}
	if len(summary.Nodes) != 4 {
		t.Fatalf("nodes = %d, want 4", len(summary.Nodes))
	}

	want := map[string]model.FleetNodeStatus{
		"node-online":  model.FleetNodeOnline,
		"node-stale":   model.FleetNodeStale,
		"node-offline": model.FleetNodeOffline,
		"node-unknown": model.FleetNodeUnknown,
	}
	for index, node := range summary.Nodes {
		if index > 0 && summary.Nodes[index-1].DeviceID >= node.DeviceID {
			t.Fatalf("nodes are not deterministically sorted: %+v", summary.Nodes)
		}
		if node.Status != want[node.DeviceID] {
			t.Errorf("%s status = %q, want %q", node.DeviceID, node.Status, want[node.DeviceID])
		}
		if node.DeviceID == "node-unknown" && node.LastSeen != nil {
			t.Errorf("unknown node LastSeen = %v, want null", node.LastSeen)
		}
		if node.DeviceID == "node-online" {
			if node.LastSeen == nil || !node.LastSeen.Equal(generatedAt.Add(-30*time.Second)) {
				t.Errorf("online LastSeen = %v, want relay receive timestamp", node.LastSeen)
			}
			if len(node.Metrics) != 2 {
				t.Fatalf("online metrics = %d, want 2", len(node.Metrics))
			}
			byName := make(map[string]model.FleetMetric, len(node.Metrics))
			for _, metric := range node.Metrics {
				byName[metric.Name] = metric
			}
			if !bytes.Equal(byName["system.memory.used_bytes"].Value, []byte("null")) ||
				byName["system.memory.used_bytes"].Availability != model.AvailabilityUnknown {
				t.Errorf("missing memory reading was converted: %+v", byName["system.memory.used_bytes"])
			}
			if string(byName["system.cpu.utilization"].Value) != "73.5" ||
				!byName["system.cpu.utilization"].ObservedAt.Equal(observedAt) {
				t.Errorf("CPU metric value/timestamp changed: %+v", byName["system.cpu.utilization"])
			}
		}
	}
}

func TestBuildFleetSummaryUsesInclusiveFreshnessBoundaries(t *testing.T) {
	generatedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	policy := FleetFreshnessPolicy{StaleAfter: time.Minute, OfflineAfter: 5 * time.Minute}
	tests := []struct {
		name string
		age  time.Duration
		want model.FleetNodeStatus
	}{
		{name: "at online threshold", age: time.Minute, want: model.FleetNodeOnline},
		{name: "just stale", age: time.Minute + time.Nanosecond, want: model.FleetNodeStale},
		{name: "at stale threshold", age: 5 * time.Minute, want: model.FleetNodeStale},
		{name: "just offline", age: 5*time.Minute + time.Nanosecond, want: model.FleetNodeOffline},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := fleetProjectionState("node-01", generatedAt.Add(-test.age))
			summary, err := BuildFleetSummary([]RelayNodeState{state}, generatedAt, policy)
			if err != nil {
				t.Fatalf("BuildFleetSummary() error = %v", err)
			}
			if got := summary.Nodes[0].Status; got != test.want {
				t.Fatalf("status = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildFleetSummaryRejectsInvalidOrAmbiguousState(t *testing.T) {
	generatedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	observedAt := generatedAt.Add(-time.Minute)
	baseObservation := fleetProjectionObservation(
		"node-01", "obs-01", "system.cpu.utilization", "10",
		model.AvailabilityAvailable, observedAt,
	)
	otherMetricScope := baseObservation
	otherMetricScope.ID = "obs-02"
	otherMetricScope.Metric.Scope = model.ScopeProcess
	otherMetricScope.Metric.ScopeID = "process-123"
	tests := []struct {
		name   string
		states []RelayNodeState
		now    time.Time
		policy FleetFreshnessPolicy
	}{
		{
			name:   "missing generation time",
			states: []RelayNodeState{fleetProjectionState("node-01", generatedAt)},
			now:    time.Time{},
			policy: DefaultFleetFreshnessPolicy(),
		},
		{
			name:   "invalid freshness policy",
			states: []RelayNodeState{fleetProjectionState("node-01", generatedAt)},
			now:    generatedAt,
			policy: FleetFreshnessPolicy{StaleAfter: time.Minute, OfflineAfter: time.Minute},
		},
		{
			name:   "future last seen",
			states: []RelayNodeState{fleetProjectionState("node-01", generatedAt.Add(time.Second))},
			now:    generatedAt,
			policy: DefaultFleetFreshnessPolicy(),
		},
		{
			name: "duplicate device",
			states: []RelayNodeState{
				fleetProjectionState("node-01", generatedAt),
				fleetProjectionState("node-01", generatedAt),
			},
			now:    generatedAt,
			policy: DefaultFleetFreshnessPolicy(),
		},
		{
			name: "observation identity mismatch",
			states: []RelayNodeState{fleetProjectionState("node-01", generatedAt,
				fleetProjectionObservation("node-other", "obs-other", "system.cpu.utilization", "10", model.AvailabilityAvailable, observedAt))},
			now:    generatedAt,
			policy: DefaultFleetFreshnessPolicy(),
		},
		{
			name:   "ambiguous duplicate metric name",
			states: []RelayNodeState{fleetProjectionState("node-01", generatedAt, baseObservation, otherMetricScope)},
			now:    generatedAt,
			policy: DefaultFleetFreshnessPolicy(),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := BuildFleetSummary(test.states, test.now, test.policy); err == nil {
				t.Fatal("BuildFleetSummary() succeeded, want an error")
			}
		})
	}
}

func TestFileRelayStateStoreFleetSummaryIsReadOnly(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	store, err := OpenFileRelayStateStore(t.TempDir() + "/relay-state.json")
	if err != nil {
		t.Fatalf("OpenFileRelayStateStore() error = %v", err)
	}
	defer func() { _ = store.Close() }()

	batch := validNodeBatch(now)
	if err := store.Accept(batch, now); err != nil {
		t.Fatalf("Accept() error = %v", err)
	}
	before, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() before projection: %v", err)
	}
	summary, err := store.FleetSummary(now.Add(2*time.Minute), DefaultFleetFreshnessPolicy())
	if err != nil {
		t.Fatalf("FleetSummary() error = %v", err)
	}
	if len(summary.Nodes) != 1 || summary.Nodes[0].Status != model.FleetNodeStale {
		t.Fatalf("unexpected fleet status: %+v", summary.Nodes)
	}
	after, err := store.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() after projection: %v", err)
	}
	if len(before) != len(after) || before[0].LastSeen != after[0].LastSeen ||
		before[0].Sequence != after[0].Sequence ||
		!bytes.Equal(before[0].Observations[0].Metric.Value, after[0].Observations[0].Metric.Value) {
		t.Fatalf("fleet projection mutated persisted latest state: before=%+v after=%+v", before, after)
	}
}

func TestBuildFleetSummaryRejectsTooManyMetrics(t *testing.T) {
	generatedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	observedAt := generatedAt.Add(-time.Minute)
	observations := make([]model.Observation, 0, 65)
	for index := 0; index < 65; index++ {
		observation := fleetProjectionObservation(
			"node-01", fmt.Sprintf("obs-%02d", index), fmt.Sprintf("metric.%02d", index),
			"1", model.AvailabilityAvailable, observedAt,
		)
		observations = append(observations, observation)
	}
	state := fleetProjectionState("node-01", generatedAt, observations...)
	if _, err := BuildFleetSummary([]RelayNodeState{state}, generatedAt, DefaultFleetFreshnessPolicy()); err == nil {
		t.Fatal("BuildFleetSummary() accepted more than 64 metrics")
	}
}

func TestBuildFleetSummaryWithInventoryIncludesNeverSeenAndExcludesRevoked(t *testing.T) {
	generatedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	observedAt := generatedAt.Add(-20 * time.Second)
	activeObservation := fleetProjectionObservation(
		"node-active", "obs-active", "system.cpu.utilization", "42",
		model.AvailabilityAvailable, observedAt,
	)
	revokedLastSeen := generatedAt.Add(-time.Second)
	states := []RelayNodeState{
		fleetProjectionState("node-active", revokedLastSeen, activeObservation),
		fleetProjectionState("node-revoked", revokedLastSeen),
	}
	issuedAt := generatedAt.Add(-time.Hour)
	revokedAt := generatedAt.Add(-time.Minute)
	inventory := []CredentialInfo{
		{DeviceID: "node-active", Generation: 1, IssuedAt: issuedAt},
		{DeviceID: "node-never-seen", Generation: 1, IssuedAt: issuedAt},
		{DeviceID: "node-revoked", Generation: 1, IssuedAt: issuedAt, RevokedAt: &revokedAt},
	}

	summary, err := BuildFleetSummaryWithInventory(states, inventory, generatedAt, DefaultFleetFreshnessPolicy())
	if err != nil {
		t.Fatalf("BuildFleetSummaryWithInventory() error = %v", err)
	}
	if err := summary.Validate(); err != nil {
		t.Fatalf("derived fleet summary is invalid: %v", err)
	}
	if len(summary.Nodes) != 2 {
		t.Fatalf("fleet nodes = %d, want 2 (revoked node excluded): %+v", len(summary.Nodes), summary.Nodes)
	}
	neverSeen := summary.Nodes[0]
	if neverSeen.DeviceID != "node-never-seen" || neverSeen.Status != model.FleetNodeUnknown ||
		neverSeen.LastSeen != nil || len(neverSeen.Metrics) != 0 || len(neverSeen.Findings) != 0 {
		t.Fatalf("never-seen enrolled device was not represented as empty unknown: %+v", neverSeen)
	}
	active := summary.Nodes[1]
	if active.DeviceID != "node-active" || active.Status != model.FleetNodeOnline ||
		len(active.Metrics) != 1 || string(active.Metrics[0].Value) != "42" ||
		!active.Metrics[0].ObservedAt.Equal(observedAt) {
		t.Fatalf("active device state/value/timestamp changed: %+v", active)
	}
}

func TestBuildFleetSummaryWithInventoryRejectsInconsistentRegistry(t *testing.T) {
	generatedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	issuedAt := generatedAt.Add(-time.Hour)
	validCredential := CredentialInfo{DeviceID: "node-01", Generation: 1, IssuedAt: issuedAt}
	tests := []struct {
		name      string
		states    []RelayNodeState
		inventory []CredentialInfo
	}{
		{
			name:      "state without credential",
			states:    []RelayNodeState{fleetProjectionState("node-01", generatedAt)},
			inventory: nil,
		},
		{
			name:      "duplicate credential",
			inventory: []CredentialInfo{validCredential, validCredential},
		},
		{
			name: "invalid credential generation",
			inventory: []CredentialInfo{{
				DeviceID: "node-01", Generation: 0, IssuedAt: issuedAt,
			}},
		},
		{
			name: "revocation before issue",
			inventory: []CredentialInfo{{
				DeviceID: "node-01", Generation: 1, IssuedAt: issuedAt,
				RevokedAt: func() *time.Time { value := issuedAt.Add(-time.Second); return &value }(),
			}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := BuildFleetSummaryWithInventory(test.states, test.inventory, generatedAt, DefaultFleetFreshnessPolicy()); err == nil {
				t.Fatal("BuildFleetSummaryWithInventory() succeeded, want an error")
			}
		})
	}
}

