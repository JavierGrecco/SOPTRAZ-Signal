package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

type fixedCollector struct {
	observations []model.Observation
	err          error
}

func (c fixedCollector) Collect(context.Context) ([]model.Observation, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.observations, nil
}

func testObservation(name string, observedAt, collectedAt time.Time) model.Observation {
	return model.Observation{
		SchemaVersion: model.ObservationSchemaV1,
		ID:            "obs-" + name,
		Asset: model.AssetRef{
			DeviceID: "device-01", Platform: "linux", Architecture: "amd64",
		},
		Producer: model.ProducerRef{
			Product: model.ProductPhoneBox, Component: "agent", Version: "0.11.7",
			AdapterID: "phonebox-local-state", AdapterVersion: "0.1.0",
			CollectorFamily: "phonebox.system-monitor", MeasurementPath: "GET /api/state pc." + name,
			IndependenceGroup: "unknown",
		},
		Metric: model.Metric{
			Name: name, Value: json.RawMessage("1"), Unit: "count",
			Scope: model.ScopeHost, Availability: model.AvailabilityAvailable,
		},
		ObservedAt: observedAt, CollectedAt: collectedAt, SampleCount: 1,
		Coverage: model.CoveragePartial,
	}
}

func TestStoreAppliesSortedCopyOfLatestObservations(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	store := NewStore()
	observations := []model.Observation{
		testObservation("z.metric", now, now),
		testObservation("a.metric", now, now),
	}
	if err := store.Apply(observations); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}

	snapshot := store.Snapshot()
	if len(snapshot) != 2 || snapshot[0].Metric.Name != "a.metric" || snapshot[1].Metric.Name != "z.metric" {
		t.Fatalf("Snapshot() order/content = %#v", snapshot)
	}
	snapshot[0].Metric.Value[0] = '9'
	if got := string(store.Snapshot()[0].Metric.Value); got != "1" {
		t.Fatalf("Snapshot() exposed mutable internal bytes: %q", got)
	}
}

func TestStoreRejectsStaleBatchWithoutPartialMutation(t *testing.T) {
	store := NewStore()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if err := store.Apply([]model.Observation{testObservation("a.metric", now, now)}); err != nil {
		t.Fatal(err)
	}

	older := now.Add(-time.Minute)
	err := store.Apply([]model.Observation{
		testObservation("b.metric", now, now),
		testObservation("a.metric", older, now),
	})
	if err == nil || !strings.Contains(err.Error(), "stale observation") {
		t.Fatalf("Apply() error = %v, want stale observation error", err)
	}
	if got := len(store.Snapshot()); got != 1 {
		t.Fatalf("store changed partially after rejected batch: got %d entries, want 1", got)
	}
}

func TestRunnerOnceEmitsOneSelfContainedFrame(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	var output bytes.Buffer
	runner := Runner{
		Source: fixedCollector{observations: []model.Observation{
			testObservation("cpu.utilization", now, now),
			testObservation("memory.used", now, now),
		}},
		Store: NewStore(), Interval: 30 * time.Second, Output: &output,
	}

	if err := runner.Run(context.Background(), true); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	var frame []model.Observation
	if err := json.NewDecoder(&output).Decode(&frame); err != nil {
		t.Fatalf("decode emitted frame: %v", err)
	}
	if len(frame) != 2 {
		t.Fatalf("frame contains %d observations, want 2", len(frame))
	}
	if len(runner.Store.Snapshot()) != 2 {
		t.Fatalf("store contains %d observations, want 2", len(runner.Store.Snapshot()))
	}
	if strings.Count(strings.TrimSpace(output.String()), "\n") != 0 {
		t.Fatalf("one-shot output should contain exactly one NDJSON frame: %q", output.String())
	}
}

func TestRunnerOnceReturnsCollectionError(t *testing.T) {
	var output bytes.Buffer
	runner := Runner{
		Source: fixedCollector{err: errors.New("PhoneBox unavailable")},
		Store:  NewStore(), Interval: 30 * time.Second, Output: &output,
	}
	if err := runner.Run(context.Background(), true); err == nil || !strings.Contains(err.Error(), "PhoneBox unavailable") {
		t.Fatalf("Run() error = %v, want collection error", err)
	}
	if output.Len() != 0 {
		t.Fatalf("failed poll emitted a frame: %q", output.String())
	}
}

func TestRunnerRejectsIntervalsBelowMinimum(t *testing.T) {
	runner := Runner{
		Source: fixedCollector{observations: []model.Observation{}},
		Store:  NewStore(), Interval: 19 * time.Second, Output: &bytes.Buffer{},
	}
	if err := runner.Run(context.Background(), true); err == nil {
		t.Fatal("expected a too-fast poll interval to be rejected")
	}
}
