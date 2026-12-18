package correlation

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func memoryObservation(id string, product model.Product, metric, unit, value, group string, at time.Time) model.Observation {
	component := "agent"
	version := "0.11.7"
	adapter := "phonebox-local-state"
	family := "phonebox.system-monitor"
	path := "GET /api/state pc.ramUsedGb"
	if product == model.ProductSOPTRAZ {
		component = "pc-check"
		version = "schema-1.4.0"
		adapter = "soptraz-pc-check-json"
		family = "soptraz.fieldinventory"
		path = "pc-check JSON $.memory.used_bytes"
	}
	return model.Observation{
		SchemaVersion: model.ObservationSchemaV1,
		ID:            id,
		Asset: model.AssetRef{
			DeviceID: "device-01", Platform: "linux", Architecture: "amd64",
		},
		Producer: model.ProducerRef{
			Product: product, Component: component, Version: version,
			AdapterID: adapter, AdapterVersion: "0.1.0",
			CollectorFamily: family, MeasurementPath: path,
			IndependenceGroup: group,
		},
		Metric: model.Metric{
			Name: metric, Value: json.RawMessage(value), Unit: unit,
			Scope: model.ScopeHost, Availability: model.AvailabilityAvailable,
		},
		ObservedAt: at, CollectedAt: at.Add(time.Second),
		SampleCount: 1, Coverage: model.CoverageComplete,
	}
}

func fixedEngine(now time.Time) *Engine {
	return NewEngine(Config{Now: func() time.Time { return now }})
}

func memoryPair(now time.Time, phoneboxGiB, soptrazBytes, phoneboxGroup, soptrazGroup string) []model.Observation {
	return []model.Observation{
		memoryObservation("obs-phonebox", model.ProductPhoneBox, "memory.used", "GiB", phoneboxGiB, phoneboxGroup, now),
		memoryObservation("obs-soptraz", model.ProductSOPTRAZ, "system.memory.used_bytes", "bytes", soptrazBytes, soptrazGroup, now.Add(10*time.Second)),
	}
}

func TestMemoryRuleCorroboratesCloseIndependentCompleteReadings(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	findings, err := fixedEngine(now.Add(20*time.Second)).Evaluate(memoryPair(now, "8.1", "8589934592", "phonebox.mem", "soptraz.mem"))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	finding := findings[0]
	if finding.EvidenceRelation != model.RelationCorroborated || finding.Confidence != model.ConfidenceHigh {
		t.Fatalf("finding = %+v, want high-confidence corroborated", finding)
	}
	if len(finding.ObservationIDs) != 2 {
		t.Fatalf("observationIds = %v, want both source IDs", finding.ObservationIDs)
	}
	if err := finding.Validate(); err != nil {
		t.Fatalf("generated finding is invalid: %v", err)
	}
}

func TestMemoryRuleReportsConflictBeyondTolerance(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	findings, err := fixedEngine(now.Add(time.Second)).Evaluate(memoryPair(now, "12", "8589934592", "phonebox.mem", "soptraz.mem"))
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].EvidenceRelation != model.RelationConflicting {
		t.Fatalf("findings = %+v, want one conflicting finding", findings)
	}
	if findings[0].Severity != model.SeverityMedium {
		t.Fatalf("severity = %q, want medium", findings[0].Severity)
	}
}

func TestMemoryRuleDoesNotClaimCorroborationWhenIndependenceUnknown(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	findings, err := fixedEngine(now.Add(time.Second)).Evaluate(memoryPair(now, "8", "8589934592", "unknown", "unknown"))
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationPartial {
		t.Fatalf("relation = %q, want partial", findings[0].EvidenceRelation)
	}
	if len(findings[0].Limitations) == 0 {
		t.Fatal("expected an explicit independence limitation")
	}
}

