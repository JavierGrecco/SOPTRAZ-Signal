package model

import (
	"strings"
	"testing"
	"time"
)

func validObservation() Observation {
	return Observation{
		SchemaVersion: ObservationSchemaV1,
		ID:            "obs-test-1",
		Asset:         AssetRef{DeviceID: "device-test", Platform: "windows", Architecture: "amd64"},
		Producer: ProducerRef{
			Product: ProductPhoneBox, Component: "agent", Version: "unknown",
			AdapterID: "phonebox-local-state", AdapterVersion: "0.1.0",
			CollectorFamily:   "phonebox.system-monitor",
			MeasurementPath:   "GET /api/state -> pc (loopback)",
			IndependenceGroup: "phonebox.system-monitor",
		},
		Metric: Metric{
			Name: "cpu.utilization", Value: []byte("34.7"), Unit: "percent",
			Scope: ScopeHost, Availability: AvailabilityAvailable,
		},
		ObservedAt:  time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC),
		CollectedAt: time.Date(2026, 12, 18, 10, 0, 0, 120000000, time.UTC),
		SampleCount: 1,
		Coverage:    CoveragePartial,
		Limitations: []string{"test fixture; not a live measurement"},
	}
}

func TestValidObservation(t *testing.T) {
	if err := validObservation().Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestAvailableMetricRequiresNonNullValue(t *testing.T) {
	observation := validObservation()
	observation.Metric.Value = []byte("null")
	if err := observation.Validate(); err == nil {
		t.Fatal("expected available metric with null value to be rejected")
	}
}

func TestUnknownMetricUsesExplicitNull(t *testing.T) {
	observation := validObservation()
	observation.Metric.Availability = AvailabilityUnknown
	observation.Metric.Value = []byte("null")
	if err := observation.Validate(); err != nil {
		t.Fatalf("unknown metric with explicit null should be valid: %v", err)
	}
}

func TestUnknownMetricStillRequiresValueField(t *testing.T) {
	observation := validObservation()
	observation.Metric.Availability = AvailabilityUnknown
	observation.Metric.Value = nil
	if err := observation.Validate(); err == nil {
		t.Fatal("expected missing value field to be rejected")
	}
}

func TestRejectsComplexMetricValue(t *testing.T) {
	observation := validObservation()
	observation.Metric.Value = []byte(`{"raw":1}`)
	if err := observation.Validate(); err == nil {
		t.Fatal("expected object metric value to be rejected")
	}
}

func TestNonHostMetricRequiresScopeID(t *testing.T) {
	observation := validObservation()
	observation.Metric.Scope = ScopeProcess
	if err := observation.Validate(); err == nil {
		t.Fatal("expected missing scopeId to be rejected")
	}
}

func TestDecodeRejectsUnknownFields(t *testing.T) {
	payload := `{"schemaVersion":"signal.observation.v1","unexpected":true}`
	if _, err := DecodeObservation(strings.NewReader(payload)); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}
}

func TestDecodeRejectsMultipleValues(t *testing.T) {
	payload := `{"schemaVersion":"signal.observation.v1"} {}`
	if _, err := DecodeObservation(strings.NewReader(payload)); err == nil {
		t.Fatal("expected trailing JSON value to be rejected")
	}
}
