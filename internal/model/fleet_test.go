package model

import (
	"encoding/json"
	"testing"
	"time"
)

func validFleetSummaryForTest() FleetSummary {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	lastSeen := now
	return FleetSummary{
		SchemaVersion: FleetSummarySchemaV1,
		GeneratedAt:   now,
		Nodes: []FleetNodeSummary{{
			DeviceID: "device-01",
			Platform: "linux",
			Status:   FleetNodeOnline,
			LastSeen: &lastSeen,
			Metrics: []FleetMetric{{
				Name: "system.memory.used_bytes", Value: json.RawMessage("null"),
				Unit: "bytes", Availability: AvailabilityUnknown, ObservedAt: now,
			}},
			Findings: []Finding{},
		}},
	}
}

func TestFleetSummaryValidateAcceptsUnknownMetricAndNullLastSeen(t *testing.T) {
	summary := validFleetSummaryForTest()
	summary.Nodes[0].LastSeen = nil
	if err := summary.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("marshal summary: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	nodes := decoded["nodes"].([]any)
	node := nodes[0].(map[string]any)
	if node["lastSeen"] != nil {
		t.Fatalf("lastSeen = %#v, want explicit JSON null", node["lastSeen"])
	}
}

func TestFleetSummaryValidateRejectsInvalidShapes(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*FleetSummary)
	}{
		{
			name: "null nodes",
			mutate: func(summary *FleetSummary) {
				summary.Nodes = nil
			},
		},
		{
			name: "duplicate device",
			mutate: func(summary *FleetSummary) {
				summary.Nodes = append(summary.Nodes, summary.Nodes[0])
			},
		},
		{
			name: "duplicate metric",
			mutate: func(summary *FleetSummary) {
				summary.Nodes[0].Metrics = append(summary.Nodes[0].Metrics, summary.Nodes[0].Metrics[0])
			},
		},
		{
			name: "non scalar metric",
			mutate: func(summary *FleetSummary) {
				summary.Nodes[0].Metrics[0].Value = json.RawMessage(`{"nested":true}`)
			},
		},
		{
			name: "available null metric",
			mutate: func(summary *FleetSummary) {
				summary.Nodes[0].Metrics[0].Availability = AvailabilityAvailable
			},
		},
		{
			name: "missing findings array",
			mutate: func(summary *FleetSummary) {
				summary.Nodes[0].Findings = nil
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			summary := validFleetSummaryForTest()
			test.mutate(&summary)
			if err := summary.Validate(); err == nil {
				t.Fatal("Validate() succeeded, want an error")
			}
		})
	}
}

func TestFleetSummaryValidateBindsFindingToItsDevice(t *testing.T) {
	summary := validFleetSummaryForTest()
	now := summary.GeneratedAt
	summary.Nodes[0].Findings = []Finding{{
		SchemaVersion:    FindingSchemaV1,
		ID:               "finding-01",
		AssetID:          "another-device",
		Kind:             FindingKindDiagnosticContext,
		Title:            "Diagnostic context",
		Summary:          "A source report contains bounded context.",
		Severity:         FindingSeverityInfo,
		EvidenceRelation: EvidenceSingleSource,
		Confidence:       FindingConfidenceNotRated,
		CausalAssessment: CausalNotAssessed,
		ObservationIDs:   []string{"obs-01"},
		GeneratedAt:      now,
		Rule:             FindingRule{ID: "diagnostic-context", Version: "1"},
	}}
	if err := summary.Validate(); err == nil {
		t.Fatal("Validate() accepted a finding attached to another device")
	}
}

func TestFindingValidateRejectsDuplicateObservationIDs(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	finding := Finding{
		SchemaVersion:    FindingSchemaV1,
		ID:               "finding-01",
		AssetID:          "device-01",
		Kind:             FindingKindCorrelation,
		Title:            "Memory samples differ",
		Summary:          "Two comparable samples are outside the reviewed tolerance.",
		Severity:         FindingSeverityUnknown,
		EvidenceRelation: EvidenceUnknown,
		Confidence:       FindingConfidenceNotRated,
		CausalAssessment: CausalNotEstablished,
		ObservationIDs:   []string{"obs-01", "obs-01"},
		GeneratedAt:      now,
		Rule:             FindingRule{ID: "memory-compare", Version: "1"},
	}
	if err := finding.Validate(); err == nil {
		t.Fatal("Finding.Validate() accepted duplicate observation IDs")
	}
}
