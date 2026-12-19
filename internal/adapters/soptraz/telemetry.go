package soptraz

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	TelemetrySchemaV1         = "soptraz.telemetry.v1"
	MaxTelemetrySnapshotBytes = 64 * 1024
	MaxTelemetryNDJSONBytes   = 2 * 1024 * 1024
	MaxTelemetryNDJSONRecords = 256
	TelemetryAdapterVersion   = "0.1.0"
	TelemetryV1MetricCount    = 11
)

type telemetrySnapshot struct {
	SchemaVersion    string            `json:"schema_version"`
	GeneratedAt      time.Time         `json:"generated_at"`
	CollectionStatus string            `json:"collection_status"`
	Metrics          []telemetryMetric `json:"metrics"`
	MutationsApplied *bool             `json:"mutations_applied"`
	ScopeNote        string            `json:"scope_note"`
}

type telemetryMetric struct {
	Name         string          `json:"name"`
	Value        json.RawMessage `json:"value"`
	Unit         string          `json:"unit"`
	Availability string          `json:"availability"`
	Scope        string          `json:"scope"`
	ObservedAt   time.Time       `json:"observed_at"`
}

type telemetryMetricDefinition struct {
	name string
	unit string
}

var telemetryMetricDefinitions = [...]telemetryMetricDefinition{
	{name: "system.cpu.logical_cores", unit: "cores"},
	{name: "system.cpu.physical_cores", unit: "cores"},
	{name: "system.memory.available_bytes", unit: "bytes"},
	{name: "system.memory.total_bytes", unit: "bytes"},
	{name: "system.memory.used_bytes", unit: "bytes"},
	{name: "system.memory.used_percent", unit: "percent"},
	{name: "system.process.count", unit: "count"},
	{name: "system.swap.total_bytes", unit: "bytes"},
	{name: "system.swap.used_bytes", unit: "bytes"},
	{name: "system.swap.used_percent", unit: "percent"},
	{name: "system.uptime_seconds", unit: "seconds"},
}

var telemetryLimitations = []string{
	"SOPTRAZ Field telemetry is a point-in-time snapshot; it does not establish sustained pressure or CPU utilization.",
	"Device identity, platform and architecture are supplied out-of-band by the importer; the telemetry payload carries no host identity.",
	"All metrics come from one Field telemetry collection path and are not independent corroborating sources.",
	"Unavailable and unsupported metrics remain null; they are never interpreted as zero.",
}

// ImportTelemetrySnapshot converts one SOPTRAZ Field telemetry v1 snapshot
// into Signal observations. Asset identity and platform metadata must be
// supplied by the caller because the source payload intentionally omits them.
func ImportTelemetrySnapshot(r io.Reader, deviceID, platform, architecture string) ([]model.Observation, error) {
	asset, err := telemetryAsset(deviceID, platform, architecture)
	if err != nil {
		return nil, err
	}
	snapshot, err := decodeTelemetrySnapshot(r)
	if err != nil {
		return nil, err
	}
	return telemetrySnapshotObservations(snapshot, asset)
}

func telemetrySnapshotObservations(snapshot telemetrySnapshot, asset model.AssetRef) ([]model.Observation, error) {
	if err := validateTelemetryPlatformAvailability(snapshot, asset.Platform); err != nil {
		return nil, err
	}
	collectedAt := time.Now().UTC()
	coverage := telemetryCoverage(snapshot.CollectionStatus)
	observations := make([]model.Observation, 0, len(snapshot.Metrics))
	for _, sourceMetric := range snapshot.Metrics {
		availability := telemetryAvailability(sourceMetric.Availability)
		idBytes := make([]byte, 16)
		if _, err := rand.Read(idBytes); err != nil {
			return nil, fmt.Errorf("generate telemetry observation ID: %w", err)
		}

		value := append(json.RawMessage(nil), bytes.TrimSpace(sourceMetric.Value)...)
		observations = append(observations, model.Observation{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            "obs-" + hex.EncodeToString(idBytes),
			Asset:         asset,
			Producer: model.ProducerRef{
				Product:           model.ProductSOPTRAZ,
				Component:         "field-telemetry",
				Version:           "schema-" + TelemetrySchemaV1,
				AdapterID:         "soptraz-telemetry-json",
				AdapterVersion:    TelemetryAdapterVersion,
				CollectorFamily:   "soptraz.field.telemetry",
				MeasurementPath:   "soptraz.telemetry.v1 metric " + sourceMetric.Name,
				IndependenceGroup: "unknown",
			},
			Metric: model.Metric{
				Name:         sourceMetric.Name,
				Value:        value,
				Unit:         sourceMetric.Unit,
				Scope:        model.ScopeHost,
				Availability: availability,
			},
			ObservedAt:  sourceMetric.ObservedAt.UTC(),
			CollectedAt: collectedAt,
			SampleCount: 1,
			Coverage:    coverage,
			Limitations: append([]string(nil), telemetryLimitations...),
		})
	}
	return observations, nil
}

