package node

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/phonebox"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

// PhoneBoxReader is the narrow interface consumed by the Node collector.
type PhoneBoxReader interface {
	Read(context.Context) (phonebox.Snapshot, error)
}

type PhoneBoxCollector struct {
	reader PhoneBoxReader
	asset  model.AssetRef

	mu         sync.Mutex
	lastRunID  string
	lastSample int64
}

func NewPhoneBoxCollector(reader PhoneBoxReader, asset model.AssetRef) (*PhoneBoxCollector, error) {
	if reader == nil {
		return nil, errors.New("PhoneBox reader is required")
	}
	if strings.TrimSpace(asset.DeviceID) == "" ||
		strings.TrimSpace(asset.Platform) == "" ||
		strings.TrimSpace(asset.Architecture) == "" {
		return nil, errors.New("asset deviceId, platform and architecture are required")
	}
	return &PhoneBoxCollector{reader: reader, asset: asset}, nil
}

func (c *PhoneBoxCollector) Collect(ctx context.Context) ([]model.Observation, error) {
	if c == nil || c.reader == nil {
		return nil, errors.New("PhoneBox collector is not configured")
	}
	snapshot, err := c.reader.Read(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(snapshot.PC.RunID) == "" || snapshot.PC.Seq < 1 {
		return nil, errors.New("PhoneBox pc snapshot is missing its runId or positive seq sample identity")
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if snapshot.PC.RunID == c.lastRunID && snapshot.PC.Seq <= c.lastSample {
		return nil, fmt.Errorf("PhoneBox SystemMonitor sample did not advance (runId unchanged, seq=%d; last=%d)", snapshot.PC.Seq, c.lastSample)
	}

	observations, err := snapshot.Observations(c.asset)
	if err != nil {
		return nil, err
	}
	c.lastRunID = snapshot.PC.RunID
	c.lastSample = snapshot.PC.Seq
	return observations, nil
}
