package soptraz

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const telemetryV1Fixture = `{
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
  "scope_note": "Read-only host snapshot. Identity is supplied by the importer."
}`

func TestImportTelemetrySnapshotMapsV1MetricsToObservations(t *testing.T) {
	observations, err := ImportTelemetrySnapshot(strings.NewReader(telemetryV1Fixture), "opaque-device-01", "linux", "amd64")
	if err != nil {
		t.Fatalf("ImportTelemetrySnapshot() error = %v", err)
	}
	if len(observations) != len(telemetryMetricDefinitions) {
		t.Fatalf("observations = %d, want %d", len(observations), len(telemetryMetricDefinitions))
	}

	seenIDs := make(map[string]bool, len(observations))
	seenMetrics := make(map[string]bool, len(observations))
	for _, observation := range observations {
		if err := observation.Validate(); err != nil {
			t.Fatalf("imported observation is invalid: %v", err)
		}
		if seenIDs[observation.ID] {
			t.Fatalf("duplicate observation ID %q", observation.ID)
		}
		seenIDs[observation.ID] = true
		if seenMetrics[observation.Metric.Name] {
			t.Fatalf("duplicate metric %q", observation.Metric.Name)
		}
		seenMetrics[observation.Metric.Name] = true
		if observation.Asset.DeviceID != "opaque-device-01" || observation.Asset.Platform != "linux" || observation.Asset.Architecture != "amd64" {
			t.Fatalf("asset identity was not taken from explicit importer arguments: %+v", observation.Asset)
		}
		if observation.Producer.Product != model.ProductSOPTRAZ ||
			observation.Producer.AdapterID != "soptraz-telemetry-json" ||
			observation.Producer.IndependenceGroup != "unknown" {
			t.Fatalf("unexpected producer provenance: %+v", observation.Producer)
		}
		if observation.Coverage != model.CoverageComplete || observation.Metric.Availability != model.AvailabilityAvailable {
			t.Fatalf("unexpected complete snapshot coverage: coverage=%s availability=%s", observation.Coverage, observation.Metric.Availability)
		}
		if observation.ObservedAt.Format(time.RFC3339) != "2026-12-19T12:00:00Z" || observation.CollectedAt.IsZero() {
			t.Fatalf("timestamps were not preserved/populated: observed=%s collected=%s", observation.ObservedAt, observation.CollectedAt)
		}
		if len(observation.Limitations) < 3 {
			t.Fatalf("expected explicit telemetry limitations, got %v", observation.Limitations)
		}
	}
	if string(findTelemetryValue(t, observations, "system.memory.used_percent")) != "60.5" {
		t.Fatalf("memory percentage was not preserved")
	}
}

func TestImportTelemetrySnapshotPreservesUnavailableAndUnsupportedAsNull(t *testing.T) {
	input := strings.Replace(
		telemetryV1Fixture,
		`"name":"system.cpu.physical_cores","value":4,"unit":"cores","availability":"available"`,
		`"name":"system.cpu.physical_cores","value":null,"unit":"cores","availability":"unavailable"`,
		1,
	)
	input = strings.Replace(
		input,
		`"name":"system.process.count","value":120,"unit":"count","availability":"available"`,
		`"name":"system.process.count","value":null,"unit":"count","availability":"unsupported"`,
		1,
	)
	input = strings.Replace(
		input,
		`"name":"system.uptime_seconds","value":9000,"unit":"seconds","availability":"available"`,
		`"name":"system.uptime_seconds","value":null,"unit":"seconds","availability":"unsupported"`,
		1,
	)
	input = strings.Replace(input, `"collection_status": "ok"`, `"collection_status": "partial"`, 1)

	observations, err := ImportTelemetrySnapshot(strings.NewReader(input), "device-02", "windows", "amd64")
	if err != nil {
		t.Fatalf("ImportTelemetrySnapshot() error = %v", err)
	}
	for _, observation := range observations {
		switch observation.Metric.Name {
		case "system.cpu.physical_cores":
			if observation.Metric.Availability != model.AvailabilityUnavailable || string(observation.Metric.Value) != "null" {
				t.Fatalf("unavailable metric was not retained as null: %+v", observation.Metric)
			}
			if observation.Coverage != model.CoveragePartial {
				t.Fatalf("coverage = %s, want partial", observation.Coverage)
			}
		case "system.process.count", "system.uptime_seconds":
			if observation.Metric.Availability != model.AvailabilityUnsupported || string(observation.Metric.Value) != "null" {
				t.Fatalf("platform-unsupported metric was not retained as null: %+v", observation.Metric)
			}
		}
	}
}

