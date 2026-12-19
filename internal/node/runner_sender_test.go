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

type senderTestCollector struct {
	observations []model.Observation
}

func (c senderTestCollector) Collect(context.Context) ([]model.Observation, error) {
	return c.observations, nil
}

type senderTestSink struct {
	observations []model.Observation
	err          error
	calls        int
}

func (s *senderTestSink) Send(_ context.Context, observations []model.Observation) error {
	s.calls++
	s.observations = observations
	return s.err
}

func senderTestObservation(now time.Time) model.Observation {
	return model.Observation{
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
	}
}

func TestRunnerSendsTheSameSnapshotItWritesLocally(t *testing.T) {
	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	observations := []model.Observation{senderTestObservation(now)}
	sender := &senderTestSink{}
	var output bytes.Buffer
	runner := Runner{
		Source:      senderTestCollector{observations: observations},
		Store:       NewStore(),
		Sender:      sender,
		Interval:    MinPollInterval,
		Output:      &output,
		ErrorOutput: &bytes.Buffer{},
	}
	if err := runner.Run(context.Background(), true); err != nil {
		t.Fatalf("Runner.Run() error = %v", err)
	}
	if sender.calls != 1 || len(sender.observations) != 1 {
		t.Fatalf("sender calls/observations = %d/%d, want 1/1", sender.calls, len(sender.observations))
	}
	if sender.observations[0].ID != observations[0].ID {
		t.Fatalf("sent observation ID = %q, want %q", sender.observations[0].ID, observations[0].ID)
	}
	var written []model.Observation
	if err := json.Unmarshal(output.Bytes(), &written); err != nil {
		t.Fatalf("decode local NDJSON frame: %v", err)
	}
	if len(written) != 1 || written[0].ID != sender.observations[0].ID {
		t.Fatalf("local frame and sent snapshot differ: local=%+v sent=%+v", written, sender.observations)
	}
}

func TestRunnerReportsSenderFailureAfterPreservingLocalFrame(t *testing.T) {
	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	sender := &senderTestSink{err: errors.New("Relay unavailable")}
	var output bytes.Buffer
	var errorOutput bytes.Buffer
	runner := Runner{
		Source:      senderTestCollector{observations: []model.Observation{senderTestObservation(now)}},
		Store:       NewStore(),
		Sender:      sender,
		Interval:    MinPollInterval,
		Output:      &output,
		ErrorOutput: &errorOutput,
	}
	err := runner.Run(context.Background(), true)
	if err == nil || !strings.Contains(err.Error(), "Relay unavailable") {
		t.Fatalf("Runner.Run() error = %v, want sender error", err)
	}
	if output.Len() == 0 {
		t.Fatal("local NDJSON frame was not preserved after Relay send failure")
	}
	if sender.calls != 1 {
		t.Fatalf("sender calls = %d, want 1", sender.calls)
	}
}
