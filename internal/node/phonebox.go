package node

import (
	"context"
	"errors"
	"strings"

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
	return snapshot.Observations(c.asset)
}