func TestImportTelemetrySnapshotEnforcesLinuxOnlyMetricAvailability(t *testing.T) {
	nonLinuxFixture := strings.Replace(
		telemetryV1Fixture,
		`"name":"system.process.count","value":120,"unit":"count","availability":"available"`,
		`"name":"system.process.count","value":null,"unit":"count","availability":"unsupported"`,
		1,
	)
	nonLinuxFixture = strings.Replace(
		nonLinuxFixture,
		`"name":"system.uptime_seconds","value":9000,"unit":"seconds","availability":"available"`,
		`"name":"system.uptime_seconds","value":null,"unit":"seconds","availability":"unsupported"`,
		1,
	)
	nonLinuxFixture = strings.Replace(nonLinuxFixture, `"collection_status": "ok"`, `"collection_status": "partial"`, 1)

	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform+" accepts source unsupported metrics", func(t *testing.T) {
			if _, err := ImportTelemetrySnapshot(strings.NewReader(nonLinuxFixture), "device-platform", platform, "amd64"); err != nil {
				t.Fatalf("non-Linux exporter output rejected: %v", err)
			}
		})
	}

	if _, err := ImportTelemetrySnapshot(strings.NewReader(nonLinuxFixture), "device-platform", "linux", "amd64"); err == nil {
		t.Fatal("Linux import accepted unsupported process-count and uptime metrics")
	}
	if _, err := ImportTelemetrySnapshot(strings.NewReader(telemetryV1Fixture), "device-platform", "windows", "amd64"); err == nil {
		t.Fatal("Windows import accepted Linux-only metrics as available")
	}
	if _, err := ImportTelemetrySnapshot(strings.NewReader(telemetryV1Fixture), "device-platform", "darwin", "arm64"); err == nil {
		t.Fatal("macOS import accepted Linux-only metrics as available")
	}
}