func TestMemoryRuleClassifiesOldEvidenceAsStale(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	old := now.Add(-10 * time.Minute)
	input := memoryPair(old, "8", "8589934592", "phonebox.mem", "soptraz.mem")
	findings, err := fixedEngine(now).Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationStale {
		t.Fatalf("relation = %q, want stale", findings[0].EvidenceRelation)
	}
}

func TestMemoryRuleUsesSingleSourceWhenPairIsIncomplete(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	input := []model.Observation{
		memoryObservation("obs-phonebox", model.ProductPhoneBox, "memory.used", "GiB", "8", "phonebox.mem", now),
	}
	findings, err := fixedEngine(now.Add(time.Second)).Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationSingleSource || len(findings[0].ObservationIDs) != 1 {
		t.Fatalf("finding = %+v, want single-source with one observation ID", findings[0])
	}
}

func TestMemoryRuleRejectsSkewAndUnknownUnitsAsPartial(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	input := memoryPair(now, "8", "8589934592", "phonebox.mem", "soptraz.mem")
	input[1].ObservedAt = now.Add(5 * time.Minute)
	findings, err := fixedEngine(now.Add(5*time.Minute)).Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationPartial {
		t.Fatalf("relation = %q, want partial for timestamp skew", findings[0].EvidenceRelation)
	}

	input = memoryPair(now, "8", "8388608", "phonebox.mem", "soptraz.mem")
	input[1].Metric.Unit = "KB"
	findings, err = fixedEngine(now.Add(time.Second)).Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationPartial {
		t.Fatalf("relation = %q, want partial for unsupported unit", findings[0].EvidenceRelation)
	}
}

func TestMemoryRuleRejectsFutureAndNonOverlappingWindows(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	input := memoryPair(now, "8", "8589934592", "phonebox.mem", "soptraz.mem")
	input[0].ObservedAt = now.Add(time.Minute)
	findings, err := fixedEngine(now).Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationPartial {
		t.Fatalf("relation = %q, want partial for future timestamp", findings[0].EvidenceRelation)
	}

	input = memoryPair(now, "8", "8589934592", "phonebox.mem", "soptraz.mem")
	input[0].Window = &model.TimeWindow{Start: now, End: now.Add(time.Second)}
	input[1].Window = &model.TimeWindow{Start: now.Add(time.Minute), End: now.Add(2 * time.Minute)}
	findings, err = fixedEngine(now.Add(time.Second)).Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if findings[0].EvidenceRelation != model.RelationPartial {
		t.Fatalf("relation = %q, want partial for non-overlapping windows", findings[0].EvidenceRelation)
	}
}

func TestMemoryRuleOutputIsDeterministic(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	input := memoryPair(now, "8", "8589934592", "unknown", "unknown")
	engine := fixedEngine(now.Add(time.Second))
	first, err := engine.Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.Evaluate(input)
	if err != nil {
		t.Fatal(err)
	}
	if first[0].ID != second[0].ID || first[0].Summary != second[0].Summary {
		t.Fatalf("evaluation is not deterministic: first=%+v second=%+v", first[0], second[0])
	}
}

func TestMemoryRuleChoosesLatestObservationPerSource(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	older := memoryObservation("obs-phonebox-old", model.ProductPhoneBox, "memory.used", "GiB", "40", "phonebox.mem", now)
	newer := memoryObservation("obs-phonebox-new", model.ProductPhoneBox, "memory.used", "GiB", "8", "phonebox.mem", now.Add(20*time.Second))
	soptraz := memoryObservation("obs-soptraz", model.ProductSOPTRAZ, "system.memory.used_bytes", "bytes", "8589934592", "soptraz.mem", now.Add(20*time.Second))
	findings, err := fixedEngine(now.Add(21*time.Second)).Evaluate([]model.Observation{older, newer, soptraz})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings[0].ObservationIDs) != 2 || findings[0].ObservationIDs[0] == older.ID || findings[0].EvidenceRelation != model.RelationCorroborated {
		t.Fatalf("did not select latest source observation: %+v", findings[0])
	}
}
