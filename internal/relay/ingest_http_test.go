package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type ingestTestEnv struct {
	server      *httptest.Server
	credentials *FileCredentialStore
	state       *FileRelayStateStore
	token       string
	now         time.Time
}

func newIngestTestEnv(t *testing.T, ratePerMinute float64, burst int) *ingestTestEnv {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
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
		Verifier:          credentials,
		State:             state,
		Clock:             func() time.Time { return now },
		RequestsPerMinute: ratePerMinute,
		RequestBurst:      burst,
	})
	if err != nil {
		t.Fatalf("NewNodeIngestHandler() error = %v", err)
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)

	return &ingestTestEnv{
		server:      server,
		credentials: credentials,
		state:       state,
		token:       token,
		now:         now,
	}
}

func postNodeBatch(t *testing.T, env *ingestTestEnv, token, deviceID string, body []byte, contentType string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost,
		env.server.URL+"/v1/nodes/"+deviceID+"/observations",
		bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", contentType)
	response, err := env.server.Client().Do(request)
	if err != nil {
		t.Fatalf("send ingest request: %v", err)
	}
	return response
}

func mustMarshalBatch(t *testing.T, batch NodeBatch) []byte {
	t.Helper()
	body, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestNodeIngestHandlerAcceptsTLSBatchAndPersistsBeforeAck(t *testing.T) {
	env := newIngestTestEnv(t, 120, 20)
	batch := validNodeBatch(env.now)
	response := postNodeBatch(t, env, env.token, "device-01", mustMarshalBatch(t, batch), "application/json")
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("status = %d, want 200; body=%s", response.StatusCode, body)
	}
	var acknowledgement ingestAcknowledgement
	if err := json.NewDecoder(response.Body).Decode(&acknowledgement); err != nil {
		t.Fatalf("decode acknowledgement: %v", err)
	}
	if !acknowledgement.OK || acknowledgement.DeviceID != "device-01" || acknowledgement.Sequence != 1 {
		t.Fatalf("unexpected acknowledgement: %+v", acknowledgement)
	}
	if acknowledgement.LastSeen.IsZero() {
		t.Fatal("acknowledgement lastSeen is missing")
	}

	snapshot, err := env.state.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != 1 || snapshot[0].Sequence != 1 || len(snapshot[0].Observations) != 1 {
		t.Fatalf("Node state was not persisted before ACK: %#v", snapshot)
	}
}

func TestNodeIngestHandlerRejectsReplayWithConflict(t *testing.T) {
	env := newIngestTestEnv(t, 120, 20)
	body := mustMarshalBatch(t, validNodeBatch(env.now))

	first := postNodeBatch(t, env, env.token, "device-01", body, "application/json")
	_ = first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", first.StatusCode)
	}
	second := postNodeBatch(t, env, env.token, "device-01", body, "application/json")
	defer func() { _ = second.Body.Close() }()
	if second.StatusCode != http.StatusConflict {
		t.Fatalf("replay status = %d, want 409", second.StatusCode)
	}
}

func TestNodeIngestHandlerRejectsInvalidCredentialsAndIdentityMismatch(t *testing.T) {
	env := newIngestTestEnv(t, 120, 20)
	body := mustMarshalBatch(t, validNodeBatch(env.now))

	invalid := postNodeBatch(t, env, "not-a-token", "device-01", body, "application/json")
	_ = invalid.Body.Close()
	if invalid.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid credential status = %d, want 401", invalid.StatusCode)
	}

	wrongPath := postNodeBatch(t, env, env.token, "device-02", body, "application/json")
	_ = wrongPath.Body.Close()
	if wrongPath.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong path device status = %d, want 403", wrongPath.StatusCode)
	}

	spoofed := validNodeBatch(env.now)
	spoofed.DeviceID = "device-02"
	spoofed.Observations[0].Asset.DeviceID = "device-02"
	spoofedBody := mustMarshalBatch(t, spoofed)
	wrongEnvelope := postNodeBatch(t, env, env.token, "device-01", spoofedBody, "application/json")
	defer func() { _ = wrongEnvelope.Body.Close() }()
	if wrongEnvelope.StatusCode != http.StatusForbidden {
		t.Fatalf("spoofed envelope status = %d, want 403", wrongEnvelope.StatusCode)
	}

	snapshot, err := env.state.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != 0 {
		t.Fatalf("unauthorized requests changed state: %#v", snapshot)
	}
}

func TestNodeIngestHandlerRequiresTLSMethodAndJSON(t *testing.T) {
	env := newIngestTestEnv(t, 120, 20)
	body := mustMarshalBatch(t, validNodeBatch(env.now))

	plain := httptest.NewServer(env.server.Config.Handler)
	defer plain.Close()
	request, err := http.NewRequest(http.MethodPost, plain.URL+"/v1/nodes/device-01/observations", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+env.token)
	request.Header.Set("Content-Type", "application/json")
	plainResponse, err := plain.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = plainResponse.Body.Close()
	if plainResponse.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("plain HTTP status = %d, want 426", plainResponse.StatusCode)
	}

	getRequest, err := http.NewRequest(http.MethodGet, env.server.URL+"/v1/nodes/device-01/observations", nil)
	if err != nil {
		t.Fatal(err)
	}
	getResponse, err := env.server.Client().Do(getRequest)
	if err != nil {
		t.Fatal(err)
	}
	_ = getResponse.Body.Close()
	if getResponse.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", getResponse.StatusCode)
	}

	wrongType := postNodeBatch(t, env, env.token, "device-01", body, "text/plain")
	defer func() { _ = wrongType.Body.Close() }()
	if wrongType.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type status = %d, want 415", wrongType.StatusCode)
	}
}

