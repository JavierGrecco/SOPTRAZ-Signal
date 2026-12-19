package phonebox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func testHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func TestReadSupportedVersionAndAllowListedPC(t *testing.T) {
	var stateRequested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/info":
			_, _ = fmt.Fprint(w, `{"version":"0.11.7","configPath":"MUST_NOT_BE_RETAINED","logPath":"SECRET"}`)
		case "/api/state":
			stateRequested.Store(true)
			_, _ = fmt.Fprint(w, `{
				"ts":1797595200000,
				"host":"DO_NOT_RETAIN",
				"rules":[{"name":"PRIVATE"}],
				"privacy":{"example":true},
				"pc":{"seq":42,"runId":"synthetic-run","cpu":31.5,"cpuTemp":49.0,"cpuName":"Test CPU","ramUsedGb":8.0,"ramTotalGb":16.0,"netDownBps":1024.0,"netUpBps":512.0,"disks":[{"name":"PRIVATE_PATH","usedGb":1,"totalGb":2}],"uptimeSec":120}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := newClient(server.URL, supportedAgentVersions, testHTTPClient())
	snapshot, err := client.Read(context.Background())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if snapshot.AgentVersion != "0.11.7" {
		t.Fatalf("AgentVersion = %q, want 0.11.7", snapshot.AgentVersion)
	}
	if snapshot.PC.RunID != "synthetic-run" || snapshot.PC.Seq != 42 {
		t.Fatalf("sample identity = (%q, %d), want (synthetic-run, 42)", snapshot.PC.RunID, snapshot.PC.Seq)
	}
	if snapshot.FrameAt.UnixMilli() != 1797595200000 {
		t.Fatalf("FrameAt = %s, want root state frame timestamp", snapshot.FrameAt)
	}
	if !stateRequested.Load() {
		t.Fatal("expected /api/state to be requested for supported version")
	}
	if snapshot.PC.CPU == nil || *snapshot.PC.CPU != 31.5 {
		t.Fatalf("CPU = %v, want 31.5", snapshot.PC.CPU)
	}

	observations, err := snapshot.Observations(model.AssetRef{
		DeviceID: "asset-test-01", Platform: "windows", Architecture: "amd64",
	})
	if err != nil {
		t.Fatalf("Observations() error = %v", err)
	}
	if len(observations) != 7 {
		t.Fatalf("observations = %d, want 7", len(observations))
	}
	expectedMetrics := map[string]struct {
		value string
		unit  string
	}{
		"cpu.utilization":  {"31.5", "percent"},
		"cpu.temperature":  {"49", "celsius"},
		"memory.used":      {"8", "GiB"},
		"memory.total":     {"16", "GiB"},
		"network.download": {"1024", "bytes/second"},
		"network.upload":   {"512", "bytes/second"},
		"system.uptime":    {"120", "seconds"},
	}
	seen := make(map[string]bool, len(expectedMetrics))
	for _, observation := range observations {
		expected, ok := expectedMetrics[observation.Metric.Name]
		if !ok {
			t.Fatalf("unexpected metric from PhoneBox pc allow-list: %q", observation.Metric.Name)
		}
		seen[observation.Metric.Name] = true
		if string(observation.Metric.Value) != expected.value || observation.Metric.Unit != expected.unit {
			t.Errorf("metric %s = %s %s, want %s %s", observation.Metric.Name, observation.Metric.Value, observation.Metric.Unit, expected.value, expected.unit)
		}
		if observation.Coverage != model.CoveragePartial || !observation.ObservedAt.Equal(snapshot.CollectedAt) {
			t.Errorf("metric %s should use the collection-time proxy and partial coverage: observedAt=%s collectedAt=%s coverage=%s", observation.Metric.Name, observation.ObservedAt, snapshot.CollectedAt, observation.Coverage)
		}
		if !strings.Contains(strings.Join(observation.Limitations, " "), "root ts is assigned while the state response is assembled") {
			t.Errorf("metric %s does not explain the source timestamp limitation", observation.Metric.Name)
		}
		if observation.Producer.IndependenceGroup != "unknown" {
			t.Errorf("IndependenceGroup = %q, want unknown", observation.Producer.IndependenceGroup)
		}
		if strings.Contains(observation.Producer.MeasurementPath, "PRIVATE") {
			t.Errorf("sensitive state leaked into observation: %+v", observation)
		}
		if observation.Metric.Name == "network.download" && !strings.Contains(strings.Join(observation.Limitations, " "), "two successful counter samples") {
			t.Errorf("network freshness limitation missing: %+v", observation.Limitations)
		}
	}
	if len(seen) != len(expectedMetrics) {
		t.Fatalf("saw %d distinct metrics, want %d", len(seen), len(expectedMetrics))
	}
}

func TestReadSourceReviewed0118AndIgnoresAddedBatteryField(t *testing.T) {
	var stateRequested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			_, _ = fmt.Fprint(w, `{"version":"0.11.8"}`)
			return
		}
		if r.URL.Path == "/api/state" {
			stateRequested.Store(true)
			_, _ = fmt.Fprint(w, `{"ts":1797595200000,"pc":{"seq":2,"runId":"phonebox-0118","cpu":22.5,"cpuTemp":null,"ramUsedGb":4.2,"ramTotalGb":16,"netDownBps":0,"netUpBps":0,"uptimeSec":7200,"battery":{"percent":80,"charging":false}}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := newClient(server.URL, supportedAgentVersions, testHTTPClient())
	snapshot, err := client.Read(context.Background())
	if err != nil {
		t.Fatalf("Read() should accept source-reviewed PhoneBox 0.11.8: %v", err)
	}
	if snapshot.AgentVersion != "0.11.8" || snapshot.PC.Seq != 2 || snapshot.PC.RunID != "phonebox-0118" {
		t.Fatalf("unexpected 0.11.8 sample: %+v", snapshot)
	}
	if snapshot.PC.CPU == nil || *snapshot.PC.CPU != 22.5 {
		t.Fatalf("CPU = %v, want 22.5", snapshot.PC.CPU)
	}
	if !stateRequested.Load() {
		t.Fatal("expected /api/state to be requested for source-reviewed version")
	}
	observations, err := snapshot.Observations(model.AssetRef{DeviceID: "macbook-local", Platform: "macos", Architecture: "arm64"})
	if err != nil || len(observations) != 7 {
		t.Fatalf("0.11.8 observations = %d, error = %v; want seven allow-listed metrics", len(observations), err)
	}
}

func TestRejectsUntestedAgentVersionBeforeReadingState(t *testing.T) {
	var stateRequested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			_, _ = fmt.Fprint(w, `{"version":"0.11.9"}`)
			return
		}
		if r.URL.Path == "/api/state" {
			stateRequested.Store(true)
			_, _ = fmt.Fprint(w, `{"ts":1797595200000,"pc":{"seq":1,"runId":"unsupported","cpu":12}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := newClient(server.URL, supportedAgentVersions, testHTTPClient())
	if _, err := client.Read(context.Background()); err == nil || !strings.Contains(err.Error(), "unsupported PhoneBox Agent version") {
		t.Fatalf("Read() error = %v, want unsupported Agent version error", err)
	}
	if stateRequested.Load() {
		t.Fatal("state endpoint must not be read for an untested version")
	}
}

func TestRejectsMissingPCSampleIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			_, _ = fmt.Fprint(w, `{"version":"0.11.7"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"ts":1797595200000,"pc":{"seq":0,"runId":"","cpu":12}}`)
	}))
	defer server.Close()

	client := newClient(server.URL, supportedAgentVersions, testHTTPClient())
	if _, err := client.Read(context.Background()); err == nil || !strings.Contains(err.Error(), "sample identity") {
		t.Fatalf("Read() error = %v, want missing PC sample identity error", err)
	}
}

func TestRejectsMissingStateTimestamp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/info" {
			_, _ = fmt.Fprint(w, `{"version":"0.11.7"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"pc":{"cpu":12}}`)
	}))
	defer server.Close()

	client := newClient(server.URL, supportedAgentVersions, testHTTPClient())
	if _, err := client.Read(context.Background()); err == nil {
		t.Fatal("expected missing source timestamp to be rejected")
	}
}

func TestObservationsKeepMissingCPUAsUnknownNotZero(t *testing.T) {
	snapshot := Snapshot{
		AgentVersion: "0.11.7",
		FrameAt:      time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC),
		CollectedAt:  time.Date(2026, 12, 18, 10, 0, 0, 1000000, time.UTC),
		PC:           PCSnapshot{RunID: "synthetic-run", Seq: 1, RAMUsedGB: 4, RAMTotalGB: 8},
	}
	observations, err := snapshot.Observations(model.AssetRef{
		DeviceID: "asset-test-01", Platform: "linux", Architecture: "amd64",
	})
	if err != nil {
		t.Fatalf("Observations() error = %v", err)
	}
	for _, observation := range observations {
		if observation.Metric.Name == "cpu.utilization" {
			if observation.Metric.Availability != model.AvailabilityUnknown || string(observation.Metric.Value) != "null" {
				t.Fatalf("missing CPU was not preserved as unknown: %+v", observation.Metric)
			}
			return
		}
	}
	t.Fatal("cpu.utilization observation not found")
}

func TestNewClientRejectsPortsOutsidePhoneBoxAgentContract(t *testing.T) {
	for _, port := range []int{80, 1023, 65536, 1719, 1720, 1723, 2049, 3659, 4045, 4190, 5060, 5061, 6000, 6566, 6665, 6666, 6667, 6668, 6669, 6679, 6697, 10080} {
		if _, err := NewClient(port); err == nil {
			t.Errorf("NewClient(%d) succeeded; PhoneBox Agent rejects this port", port)
		}
	}
}

func TestNewClientAcceptsPhoneBoxAgentValidPorts(t *testing.T) {
	for _, port := range []int{1024, 8765, 18765, 65535} {
		if _, err := NewClient(port); err != nil {
			t.Errorf("NewClient(%d) error = %v", port, err)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var targetRequested atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRequested.Store(true)
		_, _ = fmt.Fprint(w, `{"version":"0.11.7"}`)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/api/info", http.StatusFound)
	}))
	defer redirect.Close()

	client := newClient(redirect.URL, supportedAgentVersions, testHTTPClient())
	if _, err := client.Read(context.Background()); err == nil {
		t.Fatal("expected redirect response to be rejected")
	}
	if targetRequested.Load() {
		t.Fatal("PhoneBox client must not follow redirects")
	}
}
