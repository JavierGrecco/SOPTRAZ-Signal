package relay

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeCredentialRotationAndRevocationAcrossTLSRestarts(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	credentialPath := filepath.Join(root, "credentials.json")
	statePath := filepath.Join(root, "relay-state.json")

	newStores := func() (*FileCredentialStore, *FileRelayStateStore) {
		t.Helper()
		credentials, err := OpenFileCredentialStore(credentialPath)
		if err != nil {
			t.Fatalf("OpenFileCredentialStore() error = %v", err)
		}
		state, err := OpenFileRelayStateStore(statePath)
		if err != nil {
			_ = credentials.Close()
			t.Fatalf("OpenFileRelayStateStore() error = %v", err)
		}
		return credentials, state
	}
	newHandler := func(credentials *FileCredentialStore, state *FileRelayStateStore, at time.Time) http.Handler {
		t.Helper()
		handler, err := NewNodeIngestHandler(NodeIngestConfig{
			Verifier: credentials,
			State:    state,
			Clock:    func() time.Time { return at },
		})
		if err != nil {
			t.Fatalf("NewNodeIngestHandler() error = %v", err)
		}
		return handler
	}
	newClient := func(endpoint, caBundle, token string, clock func() time.Time) *NodeRelayClient {
		t.Helper()
		client, err := NewNodeRelayClient(NodeRelayClientConfig{
			Endpoint:    endpoint,
			DeviceID:    "device-01",
			BearerToken: token,
			CABundle:    caBundle,
			Clock:       clock,
		})
		if err != nil {
			t.Fatalf("NewNodeRelayClient() error = %v", err)
		}
		t.Cleanup(client.CloseIdleConnections)
		return client
	}

	// Initial enrollment and successful delivery.
	credentials, state := newStores()
	oldToken, err := credentials.Enroll("device-01", now)
	if err != nil {
		t.Fatalf("Enroll() error = %v", err)
	}
	server, caBundle := newNodeRelayTLSTestServer(t, newHandler(credentials, state, now.Add(time.Minute)))
	client := newClient(server.URL, caBundle, oldToken, perNodeRelayTestClock(now.Add(10*time.Second)))
	firstSnapshot := validNodeBatch(now.Add(10 * time.Second)).Observations
	firstSnapshot[0].ID = "before-rotation"
	if err := client.Send(t.Context(), firstSnapshot); err != nil {
		t.Fatalf("initial credential did not deliver over TLS: %v", err)
	}

	// Match the documented operational flow: stop the service and close the
	// exclusive file stores before running local credential administration.
	client.CloseIdleConnections()
	server.Close()
	if err := credentials.Close(); err != nil {
		t.Fatalf("close credential store before rotation: %v", err)
	}
	if err := state.Close(); err != nil {
		t.Fatalf("close state store before rotation: %v", err)
	}

	credentials, err = OpenFileCredentialStore(credentialPath)
	if err != nil {
		t.Fatalf("reopen credentials for rotation: %v", err)
	}
	rotatedToken, err := credentials.Rotate("device-01", now.Add(time.Minute))
	if err != nil {
		_ = credentials.Close()
		t.Fatalf("Rotate() error = %v", err)
	}
	if rotatedToken == oldToken {
		_ = credentials.Close()
		t.Fatal("Rotate() returned the previous token")
	}
	if err := credentials.Close(); err != nil {
		t.Fatalf("close credential store after rotation: %v", err)
	}

	// Restart the Relay with the persisted rotated credential. The previous
	// token must now fail at the HTTPS ingress, while the new token succeeds.
	credentials, state = newStores()
	server, caBundle = newNodeRelayTLSTestServer(t, newHandler(credentials, state, now.Add(3*time.Minute)))
	oldClient := newClient(server.URL, caBundle, oldToken, perNodeRelayTestClock(now.Add(2*time.Minute)))
	secondSnapshot := validNodeBatch(now.Add(2 * time.Minute)).Observations
	secondSnapshot[0].ID = "after-rotation"
	if err := oldClient.Send(t.Context(), secondSnapshot); err == nil || !strings.Contains(err.Error(), "HTTP status 401") {
		t.Fatalf("superseded token error = %v, want HTTP status 401", err)
	}

	rotatedClient := newClient(server.URL, caBundle, rotatedToken, perNodeRelayTestClock(now.Add(2*time.Minute)))
	if err := rotatedClient.Send(t.Context(), secondSnapshot); err != nil {
		t.Fatalf("rotated credential did not deliver after restart: %v", err)
	}
	rotatedClient.CloseIdleConnections()
	oldClient.CloseIdleConnections()
	server.Close()
	if err := credentials.Close(); err != nil {
		t.Fatalf("close credential store before revocation: %v", err)
	}
	if err := state.Close(); err != nil {
		t.Fatalf("close state store before revocation: %v", err)
	}

	// Revoke locally while the Relay is stopped, then restart it. The revoked
	// token must remain invalid after the credential file is reopened.
	credentials, err = OpenFileCredentialStore(credentialPath)
	if err != nil {
		t.Fatalf("reopen credentials for revocation: %v", err)
	}
	if err := credentials.Revoke("device-01", now.Add(3*time.Minute)); err != nil {
		_ = credentials.Close()
		t.Fatalf("Revoke() error = %v", err)
	}
	if err := credentials.Close(); err != nil {
		t.Fatalf("close credential store after revocation: %v", err)
	}

	credentials, state = newStores()
	server, caBundle = newNodeRelayTLSTestServer(t, newHandler(credentials, state, now.Add(5*time.Minute)))
	revokedClient := newClient(server.URL, caBundle, rotatedToken, perNodeRelayTestClock(now.Add(4*time.Minute)))
	thirdSnapshot := validNodeBatch(now.Add(4 * time.Minute)).Observations
	thirdSnapshot[0].ID = "after-revocation"
	if err := revokedClient.Send(t.Context(), thirdSnapshot); err == nil || !strings.Contains(err.Error(), "HTTP status 401") {
		t.Fatalf("revoked token error = %v, want HTTP status 401", err)
	}

	snapshot, err := state.Snapshot()
	if err != nil {
		t.Fatalf("state Snapshot() error = %v", err)
	}
	if len(snapshot) != 1 || snapshot[0].DeviceID != "device-01" || snapshot[0].Sequence != 1 {
		t.Fatalf("rejected revoked token mutated the persisted device state: %+v", snapshot)
	}
	if len(snapshot[0].Observations) != 1 || snapshot[0].Observations[0].ID != "after-rotation" {
		t.Fatalf("revoked token changed the latest observation: %+v", snapshot[0].Observations)
	}
	if err := credentials.Close(); err != nil {
		t.Fatalf("close final credential store: %v", err)
	}
	if err := state.Close(); err != nil {
		t.Fatalf("close final state store: %v", err)
	}
}
