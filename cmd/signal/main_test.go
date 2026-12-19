package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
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
	code := run([]string{"watch-phonebox", "--device-id", "device-01", "--interval", "19s"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("run() = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "between 20s and 1h0m0s") {
		t.Fatalf("expected minimum interval message, got %s", stderr.String())
	}
}

func TestPublishFleetRequiresDevice(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"publish-fleet"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run() = %d, want 2; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "requires --device-id") {
		t.Fatalf("expected device requirement, got %s", stderr.String())
	}
}

func TestPublishFleetRejectsInvalidReportBeforePhoneBoxIO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid-pc-check.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":"unsupported"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"publish-fleet", "--device-id", "device-01", "--pc-check-report", path, "--port", "8765"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run() = %d, want 1; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "unsupported SOPTRAZ pc-check schema") {
		t.Fatalf("expected report validation error before PhoneBox I/O, got %s", stderr.String())
	}
}

func TestPublishFleetCommandCollectsImportsAndPublishes(t *testing.T) {
	var published model.FleetSummary
	var pushRequests int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/info":
			if r.Method != http.MethodGet {
				t.Errorf("/api/info method = %s, want GET", r.Method)
			}
			_, _ = w.Write([]byte(`{"version":"0.11.7"}`))
		case "/api/state":
			if r.Method != http.MethodGet {
				t.Errorf("/api/state method = %s, want GET", r.Method)
			}
			_, _ = w.Write([]byte(`{"ts":1797591600000,"pc":{"seq":1,"runId":"phonebox-run-1","cpu":42.5,"cpuTemp":51.2,"ramUsedGb":8.1,"ramTotalGb":16,"netDownBps":100,"netUpBps":25,"uptimeSec":3600}}`))
		case "/api/push/soptraz.signal.fleet":
			if r.Method != http.MethodPost {
				t.Errorf("push method = %s, want POST", r.Method)
			}
			if got := r.URL.Query().Get("ttl"); got != "90" {
				t.Errorf("push ttl = %q, want 90", got)
			}
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("unexpected Authorization header: %q", got)
			}
			var payload model.FleetSummary
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode published fleet summary: %v", err)
			}
			if err := payload.Validate(); err != nil {
				t.Errorf("published fleet summary invalid: %v", err)
			}
			mu.Lock()
			published = payload
			pushRequests++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"key":"soptraz.signal.fleet","version":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" {
		t.Fatalf("test server host = %q, want 127.0.0.1", host)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	report := `{
		"schema_version":"1.4.0",
		"generated_at":"2026-12-18T10:00:00Z",
		"status":"attention",
		"host":{"os":"windows","platform":"Windows","architecture":"amd64"},
		"memory":{"available":true,"used_bytes":8589934592,"used_percent":50},
		"processes":{"total":10,"inspected":10,"returned":10},
		"services":{"inspected":5,"returned":1},
		"device_errors":{"returned":0},
		"event_logs":{"collection_status":"unsupported","inspected_count":0,"returned_count":0},
		"collections":{"system":"ok","processes":"ok","services":"ok","device_errors":"unsupported","event_logs":"unsupported"},
		"findings":[{"severity":"warning"}],
		"mutations_applied":false,
		"active_network_tests":false
	}`
	reportPath := filepath.Join(t.TempDir(), "pc-check.json")
	if err := os.WriteFile(reportPath, []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"publish-fleet", "--device-id", "device-01", "--pc-check-report", reportPath,
		"--platform", "windows", "--architecture", "amd64", "--port", strconv.Itoa(port),
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	mu.Lock()
	gotPublished, gotPushRequests := published, pushRequests
	mu.Unlock()
	if gotPushRequests != 1 {
		t.Fatalf("push requests = %d, want 1", gotPushRequests)
	}
	if len(gotPublished.Nodes) != 1 || len(gotPublished.Nodes[0].Findings) != 1 {
		t.Fatalf("unexpected published fleet content: %+v", gotPublished)
	}
	finding := gotPublished.Nodes[0].Findings[0]
	if finding.EvidenceRelation != model.EvidenceSingleSource || finding.Severity != model.FindingSeverityUnknown {
		t.Fatalf("published finding overstates evidence: %+v", finding)
	}
	if !strings.Contains(stdout.String(), "published single-host fleet summary") {
		t.Fatalf("unexpected success output: %s", stdout.String())
	}
}

