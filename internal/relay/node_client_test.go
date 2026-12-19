package relay

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func nodeRelayTestToken() string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, NodeCredentialBytes))
}

func newNodeRelayTLSTestServer(t *testing.T, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	certificate := server.TLS.Certificates[0].Certificate[0]
	if _, err := x509.ParseCertificate(certificate); err != nil {
		t.Fatalf("parse test server certificate: %v", err)
	}
	caBundle := filepath.Join(t.TempDir(), "relay-ca.pem")
	if err := os.WriteFile(caBundle, pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certificate,
	}), 0o600); err != nil {
		t.Fatalf("write test CA bundle: %v", err)
	}
	return server, caBundle
}

func newTestNodeRelayClient(t *testing.T, endpoint, caBundle string, clock func() time.Time) *NodeRelayClient {
	t.Helper()
	client, err := NewNodeRelayClient(NodeRelayClientConfig{
		Endpoint:    endpoint,
		DeviceID:    "device-01",
		BearerToken: nodeRelayTestToken(),
		CABundle:    caBundle,
		Clock:       clock,
	})
	if err != nil {
		t.Fatalf("NewNodeRelayClient() error = %v", err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func incrementingRelayClock() func() time.Time {
	base := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var tick int64
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
}

func writeNodeRelayAcknowledgement(w http.ResponseWriter, batch NodeBatch) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(nodeRelayAcknowledgement{
		OK:       true,
		DeviceID: batch.DeviceID,
		Sequence: batch.Sequence,
		LastSeen: batch.SentAt.Add(time.Second),
	})
}

func TestNodeRelayClientSendsOrderedSnapshotsOverVerifiedHTTPS(t *testing.T) {
	var mu sync.Mutex
	received := make([]NodeBatch, 0, 2)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			t.Error("Node Relay request was not sent over TLS")
		}
		if got := r.URL.Path; got != "/v1/nodes/device-01/observations" {
			t.Errorf("request path = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+nodeRelayTestToken() {
			t.Errorf("Authorization header = %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		batch, err := DecodeNodeBatch(r.Body)
		if err != nil {
			t.Errorf("DecodeNodeBatch() error = %v", err)
			http.Error(w, "invalid batch", http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, batch)
		mu.Unlock()
		writeNodeRelayAcknowledgement(w, batch)
	})
	server, caBundle := newNodeRelayTLSTestServer(t, handler)
	client := newTestNodeRelayClient(t, server.URL, caBundle, incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations

	for i := 0; i < 2; i++ {
		if err := client.Send(t.Context(), observations); err != nil {
			t.Fatalf("Send(%d) error = %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) != 2 {
		t.Fatalf("received batches = %d, want 2", len(received))
	}
	if received[0].Sequence != 1 || received[1].Sequence != 2 {
		t.Fatalf("sequences = %d, %d; want 1, 2", received[0].Sequence, received[1].Sequence)
	}
	if received[0].SessionID == "" || received[0].SessionID != received[1].SessionID {
		t.Fatalf("session IDs did not remain stable: %q, %q", received[0].SessionID, received[1].SessionID)
	}
}

func TestNodeRelayClientStartsNewSessionAfterAmbiguousConflict(t *testing.T) {
	var mu sync.Mutex
	received := make([]NodeBatch, 0, 2)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		batch, err := DecodeNodeBatch(r.Body)
		if err != nil {
			t.Errorf("DecodeNodeBatch() error = %v", err)
			http.Error(w, "invalid batch", http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, batch)
		count := len(received)
		mu.Unlock()
		if count == 1 {
			http.Error(w, "replay", http.StatusConflict)
			return
		}
		writeNodeRelayAcknowledgement(w, batch)
	})
	server, caBundle := newNodeRelayTLSTestServer(t, handler)
	client := newTestNodeRelayClient(t, server.URL, caBundle, incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations

	if err := client.Send(t.Context(), observations); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(received) != 2 {
		t.Fatalf("received batches = %d, want 2", len(received))
	}
	if received[0].Sequence != 1 || received[1].Sequence != 1 {
		t.Fatalf("conflict recovery sequences = %d, %d; want 1, 1", received[0].Sequence, received[1].Sequence)
	}
	if received[0].SessionID == received[1].SessionID {
		t.Fatal("conflict recovery reused the original session")
	}
	if !received[1].SentAt.After(received[0].SentAt) {
		t.Fatalf("new session sentAt %s did not advance beyond %s", received[1].SentAt, received[0].SentAt)
	}
}

func TestNodeRelayClientRetriesTemporaryUnavailable(t *testing.T) {
	var requests int
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		batch, err := DecodeNodeBatch(r.Body)
		if err != nil {
			http.Error(w, "invalid batch", http.StatusBadRequest)
			return
		}
		if requests == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeNodeRelayAcknowledgement(w, batch)
	})
	server, caBundle := newNodeRelayTLSTestServer(t, handler)
	client := newTestNodeRelayClient(t, server.URL, caBundle, incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations
	if err := client.Send(t.Context(), observations); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if requests != 2 {
		t.Fatalf("request attempts = %d, want 2", requests)
	}
}

func TestNodeRelayClientDoesNotTrustUnknownTLSCertificate(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
	}))
	defer server.Close()
	client := newTestNodeRelayClient(t, server.URL, "", incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations
	err := client.Send(t.Context(), observations)
	if err == nil {
		t.Fatal("Send() succeeded without trusting the self-signed Relay certificate")
	}
	if requests != 0 {
		t.Fatalf("untrusted TLS request reached the server %d times", requests)
	}
}

func TestNewNodeRelayClientRejectsUnsafeEndpointTokenAndDevice(t *testing.T) {
	valid := NodeRelayClientConfig{
		Endpoint:    "https://relay.example.test",
		DeviceID:    "device-01",
		BearerToken: nodeRelayTestToken(),
	}
	tests := []struct {
		name   string
		mutate func(*NodeRelayClientConfig)
	}{
		{name: "plain HTTP", mutate: func(c *NodeRelayClientConfig) { c.Endpoint = "http://relay.example.test" }},
		{name: "credentials in URL", mutate: func(c *NodeRelayClientConfig) { c.Endpoint = "https://user:pass@relay.example.test" }},
		{name: "query in URL", mutate: func(c *NodeRelayClientConfig) { c.Endpoint = "https://relay.example.test?token=secret" }},
		{name: "empty forced query", mutate: func(c *NodeRelayClientConfig) { c.Endpoint = "https://relay.example.test?" }},
		{name: "path prefix", mutate: func(c *NodeRelayClientConfig) { c.Endpoint = "https://relay.example.test/prefix" }},
		{name: "invalid bearer token", mutate: func(c *NodeRelayClientConfig) { c.BearerToken = "not-a-token" }},
		{name: "unsafe device path", mutate: func(c *NodeRelayClientConfig) { c.DeviceID = "device/name" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			test.mutate(&config)
			if _, err := NewNodeRelayClient(config); err == nil {
				t.Fatal("NewNodeRelayClient() accepted invalid configuration")
			}
		})
	}
}

func TestNodeRelayClientRejectsMalformedAcknowledgement(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintln(w, `{"ok":true,"deviceId":"other-device","sequence":1,"lastSeen":"2026-12-19T06:00:01Z"}`)
	})
	server, caBundle := newNodeRelayTLSTestServer(t, handler)
	client := newTestNodeRelayClient(t, server.URL, caBundle, incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations
	if err := client.Send(t.Context(), observations); err == nil {
		t.Fatal("Send() accepted an acknowledgement for another device")
	}
}

func TestNodeRelayClientRejectsOversizedAcknowledgement(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		batch, err := DecodeNodeBatch(r.Body)
		if err != nil {
			http.Error(w, "invalid batch", http.StatusBadRequest)
			return
		}
		writeNodeRelayAcknowledgement(w, batch)
		_, _ = fmt.Fprint(w, strings.Repeat(" ", MaxNodeRelayResponseBytes+1))
	})
	server, caBundle := newNodeRelayTLSTestServer(t, handler)
	client := newTestNodeRelayClient(t, server.URL, caBundle, incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations
	err := client.Send(t.Context(), observations)
	if err == nil || !strings.Contains(err.Error(), "response size limit") {
		t.Fatalf("Send() error = %v, want oversized acknowledgement error", err)
	}
}

func TestNodeRelayClientDoesNotFollowRedirects(t *testing.T) {
	redirectTargetRequests := 0
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetRequests++
	}))
	defer target.Close()

	redirect, caBundle := newNodeRelayTLSTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/nodes/device-01/observations", http.StatusTemporaryRedirect)
	}))
	client := newTestNodeRelayClient(t, redirect.URL, caBundle, incrementingRelayClock())
	observations := validNodeBatch(time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)).Observations
	if err := client.Send(t.Context(), observations); err == nil {
		t.Fatal("Send() unexpectedly accepted a redirect response")
	}
	if redirectTargetRequests != 0 {
		t.Fatalf("redirect target was contacted %d times", redirectTargetRequests)
	}
}

