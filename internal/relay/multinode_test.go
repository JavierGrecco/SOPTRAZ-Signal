package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func perNodeRelayTestClock(start time.Time) func() time.Time {
	var mu sync.Mutex
	current := start
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		current = current.Add(time.Second)
		return current
	}
}

func multiNodeTestObservations(deviceID string, value int, observedAt time.Time) []model.Observation {
	observation := validNodeBatch(observedAt).Observations[0]
	observation.ID = "obs-" + deviceID
	observation.Asset.DeviceID = deviceID
	observation.Metric.Value = json.RawMessage(fmt.Sprintf("%d", value))
	return []model.Observation{observation}
}

func TestTwoNodeClientsShareRelayWithoutCrossDeviceStateOrCredentials(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()

	credentials, err := OpenFileCredentialStore(filepath.Join(root, "credentials.json"))
	if err != nil {
		t.Fatalf("OpenFileCredentialStore() error = %v", err)
	}
	t.Cleanup(func() { _ = credentials.Close() })

	tokenA, err := credentials.Enroll("node-alpha", now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("Enroll(node-alpha) error = %v", err)
	}
	tokenB, err := credentials.Enroll("node-beta", now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("Enroll(node-beta) error = %v", err)
	}
	if tokenA == tokenB {
		t.Fatal("independent Nodes received the same bearer token")
	}
	if authenticated, err := credentials.Authenticate(tokenA); err != nil || authenticated != "node-alpha" {
		t.Fatalf("Authenticate(node-alpha token) = %q, %v", authenticated, err)
	}
	if authenticated, err := credentials.Authenticate(tokenB); err != nil || authenticated != "node-beta" {
		t.Fatalf("Authenticate(node-beta token) = %q, %v", authenticated, err)
	}

	statePath := filepath.Join(root, "relay-state.json")
	state, err := OpenFileRelayStateStore(statePath)
	if err != nil {
		t.Fatalf("OpenFileRelayStateStore() error = %v", err)
	}
	t.Cleanup(func() { _ = state.Close() })

	handler, err := NewNodeIngestHandler(NodeIngestConfig{
		Verifier: credentials,
		State:    state,
		Clock:    func() time.Time { return now.Add(time.Minute) },
	})
	if err != nil {
		t.Fatalf("NewNodeIngestHandler() error = %v", err)
	}
	server, caBundle := newNodeRelayTLSTestServer(t, handler)

	newClient := func(deviceID, token string) *NodeRelayClient {
		t.Helper()
		client, err := NewNodeRelayClient(NodeRelayClientConfig{
			Endpoint:    server.URL,
			DeviceID:    deviceID,
			BearerToken: token,
			CABundle:    caBundle,
			Clock:       perNodeRelayTestClock(now),
		})
		if err != nil {
			t.Fatalf("NewNodeRelayClient(%s) error = %v", deviceID, err)
		}
		t.Cleanup(client.CloseIdleConnections)
		return client
	}

	clients := []struct {
		deviceID string
		token    string
		value    int
	}{
		{deviceID: "node-alpha", token: tokenA, value: 41},
		{deviceID: "node-beta", token: tokenB, value: 73},
	}

	var wait sync.WaitGroup
	errorsFound := make(chan error, len(clients))
	for _, node := range clients {
		node := node
		client := newClient(node.deviceID, node.token)
		wait.Add(1)
		go func() {
			defer wait.Done()
			for sample := 0; sample < 2; sample++ {
				observations := multiNodeTestObservations(node.deviceID, node.value+sample, now.Add(time.Duration(sample)*time.Second))
				if err := client.Send(t.Context(), observations); err != nil {
					errorsFound <- fmt.Errorf("%s send %d: %w", node.deviceID, sample+1, err)
					return
				}
			}
		}()
	}
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Errorf("Node sender error: %v", err)
	}
	if t.Failed() {
		return
	}

	// A valid token for one Node must not authorize a different Node's route,
	// even when the submitted batch and its observations claim that other ID.
	spoofed := validNodeBatch(now.Add(30 * time.Second))
	spoofed.DeviceID = "node-beta"
	spoofed.Observations[0].Asset.DeviceID = "node-beta"
	spoofed.Observations[0].ID = "spoofed-node-beta"
	body, err := json.Marshal(spoofed)
	if err != nil {
		t.Fatalf("marshal cross-device batch: %v", err)
	}
	request, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		server.URL+"/v1/nodes/node-beta/observations",
		bytes.NewReader(body),
	)
	if err != nil {
		t.Fatalf("create cross-device request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+tokenA)
	request.Header.Set("Content-Type", "application/json")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatalf("send cross-device request: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-device credential status = %d, want %d", response.StatusCode, http.StatusForbidden)
	}

	snapshot, err := state.Snapshot()
	if err != nil {
		t.Fatalf("state Snapshot() error = %v", err)
	}
	if len(snapshot) != 2 {
		t.Fatalf("stored Nodes = %d, want 2: %+v", len(snapshot), snapshot)
	}
	statesByDevice := make(map[string]RelayNodeState, len(snapshot))
	for _, node := range snapshot {
		statesByDevice[node.DeviceID] = node
	}
	for _, expected := range clients {
		stored, exists := statesByDevice[expected.deviceID]
		if !exists {
			t.Errorf("Relay state is missing %s", expected.deviceID)
			continue
		}
		if stored.Sequence != 2 {
			t.Errorf("%s sequence = %d, want 2", expected.deviceID, stored.Sequence)
		}
		if len(stored.Observations) != 1 {
			t.Errorf("%s observations = %d, want 1", expected.deviceID, len(stored.Observations))
			continue
		}
		observation := stored.Observations[0]
		if observation.Asset.DeviceID != expected.deviceID {
			t.Errorf("%s stored observation belongs to %q", expected.deviceID, observation.Asset.DeviceID)
		}
		wantValue := fmt.Sprintf("%d", expected.value+1)
		if string(observation.Metric.Value) != wantValue {
			t.Errorf("%s latest metric value = %s, want %s", expected.deviceID, observation.Metric.Value, wantValue)
		}
	}

	// Reopen the same file after closing the live store to verify both device
	// positions and latest observations survive a normal Relay restart.
	if err := state.Close(); err != nil {
		t.Fatalf("close Relay state: %v", err)
	}
	reopened, err := OpenFileRelayStateStore(statePath)
	if err != nil {
		t.Fatalf("reopen Relay state after simulated restart: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	recovered, err := reopened.Snapshot()
	if err != nil {
		t.Fatalf("recovered state Snapshot() error = %v", err)
	}
	if len(recovered) != 2 {
		t.Fatalf("recovered Nodes = %d, want 2", len(recovered))
	}
	for _, node := range recovered {
		if node.Sequence != 2 || len(node.Observations) != 1 {
			t.Errorf("unexpected recovered state for %s: sequence=%d observations=%d", node.DeviceID, node.Sequence, len(node.Observations))
		}
	}
}
