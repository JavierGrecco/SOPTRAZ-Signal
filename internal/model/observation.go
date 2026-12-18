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
	SchemaVersion string      `json:"schemaVersion"`
	ID            string      `json:"id"`
	Asset         AssetRef    `json:"asset"`
	Producer      ProducerRef `json:"producer"`
	Metric        Metric      `json:"metric"`
	ObservedAt    time.Time   `json:"observedAt"`
	CollectedAt   time.Time   `json:"collectedAt"`
	Window        *TimeWindow `json:"window,omitempty"`
	SampleCount   int         `json:"sampleCount"`
	Coverage      Coverage    `json:"coverage"`
	Limitations   []string    `json:"limitations,omitempty"`
}

type AssetRef struct {
	DeviceID     string `json:"deviceId"`
	Alias        string `json:"alias,omitempty"`
	Platform     string `json:"platform"`
	Architecture string `json:"architecture"`
}

type ProducerRef struct {
	Product           Product `json:"product"`
	Component         string  `json:"component"`
	Version           string  `json:"version"`
	AdapterID         string  `json:"adapterId"`
	AdapterVersion    string  `json:"adapterVersion"`
	CollectorFamily   string  `json:"collectorFamily"`
	MeasurementPath   string  `json:"measurementPath"`
	IndependenceGroup string  `json:"independenceGroup"`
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
	if err := requireLength("id", o.ID, 128); err != nil {
		return err
	}
	if err := requireLength("asset.deviceId", o.Asset.DeviceID, 128); err != nil {
		return err
	}
	if err := checkMaxLength("asset.alias", o.Asset.Alias, 128); err != nil {
		return err
	}
	if err := requireLength("asset.platform", o.Asset.Platform, 64); err != nil {
		return err
	}
	if err := requireLength("asset.architecture", o.Asset.Architecture, 32); err != nil {
		return err
	}

	if err := requireLength("producer.component", o.Producer.Component, 128); err != nil {
		return err
	}
	if err := requireLength("producer.version", o.Producer.Version, 64); err != nil {
		return err
	}
	if err := requireLength("producer.adapterId", o.Producer.AdapterID, 128); err != nil {
		return err
	}
	if err := requireLength("producer.adapterVersion", o.Producer.AdapterVersion, 64); err != nil {
		return err
	}
	if err := requireLength("producer.collectorFamily", o.Producer.CollectorFamily, 128); err != nil {
		return err
	}
	if err := requireLength("producer.measurementPath", o.Producer.MeasurementPath, 256); err != nil {
		return err
	}
	if err := requireLength("producer.independenceGroup", o.Producer.IndependenceGroup, 128); err != nil {
		return err
	}
	switch o.Producer.Product {
	case ProductSOPTRAZ, ProductPhoneBox, ProductSignal, ProductOther:
	default:
		return fmt.Errorf("unsupported producer.product %q", o.Producer.Product)
	}

	if err := requireLength("metric.name", o.Metric.Name, 128); err != nil {
		return err
	}
	if err := requireLength("metric.unit", o.Metric.Unit, 32); err != nil {
		return err
	}
	if err := checkMaxLength("metric.scopeId", o.Metric.ScopeID, 128); err != nil {
		return err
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
	rawValue := bytes.TrimSpace(o.Metric.Value)
	if len(rawValue) == 0 {
		return errors.New("metric.value must be present; use null when no scalar value is available")
	}
	if !json.Valid(rawValue) || !isScalarJSON(rawValue) {
		return errors.New("metric.value must be a JSON scalar (number, string, boolean or null)")
	}
	hasValue := !bytes.Equal(rawValue, []byte("null"))
	if (o.Metric.Availability == AvailabilityAvailable || o.Metric.Availability == AvailabilityPartial) && !hasValue {
		return errors.New("metric.value must not be null when availability is available or partial")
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
	if len(o.Limitations) > 32 {
		return errors.New("limitations must not contain more than 32 items")
	}
	for i, limitation := range o.Limitations {
		if !required(limitation) {
			return fmt.Errorf("limitations[%d] must not be blank", i)
		}
	}
	return nil
}

func isScalarJSON(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	switch value.(type) {
	case nil, bool, string, json.Number:
		return true
	default:
		return false
	}
}

func requireLength(field, value string, max int) error {
	if !required(value) {
		return fmt.Errorf("%s is required", field)
	}
	if len(value) > max {
		return fmt.Errorf("%s exceeds %d characters", field, max)
	}
	return nil
}

func checkMaxLength(field, value string, max int) error {
	if len(value) > max {
		return fmt.Errorf("%s exceeds %d characters", field, max)
	}
	return nil
}

func required(value string) bool {
	return strings.TrimSpace(value) != ""
}
