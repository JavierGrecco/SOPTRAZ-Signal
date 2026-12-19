package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/phonebox"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
)

type testSignalLogWriter struct {
	mu      sync.Mutex
	builder strings.Builder
	written chan struct{}
}

func (w *testSignalLogWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	n, err := w.builder.Write(data)
	w.mu.Unlock()
	if w.written != nil {
		select {
		case w.written <- struct{}{}:
		default:
		}
	}
	return n, err
}

func (w *testSignalLogWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.builder.String()
}

type testRelayFleetSource struct {
	summary model.FleetSummary
	err     error
	calls   int
	lastAt  time.Time
	policy  relay.FleetFreshnessPolicy
}

func (s *testRelayFleetSource) FleetSummary(at time.Time, policy relay.FleetFreshnessPolicy) (model.FleetSummary, error) {
	s.calls++
	s.lastAt = at
	s.policy = policy
	return s.summary, s.err
}

type testRelayFleetPublisher struct {
	summaries []model.FleetSummary
	err       error
	called    chan struct{}
	onPush    func()
}

func (p *testRelayFleetPublisher) PushFleet(_ context.Context, summary model.FleetSummary) error {
	p.summaries = append(p.summaries, summary)
	if p.called != nil {
		p.called <- struct{}{}
	}
	if p.onPush != nil {
		p.onPush()
	}
	return p.err
}

