package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const cliTelemetrySnapshot = `{
  "schema_version": "soptraz.telemetry.v1",
  "generated_at": "2026-12-19T12:00:00Z",
  "collection_status": "ok",
  "metrics": [
    {"name":"system.cpu.logical_cores","value":8,"unit":"cores","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.cpu.physical_cores","value":4,"unit":"cores","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.memory.available_bytes","value":400,"unit":"bytes","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.memory.total_bytes","value":1000,"unit":"bytes","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.memory.used_bytes","value":600,"unit":"bytes","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.memory.used_percent","value":60.5,"unit":"percent","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.process.count","value":120,"unit":"count","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.swap.total_bytes","value":500,"unit":"bytes","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.swap.used_bytes","value":50,"unit":"bytes","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.swap.used_percent","value":10.0,"unit":"percent","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"},
    {"name":"system.uptime_seconds","value":9000,"unit":"seconds","availability":"available","scope":"host","observed_at":"2026-12-19T12:00:00Z"}
  ],
  "mutations_applied": false,
  "scope_note": "Read-only snapshot. Device identity is assigned explicitly by the importer."
}`

func TestImportSOPTRAZTelemetryCommandEmitsValidatedObservations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.json")
	if err := os.WriteFile(path, []byte(cliTelemetrySnapshot), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	code := run([]string{"import-soptraz-telemetry", path, "device-cli-01", "linux", "amd64"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	var observations []model.Observation
	if err := json.Unmarshal([]byte(stdout.String()), &observations); err != nil {
		t.Fatalf("decode observations: %v", err)
	}
	if len(observations) != 11 {
		t.Fatalf("observations = %d, want 11", len(observations))
	}
	for _, observation := range observations {
		if err := observation.Validate(); err != nil {
			t.Fatalf("invalid imported observation: %v", err)
		}
		if observation.Asset.DeviceID != "device-cli-01" || observation.Asset.Platform != "linux" || observation.Asset.Architecture != "amd64" {
			t.Fatalf("unexpected explicit asset metadata: %+v", observation.Asset)
		}
	}
	if strings.Contains(stdout.String(), "scope_note") || strings.Contains(stdout.String(), "hostname") {
		t.Fatalf("source envelope details leaked into output: %s", stdout.String())
	}
}

func TestImportSOPTRAZTelemetryCommandReadsNDJSON(t *testing.T) {
	line := strings.Join(strings.Fields(cliTelemetrySnapshot), " ")
	path := filepath.Join(t.TempDir(), "telemetry.ndjson")
	if err := os.WriteFile(path, []byte(line+"\n"+line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	code := run([]string{"import-soptraz-telemetry", "--ndjson", path, "device-cli-02", "windows", "amd64"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	var observations []model.Observation
	if err := json.Unmarshal([]byte(stdout.String()), &observations); err != nil {
		t.Fatalf("decode NDJSON observations: %v", err)
	}
	if len(observations) != 22 {
		t.Fatalf("observations = %d, want 22", len(observations))
	}
	for _, observation := range observations {
		if err := observation.Validate(); err != nil {
			t.Fatalf("invalid NDJSON observation: %v", err)
		}
		if observation.Asset.Platform != "windows" {
			t.Fatalf("platform = %q, want windows", observation.Asset.Platform)
		}
	}
}

func TestImportSOPTRAZTelemetryCommandRequiresAllArguments(t *testing.T) {
	var stdout, stderr strings.Builder
	if code := run([]string{"import-soptraz-telemetry", "telemetry.json", "device-01"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run() = %d, want 2; stderr = %s", code, stderr.String())
	}
}
