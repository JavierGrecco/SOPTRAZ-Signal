package soptraz

import (
	_ "embed"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

// Synthetic fixture based on the published SOPTRAZ pc-check v1.4.0 JSON shape.
// It deliberately contains fake private markers to prove the importer drops raw details.

//go:embed testdata/pc-check-v1.4.0.synthetic.json
var validPCCheck string

func TestImportPCCheckMapsOnlyApprovedScalarEvidence(t *testing.T) {
	observations, err := ImportPCCheck(strings.NewReader(validPCCheck), "opaque-device-01")
	if err != nil {
		t.Fatalf("ImportPCCheck() error = %v", err)
	}
	if len(observations) != 16 {
		t.Fatalf("observations = %d, want 16", len(observations))
	}

	var memoryPercent, memoryUsedBytes, memoryTimestamp, serviceCount, eventCount, criticalCount, statusFound bool
	for _, observation := range observations {
		if err := observation.Validate(); err != nil {
			t.Fatalf("imported observation is invalid: %v", err)
		}
		if observation.Producer.Product != model.ProductSOPTRAZ {
			t.Fatalf("Product = %q, want soptraz", observation.Producer.Product)
		}
		if observation.Producer.IndependenceGroup != "unknown" {
			t.Fatalf("IndependenceGroup = %q, want unknown", observation.Producer.IndependenceGroup)
		}
		if observation.Asset.DeviceID != "opaque-device-01" || observation.Asset.Platform != "windows" {
			t.Fatalf("unexpected asset mapping: %+v", observation.Asset)
		}
		if strings.Contains(observation.Producer.MeasurementPath, "PRIVATE") {
			t.Fatalf("sensitive source content leaked: %+v", observation)
		}
		switch observation.Metric.Name {
		case "system.memory.used_percent":
			memoryPercent = string(observation.Metric.Value) == "75" && observation.Metric.Unit == "percent"
		case "system.memory.used_bytes":
			memoryUsedBytes = string(observation.Metric.Value) == "12884901888" &&
				observation.Metric.Unit == "bytes" &&
				observation.Metric.Availability == model.AvailabilityAvailable &&
				observation.Coverage == model.CoveragePartial &&
				observation.Producer.IndependenceGroup == "unknown"
			memoryTimestamp = observation.ObservedAt.Format(time.RFC3339) == "2026-12-18T10:00:00Z" &&
				strings.Contains(strings.Join(observation.Limitations, " "), "not each module's individual sampling instant")
		case "system.services.returned":
			serviceCount = observation.Metric.Availability == model.AvailabilityPartial && string(observation.Metric.Value) == "2"
		case "system.event_logs.returned":
			eventCount = string(observation.Metric.Value) == "5"
		case "diagnostic.findings.critical":
			criticalCount = string(observation.Metric.Value) == "1"
		case "diagnostic.status":
			statusFound = string(observation.Metric.Value) == "\"attention\""
		}
	}
	if !memoryPercent || !memoryUsedBytes || !memoryTimestamp || !serviceCount || !eventCount || !criticalCount || !statusFound {
		t.Fatalf("missing or incorrect mapped observations: memoryPercent=%v memoryUsedBytes=%v memoryTimestamp=%v service=%v events=%v critical=%v status=%v",
			memoryPercent, memoryUsedBytes, memoryTimestamp, serviceCount, eventCount, criticalCount, statusFound)
	}
}

func TestImportPCCheckRejectsUnknownSchema(t *testing.T) {
	input := strings.Replace(validPCCheck, "\"schema_version\": \"1.4.0\"", "\"schema_version\": \"1.5.0\"", 1)
	if _, err := ImportPCCheck(strings.NewReader(input), "device-1"); err == nil {
		t.Fatal("expected unsupported schema version to be rejected")
	}
}

func TestImportPCCheckRejectsNonReadOnlyReport(t *testing.T) {
	input := strings.Replace(validPCCheck, "\"mutations_applied\": false", "\"mutations_applied\": true", 1)
	if _, err := ImportPCCheck(strings.NewReader(input), "device-1"); err == nil {
		t.Fatal("expected mutating report to be rejected")
	}
}

func TestImportPCCheckPreservesUnavailableMemoryAsUnknown(t *testing.T) {
	input := strings.Replace(validPCCheck, "\"available\": true", "\"available\": false", 1)
	observations, err := ImportPCCheck(strings.NewReader(input), "device-1")
	if err != nil {
		t.Fatalf("ImportPCCheck() error = %v", err)
	}
	encoded, err := json.Marshal(observations)
	if err != nil {
		t.Fatalf("marshal observations: %v", err)
	}
	if strings.Contains(string(encoded), "SYNTHETIC_PRIVATE") {
		t.Fatalf("private fixture marker leaked into observations: %s", encoded)
	}
	for _, observation := range observations {
		if observation.Metric.Name == "system.memory.used_percent" {
			if observation.Metric.Availability != model.AvailabilityUnknown || string(observation.Metric.Value) != "null" {
				t.Fatalf("unavailable memory was not kept unknown: %+v", observation.Metric)
			}
			return
		}
	}
	t.Fatal("system.memory.used_percent observation not found")
}

func TestImportPCCheckRequiresExplicitReadOnlyFlags(t *testing.T) {
	withoutMutationFlag := strings.Replace(validPCCheck, `  "mutations_applied": false,`, "", 1)
	if _, err := ImportPCCheck(strings.NewReader(withoutMutationFlag), "device-1"); err == nil {
		t.Fatal("expected missing mutations_applied flag to be rejected")
	}
	withoutNetworkFlag := strings.Replace(validPCCheck, `  "mutations_applied": false,
  "active_network_tests": false`, `  "mutations_applied": false`, 1)
	if _, err := ImportPCCheck(strings.NewReader(withoutNetworkFlag), "device-1"); err == nil {
		t.Fatal("expected missing active_network_tests flag to be rejected")
	}
}

func TestImportPCCheckRejectsTrailingJSON(t *testing.T) {
	if _, err := ImportPCCheck(strings.NewReader(validPCCheck+` {}`), "device-1"); err == nil {
		t.Fatal("expected trailing JSON to be rejected")
	}
}

func TestImportPCCheckRequiresDeviceID(t *testing.T) {
	if _, err := ImportPCCheck(strings.NewReader(validPCCheck), ""); err == nil {
		t.Fatal("expected missing device ID to be rejected")
	}
}


func TestImportPCCheckPreservesOmittedMemoryUsedBytesAsUnknown(t *testing.T) {
	input := strings.Replace(validPCCheck, `    "used_bytes": 12884901888,
`, "", 1)
	if input == validPCCheck {
		t.Fatal("test fixture did not contain the memory used_bytes field")
	}

	observations, err := ImportPCCheck(strings.NewReader(input), "device-1")
	if err != nil {
		t.Fatalf("ImportPCCheck() error = %v", err)
	}
	for _, observation := range observations {
		if observation.Metric.Name == "system.memory.used_bytes" {
			if observation.Metric.Availability != model.AvailabilityUnknown || string(observation.Metric.Value) != "null" {
				t.Fatalf("omitted memory used_bytes was not kept unknown: %+v", observation.Metric)
			}
			return
		}
	}
	t.Fatal("system.memory.used_bytes observation not found")
}