func TestPublishFleetCommandPublishesPhoneBoxOnlyWithoutSOPTRAZ(t *testing.T) {
	var published model.FleetSummary
	var pushRequests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/info":
			_, _ = w.Write([]byte(`{"version":"0.11.8"}`))
		case "/api/state":
			_, _ = w.Write([]byte(`{"ts":1797591600000,"pc":{"seq":2,"runId":"phonebox-run-0118","cpu":31.5,"cpuTemp":null,"ramUsedGb":7.2,"ramTotalGb":16,"netDownBps":1200,"netUpBps":250,"uptimeSec":7200,"battery":{"percent":80,"charging":false}}}`))
		case "/api/push/soptraz.signal.fleet":
			if r.Method != http.MethodPost {
				t.Errorf("push method = %s, want POST", r.Method)
			}
			if got := r.URL.Query().Get("ttl"); got != "90" {
				t.Errorf("push ttl = %q, want 90", got)
			}
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("unexpected Authorization header: %q", got)
			}
			if err := json.NewDecoder(r.Body).Decode(&published); err != nil {
				t.Errorf("decode published summary: %v", err)
			}
			if err := published.Validate(); err != nil {
				t.Errorf("PhoneBox-only summary invalid: %v", err)
			}
			pushRequests++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"key":"soptraz.signal.fleet","version":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" {
		t.Fatalf("test server host = %q, want 127.0.0.1", host)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"publish-fleet", "--device-id", "macbook-local",
		"--platform", "macos", "--architecture", "arm64",
		"--port", strconv.Itoa(port),
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() = %d, stderr = %s", code, stderr.String())
	}
	if pushRequests != 1 {
		t.Fatalf("push requests = %d, want 1", pushRequests)
	}
	if len(published.Nodes) != 1 {
		t.Fatalf("published nodes = %d, want 1", len(published.Nodes))
	}
	node := published.Nodes[0]
	if node.DeviceID != "macbook-local" || node.Platform != "macos" || node.Status != model.FleetNodeOnline {
		t.Fatalf("unexpected published node: %+v", node)
	}
	if len(node.Metrics) != 7 {
		t.Fatalf("published metrics = %d, want seven PhoneBox metrics", len(node.Metrics))
	}
	if len(node.Findings) != 0 {
		t.Fatalf("PhoneBox-only summary must not invent diagnostic findings: %+v", node.Findings)
	}
	if !strings.Contains(stdout.String(), "findings=0") {
		t.Fatalf("success output should state zero findings: %s", stdout.String())
	}
}

