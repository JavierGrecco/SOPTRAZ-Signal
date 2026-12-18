package soptraz

import (
	"strings"
	"testing"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const validPCCheck = `{
  "schema_version": "1.4.0",
  "generated_at": "2026-12-18T10:00:00Z",
  "status": "attention",
  "summary": "DO_NOT_IMPORT_FREE_TEXT",
  "host": {
    "os": "windows",
    "platform": "Windows 11",
    "architecture": "amd64",
    "cpu_model": "DO_NOT_IMPORT_CPU_MODEL"
  },
  "memory": {
    "available": true,
    "total_bytes": 17179869184,
    "available_bytes": 4294967296,
    "used_bytes": 12884901888,
    "used_percent": 75.0
  },
  "volumes": [{"mount_point": "C:\\Users\\Private", "total_bytes": 1000, "free_bytes": 100}],
  "processes": {"total": 120, "inspected": 120, "returned": 10, "limit": 10, "truncated": true},
  "services": {"inspected": 40, "returned": 2, "limit": 20, "truncated": false},
  "device_errors": {
    "inspected": 8, "returned": 1, "limit": 5, "truncated": false,
    "issues": [{"name": "PRIVATE_DEVICE_NAME", "problem_code": 10, "problem_name": "PRIVATE_TEXT"}]
  },
  "event_logs": {
    "collection_status": "ok",
    "window_hours": 24,
    "inspected_count": 800,
    "returned_count": 5,
    "truncated": false,
    "recent": [{"message": "PRIVATE_EVENT_TEXT"}]
  },
  "collections": {
    "system": "ok",
    "processes": "ok",
    "services": "partial",
    "device_errors": "ok",
    "event_logs": "ok"
  },
  "findings": [
    {"severity": "warning", "title": "DO_NOT_IMPORT_TITLE", "evidence": "DO_NOT_IMPORT_EVIDENCE"},
    {"severity": "critical"}
  ],
  "mutations_applied": false,
  "active_network_tests": false
}`

func TestImportPCCheckMapsOnlyApprovedScalarEvidence(t *testing.T) {
	observations, err := ImportPCCheck(strings.NewReader(validPCCheck), "opaque-device-01")
	if err != nil {
		t.Fatalf("ImportPCCheck() error = %v", err)
	}
	if len(observations) != 16 {
		t.Fatalf("observations = %d, want 16", len(observations))
	}

	var memoryPercent, serviceCount, eventCount, criticalCount, statusFound bool
	for _, observation := range observations {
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
			memoryPercent = string(observation.Metric.Value) == "75"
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
	if !memoryPercent || !serviceCount || !eventCount || !criticalCount || !statusFound {
		t.Fatalf("missing or incorrect mapped observations: memory=%v service=%v events=%v critical=%v status=%v",
			memoryPercent, serviceCount, eventCount, criticalCount, statusFound)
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
	withoutNetworkFlag := strings.Replace(validPCCheck, `  "active_network_tests": false`, "", 1)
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
