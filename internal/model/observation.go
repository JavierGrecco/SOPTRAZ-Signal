package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	ObservationSchemaV1 = "signal.observation.v1"
	MaxObservationBytes = 256 * 1024
)

type Product string

const (
	ProductSOPTRAZ Product = "soptraz"
	ProductPhoneBox Product = "phonebox"
	ProductSignal Product = "signal"
	ProductOther Product = "other"
)

type Availability string

const (
	AvailabilityAvailable   Availability = "available"
	AvailabilityPartial     Availability = "partial"
	AvailabilityUnknown     Availability = "unknown"
	AvailabilityUnavailable Availability = "unavailable"
	AvailabilityUnsupported Availability = "unsupported"
	AvailabilityBlocked     Availability = "blocked"
	AvailabilityError       Availability = "error"
)

type Coverage string

const (
	CoverageComplete Coverage = "complete"
	CoveragePartial  Coverage = "partial"
	CoverageUnknown  Coverage = "unknown"
)

type Scope string

const (
	ScopeHost        Scope = "host"
	ScopeProcess     Scope = "process"
	ScopeDevice      Scope = "device"
	ScopeVolume      Scope = "volume"
	ScopeInterface   Scope = "interface"
	ScopeService     Scope = "service"
	ScopeApplication Scope = "application"
)

type Observation struct {
	SchemaVersion string       `json:"schemaVersion"`
	ID            string       `json:"id"`
	Asset         AssetRef     `json:"asset"`
	Producer      ProducerRef  `json:"producer"`
	Metric        Metric       `json:"metric"`
	ObservedAt    time.Time    `json:"observedAt"`
	CollectedAt   time.Time    `json:"collectedAt"`
	Window        *TimeWindow  `json:"window,omitempty"`
	SampleCount   int          `json:"sampleCount"`
	Coverage      Coverage     `json:"coverage"`
	Limitations   []string     `json:"limitations,omitempty"`
}

type AssetRef struct {
	DeviceID     string `json:"deviceId"`
	Alias        string `json:"alias,omitempty"`
	Platform     string `json:"platform"`
	Architecture string `json:"architecture"`
}

type ProducerRef struct {
	Product             Product `json:"product"`
	Component           string  `json:"component"`
	Version             string  `json:"version"`
	AdapterID           string  `json:"adapterId"`
	AdapterVersion      string  `json:"adapterVersion"`
	CollectorFamily     string  `json:"collectorFamily"`
	MeasurementPath     string  `json:"measurementPath"`
	IndependenceGroup   string  `json:"independenceGroup"`
}

type Metric struct {
	Name         string          `json:"name"`
	Value        json.RawMessage `json:"value"`
	Unit         string          `json:"unit"`
	Scope        Scope           `json:"scope"`
	ScopeID      string          `json:"scopeId,omitempty"`
	Availability Availability    `json:"availability"`
}

type TimeWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// DecodeObservation applies a byte limit, rejects unknown fields and trailing JSON,
// then validates the envelope's semantic invariants.
func DecodeObservation(r io.Reader) (Observation, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxObservationBytes+1))
	if err != nil {
		return Observation{}, fmt.Errorf("read observation: %w", err)
	}
	if len(data) > MaxObservationBytes {
		return Observation{}, fmt.Errorf("observation exceeds %d bytes", MaxObservationBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var observation Observation
	if err := decoder.Decode(&observation); err != nil {
		return Observation{}, fmt.Errorf("decode JSON: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return Observation{}, errors.New("multiple JSON values are not allowed")
		}
		return Observation{}, fmt.Errorf("trailing data: %w", err)
	}
	if err := observation.Validate(); err != nil {
		return Observation{}, err
	}
	return observation, nil
}

func (o Observation) Validate() error {
	if o.SchemaVersion != ObservationSchemaV1 {
		return fmt.Errorf("unsupported schemaVersion %q", o.SchemaVersion)
	}
	if !required(o.ID) {
		return errors.New("id is required")
	}
	if len(o.ID) > 128 {
		return errors.New("id exceeds 128 characters")
	}
	if !required(o.Asset.DeviceID) || !required(o.Asset.Platform) || !required(o.Asset.Architecture) {
		return errors.New("asset.deviceId, asset.platform and asset.architecture are required")
	}
	if !required(o.Producer.Component) || !required(o.Producer.Version) ||
		!required(o.Producer.AdapterID) || !required(o.Producer.AdapterVersion) ||
		!required(o.Producer.CollectorFamily) || !required(o.Producer.MeasurementPath) ||
		!required(o.Producer.IndependenceGroup) {
		return errors.New("producer component, version, adapter, collector, measurementPath and independenceGroup are required")
	}
	switch o.Producer.Product {
	case ProductSOPTRAZ, ProductPhoneBox, ProductSignal, ProductOther:
	default:
		return fmt.Errorf("unsupported producer.product %q", o.Producer.Product)
	}
	if !required(o.Metric.Name) || !required(o.Metric.Unit) {
		return errors.New("metric.name and metric.unit are required")
	}
	switch o.Metric.Scope {
	case ScopeHost, ScopeProcess, ScopeDevice, ScopeVolume, ScopeInterface, ScopeService, ScopeApplication:
	default:
		return fmt.Errorf("unsupported metric.scope %q", o.Metric.Scope)
	}
	if o.Metric.Scope != ScopeHost && !required(o.Metric.ScopeID) {
		return errors.New("metric.scopeId is required for non-host metrics")
	}
	switch o.Metric.Availability {
	case AvailabilityAvailable, AvailabilityPartial, AvailabilityUnknown,
		AvailabilityUnavailable, AvailabilityUnsupported, AvailabilityBlocked, AvailabilityError:
	default:
		return fmt.Errorf("unsupported metric.availability %q", o.Metric.Availability)
	}
	hasValue := len(o.Metric.Value) > 0 && !bytes.Equal(bytes.TrimSpace(o.Metric.Value), []byte("null"))
	if hasValue && !json.Valid(o.Metric.Value) {
		return errors.New("metric.value must be valid JSON")
	}
	if (o.Metric.Availability == AvailabilityAvailable || o.Metric.Availability == AvailabilityPartial) && !hasValue {
		return errors.New("metric.value is required when availability is available or partial")
	}
	if o.ObservedAt.IsZero() || o.CollectedAt.IsZero() {
		return errors.New("observedAt and collectedAt are required")
	}
	if o.SampleCount < 1 {
		return errors.New("sampleCount must be at least 1")
	}
	switch o.Coverage {
	case CoverageComplete, CoveragePartial, CoverageUnknown:
	default:
		return fmt.Errorf("unsupported coverage %q", o.Coverage)
	}
	if o.Window != nil {
		if o.Window.Start.IsZero() || o.Window.End.IsZero() {
			return errors.New("window.start and window.end are required when window is present")
		}
		if o.Window.End.Before(o.Window.Start) {
			return errors.New("window.end must not precede window.start")
		}
	}
	for i, limitation := range o.Limitations {
		if !required(limitation) {
			return fmt.Errorf("limitations[%d] must not be blank", i)
		}
	}
	return nil
}

func required(value string) bool {
	return strings.TrimSpace(value) != ""
}