func TestNodeRelayClientEndToEndWithTLSRelayAndAtomicState(t *testing.T) {
	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	root := t.TempDir()
	credentials, err := OpenFileCredentialStore(filepath.Join(root, "credentials.json"))
	if err != nil {
		t.Fatalf("OpenFileCredentialStore() error = %v", err)
	}
	t.Cleanup(func() { _ = credentials.Close() })
	token, err := credentials.Enroll("device-01", now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("Enroll() error = %v", err)
	}

	state, err := OpenFileRelayStateStore(filepath.Join(root, "relay-state.json"))
	if err != nil {
		t.Fatalf("OpenFileRelayStateStore() error = %v", err)
	}
	t.Cleanup(func() { _ = state.Close() })
	handler, err := NewNodeIngestHandler(NodeIngestConfig{
		Verifier: credentials,
		State:    state,
		Clock:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewNodeIngestHandler() error = %v", err)
	}
	server, caBundle := newNodeRelayTLSTestServer(t, handler)
	client, err := NewNodeRelayClient(NodeRelayClientConfig{
		Endpoint:    server.URL,
		DeviceID:    "device-01",
		BearerToken: token,
		CABundle:    caBundle,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewNodeRelayClient() error = %v", err)
	}
	t.Cleanup(client.CloseIdleConnections)

	batch := validNodeBatch(now)
	if err := client.Send(t.Context(), batch.Observations); err != nil {
		t.Fatalf("NodeRelayClient.Send() error = %v", err)
	}
	snapshot, err := state.Snapshot()
	if err != nil {
		t.Fatalf("state Snapshot() error = %v", err)
	}
	if len(snapshot) != 1 {
		t.Fatalf("stored nodes = %d, want 1", len(snapshot))
	}
	if snapshot[0].DeviceID != "device-01" || snapshot[0].Sequence != 1 {
		t.Fatalf("unexpected stored node identity/replay position: %+v", snapshot[0])
	}
	if len(snapshot[0].Observations) != len(batch.Observations) {
		t.Fatalf("stored observations = %d, want %d", len(snapshot[0].Observations), len(batch.Observations))
	}
}