// ImportTelemetryNDJSON converts a bounded stream of one-line telemetry v1
// snapshots into one flat observation slice. Each line remains validated
// independently and keeps its own per-metric sampling timestamps.
func ImportTelemetryNDJSON(r io.Reader, deviceID, platform, architecture string) ([]model.Observation, error) {
	batches, err := ImportTelemetryNDJSONBatches(r, deviceID, platform, architecture)
	if err != nil {
		return nil, err
	}
	observations := make([]model.Observation, 0, len(batches)*TelemetryV1MetricCount)
	for _, batch := range batches {
		observations = append(observations, batch...)
	}
	return observations, nil
}

// ImportTelemetryNDJSONBatches validates an entire bounded NDJSON stream and
// returns one independent observation batch per source snapshot. Generated
// timestamps must be monotonic so callers can safely identify the final
// (latest) snapshot for the Relay's latest-state model.
func ImportTelemetryNDJSONBatches(r io.Reader, deviceID, platform, architecture string) ([][]model.Observation, error) {
	if r == nil {
		return nil, errors.New("telemetry NDJSON input is required")
	}
	asset, err := telemetryAsset(deviceID, platform, architecture)
	if err != nil {
		return nil, err
	}

	limited := &io.LimitedReader{R: r, N: MaxTelemetryNDJSONBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), MaxTelemetrySnapshotBytes+1)

	batches := make([][]model.Observation, 0)
	recordCount := 0
	var previousGeneratedAt time.Time
	for scanner.Scan() {
		recordCount++
		if recordCount > MaxTelemetryNDJSONRecords {
			return nil, fmt.Errorf("telemetry NDJSON exceeds %d records", MaxTelemetryNDJSONRecords)
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			return nil, fmt.Errorf("telemetry NDJSON record %d is blank", recordCount)
		}
		snapshot, err := decodeTelemetrySnapshot(bytes.NewReader(line))
		if err != nil {
			return nil, fmt.Errorf("telemetry NDJSON record %d: %w", recordCount, err)
		}
		if !previousGeneratedAt.IsZero() && snapshot.GeneratedAt.Before(previousGeneratedAt) {
			return nil, fmt.Errorf("telemetry NDJSON record %d generated_at regresses behind the preceding snapshot", recordCount)
		}
		previousGeneratedAt = snapshot.GeneratedAt

		batch, err := telemetrySnapshotObservations(snapshot, asset)
		if err != nil {
			return nil, fmt.Errorf("telemetry NDJSON record %d: %w", recordCount, err)
		}
		batches = append(batches, batch)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read telemetry NDJSON: %w", err)
	}
	if limited.N == 0 {
		return nil, fmt.Errorf("telemetry NDJSON exceeds %d bytes", MaxTelemetryNDJSONBytes)
	}
	if recordCount == 0 {
		return nil, errors.New("telemetry NDJSON contains no records")
	}
	return batches, nil
}