func TestImportTelemetrySnapshotRejectsInvalidContracts(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "unknown schema", input: strings.Replace(telemetryV1Fixture, TelemetrySchemaV1, "soptraz.telemetry.v2", 1)},
		{name: "mutations applied", input: strings.Replace(telemetryV1Fixture, `"mutations_applied": false`, `"mutations_applied": true`, 1)},
		{name: "missing mutation declaration", input: strings.Replace(telemetryV1Fixture, `  "mutations_applied": false,`, "", 1)},
		{name: "unknown host identity field", input: strings.Replace(telemetryV1Fixture, `  "mutations_applied": false,`, `  "hostname": "private-host",
  "mutations_applied": false,`, 1)},
		{name: "wrong unit", input: strings.Replace(telemetryV1Fixture, `"unit":"cores"`, `"unit":"count"`, 1)},
		{name: "wrong scope", input: strings.Replace(telemetryV1Fixture, `"scope":"host"`, `"scope":"process"`, 1)},
		{name: "available null", input: strings.Replace(telemetryV1Fixture, `"name":"system.cpu.logical_cores","value":8`, `"name":"system.cpu.logical_cores","value":null`, 1)},
		{name: "negative counter", input: strings.Replace(telemetryV1Fixture, `"name":"system.cpu.logical_cores","value":8`, `"name":"system.cpu.logical_cores","value":-8`, 1)},
		{name: "fractional counter", input: strings.Replace(telemetryV1Fixture, `"name":"system.cpu.logical_cores","value":8`, `"name":"system.cpu.logical_cores","value":8.5`, 1)},
		{name: "percentage out of range", input: strings.Replace(telemetryV1Fixture, `"value":60.5,"unit":"percent"`, `"value":120.5,"unit":"percent"`, 1)},
		{name: "status mismatch", input: strings.Replace(telemetryV1Fixture, `"collection_status": "ok"`, `"collection_status": "partial"`, 1)},
		{name: "missing metric", input: strings.Replace(telemetryV1Fixture, ",\n    {\"name\":\"system.uptime_seconds\",\"value\":9000,\"unit\":\"seconds\",\"availability\":\"available\",\"scope\":\"host\",\"observed_at\":\"2026-12-19T12:00:00Z\"}", "", 1)},
		{name: "non UTC timestamp", input: strings.Replace(telemetryV1Fixture, "2026-12-19T12:00:00Z", "2026-12-19T13:00:00+01:00", 1)},
		{name: "trailing JSON", input: telemetryV1Fixture + ` {}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ImportTelemetrySnapshot(strings.NewReader(test.input), "device-03", "darwin", "arm64"); err == nil {
				t.Fatal("expected invalid telemetry contract to be rejected")
			}
		})
	}
}

func TestImportTelemetrySnapshotRequiresExplicitAssetMetadata(t *testing.T) {
	tests := []struct {
		deviceID     string
		platform     string
		architecture string
	}{
		{deviceID: "", platform: "linux", architecture: "amd64"},
		{deviceID: "device", platform: "", architecture: "amd64"},
		{deviceID: "device", platform: "linux", architecture: ""},
		{deviceID: "device", platform: "android", architecture: "arm64"},
		{deviceID: "device", platform: "linux", architecture: "arm/64"},
	}
	for _, test := range tests {
		if _, err := ImportTelemetrySnapshot(strings.NewReader(telemetryV1Fixture), test.deviceID, test.platform, test.architecture); err == nil {
			t.Errorf("accepted invalid asset metadata: %+v", test)
		}
	}
}

func TestImportTelemetrySnapshotRejectsOversizedInput(t *testing.T) {
	input := strings.NewReader(strings.Repeat(" ", MaxTelemetrySnapshotBytes+1))
	if _, err := ImportTelemetrySnapshot(input, "device-04", "linux", "amd64"); err == nil {
		t.Fatal("expected oversized snapshot to be rejected")
	}
}

func TestImportTelemetryNDJSONImportsEachBoundedSnapshot(t *testing.T) {
	line := strings.Join(strings.Fields(telemetryV1Fixture), " ")
	input := line + "\n" + line + "\n"
	observations, err := ImportTelemetryNDJSON(strings.NewReader(input), "device-05", "linux", "amd64")
	if err != nil {
		t.Fatalf("ImportTelemetryNDJSON() error = %v", err)
	}
	if len(observations) != 2*len(telemetryMetricDefinitions) {
		t.Fatalf("observations = %d, want %d", len(observations), 2*len(telemetryMetricDefinitions))
	}
	for _, observation := range observations {
		if err := observation.Validate(); err != nil {
			t.Fatalf("NDJSON observation is invalid: %v", err)
		}
	}
}

func TestImportTelemetryNDJSONBatchesKeepSnapshotBoundariesAndRejectTimeRegression(t *testing.T) {
	first := strings.Join(strings.Fields(telemetryV1Fixture), " ")
	second := strings.ReplaceAll(first, "2026-12-19T12:00:00Z", "2026-12-19T12:00:10Z")
	second = strings.Replace(second, `"value":60.5,"unit":"percent"`, `"value":70.5,"unit":"percent"`, 1)

	batches, err := ImportTelemetryNDJSONBatches(strings.NewReader(first+"\n"+second+"\n"), "device-batches", "linux", "amd64")
	if err != nil {
		t.Fatalf("ImportTelemetryNDJSONBatches() error = %v", err)
	}
	if len(batches) != 2 {
		t.Fatalf("snapshot batches = %d, want 2", len(batches))
	}
	for index, batch := range batches {
		if len(batch) != TelemetryV1MetricCount {
			t.Fatalf("batch %d observations = %d, want %d", index, len(batch), TelemetryV1MetricCount)
		}
		for _, observation := range batch {
			if err := observation.Validate(); err != nil {
				t.Fatalf("batch %d observation is invalid: %v", index, err)
			}
		}
	}
	if got := string(findTelemetryValue(t, batches[1], "system.memory.used_percent")); got != "70.5" {
		t.Fatalf("latest memory percentage = %s, want 70.5", got)
	}

	regressed := strings.ReplaceAll(second, "2026-12-19T12:00:10Z", "2026-12-19T11:59:59Z")
	if _, err := ImportTelemetryNDJSONBatches(strings.NewReader(second+"\n"+regressed+"\n"), "device-batches", "linux", "amd64"); err == nil {
		t.Fatal("expected generated_at regression to be rejected")
	}
}

func TestImportTelemetryNDJSONRejectsBlankLongAndExcessiveStreams(t *testing.T) {
	if _, err := ImportTelemetryNDJSON(strings.NewReader(strings.Join(strings.Fields(telemetryV1Fixture), " ")+"\n\n"), "device-06", "linux", "amd64"); err == nil {
		t.Fatal("expected blank NDJSON record to be rejected")
	}
	longRecord := strings.Repeat("x", MaxTelemetrySnapshotBytes+1)
	if _, err := ImportTelemetryNDJSON(strings.NewReader(longRecord), "device-06", "linux", "amd64"); err == nil {
		t.Fatal("expected oversized NDJSON record to be rejected")
	}

	var records strings.Builder
	for i := 0; i <= MaxTelemetryNDJSONRecords; i++ {
		records.WriteString(strings.Join(strings.Fields(telemetryV1Fixture), " "))
		records.WriteByte('\n')
	}
	if _, err := ImportTelemetryNDJSON(strings.NewReader(records.String()), "device-06", "linux", "amd64"); err == nil {
		t.Fatal("expected excessive NDJSON record count to be rejected")
	}
}

func TestForEachTelemetryNDJSONSnapshotStreamsValidatedBatches(t *testing.T) {
	first := strings.Join(strings.Fields(telemetryV1Fixture), " ")
	second := strings.ReplaceAll(first, "2026-12-19T12:00:00Z", "2026-12-19T12:00:10Z")
	second = strings.Replace(second, `"value":60.5,"unit":"percent"`, `"value":70.5,"unit":"percent"`, 1)

	var received [][]model.Observation
	err := ForEachTelemetryNDJSONSnapshot(strings.NewReader(first+"\n"+second+"\n"), "stream-device", "linux", "amd64", func(batch []model.Observation) error {
		for _, observation := range batch {
			if err := observation.Validate(); err != nil {
				t.Fatalf("streamed observation is invalid: %v", err)
			}
		}
		received = append(received, batch)
		return nil
	})
	if err != nil {
		t.Fatalf("ForEachTelemetryNDJSONSnapshot() error = %v", err)
	}
	if len(received) != 2 {
		t.Fatalf("received %d snapshots, want 2", len(received))
	}
	for index, batch := range received {
		if len(batch) != TelemetryV1MetricCount {
			t.Fatalf("snapshot %d metrics = %d, want %d", index, len(batch), TelemetryV1MetricCount)
		}
	}
	if got := string(findTelemetryValue(t, received[1], "system.memory.used_percent")); got != "70.5" {
		t.Fatalf("second streamed snapshot memory percentage = %s, want 70.5", got)
	}
}

func TestForEachTelemetryNDJSONSnapshotRejectsInvalidStreamAndStopsCallback(t *testing.T) {
	line := strings.Join(strings.Fields(telemetryV1Fixture), " ")
	tests := []struct {
		name  string
		input string
	}{
		{name: "empty stream", input: ""},
		{name: "blank record", input: line + "\n\n"},
		{name: "oversized record", input: strings.Repeat("x", MaxTelemetrySnapshotBytes+1)},
		{name: "timestamp regression", input: line + "\n" + strings.ReplaceAll(line, "2026-12-19T12:00:00Z", "2026-12-19T11:59:59Z")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			err := ForEachTelemetryNDJSONSnapshot(strings.NewReader(test.input), "stream-device", "linux", "amd64", func([]model.Observation) error {
				calls++
				return nil
			})
			if err == nil {
				t.Fatal("expected invalid stream to be rejected")
			}
		})
	}

	calls := 0
	err := ForEachTelemetryNDJSONSnapshot(strings.NewReader(line+"\n"+line+"\n"), "stream-device", "linux", "amd64", func([]model.Observation) error {
		calls++
		return fmt.Errorf("stop after first record")
	})
	if err == nil || calls != 1 {
		t.Fatalf("callback failure should stop immediately: err=%v calls=%d", err, calls)
	}
}

func findTelemetryValue(t *testing.T, observations []model.Observation, name string) []byte {
	t.Helper()
	for _, observation := range observations {
		if observation.Metric.Name == name {
			return observation.Metric.Value
		}
	}
	t.Fatalf("metric %q not found", name)
	return nil
}

func ExampleImportTelemetrySnapshot() {
	observations, err := ImportTelemetrySnapshot(strings.NewReader(telemetryV1Fixture), "opaque-device", "linux", "amd64")
	fmt.Println(len(observations), err == nil)
	// Output: 11 true
}
