package node

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/phonebox"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func singleHostFleetFixtures() ([]model.Observation, []model.Observation, time.Time) {
	now := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	cpu := 42.5
	snapshot := phonebox.Snapshot{
		AgentVersion: "0.11.7",
		FrameAt:      now,
		CollectedAt:  now,
		PC: phonebox.PCSnapshot{
			Seq: 7, RunID: "phonebox-run-1", CPU: &cpu,
			RAMUsedGB: 8.1, RAMTotalGB: 16, NetDownBps: 120, NetUpBps: 35, UptimeSec: 3600,
		},
	}
	asset := model.AssetRef{DeviceID: "device-01", Platform: "windows", Architecture: "amd64"}
	phoneBoxObservations, _ := snapshot.Observations(asset)
	diagnosticObservations := []model.Observation{
		{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            "obs-soptraz-status",
			Asset:         asset,
			Producer: model.ProducerRef{
				Product: model.ProductSOPTRAZ, Component: "pc-check", Version: "schema-1.4.0",
				AdapterID: "soptraz-pc-check-json", AdapterVersion: "0.1.0",
				CollectorFamily: "soptraz.pccheck.assessment", MeasurementPath: "pc-check JSON $.status",
				IndependenceGroup: "unknown",
			},
			Metric: model.Metric{
				Name: "diagnostic.status", Value: json.RawMessage("\"attention\""), Unit: "state",
				Scope: model.ScopeHost, Availability: model.AvailabilityAvailable,
			},
			ObservedAt: now.Add(-time.Minute), CollectedAt: now.Add(time.Second),
			SampleCount: 1, Coverage: model.CoveragePartial,
			Limitations: []string{"synthetic fixture"},
		},
		{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            "obs-soptraz-memory",
			Asset:         asset,
			Producer: model.ProducerRef{
				Product: model.ProductSOPTRAZ, Component: "pc-check", Version: "schema-1.4.0",
				AdapterID: "soptraz-pc-check-json", AdapterVersion: "0.1.0",
				CollectorFamily: "soptraz.fieldinventory", MeasurementPath: "pc-check JSON $.memory.used_bytes",
				IndependenceGroup: "unknown",
			},
			Metric: model.Metric{
				Name: "system.memory.used_bytes", Value: json.RawMessage("8589934592"), Unit: "bytes",
				Scope: model.ScopeHost, Availability: model.AvailabilityAvailable,
			},
			ObservedAt: now.Add(-time.Minute), CollectedAt: now.Add(time.Second),
			SampleCount: 1, Coverage: model.CoveragePartial,
			Limitations: []string{"synthetic fixture"},
		},
	}
	return phoneBoxObservations, diagnosticObservations, now.Add(2 * time.Second)
}

func TestBuildSingleHostFleetSummaryPreservesSourcesWithoutClaimingCorrelation(t *testing.T) {
	phoneBoxObservations, diagnosticObservations, generatedAt := singleHostFleetFixtures()
	summary, err := BuildSingleHostFleetSummary(phoneBoxObservations, diagnosticObservations, generatedAt)
	if err != nil {
		t.Fatalf("BuildSingleHostFleetSummary() error = %v", err)
	}
	if err := summary.Validate(); err != nil {
		t.Fatalf("summary is invalid: %v", err)
	}
	if len(summary.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(summary.Nodes))
	}
	node := summary.Nodes[0]
	if node.DeviceID != "device-01" || node.Status != model.FleetNodeOnline {
		t.Fatalf("unexpected node identity/status: %+v", node)
	}
	if got, want := len(node.Metrics), len(phoneBoxObservations)+len(diagnosticObservations); got != want {
		t.Fatalf("metrics = %d, want %d", got, want)
	}
	if node.LastSeen == nil || !node.LastSeen.Equal(phoneBoxObservations[0].CollectedAt) {
		t.Fatalf("lastSeen = %v, want fresh PhoneBox collection time %v", node.LastSeen, phoneBoxObservations[0].CollectedAt)
	}
	if len(node.Findings) != 1 {
		t.Fatalf("findings = %d, want one diagnostic-context finding", len(node.Findings))
	}
	finding := node.Findings[0]
	if finding.Kind != model.FindingKindDiagnosticContext ||
		finding.EvidenceRelation != model.EvidenceSingleSource ||
		finding.Severity != model.FindingSeverityUnknown ||
		finding.Confidence != model.FindingConfidenceNotRated ||
		finding.CausalAssessment != model.CausalNotEstablished {
		t.Fatalf("finding overstates evidence: %+v", finding)
	}
	if len(finding.ObservationIDs) != 1 || finding.ObservationIDs[0] != "obs-soptraz-status" {
		t.Fatalf("finding observation references = %v", finding.ObservationIDs)
	}
	for _, metric := range node.Metrics {
		if metric.Name == "memory.used" && metric.Unit != "GiB" {
			t.Fatalf("PhoneBox RAM unit = %q, want GiB", metric.Unit)
		}
		if metric.Name == "system.memory.used_bytes" && metric.Unit != "bytes" {
			t.Fatalf("SOPTRAZ RAM unit = %q, want bytes", metric.Unit)
		}
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "corroborated") || strings.Contains(string(encoded), "PRIVATE_") {
		t.Fatalf("summary contains an unsupported evidence claim or private marker: %s", encoded)
	}
}