// ForEachTelemetryNDJSONSnapshot reads an unbounded-duration NDJSON stream
// with bounded per-record memory. It validates each full snapshot before
// invoking onSnapshot, preserves record boundaries, and requires monotonic
// generated_at timestamps. A callback error stops the stream immediately.
func ForEachTelemetryNDJSONSnapshot(
	r io.Reader,
	deviceID, platform, architecture string,
	onSnapshot func([]model.Observation) error,
) error {
	if r == nil {
		return errors.New("telemetry NDJSON input is required")
	}
	if onSnapshot == nil {
		return errors.New("telemetry NDJSON snapshot callback is required")
	}
	asset, err := telemetryAsset(deviceID, platform, architecture)
	if err != nil {
		return err
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), MaxTelemetrySnapshotBytes+1)
	recordCount := 0
	var previousGeneratedAt time.Time
	for scanner.Scan() {
		recordCount++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			return fmt.Errorf("telemetry NDJSON record %d is blank", recordCount)
		}
		snapshot, err := decodeTelemetrySnapshot(bytes.NewReader(line))
		if err != nil {
			return fmt.Errorf("telemetry NDJSON record %d: %w", recordCount, err)
		}
		if !previousGeneratedAt.IsZero() && snapshot.GeneratedAt.Before(previousGeneratedAt) {
			return fmt.Errorf("telemetry NDJSON record %d generated_at regresses behind the preceding snapshot", recordCount)
		}
		previousGeneratedAt = snapshot.GeneratedAt

		batch, err := telemetrySnapshotObservations(snapshot, asset)
		if err != nil {
			return fmt.Errorf("telemetry NDJSON record %d: %w", recordCount, err)
		}
		if err := onSnapshot(batch); err != nil {
			return fmt.Errorf("process telemetry NDJSON record %d: %w", recordCount, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read telemetry NDJSON: %w", err)
	}
	if recordCount == 0 {
		return errors.New("telemetry NDJSON contains no records")
	}
	return nil
}

func validateTelemetryPlatformAvailability(snapshot telemetrySnapshot, platform string) error {
	for _, metric := range snapshot.Metrics {
		linuxOnly := metric.Name == "system.process.count" || metric.Name == "system.uptime_seconds"
		expectedUnsupported := linuxOnly && platform != "linux"
		if expectedUnsupported && metric.Availability != "unsupported" {
			return fmt.Errorf("telemetry metric %q must be unsupported on %s", metric.Name, platform)
		}
		if !expectedUnsupported && metric.Availability == "unsupported" {
			return fmt.Errorf("telemetry metric %q cannot be unsupported on %s", metric.Name, platform)
		}
	}
	return nil
}

func decodeTelemetrySnapshot(r io.Reader) (telemetrySnapshot, error) {
	if r == nil {
		return telemetrySnapshot{}, errors.New("telemetry snapshot input is required")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxTelemetrySnapshotBytes+1))
	if err != nil {
		return telemetrySnapshot{}, fmt.Errorf("read telemetry snapshot: %w", err)
	}
	if len(data) > MaxTelemetrySnapshotBytes {
		return telemetrySnapshot{}, fmt.Errorf("telemetry snapshot exceeds %d bytes", MaxTelemetrySnapshotBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot telemetrySnapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return telemetrySnapshot{}, fmt.Errorf("decode SOPTRAZ telemetry snapshot: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return telemetrySnapshot{}, errors.New("telemetry snapshot contains multiple JSON values")
		}
		return telemetrySnapshot{}, fmt.Errorf("telemetry snapshot has trailing data: %w", err)
	}
	if err := validateTelemetrySnapshot(snapshot); err != nil {
		return telemetrySnapshot{}, err
	}
	return snapshot, nil
}

