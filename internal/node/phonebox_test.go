package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/phonebox"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

type sequencePhoneBoxReader struct {
	snapshots []phonebox.Snapshot
	index     int
}

func (r *sequencePhoneBoxReader) Read(context.Context) (phonebox.Snapshot, error) {
	if r.index >= len(r.snapshots) {
		return phonebox.Snapshot{}, context.DeadlineExceeded
	}
	snapshot := r.snapshots[r.index]
	r.index++
	return snapshot, nil
}

func TestPhoneBoxCollectorRejectsRepeatedAndRegressingSamples(t *testing.T) {
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	asset := model.AssetRef{DeviceID: "device-01", Platform: "linux", Architecture: "amd64"}
	reader := &sequencePhoneBoxReader{snapshots: []phonebox.Snapshot{
		{AgentVersion: "0.11.7", FrameAt: base, CollectedAt: base.Add(time.Second), PC: phonebox.PCSnapshot{RunID: "run-a", Seq: 10, RAMUsedGB: 4, RAMTotalGB: 8}},
		{AgentVersion: "0.11.7", FrameAt: base.Add(10 * time.Second), CollectedAt: base.Add(11 * time.Second), PC: phonebox.PCSnapshot{RunID: "run-a", Seq: 10, RAMUsedGB: 4, RAMTotalGB: 8}},
		{AgentVersion: "0.11.7", FrameAt: base.Add(20 * time.Second), CollectedAt: base.Add(21 * time.Second), PC: phonebox.PCSnapshot{RunID: "run-a", Seq: 9, RAMUsedGB: 4, RAMTotalGB: 8}},
		{AgentVersion: "0.11.7", FrameAt: base.Add(30 * time.Second), CollectedAt: base.Add(31 * time.Second), PC: phonebox.PCSnapshot{RunID: "run-a", Seq: 11, RAMUsedGB: 5, RAMTotalGB: 8}},
		{AgentVersion: "0.11.7", FrameAt: base.Add(40 * time.Second), CollectedAt: base.Add(41 * time.Second), PC: phonebox.PCSnapshot{RunID: "run-b", Seq: 1, RAMUsedGB: 6, RAMTotalGB: 8}},
	}}
	collector, err := NewPhoneBoxCollector(reader, asset)
	if err != nil {
		t.Fatalf("NewPhoneBoxCollector() error = %v", err)
	}

	first, err := collector.Collect(context.Background())
	if err != nil || len(first) != 7 {
		t.Fatalf("first Collect() = %d observations, %v; want 7 and no error", len(first), err)
	}
	for _, name := range []string{"repeated", "regressing"} {
		_, err := collector.Collect(context.Background())
		if err == nil || !strings.Contains(err.Error(), "sample did not advance") {
			t.Fatalf("%s sample error = %v, want no-advance error", name, err)
		}
	}
	next, err := collector.Collect(context.Background())
	if err != nil || len(next) != 7 {
		t.Fatalf("advanced Collect() = %d observations, %v; want 7 and no error", len(next), err)
	}
	restarted, err := collector.Collect(context.Background())
	if err != nil || len(restarted) != 7 {
		t.Fatalf("new run Collect() = %d observations, %v; want 7 and no error", len(restarted), err)
	}
}
