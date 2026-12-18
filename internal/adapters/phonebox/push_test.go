package phonebox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func fleetSummaryFixture() model.FleetSummary {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	lastSeen := now
	return model.FleetSummary{
		SchemaVersion: model.FleetSummarySchemaV1,
		GeneratedAt:   now,
		Nodes: []model.FleetNodeSummary{{
			DeviceID: "device-01",
			Platform: "linux",
			Status:   model.FleetNodeOnline,
			LastSeen: &lastSeen,
			Metrics: []model.FleetMetric{{
				Name: "system.memory.used_bytes", Value: json.RawMessage("1234"),
				Unit: "bytes", Availability: model.AvailabilityAvailable, ObservedAt: now,
			}},
			Findings: []model.Finding{},
		}},
	}
}

func testPublisher(server *httptest.Server) *Client {
	return newClient(server.URL, supportedAgentVersions, server.Client())
}

func TestPushFleetPostsValidatedSummaryWithTTLAndNoCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/api/push/"+FleetPushKey {
			t.Errorf("path = %s, want fleet push key", r.URL.Path)
		}
		if got := r.URL.Query().Get("ttl"); got != strconv.Itoa(int(DefaultFleetPushTTL/time.Second)) {
			t.Errorf("ttl = %q, want %s", got, DefaultFleetPushTTL)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("Authorization unexpectedly set: %q", got)
		}
		var payload model.FleetSummary
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode posted summary: %v", err)
		} else if err := payload.Validate(); err != nil {
			t.Errorf("posted summary is invalid: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"key":%q,"version":123}`, FleetPushKey)
	}))
	defer server.Close()

	client := testPublisher(server)
	if err := client.PushFleet(context.Background(), fleetSummaryFixture()); err != nil {
		t.Fatalf("PushFleet() error = %v", err)
	}
}

func TestPushFleetRejectsInvalidSummaryBeforeNetworkRequest(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"key":"soptraz.signal.fleet","version":1}`))
	}))
	defer server.Close()

	summary := fleetSummaryFixture()
	summary.SchemaVersion = "signal.fleet.v2"
	if err := testPublisher(server).PushFleet(context.Background(), summary); err == nil {
		t.Fatal("expected invalid fleet schema to be rejected")
	}
	if requests != 0 {
		t.Fatalf("sent %d requests for invalid summary, want 0", requests)
	}
}

func TestPushFleetRejectsPayloadAbovePhoneBoxLimit(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"key":"soptraz.signal.fleet","version":1}`))
	}))
	defer server.Close()

	summary := model.FleetSummary{
		SchemaVersion: model.FleetSummarySchemaV1,
		GeneratedAt:   time.Now().UTC(),
		Nodes:         make([]model.FleetNodeSummary, 500),
	}
	for i := range summary.Nodes {
		lastSeen := summary.GeneratedAt
		summary.Nodes[i] = model.FleetNodeSummary{
			DeviceID: fmt.Sprintf("device-%03d", i),
			Alias:    strings.Repeat("a", 128),
			Status:   model.FleetNodeOnline,
			LastSeen: &lastSeen,
			Metrics:  []model.FleetMetric{},
			Findings: []model.Finding{},
		}
	}
	if err := testPublisher(server).PushFleet(context.Background(), summary); err == nil {
		t.Fatal("expected oversized fleet payload to be rejected")
	}
	if requests != 0 {
		t.Fatalf("sent %d requests for oversized payload, want 0", requests)
	}
}

func TestPushFleetRejectsNonSuccessAndUnexpectedAcknowledgement(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
	}{
		{name: "http error", statusCode: http.StatusUnauthorized, body: `{"error":"denied"}`},
		{name: "negative acknowledgement", statusCode: http.StatusOK, body: `{"ok":false,"key":"soptraz.signal.fleet","version":123}`},
		{name: "wrong key", statusCode: http.StatusOK, body: `{"ok":true,"key":"other.key","version":123}`},
		{name: "missing version", statusCode: http.StatusOK, body: `{"ok":true,"key":"soptraz.signal.fleet","version":0}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.statusCode)
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			if err := testPublisher(server).PushFleet(context.Background(), fleetSummaryFixture()); err == nil {
				t.Fatal("expected push failure")
			}
		})
	}
}

func TestPushFleetRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", MaxFleetPushResponseBytes+1)))
	}))
	defer server.Close()
	if err := testPublisher(server).PushFleet(context.Background(), fleetSummaryFixture()); err == nil {
		t.Fatal("expected oversized response to be rejected")
	}
}
