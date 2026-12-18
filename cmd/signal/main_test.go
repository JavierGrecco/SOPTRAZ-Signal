package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportPCCheckCommandEmitsFilteredObservations(t *testing.T) {
	report := `{
		"schema_version":"1.4.0",
		"generated_at":"2026-12-18T10:00:00Z",
		"status":"attention",
		"summary":"PRIVATE_SUMMARY_TEXT",
		"host":{"os":"windows","platform":"Windows","architecture":"amd64","cpu_model":"PRIVATE_CPU_MODEL"},
		"memory":{"available":true,"used_percent":75},
		"volumes":[{"mount_point":"C:\\Users\\Private","total_bytes":1000,"free_bytes":10}],
		"processes":{"total":10,"inspected":10,"returned":10},
		"services":{"inspected":5,"returned":1},
		"device_errors":{"returned":1,"issues":[{"name":"PRIVATE_DEVICE"}]},
		"event_logs":{"collection_status":"ok","inspected_count":5,"returned_count":1,"recent":[{"message":"PRIVATE_EVENT"}]},
		"collections":{"system":"ok","processes":"ok","services":"ok","device_errors":"unsupported","event_logs":"unsupported"},
		"findings":[{"severity":"warning"}],
		"mutations_applied":false,
		"active_network_tests":false
	}`
	path := filepath.Join(t.TempDir(), "pc-check.json")
	if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"import-pc-check", path, "device-01"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"diagnostic.status"`) {
		t.Fatalf("expected JSON observations, got %s", stdout.String())
	}
	if strings.Contains(stdout.String(), "PRIVATE_") || strings.Contains(stdout.String(), "\"summary\"") {
		t.Fatalf("unexpected raw report fields leaked: %s", stdout.String())
	}
}

func TestImportPCCheckCommandRejectsBadArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"import-pc-check"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}

func TestValidateObservationCommandReadsStdin(t *testing.T) {
	payload := `{
		"schemaVersion":"signal.observation.v1",
		"id":"obs-cli-test",
		"asset":{"deviceId":"device-01","platform":"windows","architecture":"amd64"},
		"producer":{"product":"soptraz","component":"test","version":"1","adapterId":"test","adapterVersion":"1","collectorFamily":"test","measurementPath":"stdin","independenceGroup":"unknown"},
		"metric":{"name":"test.metric","value":1,"unit":"count","scope":"host","availability":"available"},
		"observedAt":"2026-12-18T10:00:00Z",
		"collectedAt":"2026-12-18T10:00:01Z",
		"sampleCount":1,
		"coverage":"complete"
	}`
	oldStdin := os.Stdin
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := write.WriteString(payload); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdin = read
	defer func() {
		os.Stdin = oldStdin
		_ = read.Close()
	}()

	var stdout, stderr bytes.Buffer
	code := run([]string{"validate-observation", "-"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "obs-cli-test") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}
}

func TestWatchPhoneBoxRequiresDeviceID(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"watch-phonebox", "--once"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("run() = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "requires --device-id") {
		t.Fatalf("expected required device ID message, got %s", stderr.String())
	}
}

func TestWatchPhoneBoxRejectsIntervalsBelowMinimum(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"watch-phonebox", "--device-id", "device-01", "--interval", "2s"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("run() = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "between 5s and 1h0m0s") {
		t.Fatalf("expected minimum interval message, got %s", stderr.String())
	}
}


func TestCorrelateCommandEmitsValidatedSingleSourceFinding(t *testing.T) {
	input := `[
		{
			"schemaVersion":"signal.observation.v1",
			"id":"obs-cli-phonebox",
			"asset":{"deviceId":"device-01","platform":"linux","architecture":"amd64"},
			"producer":{"product":"phonebox","component":"agent","version":"0.11.7","adapterId":"phonebox-local-state","adapterVersion":"0.1.0","collectorFamily":"phonebox.system-monitor","measurementPath":"GET /api/state pc.ramUsedGb","independenceGroup":"unknown"},
			"metric":{"name":"memory.used","value":8,"unit":"GiB","scope":"host","availability":"available"},
			"observedAt":"2026-12-18T10:00:00Z",
			"collectedAt":"2026-12-18T10:00:01Z",
			"sampleCount":1,
			"coverage":"partial"
		}
	]`
	path := filepath.Join(t.TempDir(), "observations.json")
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"correlate", "--now", "2026-12-18T10:00:02Z", path}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"evidenceRelation": "single-source"`) ||
		!strings.Contains(stdout.String(), "obs-cli-phonebox") {
		t.Fatalf("expected provenance-aware single-source finding, got %s", stdout.String())
	}
}

func TestCorrelateCommandRejectsUnknownFieldsAndTrailingJSON(t *testing.T) {
	input := `[{"schemaVersion":"signal.observation.v1","unexpected":"field"}]`
	path := filepath.Join(t.TempDir(), "bad-observations.json")
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"correlate", path}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "unknown field") {
		t.Fatalf("run() = %d, stderr = %s; want strict unknown-field rejection", code, stderr.String())
	}
}