func TestBuildSingleHostFleetSummarySupportsPhoneBoxOnly(t *testing.T) {
	phoneBoxObservations, _, generatedAt := singleHostFleetFixtures()
	summary, err := BuildSingleHostFleetSummary(phoneBoxObservations, nil, generatedAt)
	if err != nil {
		t.Fatalf("BuildSingleHostFleetSummary() PhoneBox-only error = %v", err)
	}
	if err := summary.Validate(); err != nil {
		t.Fatalf("PhoneBox-only summary is invalid: %v", err)
	}
	if len(summary.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(summary.Nodes))
	}
	node := summary.Nodes[0]
	if len(node.Metrics) != len(phoneBoxObservations) {
		t.Fatalf("metrics = %d, want %d PhoneBox metrics", len(node.Metrics), len(phoneBoxObservations))
	}
	if len(node.Findings) != 0 {
		t.Fatalf("PhoneBox-only summary must not invent a diagnostic finding: %+v", node.Findings)
	}
}

func TestBuildSingleHostFleetSummaryRejectsIncompleteOrMismatchedInputs(t *testing.T) {
	phoneBoxObservations, diagnosticObservations, generatedAt := singleHostFleetFixtures()
	tests := []struct {
		name       string
		phoneBox   []model.Observation
		diagnostic []model.Observation
		generated  time.Time
	}{
		{name: "missing PhoneBox", diagnostic: diagnosticObservations, generated: generatedAt},
		{name: "missing generation time", phoneBox: phoneBoxObservations, diagnostic: diagnosticObservations},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := BuildSingleHostFleetSummary(test.phoneBox, test.diagnostic, test.generated); err == nil {
				t.Fatal("expected incomplete input to be rejected")
			}
		})
	}

	wrongDevice := append([]model.Observation(nil), diagnosticObservations...)
	wrongDevice[0].Asset.DeviceID = "other-device"
	if _, err := BuildSingleHostFleetSummary(phoneBoxObservations, wrongDevice, generatedAt); err == nil {
		t.Fatal("expected a diagnostic report from another device to be rejected")
	}

	wrongArchitecture := append([]model.Observation(nil), diagnosticObservations...)
	wrongArchitecture[0].Asset.Architecture = "arm64"
	if _, err := BuildSingleHostFleetSummary(phoneBoxObservations, wrongArchitecture, generatedAt); err == nil {
		t.Fatal("expected mismatched host architecture to be rejected")
	}
}

func TestBuildSingleHostFleetSummaryRejectsDuplicateMetricAndMissingStatus(t *testing.T) {
	phoneBoxObservations, diagnosticObservations, generatedAt := singleHostFleetFixtures()
	duplicate := diagnosticObservations[1]
	duplicate.ID = "obs-soptraz-duplicate"
	duplicate.Metric.Name = "memory.used"
	duplicate.Metric.Unit = "GiB"
	if _, err := BuildSingleHostFleetSummary(phoneBoxObservations, append(diagnosticObservations, duplicate), generatedAt); err == nil {
		t.Fatal("expected ambiguous duplicate metric name to be rejected")
	}

	withoutStatus := []model.Observation{diagnosticObservations[1]}
	if _, err := BuildSingleHostFleetSummary(phoneBoxObservations, withoutStatus, generatedAt); err == nil {
		t.Fatal("expected missing diagnostic.status to be rejected")
	}
}