func TestRelayCredentialCLIEnrollRotateRevokeAndList(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "private", "credentials.json")
	runCredential := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"relay", "credential"}, args...), &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	type issueResponse struct {
		DeviceID   string `json:"deviceId"`
		Generation uint64 `json:"generation"`
		Credential string `json:"credential"`
		Notice     string `json:"notice"`
	}

	code, stdout, stderr := runCredential("enroll", "--state-file", statePath, "--device-id", "device-01")
	if code != 0 {
		t.Fatalf("enroll exit = %d, stderr = %s", code, stderr)
	}
	var enrolled issueResponse
	if err := json.Unmarshal([]byte(stdout), &enrolled); err != nil {
		t.Fatalf("decode enroll output: %v; output=%s", err, stdout)
	}
	if enrolled.DeviceID != "device-01" || enrolled.Generation != 1 || enrolled.Credential == "" {
		t.Fatalf("unexpected enrollment response: %+v", enrolled)
	}
	if strings.Contains(stderr, enrolled.Credential) {
		t.Fatal("credential was written to stderr")
	}

	store, err := relay.OpenFileCredentialStore(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Authenticate(enrolled.Credential); err != nil || got != "device-01" {
		_ = store.Close()
		t.Fatalf("enrolled token authentication = %q, %v", got, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr = runCredential("rotate", "--state-file", statePath, "--device-id", "device-01")
	if code != 0 {
		t.Fatalf("rotate exit = %d, stderr = %s", code, stderr)
	}
	var rotated issueResponse
	if err := json.Unmarshal([]byte(stdout), &rotated); err != nil {
		t.Fatalf("decode rotation output: %v; output=%s", err, stdout)
	}
	if rotated.Generation != 2 || rotated.Credential == enrolled.Credential {
		t.Fatalf("unexpected rotation response: %+v", rotated)
	}

	store, err = relay.OpenFileCredentialStore(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Authenticate(enrolled.Credential); !errors.Is(err, relay.ErrInvalidNodeCredential) {
		_ = store.Close()
		t.Fatalf("old token authenticated after rotation: %v", err)
	}
	if got, err := store.Authenticate(rotated.Credential); err != nil || got != "device-01" {
		_ = store.Close()
		t.Fatalf("rotated token authentication = %q, %v", got, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr = runCredential("list", "--state-file", statePath)
	if code != 0 {
		t.Fatalf("list exit = %d, stderr = %s", code, stderr)
	}
	if strings.Contains(stdout, enrolled.Credential) || strings.Contains(stdout, rotated.Credential) {
		t.Fatal("list output leaked a plaintext credential")
	}
	if !strings.Contains(stdout, "device-01") || !strings.Contains(stdout, "2") {
		t.Fatalf("list output missing safe credential metadata: %s", stdout)
	}

	code, stdout, stderr = runCredential("revoke", "--state-file", statePath, "--device-id", "device-01")
	if code != 0 {
		t.Fatalf("revoke exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "revoked credential") {
		t.Fatalf("unexpected revoke output: %s", stdout)
	}
	store, err = relay.OpenFileCredentialStore(statePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.Authenticate(rotated.Credential); !errors.Is(err, relay.ErrInvalidNodeCredential) {
		t.Fatalf("revoked token authenticated: %v", err)
	}
}

func TestRelayCredentialCLIRequiresStateAndDevice(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"relay", "credential", "enroll", "--device-id", "device-01"}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing state file exit = %d, want 2", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"relay", "credential", "enroll", "--state-file", filepath.Join(t.TempDir(), "credentials.json")}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing device ID exit = %d, want 2", code)
	}
}

func TestRelayServePhoneBoxPublisherIsOptInAndIntervalBounded(t *testing.T) {
	required := []string{
		"--credential-file", filepath.Join(t.TempDir(), "credentials.json"),
		"--state-file", filepath.Join(t.TempDir(), "relay-state.json"),
		"--tls-cert", filepath.Join(t.TempDir(), "server.crt"),
		"--tls-key", filepath.Join(t.TempDir(), "server.key"),
	}
	tests := []struct {
		name      string
		extra     []string
		wantError string
	}{
		{
			name:      "custom port requires opt-in",
			extra:     []string{"--phonebox-port", "8766"},
			wantError: "--phonebox-publish",
		},
		{
			name:      "custom interval requires opt-in",
			extra:     []string{"--phonebox-publish-interval", "45s"},
			wantError: "--phonebox-publish",
		},
		{
			name:      "interval below minimum",
			extra:     []string{"--phonebox-publish", "--phonebox-publish-interval", "9s"},
			wantError: "must be between",
		},
		{
			name:      "interval above maximum",
			extra:     []string{"--phonebox-publish", "--phonebox-publish-interval", "61s"},
			wantError: "must be between",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := append([]string{"relay", "serve"}, required...)
			args = append(args, test.extra...)
			if code := run(args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), test.wantError) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), test.wantError)
			}
		})
	}
}

func TestRelayServePhoneBoxPublisherRejectsBrowserBlockedLocalPort(t *testing.T) {
	var stdout, stderr bytes.Buffer
	root := t.TempDir()
	code := run([]string{
		"relay", "serve",
		"--credential-file", filepath.Join(root, "credentials.json"),
		"--state-file", filepath.Join(root, "relay-state.json"),
		"--tls-cert", filepath.Join(root, "server.crt"),
		"--tls-key", filepath.Join(root, "server.key"),
		"--phonebox-publish",
		"--phonebox-port", "1719",
	}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "PhoneBox port") {
		t.Fatalf("blocked PhoneBox port error = %q", stderr.String())
	}
}