func validateTelemetrySnapshot(snapshot telemetrySnapshot) error {
	if snapshot.SchemaVersion != TelemetrySchemaV1 {
		return fmt.Errorf("unsupported SOPTRAZ telemetry schema %q; expected %q", snapshot.SchemaVersion, TelemetrySchemaV1)
	}
	if snapshot.GeneratedAt.IsZero() || !telemetryTimestampIsUTC(snapshot.GeneratedAt) {
		return errors.New("telemetry generated_at must be a valid UTC timestamp")
	}
	if snapshot.MutationsApplied == nil {
		return errors.New("telemetry snapshot must explicitly declare mutations_applied")
	}
	if *snapshot.MutationsApplied {
		return errors.New("telemetry snapshot is outside the expected read-only scope")
	}
	if strings.TrimSpace(snapshot.ScopeNote) == "" || len(snapshot.ScopeNote) > 1024 {
		return errors.New("telemetry scope_note is required and must not exceed 1024 bytes")
	}
	if len(snapshot.Metrics) != len(telemetryMetricDefinitions) {
		return fmt.Errorf("telemetry metrics must contain exactly %d entries", len(telemetryMetricDefinitions))
	}

	availableCount := 0
	for index, definition := range telemetryMetricDefinitions {
		metric := snapshot.Metrics[index]
		if metric.Name != definition.name {
			return fmt.Errorf("telemetry metrics[%d].name = %q, want %q in v1 contract order", index, metric.Name, definition.name)
		}
		if metric.Unit != definition.unit {
			return fmt.Errorf("telemetry metric %q unit = %q, want %q", metric.Name, metric.Unit, definition.unit)
		}
		if metric.Scope != "host" {
			return fmt.Errorf("telemetry metric %q scope must be host", metric.Name)
		}
		if metric.ObservedAt.IsZero() || !telemetryTimestampIsUTC(metric.ObservedAt) || metric.ObservedAt.After(snapshot.GeneratedAt) {
			return fmt.Errorf("telemetry metric %q observed_at must be UTC and no later than generated_at", metric.Name)
		}
		rawValue := bytes.TrimSpace(metric.Value)
		if len(rawValue) == 0 {
			return fmt.Errorf("telemetry metric %q value must be present; use null when unavailable", metric.Name)
		}
		switch metric.Availability {
		case "available":
			if bytes.Equal(rawValue, []byte("null")) {
				return fmt.Errorf("telemetry metric %q must have a numeric value when available", metric.Name)
			}
			if err := validateTelemetryNumericValue(metric.Name, rawValue); err != nil {
				return err
			}
			availableCount++
		case "unavailable", "unsupported":
			if !bytes.Equal(rawValue, []byte("null")) {
				return fmt.Errorf("telemetry metric %q must be null when %s", metric.Name, metric.Availability)
			}
		default:
			return fmt.Errorf("telemetry metric %q has unsupported availability %q", metric.Name, metric.Availability)
		}
	}

	wantStatus := "partial"
	switch {
	case availableCount == 0:
		wantStatus = "unavailable"
	case availableCount == len(telemetryMetricDefinitions):
		wantStatus = "ok"
	}
	if snapshot.CollectionStatus != wantStatus {
		return fmt.Errorf("telemetry collection_status = %q, want %q for metric availability", snapshot.CollectionStatus, wantStatus)
	}
	return nil
}

func validateTelemetryNumericValue(metricName string, raw json.RawMessage) error {
	value := string(bytes.TrimSpace(raw))
	switch metricName {
	case "system.memory.used_percent", "system.swap.used_percent":
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > 100 {
			return fmt.Errorf("telemetry metric %q must be a finite number between 0 and 100", metricName)
		}
	default:
		if _, err := strconv.ParseUint(value, 10, 64); err != nil {
			return fmt.Errorf("telemetry metric %q must be a non-negative integer", metricName)
		}
	}
	return nil
}

func telemetryAsset(deviceID, platform, architecture string) (model.AssetRef, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || len(deviceID) > 128 {
		return model.AssetRef{}, errors.New("device ID is required and must not exceed 128 characters")
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	switch platform {
	case "windows", "linux", "darwin":
	default:
		return model.AssetRef{}, errors.New("platform must be explicitly set to windows, linux or darwin")
	}
	architecture = strings.ToLower(strings.TrimSpace(architecture))
	if architecture == "" || len(architecture) > 32 {
		return model.AssetRef{}, errors.New("architecture is required and must not exceed 32 characters")
	}
	for _, char := range architecture {
		if !(char >= 'a' && char <= 'z') && !(char >= '0' && char <= '9') && char != '_' {
			return model.AssetRef{}, errors.New("architecture may contain only ASCII letters, digits and underscores")
		}
	}
	return model.AssetRef{
		DeviceID:     deviceID,
		Platform:     platform,
		Architecture: architecture,
	}, nil
}

func telemetryAvailability(value string) model.Availability {
	switch value {
	case "available":
		return model.AvailabilityAvailable
	case "unsupported":
		return model.AvailabilityUnsupported
	default:
		return model.AvailabilityUnavailable
	}
}

func telemetryCoverage(value string) model.Coverage {
	switch value {
	case "ok":
		return model.CoverageComplete
	case "partial":
		return model.CoveragePartial
	default:
		return model.CoverageUnknown
	}
}

func telemetryTimestampIsUTC(value time.Time) bool {
	_, offset := value.Zone()
	return offset == 0
}