func TestNodeIngestHandlerRejectsOversizedMalformedAndStaleBatches(t *testing.T) {
	env := newIngestTestEnv(t, 120, 20)

	oversized := postNodeBatch(t, env, env.token, "device-01",
		[]byte(strings.Repeat(" ", MaxNodeBatchBytes+1)), "application/json")
	_ = oversized.Body.Close()
	if oversized.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", oversized.StatusCode)
	}

	malformed := postNodeBatch(t, env, env.token, "device-01", []byte("{"), "application/json")
	_ = malformed.Body.Close()
	if malformed.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d, want 400", malformed.StatusCode)
	}

	stale := validNodeBatch(env.now.Add(-NodeBatchMaxAge - time.Second))
	staleResponse := postNodeBatch(t, env, env.token, "device-01", mustMarshalBatch(t, stale), "application/json")
	_ = staleResponse.Body.Close()
	if staleResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("stale batch status = %d, want 400", staleResponse.StatusCode)
	}
}

func TestNodeIngestHandlerAppliesPerNodeRateLimit(t *testing.T) {
	env := newIngestTestEnv(t, 1, 1)
	body := mustMarshalBatch(t, validNodeBatch(env.now))

	first := postNodeBatch(t, env, env.token, "device-01", body, "application/json")
	_ = first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", first.StatusCode)
	}
	second := postNodeBatch(t, env, env.token, "device-01", body, "application/json")
	defer func() { _ = second.Body.Close() }()
	if second.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want 429", second.StatusCode)
	}
	if got := second.Header.Get("Retry-After"); got == "" {
		t.Fatal("rate limited response is missing Retry-After")
	}
}

type ingestTestVerifier struct{}

func (ingestTestVerifier) Authenticate(token string) (string, error) {
	if token == "valid-test-token" {
		return "device-01", nil
	}
	return "", ErrInvalidNodeCredential
}

type ingestTestAcceptor struct {
	err error
}

func (a ingestTestAcceptor) Accept(NodeBatch, time.Time) error {
	return a.err
}

func TestNewNodeIngestHandlerRejectsUnboundedConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		config NodeIngestConfig
	}{
		{name: "too many concurrent requests", config: NodeIngestConfig{MaxConcurrent: MaxRelayConcurrentRequests + 1}},
		{name: "too many requests per minute", config: NodeIngestConfig{RequestsPerMinute: MaxRelayRequestsPerMinute + 1}},
		{name: "infinite request rate", config: NodeIngestConfig{RequestsPerMinute: math.Inf(1)}},
		{name: "nan request rate", config: NodeIngestConfig{RequestsPerMinute: math.NaN()}},
		{name: "too large request burst", config: NodeIngestConfig{RequestBurst: MaxRelayRequestBurst + 1}},
		{name: "negative concurrency", config: NodeIngestConfig{MaxConcurrent: -1}},
		{name: "negative request rate", config: NodeIngestConfig{RequestsPerMinute: -1}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := test.config
			config.Verifier = ingestTestVerifier{}
			config.State = ingestTestAcceptor{}
			if _, err := NewNodeIngestHandler(config); err == nil {
				t.Fatal("NewNodeIngestHandler() accepted unbounded configuration")
			}
		})
	}
}

func TestNodeIngestHandlerMapsStatePersistenceAndReplayFailures(t *testing.T) {
	for _, test := range []struct {
		name       string
		err        error
		wantStatus int
	}{
		{name: "persistence unavailable", err: ErrRelayStatePersistence, wantStatus: http.StatusServiceUnavailable},
		{name: "replay rejected", err: ErrReplayRejected, wantStatus: http.StatusConflict},
		{name: "state capacity", err: ErrNodeStateCapacity, wantStatus: http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
			handler, err := NewNodeIngestHandler(NodeIngestConfig{
				Verifier: ingestTestVerifier{},
				State:    ingestTestAcceptor{err: test.err},
				Clock:    func() time.Time { return now },
			})
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewTLSServer(handler)
			defer server.Close()
			body, err := json.Marshal(validNodeBatch(now))
			if err != nil {
				t.Fatal(err)
			}
			request, err := http.NewRequest(http.MethodPost, server.URL+"/v1/nodes/device-01/observations", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer valid-test-token")
			request.Header.Set("Content-Type", "application/json")
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != test.wantStatus {
				t.Fatalf("status = %d, want %d", response.StatusCode, test.wantStatus)
			}
		})
	}
}