func TestRelayServePostgresModeRequiresRuntimeDatabaseURL(t *testing.T) {
	t.Setenv("SIGNAL_DATABASE_URL", "")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"relay", "serve", "--storage", "postgres",
		"--tls-cert", filepath.Join(t.TempDir(), "cert.pem"),
		"--tls-key", filepath.Join(t.TempDir(), "key.pem"),
	}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "SIGNAL_DATABASE_URL") {
		t.Fatalf("PostgreSQL mode without runtime DSN: exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRelayServePostgresModeRejectsFileStateAndPhoneBoxPublisher(t *testing.T) {
	t.Run("file flags are rejected", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"relay", "serve", "--storage", "postgres",
			"--credential-file", "credentials.json", "--state-file", "state.json",
			"--tls-cert", "cert.pem", "--tls-key", "key.pem",
		}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "only valid with --storage file") {
			t.Fatalf("file flags with PostgreSQL: exit=%d stderr=%s", code, stderr.String())
		}
	})
	t.Run("PhoneBox publisher is not silently available", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"relay", "serve", "--storage", "postgres",
			"--tls-cert", "cert.pem", "--tls-key", "key.pem", "--phonebox-publish",
		}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "supported only with --storage file") {
			t.Fatalf("PhoneBox publish with PostgreSQL: exit=%d stderr=%s", code, stderr.String())
		}
	})
}

func TestRelayServeRejectsUnknownStorageMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"relay", "serve", "--storage", "remote"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--storage must be either file or postgres") {
		t.Fatalf("unknown storage mode: exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRelayMigratePostgresRequiresSeparateMigrationDSN(t *testing.T) {
	t.Setenv("SIGNAL_DATABASE_URL", "postgres://runtime:secret@localhost/signal?sslmode=disable")
	t.Setenv("SIGNAL_MIGRATOR_DATABASE_URL", "")
	var stdout, stderr bytes.Buffer
	code := run([]string{"relay", "migrate-postgres"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "SIGNAL_MIGRATOR_DATABASE_URL") {
		t.Fatalf("migration command without migration DSN: exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRelayRetentionRequiresDedicatedDatabaseURL(t *testing.T) {
	t.Setenv("SIGNAL_RETENTION_DATABASE_URL", "")
	t.Setenv("SIGNAL_DATABASE_URL", "postgres://runtime:secret@localhost/signal?sslmode=disable")
	var stdout, stderr bytes.Buffer
	code := run([]string{"relay", "retention", "purge", "--tenant-id", "00000000-0000-0000-0000-000000000001"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "SIGNAL_RETENTION_DATABASE_URL") {
		t.Fatalf("retention command without dedicated DSN: exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRelayRetentionValidatesBoundsBeforeConnecting(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing tenant", args: []string{"relay", "retention", "purge"}, want: "canonical lowercase UUID"},
		{name: "invalid tenant", args: []string{"relay", "retention", "purge", "--tenant-id", "tenant-a"}, want: "canonical lowercase UUID"},
		{name: "batch size too large", args: []string{"relay", "retention", "purge", "--tenant-id", "00000000-0000-0000-0000-000000000001", "--batch-size", "5001"}, want: "batch-size must be between"},
		{name: "zero batch count", args: []string{"relay", "retention", "purge", "--tenant-id", "00000000-0000-0000-0000-000000000001", "--max-batches", "0"}, want: "max-batches must be between"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(test.args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("stderr=%q, want substring %q", stderr.String(), test.want)
			}
		})
	}
}

func TestRelayAdminRequiresDedicatedAdminDatabaseURL(t *testing.T) {
	t.Setenv("SIGNAL_ADMIN_DATABASE_URL", "")
	t.Setenv("SIGNAL_DATABASE_URL", "postgres://runtime:secret@localhost/signal?sslmode=disable")
	var stdout, stderr bytes.Buffer
	code := run([]string{"relay", "admin", "tenant", "create", "--slug", "example", "--display-name", "Example"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "SIGNAL_ADMIN_DATABASE_URL") {
		t.Fatalf("admin command without dedicated DSN: exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRelayAdminValidatesTenantAndRetentionArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing tenant labels", args: []string{"relay", "admin", "tenant", "create"}, want: "--slug and --display-name"},
		{name: "retention too short", args: []string{"relay", "admin", "tenant", "create", "--slug", "example", "--display-name", "Example", "--retention-days", "0"}, want: "between 1 and 3650"},
		{name: "unsupported administration action", args: []string{"relay", "admin", "user", "create"}, want: "unsupported Relay administration action"},
		{name: "credential list requires tenant", args: []string{"relay", "admin", "credential", "list"}, want: "--tenant-id"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(test.args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("stderr=%q, want substring %q", stderr.String(), test.want)
			}
		})
	}
}

func TestRelayServeCLIRequiresCredentialStateAndTLSFiles(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"relay", "serve"}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing Relay serve flags exit = %d, want 2", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{
		"relay", "serve",
		"--credential-file", filepath.Join(t.TempDir(), "credentials.json"),
		"--state-file", filepath.Join(t.TempDir(), "relay-state.json"),
		"--tls-cert", filepath.Join(t.TempDir(), "cert.pem"),
	}, &stdout, &stderr); code != 2 {
		t.Fatalf("missing TLS private key exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "--tls-key") {
		t.Fatalf("missing-key error does not identify the required flag: %s", stderr.String())
	}
}

func TestRelayListenAddressRequiresLoopbackUnlessOptedIn(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8443", "[::1]:8443"} {
		if !isLoopbackRelayListenAddress(address) {
			t.Errorf("%q should be recognized as loopback", address)
		}
	}
	for _, address := range []string{"0.0.0.0:8443", "[::]:8443", "192.0.2.10:8443", "relay.internal:8443", "localhost:8443", "not-an-address"} {
		if isLoopbackRelayListenAddress(address) {
			t.Errorf("%q should not be recognized as loopback", address)
		}
	}
}

