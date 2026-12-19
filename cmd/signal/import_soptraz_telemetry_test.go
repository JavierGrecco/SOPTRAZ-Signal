package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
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
	code := run([]string{"import-soptraz-telemetry", "--ndjson", path, "device-cli-02", "linux", "amd64"}, &stdout, &stderr)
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
		if observation.Asset.Platform != "linux" {
			t.Fatalf("platform = %q, want linux", observation.Asset.Platform)
		}
	}
}

func TestImportSOPTRAZTelemetryCommandRequiresAllArguments(t *testing.T) {
	var stdout, stderr strings.Builder
	if code := run([]string{"import-soptraz-telemetry", "telemetry.json", "device-01"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run() = %d, want 2; stderr = %s", code, stderr.String())
	}
}

func TestImportSOPTRAZTelemetryRequiresExplicitRelayCredentialPair(t *testing.T) {
	var stdout, stderr strings.Builder
	code := run([]string{"import-soptraz-telemetry", "--relay-url", "https://relay.example.test", "snapshot.json", "device-01", "linux", "amd64"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--relay-token-file") {
		t.Fatalf("missing Relay credential exit=%d stderr=%s", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"import-soptraz-telemetry", "--relay-token-file", "credential.json", "snapshot.json", "device-01", "linux", "amd64"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "require --relay-url") {
		t.Fatalf("token file without Relay URL exit=%d stderr=%s", code, stderr.String())
	}
}

type telemetryRelayCapture struct {
	mu      sync.Mutex
	batches []relay.NodeBatch
}

func (c *telemetryRelayCapture) snapshot() []relay.NodeBatch {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]relay.NodeBatch(nil), c.batches...)
}

func newTelemetryRelayTestServer(t *testing.T, token string) (*httptest.Server, *telemetryRelayCapture, string) {
	t.Helper()
	capture := &telemetryRelayCapture{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/nodes/device-forward/observations" {
			t.Errorf("Relay path = %q, want /v1/nodes/device-forward/observations", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+token {
			t.Errorf("Authorization = %q, want per-node bearer credential", got)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if got := r.Header.Get("X-PhoneBox-Key"); got != "" {
			t.Errorf("unexpected PhoneBox credential header: %q", got)
		}
		batch, err := relay.DecodeNodeBatch(r.Body)
		if err != nil {
			t.Errorf("decode Node batch: %v", err)
			http.Error(w, "bad batch", http.StatusBadRequest)
			return
		}
		capture.mu.Lock()
		capture.batches = append(capture.batches, batch)
		capture.mu.Unlock()

		_ = json.NewEncoder(w).Encode(struct {
			OK       bool      `json:"ok"`
			DeviceID string    `json:"deviceId"`
			Sequence uint64    `json:"sequence"`
			LastSeen time.Time `json:"lastSeen"`
		}{OK: true, DeviceID: batch.DeviceID, Sequence: batch.Sequence, LastSeen: time.Now().UTC()})
	}))
	t.Cleanup(server.Close)

	caPath := filepath.Join(t.TempDir(), "relay-ca.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caPath, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	return server, capture, caPath
}

func writeTelemetryNodeToken(t *testing.T) (string, string) {
	t.Helper()
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, relay.NodeCredentialBytes))
	path := filepath.Join(t.TempDir(), "node-token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return token, path
}

func TestImportSOPTRAZTelemetryCanExplicitlyForwardSnapshotOverVerifiedHTTPS(t *testing.T) {
	token, tokenPath := writeTelemetryNodeToken(t)
	server, capture, caPath := newTelemetryRelayTestServer(t, token)

	snapshotPath := filepath.Join(t.TempDir(), "telemetry.json")
	observedAt := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Second).Format(time.RFC3339)
	snapshot := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", observedAt)
	if err := os.WriteFile(snapshotPath, []byte(snapshot), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	code := run([]string{
		"import-soptraz-telemetry",
		"--relay-url", server.URL,
		"--relay-token-file", tokenPath,
		"--relay-ca-bundle", caPath,
		snapshotPath, "device-forward", "linux", "amd64",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}

	var observations []model.Observation
	if err := json.Unmarshal([]byte(stdout.String()), &observations); err != nil {
		t.Fatalf("decode local observation output: %v", err)
	}
	if len(observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("local observations = %d, want %d", len(observations), soptraz.TelemetryV1MetricCount)
	}
	batches := capture.snapshot()
	if len(batches) != 1 {
		t.Fatalf("Relay requests = %d, want 1", len(batches))
	}
	if batches[0].DeviceID != "device-forward" || batches[0].Sequence != 1 || len(batches[0].Observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("unexpected Relay batch: %+v", batches[0])
	}
	if !strings.Contains(stderr.String(), "forwarded latest SOPTRAZ telemetry snapshot to Relay") {
		t.Fatalf("missing forwarding confirmation: %s", stderr.String())
	}
}

func TestImportSOPTRAZTelemetryNDJSONForwardsOnlyLatestSnapshot(t *testing.T) {
	token, tokenPath := writeTelemetryNodeToken(t)
	server, capture, caPath := newTelemetryRelayTestServer(t, token)

	firstAt := time.Now().UTC().Add(-20 * time.Second).Truncate(time.Second)
	secondAt := firstAt.Add(10 * time.Second)
	first := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", firstAt.Format(time.RFC3339))
	second := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", secondAt.Format(time.RFC3339))
	second = strings.Replace(second, `"value":60.5,"unit":"percent"`, `"value":70.5,"unit":"percent"`, 1)
	line1 := strings.Join(strings.Fields(first), " ")
	line2 := strings.Join(strings.Fields(second), " ")
	path := filepath.Join(t.TempDir(), "telemetry.ndjson")
	if err := os.WriteFile(path, []byte(line1+"\n"+line2+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	code := run([]string{
		"import-soptraz-telemetry", "--ndjson",
		"--relay-url", server.URL,
		"--relay-token-file", tokenPath,
		"--relay-ca-bundle", caPath,
		path, "device-forward", "linux", "amd64",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}

	var localObservations []model.Observation
	if err := json.Unmarshal([]byte(stdout.String()), &localObservations); err != nil {
		t.Fatalf("decode local observations: %v", err)
	}
	if len(localObservations) != 2*soptraz.TelemetryV1MetricCount {
		t.Fatalf("local NDJSON observations = %d, want %d", len(localObservations), 2*soptraz.TelemetryV1MetricCount)
	}

	batches := capture.snapshot()
	if len(batches) != 1 {
		t.Fatalf("Relay requests = %d, want one latest-state update", len(batches))
	}
	if len(batches[0].Observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("Relay observations = %d, want exactly one complete snapshot", len(batches[0].Observations))
	}
	for _, observation := range batches[0].Observations {
		if observation.Metric.Name == "system.memory.used_percent" && string(observation.Metric.Value) != "70.5" {
			t.Fatalf("Relay received memory percentage %s, want latest value 70.5", observation.Metric.Value)
		}
	}
	if !strings.Contains(stderr.String(), "snapshots_validated=2") {
		t.Fatalf("expected both snapshots to be validated before forwarding: %s", stderr.String())
	}
}

func TestWatchSOPTRAZTelemetryStreamsEverySnapshotWithOneRelaySession(t *testing.T) {
	token, tokenPath := writeTelemetryNodeToken(t)
	server, capture, caPath := newTelemetryRelayTestServer(t, token)

	firstAt := time.Now().UTC().Add(-20 * time.Second).Truncate(time.Second)
	secondAt := firstAt.Add(10 * time.Second)
	first := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", firstAt.Format(time.RFC3339))
	second := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", secondAt.Format(time.RFC3339))
	second = strings.Replace(second, `"value":60.5,"unit":"percent"`, `"value":70.5,"unit":"percent"`, 1)
	input := strings.Join(strings.Fields(first), " ") + "\n" + strings.Join(strings.Fields(second), " ") + "\n"

	var stdout, stderr strings.Builder
	code := runWatchSOPTRAZTelemetry([]string{
		"--relay-url", server.URL,
		"--relay-token-file", tokenPath,
		"--relay-ca-bundle", caPath,
		"device-forward", "linux", "amd64",
	}, strings.NewReader(input), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("runWatchSOPTRAZTelemetry() = %d, stderr=%s", code, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("local stream records = %d, want two JSON-array records: %s", len(lines), stdout.String())
	}
	var localBatches [][]model.Observation
	for _, line := range lines {
		var batch []model.Observation
		if err := json.Unmarshal([]byte(line), &batch); err != nil {
			t.Fatalf("decode local streaming batch: %v", err)
		}
		if len(batch) != soptraz.TelemetryV1MetricCount {
			t.Fatalf("local batch metrics = %d, want %d", len(batch), soptraz.TelemetryV1MetricCount)
		}
		localBatches = append(localBatches, batch)
	}

	relayBatches := capture.snapshot()
	if len(relayBatches) != 2 {
		t.Fatalf("Relay requests = %d, want one request per source snapshot", len(relayBatches))
	}
	for index, batch := range relayBatches {
		if batch.DeviceID != "device-forward" || batch.Sequence != uint64(index+1) || len(batch.Observations) != soptraz.TelemetryV1MetricCount {
			t.Fatalf("Relay batch %d is not a complete ordered sample: %+v", index, batch)
		}
	}
	for _, observation := range relayBatches[1].Observations {
		if observation.Metric.Name == "system.memory.used_percent" && string(observation.Metric.Value) != "70.5" {
			t.Fatalf("second Relay snapshot memory percentage = %s, want 70.5", observation.Metric.Value)
		}
	}
	if !strings.Contains(stderr.String(), "snapshots_forwarded=2") {
		t.Fatalf("missing stream completion summary: %s", stderr.String())
	}
}

func TestWatchSOPTRAZTelemetryCanStreamLocallyWithoutNetwork(t *testing.T) {
	line := strings.Join(strings.Fields(cliTelemetrySnapshot), " ")
	var stdout, stderr strings.Builder
	code := runWatchSOPTRAZTelemetry([]string{"device-local-stream", "linux", "amd64"}, strings.NewReader(line+"\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("local watch exit=%d stderr=%s", code, stderr.String())
	}
	var observations []model.Observation
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &observations); err != nil {
		t.Fatalf("decode local streaming output: %v", err)
	}
	if len(observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("local streaming metrics=%d, want %d", len(observations), soptraz.TelemetryV1MetricCount)
	}
	if !strings.Contains(stderr.String(), "snapshots_forwarded=0") {
		t.Fatalf("local-only stream should report no forwarding: %s", stderr.String())
	}
}

func TestWatchSOPTRAZTelemetryKeepsStaleSnapshotLocalAndDoesNotForward(t *testing.T) {
	token, tokenPath := writeTelemetryNodeToken(t)
	server, capture, caPath := newTelemetryRelayTestServer(t, token)

	staleAt := time.Now().UTC().Add(-relay.NodeBatchMaxAge - time.Minute).Truncate(time.Second).Format(time.RFC3339)
	stale := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", staleAt)
	line := strings.Join(strings.Fields(stale), " ")

	var stdout, stderr strings.Builder
	code := runWatchSOPTRAZTelemetry([]string{
		"--relay-url", server.URL,
		"--relay-token-file", tokenPath,
		"--relay-ca-bundle", caPath,
		"device-forward", "linux", "amd64",
	}, strings.NewReader(line+"\n"), &stdout, &stderr)
	if code != 1 {
		t.Fatalf("stale stream exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	var observations []model.Observation
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &observations); err != nil {
		t.Fatalf("stale local observations should still be emitted: %v", err)
	}
	if len(observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("stale local observations=%d, want %d", len(observations), soptraz.TelemetryV1MetricCount)
	}
	if batches := capture.snapshot(); len(batches) != 0 {
		t.Fatalf("stale snapshot must not be forwarded, got %d Relay requests", len(batches))
	}
	if !strings.Contains(stderr.String(), "Relay forwarding skipped") {
		t.Fatalf("missing stale-forwarding explanation: %s", stderr.String())
	}
}

func TestWatchSOPTRAZTelemetryRequiresPerDeviceCredentialForRelay(t *testing.T) {
	var stdout, stderr strings.Builder
	code := runWatchSOPTRAZTelemetry(
		[]string{"--relay-url", "https://relay.example.test", "device-01", "linux", "amd64"},
		strings.NewReader(""),
		&stdout,
		&stderr,
	)
	if code != 2 || !strings.Contains(stderr.String(), "--relay-token-file") {
		t.Fatalf("missing per-device credential exit=%d stderr=%s", code, stderr.String())
	}
}

func TestValidateTelemetryRelayFreshnessRejectsStaleAndFutureMetrics(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	observations := []model.Observation{{Metric: model.Metric{Name: "system.memory.used_bytes"}, ObservedAt: now.Add(-time.Minute)}}
	if err := validateTelemetryRelayFreshness(observations, now); err != nil {
		t.Fatalf("fresh metric rejected: %v", err)
	}
	observations[0].ObservedAt = now.Add(-relay.NodeBatchMaxAge - time.Second)
	if err := validateTelemetryRelayFreshness(observations, now); err == nil {
		t.Fatal("stale metric was accepted for Relay forwarding")
	}
	observations[0].ObservedAt = now.Add(relay.NodeBatchMaxFutureSkew + time.Second)
	if err := validateTelemetryRelayFreshness(observations, now); err == nil {
		t.Fatal("future metric was accepted for Relay forwarding")
	}
}

func TestImportSOPTRAZTelemetryKeepsStaleSnapshotLocalAndDoesNotForward(t *testing.T) {
	token, tokenPath := writeTelemetryNodeToken(t)
	server, capture, caPath := newTelemetryRelayTestServer(t, token)

	staleAt := time.Now().UTC().Add(-relay.NodeBatchMaxAge - time.Minute).Truncate(time.Second).Format(time.RFC3339)
	staleSnapshot := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", staleAt)
	path := filepath.Join(t.TempDir(), "stale-telemetry.json")
	if err := os.WriteFile(path, []byte(staleSnapshot), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	code := run([]string{
		"import-soptraz-telemetry",
		"--relay-url", server.URL,
		"--relay-token-file", tokenPath,
		"--relay-ca-bundle", caPath,
		path, "device-forward", "linux", "amd64",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run() = %d, want stale Relay forwarding failure; stderr=%s", code, stderr.String())
	}
	var observations []model.Observation
	if err := json.Unmarshal([]byte(stdout.String()), &observations); err != nil {
		t.Fatalf("local import output should remain available: %v", err)
	}
	if len(observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("local observations = %d, want %d", len(observations), soptraz.TelemetryV1MetricCount)
	}
	if got := len(capture.snapshot()); got != 0 {
		t.Fatalf("stale snapshot generated %d Relay requests, want 0", got)
	}
	if !strings.Contains(stderr.String(), "Relay forwarding skipped") {
		t.Fatalf("missing stale-snapshot explanation: %s", stderr.String())
	}
}

func TestImportSOPTRAZTelemetryEndToEndPersistsThroughProductionRelay(t *testing.T) {
	root := t.TempDir()
	credentials, err := relay.OpenFileCredentialStore(filepath.Join(root, "credentials.json"))
	if err != nil {
		t.Fatalf("OpenFileCredentialStore() error = %v", err)
	}
	defer func() { _ = credentials.Close() }()

	statePath := filepath.Join(root, "relay-state.json")
	state, err := relay.OpenFileRelayStateStore(statePath)
	if err != nil {
		t.Fatalf("OpenFileRelayStateStore() error = %v", err)
	}
	defer func() { _ = state.Close() }()

	issuedAt := time.Now().UTC().Add(-time.Minute)
	token, err := credentials.Enroll("device-e2e", issuedAt)
	if err != nil {
		t.Fatalf("Enroll() error = %v", err)
	}
	tokenPath := filepath.Join(root, "device-e2e.token")
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	handler, err := relay.NewNodeIngestHandler(relay.NodeIngestConfig{
		Verifier: credentials,
		State:    state,
		Clock:    time.Now,
	})
	if err != nil {
		t.Fatalf("NewNodeIngestHandler() error = %v", err)
	}
	server := httptest.NewTLSServer(handler)

	caPath := filepath.Join(root, "relay-ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		server.Close()
		t.Fatal(err)
	}

	sampleAt := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Second).Format(time.RFC3339)
	snapshot := strings.ReplaceAll(cliTelemetrySnapshot, "2026-12-19T12:00:00Z", sampleAt)
	snapshotPath := filepath.Join(root, "telemetry.json")
	if err := os.WriteFile(snapshotPath, []byte(snapshot), 0o600); err != nil {
		server.Close()
		t.Fatal(err)
	}

	var stdout, stderr strings.Builder
	code := run([]string{
		"import-soptraz-telemetry",
		"--relay-url", server.URL,
		"--relay-token-file", tokenPath,
		"--relay-ca-bundle", caPath,
		snapshotPath, "device-e2e", "linux", "amd64",
	}, &stdout, &stderr)
	server.Close()
	if code != 0 {
		t.Fatalf("import command exit=%d stderr=%s", code, stderr.String())
	}

	var local []model.Observation
	if err := json.Unmarshal([]byte(stdout.String()), &local); err != nil {
		t.Fatalf("decode local observation output: %v", err)
	}
	if len(local) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("local observations = %d, want %d", len(local), soptraz.TelemetryV1MetricCount)
	}

	accepted, err := state.Snapshot()
	if err != nil {
		t.Fatalf("Relay state Snapshot() error = %v", err)
	}
	if len(accepted) != 1 {
		t.Fatalf("Relay devices = %d, want 1", len(accepted))
	}
	if accepted[0].DeviceID != "device-e2e" || accepted[0].Sequence != 1 || accepted[0].LastSeen.IsZero() {
		t.Fatalf("unexpected accepted Relay state: %+v", accepted[0])
	}
	if len(accepted[0].Observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("persisted observations = %d, want %d", len(accepted[0].Observations), soptraz.TelemetryV1MetricCount)
	}
	if err := state.Close(); err != nil {
		t.Fatalf("close Relay state store: %v", err)
	}

	reopened, err := relay.OpenFileRelayStateStore(statePath)
	if err != nil {
		t.Fatalf("reopen persisted Relay state: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	persisted, err := reopened.Snapshot()
	if err != nil {
		t.Fatalf("reopened Relay state Snapshot() error = %v", err)
	}
	if len(persisted) != 1 || persisted[0].DeviceID != "device-e2e" || len(persisted[0].Observations) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("telemetry was not durably persisted by production Relay: %+v", persisted)
	}

	foundMemory := false
	for _, observation := range persisted[0].Observations {
		if observation.Asset.DeviceID != "device-e2e" || observation.Asset.Platform != "linux" || observation.Asset.Architecture != "amd64" {
			t.Fatalf("persisted observation has incorrect explicit identity: %+v", observation.Asset)
		}
		if observation.Metric.Name == "system.memory.used_percent" {
			foundMemory = true
			if string(observation.Metric.Value) != "60.5" || observation.Metric.Unit != "percent" {
				t.Fatalf("persisted memory metric = %s %s, want 60.5 percent", observation.Metric.Value, observation.Metric.Unit)
			}
		}
	}
	if !foundMemory {
		t.Fatal("persisted Relay state did not include system.memory.used_percent")
	}

	inventory, err := credentials.List()
	if err != nil {
		t.Fatalf("credential inventory List() error = %v", err)
	}
	fleet, err := reopened.FleetSummaryWithInventory(time.Now().UTC(), relay.DefaultFleetFreshnessPolicy(), inventory)
	if err != nil {
		t.Fatalf("FleetSummaryWithInventory() error = %v", err)
	}
	if err := fleet.Validate(); err != nil {
		t.Fatalf("derived fleet summary is invalid: %v", err)
	}
	if len(fleet.Nodes) != 1 || fleet.Nodes[0].DeviceID != "device-e2e" {
		t.Fatalf("fleet summary nodes = %+v, want device-e2e", fleet.Nodes)
	}
	if fleet.Nodes[0].Status != model.FleetNodeOnline || len(fleet.Nodes[0].Metrics) != soptraz.TelemetryV1MetricCount {
		t.Fatalf("fleet projection did not expose the imported current state: status=%s metrics=%d",
			fleet.Nodes[0].Status, len(fleet.Nodes[0].Metrics))
	}
	fleetMemoryFound := false
	for _, metric := range fleet.Nodes[0].Metrics {
		if metric.Name == "system.memory.used_percent" {
			fleetMemoryFound = true
			if string(metric.Value) != "60.5" || metric.Unit != "percent" {
				t.Fatalf("fleet memory metric = %s %s, want 60.5 percent", metric.Value, metric.Unit)
			}
		}
	}
	if !fleetMemoryFound {
		t.Fatal("fleet projection omitted system.memory.used_percent")
	}
}