func TestPublishRelayFleetSnapshotPushesDerivedStateToLoopbackPhoneBox(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	store, err := relay.OpenFileRelayStateStore(filepath.Join(t.TempDir(), "relay-state.json"))
	if err != nil {
		t.Fatalf("OpenFileRelayStateStore() error = %v", err)
	}
	defer func() { _ = store.Close() }()

	credentials, err := relay.OpenFileCredentialStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatalf("OpenFileCredentialStore() error = %v", err)
	}
	defer func() { _ = credentials.Close() }()
	for _, deviceID := range []string{"device-01", "device-02", "device-03"} {
		if _, err := credentials.Enroll(deviceID, now.Add(-time.Hour)); err != nil {
			t.Fatalf("enroll %s: %v", deviceID, err)
		}
	}
	if err := credentials.Revoke("device-03", now); err != nil {
		t.Fatalf("revoke device-03: %v", err)
	}

	batch := relay.NodeBatch{
		SchemaVersion: relay.NodeBatchSchemaV1,
		DeviceID:      "device-01",
		SessionID:     "0123456789abcdefghijklmnopqrstuv",
		Sequence:      1,
		SentAt:        now,
		Observations: []model.Observation{{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            "obs-cpu",
			Asset:         model.AssetRef{DeviceID: "device-01", Platform: "linux", Architecture: "amd64"},
			Producer: model.ProducerRef{
				Product: model.ProductPhoneBox, Component: "PhoneBox Agent", Version: "0.11.7",
				AdapterID: "phonebox-local", AdapterVersion: "0.1.0",
				CollectorFamily: "phonebox-system-monitor", MeasurementPath: "local-api",
				IndependenceGroup: "phonebox-system-monitor",
			},
			Metric: model.Metric{
				Name: "cpu.utilization", Value: json.RawMessage("42"), Unit: "percent",
				Scope: model.ScopeHost, Availability: model.AvailabilityAvailable,
			},
			ObservedAt: now.Add(-time.Second), CollectedAt: now.Add(-time.Second),
			SampleCount: 1, Coverage: model.CoverageComplete,
		}},
	}
	if err := store.Accept(batch, now); err != nil {
		t.Fatalf("accept initial Node state: %v", err)
	}
	revokedBatch := batch
	revokedBatch.DeviceID = "device-03"
	revokedBatch.Observations = append([]model.Observation(nil), batch.Observations...)
	revokedBatch.Observations[0].ID = "obs-revoked"
	revokedBatch.Observations[0].Asset.DeviceID = "device-03"
	if err := store.Accept(revokedBatch, now); err != nil {
		t.Fatalf("accept pre-revocation Node state: %v", err)
	}

	received := make(chan model.FleetSummary, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/push/"+phonebox.FleetPushKey {
			t.Errorf("unexpected PhoneBox request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("ttl"); got != "90" {
			t.Errorf("push TTL = %q, want 90 seconds", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected PhoneBox Authorization header: %q", got)
		}
		var summary model.FleetSummary
		if err := json.NewDecoder(r.Body).Decode(&summary); err != nil {
			t.Errorf("decode fleet payload: %v", err)
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if err := summary.Validate(); err != nil {
			t.Errorf("published summary invalid: %v", err)
		}
		received <- summary
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"key":%q,"version":1}`, phonebox.FleetPushKey)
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
		t.Fatalf("test server host = %q, want IPv4 loopback", host)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	client, err := phonebox.NewClient(port)
	if err != nil {
		t.Fatalf("NewClient(loopback port) error = %v", err)
	}
	source := relayCredentialBackedFleetSource{state: store, credentials: credentials}
	if err := publishRelayFleetSnapshot(context.Background(), source, client, now.Add(10*time.Second)); err != nil {
		t.Fatalf("publishRelayFleetSnapshot() error = %v", err)
	}
	summary := <-received
	if len(summary.Nodes) != 2 {
		t.Fatalf("published nodes = %d, want 2 active credentials (revoked excluded)", len(summary.Nodes))
	}
	active := summary.Nodes[0]
	if active.DeviceID != "device-01" || active.Status != model.FleetNodeOnline {
		t.Fatalf("published active node identity/status = %q/%q", active.DeviceID, active.Status)
	}
	if len(active.Metrics) != 1 || string(active.Metrics[0].Value) != "42" ||
		!active.Metrics[0].ObservedAt.Equal(now.Add(-time.Second)) {
		t.Fatalf("published metric changed source value/timestamp: %+v", active.Metrics)
	}
	unknown := summary.Nodes[1]
	if unknown.DeviceID != "device-02" || unknown.Status != model.FleetNodeUnknown ||
		unknown.LastSeen != nil || len(unknown.Metrics) != 0 {
		t.Fatalf("published never-seen device was not unknown/empty: %+v", unknown)
	}
}

func TestPublishRelayFleetSnapshotPropagatesProjectionAndPublisherErrors(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	source := &testRelayFleetSource{err: fmt.Errorf("state snapshot unavailable")}
	publisher := &testRelayFleetPublisher{}
	if err := publishRelayFleetSnapshot(context.Background(), source, publisher, now); err == nil ||
		!strings.Contains(err.Error(), "state snapshot unavailable") {
		t.Fatalf("projection error = %v", err)
	}
	if len(publisher.summaries) != 0 {
		t.Fatalf("publisher received %d summaries after projection failure", len(publisher.summaries))
	}

	source.err = nil
	publisher.err = fmt.Errorf("PhoneBox unavailable")
	if err := publishRelayFleetSnapshot(context.Background(), source, publisher, now); err == nil ||
		!strings.Contains(err.Error(), "PhoneBox unavailable") {
		t.Fatalf("publisher error = %v", err)
	}
}

func TestRelayPhoneBoxPublisherPublishesImmediatelyAndStopsOnCancellation(t *testing.T) {
	lastSeen := time.Now().UTC()
	source := &testRelayFleetSource{summary: model.FleetSummary{
		SchemaVersion: model.FleetSummarySchemaV1,
		GeneratedAt:   lastSeen,
		Nodes: []model.FleetNodeSummary{{
			DeviceID: "device-01", Status: model.FleetNodeOnline, LastSeen: &lastSeen,
			Metrics: []model.FleetMetric{}, Findings: []model.Finding{},
		}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	publisher := &testRelayFleetPublisher{onPush: cancel}
	done := make(chan error, 1)
	go func() {
		done <- runRelayPhoneBoxPublisher(ctx, source, publisher, MinRelayPhoneBoxPublishInterval, nil)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runRelayPhoneBoxPublisher() error = %v", err)
		}
	case <-time.After(time.Second):
		cancel()
		t.Fatal("publisher did not stop after context cancellation")
	}
	if len(publisher.summaries) != 1 {
		t.Fatalf("initial publish count = %d, want 1", len(publisher.summaries))
	}
}

func TestRelayPhoneBoxPublisherLogsTransientFailureAndStops(t *testing.T) {
	lastSeen := time.Now().UTC()
	source := &testRelayFleetSource{summary: model.FleetSummary{
		SchemaVersion: model.FleetSummarySchemaV1,
		GeneratedAt:   lastSeen,
		Nodes: []model.FleetNodeSummary{{
			DeviceID: "device-01", Status: model.FleetNodeOnline, LastSeen: &lastSeen,
			Metrics: []model.FleetMetric{}, Findings: []model.Finding{},
		}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	publisher := &testRelayFleetPublisher{err: fmt.Errorf("connection refused"), called: make(chan struct{}, 1)}
	logWriter := &testSignalLogWriter{written: make(chan struct{}, 1)}
	done := make(chan error, 1)
	go func() {
		done <- runRelayPhoneBoxPublisher(ctx, source, publisher, MinRelayPhoneBoxPublishInterval, logWriter)
	}()
	select {
	case <-logWriter.written:
		cancel()
	case <-time.After(time.Second):
		cancel()
		t.Fatal("initial publish failure was not logged")
	}
	if err := <-done; err != nil {
		t.Fatalf("runRelayPhoneBoxPublisher() error = %v", err)
	}
	if !strings.Contains(logWriter.String(), "PhoneBox fleet publication failed:") {
		t.Fatalf("transient failure was not logged: %q", logWriter.String())
	}
}

func TestRelayPhoneBoxPublisherRejectsOutOfRangeInterval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := &testRelayFleetSource{}
	publisher := &testRelayFleetPublisher{}
	for _, interval := range []time.Duration{
		MinRelayPhoneBoxPublishInterval - time.Nanosecond,
		MaxRelayPhoneBoxPublishInterval + time.Nanosecond,
	} {
		if err := runRelayPhoneBoxPublisher(ctx, source, publisher, interval, nil); err == nil {
			t.Errorf("interval %s accepted, want error", interval)
		}
	}
	if len(publisher.summaries) != 0 {
		t.Fatalf("publisher called %d times for invalid intervals", len(publisher.summaries))
	}
}