func TestRelayServeCLIRequiresExplicitRemoteBindingOptIn(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"relay", "serve", "--listen", "0.0.0.0:8443"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("non-loopback serve exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "--allow-remote") {
		t.Fatalf("remote bind error does not explain the opt-in: %s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"relay", "serve", "--listen", "0.0.0.0:8443", "--allow-remote"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--credential-file") {
		t.Fatalf("explicit remote opt-in should proceed to required config validation; exit=%d stderr=%s", code, stderr.String())
	}
}

func TestLoadNodeRelayTokenFileReadsRawAndEnrollmentJSON(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, relay.NodeCredentialBytes))
	for name, contents := range map[string]string{
		"raw":             token + "\n",
		"enrollment JSON": "{\"deviceId\":\"device-01\",\"generation\":1,\"credential\":\"" + token + "\",\"notice\":\"shown once\"}\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "node-credential")
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := loadNodeRelayTokenFile(path, "device-01")
			if err != nil {
				t.Fatalf("loadNodeRelayTokenFile() error = %v", err)
			}
			if got != token {
				t.Fatal("loaded Node token did not match")
			}
		})
	}
}

func TestLoadNodeRelayTokenFileRejectsWrongDeviceAndUnsafeFile(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, relay.NodeCredentialBytes))
	root := t.TempDir()
	jsonPath := filepath.Join(root, "wrong-device.json")
	body := "{\"deviceId\":\"device-02\",\"generation\":1,\"credential\":\"" + token + "\",\"notice\":\"shown once\"}"
	if err := os.WriteFile(jsonPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadNodeRelayTokenFile(jsonPath, "device-01"); err == nil {
		t.Fatal("token for another device was accepted")
	}

	link := filepath.Join(root, "credential-link")
	if err := os.Symlink(jsonPath, link); err == nil {
		if _, err := loadNodeRelayTokenFile(link, "device-02"); err == nil {
			t.Fatal("symlinked token file was accepted")
		}
	}

	if runtime.GOOS != "windows" {
		widePath := filepath.Join(root, "wide-permissions")
		if err := os.WriteFile(widePath, []byte(token), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(widePath, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadNodeRelayTokenFile(widePath, "device-01"); err == nil {
			t.Fatal("group/world-readable token file was accepted")
		}
	}
}

func TestWatchPhoneBoxRequiresRelayCredentialsOnlyWhenForwardingEnabled(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"watch-phonebox", "--device-id", "device-01", "--relay-url", "https://relay.example.test"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--relay-token-file") {
		t.Fatalf("missing Relay token exit=%d stderr=%s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"watch-phonebox", "--device-id", "device-01", "--relay-token-file", "credential.json"}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "require --relay-url") {
		t.Fatalf("token file without Relay URL exit=%d stderr=%s", code, stderr.String())
	}
}

func TestRelayUnknownCommandUsageIncludesRetention(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"relay", "unknown"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("unknown Relay command exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "signal relay <admin|credential|serve|migrate-postgres|retention>") {
		t.Fatalf("unknown Relay command usage omits retention: %s", stderr.String())
	}
}
