package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func validNodeBatch(now time.Time) NodeBatch {
	return NodeBatch{
		SchemaVersion: NodeBatchSchemaV1,
		DeviceID:      "device-01",
		SessionID:     "0123456789abcdefghijklmnopqrstuv",
		Sequence:      1,
		SentAt:        now,
		Observations: []model.Observation{{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            "obs-01",
			Asset: model.AssetRef{
				DeviceID:     "device-01",
				Platform:     "linux",
				Architecture: "amd64",
			},
			Producer: model.ProducerRef{
				Product:           model.ProductPhoneBox,
				Component:         "PhoneBox Agent",
				Version:           "0.11.7",
				AdapterID:         "phonebox-local",
				AdapterVersion:    "0.1.0",
				CollectorFamily:   "phonebox-system-monitor",
				MeasurementPath:   "local-api",
				IndependenceGroup: "phonebox-system-monitor",
			},
			Metric: model.Metric{
				Name:         "cpu.utilization",
				Value:        json.RawMessage("42"),
				Unit:         "percent",
				Scope:        model.ScopeHost,
				Availability: model.AvailabilityAvailable,
			},
			ObservedAt:  now,
			CollectedAt: now,
			SampleCount: 1,
			Coverage:    model.CoverageComplete,
		}},
	}
}

func TestDecodeNodeBatchAcceptsValidBatch(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	encoded, err := json.Marshal(validNodeBatch(now))
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeNodeBatch(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("DecodeNodeBatch() error = %v", err)
	}
	if got.DeviceID != "device-01" || got.Sequence != 1 || len(got.Observations) != 1 {
		t.Fatalf("decoded unexpected batch: %#v", got)
	}
}

func TestDecodeNodeBatchRejectsUnknownFieldsAndTrailingJSON(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	encoded, err := json.Marshal(validNodeBatch(now))
	if err != nil {
		t.Fatal(err)
	}

	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatal(err)
	}
	object["unexpected"] = true
	withUnknown, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		data []byte
	}{
		{name: "unknown field", data: withUnknown},
		{name: "second JSON value", data: append(append([]byte{}, encoded...), []byte("\n{}")...)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := DecodeNodeBatch(bytes.NewReader(test.data)); err == nil {
				t.Fatal("DecodeNodeBatch() succeeded, want an error")
			}
		})
	}
}

func TestDecodeNodeBatchRejectsOversizedBody(t *testing.T) {
	body := strings.NewReader(strings.Repeat(" ", MaxNodeBatchBytes+1))
	if _, err := DecodeNodeBatch(body); err == nil {
		t.Fatal("DecodeNodeBatch() accepted an oversized body")
	}
}

func TestDecodeNodeBatchRejectsNilReader(t *testing.T) {
	if _, err := DecodeNodeBatch(nil); err == nil {
		t.Fatal("DecodeNodeBatch(nil) succeeded, want an error")
	}
}

func TestNodeBatchValidateRejectsInvalidEnvelopeAndObservations(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		mutate func(*NodeBatch)
	}{
		{name: "wrong schema", mutate: func(b *NodeBatch) { b.SchemaVersion = "signal.node-batch.v2" }},
		{name: "missing device", mutate: func(b *NodeBatch) { b.DeviceID = " " }},
		{name: "invalid session", mutate: func(b *NodeBatch) { b.SessionID = "short" }},
		{name: "invalid session character", mutate: func(b *NodeBatch) { b.SessionID = "0123456789abcdefghijklmn/=" }},
		{name: "zero sequence", mutate: func(b *NodeBatch) { b.Sequence = 0 }},
		{name: "missing sentAt", mutate: func(b *NodeBatch) { b.SentAt = time.Time{} }},
		{name: "null observations", mutate: func(b *NodeBatch) { b.Observations = nil }},
		{name: "empty observations", mutate: func(b *NodeBatch) { b.Observations = []model.Observation{} }},
		{name: "device mismatch", mutate: func(b *NodeBatch) { b.Observations[0].Asset.DeviceID = "other-device" }},
		{name: "duplicate observation id", mutate: func(b *NodeBatch) { b.Observations = append(b.Observations, b.Observations[0]) }},
		{name: "future observation", mutate: func(b *NodeBatch) { b.Observations[0].ObservedAt = b.SentAt.Add(NodeBatchMaxFutureSkew + time.Second) }},
		{name: "too many observations", mutate: func(b *NodeBatch) {
			b.Observations = make([]model.Observation, MaxNodeBatchObservations+1)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			batch := validNodeBatch(now)
			test.mutate(&batch)
			if err := batch.Validate(); err == nil {
				t.Fatal("Validate() succeeded, want an error")
			}
		})
	}
}

func TestNodeBatchValidateFreshnessBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		sentAt  time.Time
		wantErr bool
	}{
		{name: "at maximum age", sentAt: now.Add(-NodeBatchMaxAge)},
		{name: "too old", sentAt: now.Add(-NodeBatchMaxAge - time.Nanosecond), wantErr: true},
		{name: "at future skew", sentAt: now.Add(NodeBatchMaxFutureSkew)},
		{name: "too far future", sentAt: now.Add(NodeBatchMaxFutureSkew + time.Nanosecond), wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			batch := validNodeBatch(test.sentAt)
			err := batch.ValidateFreshness(now)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateFreshness() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestMemoryReplayGuardRejectsRepeatedAndRegressingBatches(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	guard := NewMemoryReplayGuard()
	first := validNodeBatch(now)
	if err := guard.Accept(first, now); err != nil {
		t.Fatalf("first Accept() error = %v", err)
	}
	if err := guard.Accept(first, now); err == nil {
		t.Fatal("replayed batch was accepted")
	}

	second := validNodeBatch(now.Add(time.Second))
	second.Sequence = 2
	if err := guard.Accept(second, now.Add(time.Second)); err != nil {
		t.Fatalf("next sequence was rejected: %v", err)
	}

	regressed := validNodeBatch(now.Add(2 * time.Second))
	if err := guard.Accept(regressed, now.Add(2*time.Second)); err == nil {
		t.Fatal("regressing sequence was accepted")
	}
}

func TestMemoryReplayGuardRequiresNewSessionToStartAtOne(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	guard := NewMemoryReplayGuard()
	first := validNodeBatch(now)
	if err := guard.Accept(first, now); err != nil {
		t.Fatal(err)
	}

	newSession := validNodeBatch(now.Add(time.Second))
	newSession.SessionID = "fedcba9876543210fedcba9876543210"
	if err := guard.Accept(newSession, now.Add(time.Second)); err != nil {
		t.Fatalf("new session at sequence 1 was rejected: %v", err)
	}

	badSession := validNodeBatch(now.Add(2 * time.Second))
	badSession.SessionID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	badSession.Sequence = 2
	if err := guard.Accept(badSession, now.Add(2*time.Second)); err == nil {
		t.Fatal("new session starting above sequence 1 was accepted")
	}
}

func TestMemoryReplayGuardBoundsDeviceState(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	guard := NewMemoryReplayGuard()
	for index := 0; index < MaxRelayDevices; index++ {
		deviceID := fmt.Sprintf("device-%03d", index)
		batch := validNodeBatch(now.Add(time.Duration(index) * time.Millisecond))
		batch.DeviceID = deviceID
		batch.Observations[0].Asset.DeviceID = deviceID
		if err := guard.Accept(batch, now.Add(time.Duration(index)*time.Millisecond)); err != nil {
			t.Fatalf("Accept() for %s: %v", deviceID, err)
		}
	}
	last := validNodeBatch(now.Add(time.Second))
	last.DeviceID = "device-over-limit"
	last.Observations[0].Asset.DeviceID = last.DeviceID
	if err := guard.Accept(last, now.Add(time.Second)); err == nil {
		t.Fatal("guard accepted a device beyond its configured hard cap")
	}
}

func TestNodeBatchRejectsDeviceIDsThatAreNotURLSafe(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for _, deviceID := range []string{"", "-device", "_device", "device/name", "device name", "device?query", "máquina"} {
		batch := validNodeBatch(now)
		batch.DeviceID = deviceID
		batch.Observations[0].Asset.DeviceID = deviceID
		if err := batch.Validate(); err == nil {
			t.Errorf("NodeBatch.Validate() accepted unsafe device ID %q", deviceID)
		}
	}
}
