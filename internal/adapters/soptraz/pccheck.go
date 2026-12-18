package soptraz

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	PCCheckSchemaVersion  = "1.4.0"
	MaxPCCheckReportBytes = 1024 * 1024
)

type pcCheckReport struct {
	SchemaVersion string    `json:"schema_version"`
	GeneratedAt   time.Time `json:"generated_at"`
	Status        string    `json:"status"`
	Host          struct {
		OS           string `json:"os"`
		Platform     string `json:"platform"`
		Architecture string `json:"architecture"`
	} `json:"host"`
	Memory struct {
		Available      bool     `json:"available"`
		TotalBytes     *uint64  `json:"total_bytes"`
		AvailableBytes *uint64  `json:"available_bytes"`
		UsedBytes      *uint64  `json:"used_bytes"`
		UsedPercent    *float64 `json:"used_percent"`
	} `json:"memory"`
	Processes struct {
		Total     int `json:"total"`
		Inspected int `json:"inspected"`
		Returned  int `json:"returned"`
	} `json:"processes"`
	Services struct {
		Inspected int `json:"inspected"`
		Returned  int `json:"returned"`
	} `json:"services"`
	DeviceErrors *struct {
		Returned int `json:"returned"`
	} `json:"device_errors"`
	EventLogs *struct {
		CollectionStatus string `json:"collection_status"`
		InspectedCount   int    `json:"inspected_count"`
		ReturnedCount    int    `json:"returned_count"`
	} `json:"event_logs"`
	Collections struct {
		System       string `json:"system"`
		Processes    string `json:"processes"`
		Services     string `json:"services"`
		DeviceErrors string `json:"device_errors"`
		EventLogs    string `json:"event_logs"`
	} `json:"collections"`
	Findings []struct {
		Severity string `json:"severity"`
	} `json:"findings"`
	MutationsApplied   *bool `json:"mutations_applied"`
	ActiveNetworkTests *bool `json:"active_network_tests"`
}

// ImportPCCheck reads only allow-listed summary fields from a SOPTRAZ pc-check
// report. Process names, mount paths, device names, event details, free-text
// evidence/recommendations and unknown report fields are never returned.
func ImportPCCheck(r io.Reader, deviceID string) ([]model.Observation, error) {
	if strings.TrimSpace(deviceID) == "" || len(deviceID) > 128 {
		return nil, errors.New("deviceId is required and must not exceed 128 characters")
	}

	data, err := io.ReadAll(io.LimitReader(r, MaxPCCheckReportBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read pc-check report: %w", err)
	}
	if len(data) > MaxPCCheckReportBytes {
		return nil, fmt.Errorf("pc-check report exceeds %d bytes", MaxPCCheckReportBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	var report pcCheckReport
	if err := decoder.Decode(&report); err != nil {
		return nil, fmt.Errorf("decode pc-check report: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("pc-check input contains multiple JSON values")
		}
		return nil, fmt.Errorf("pc-check input has trailing data: %w", err)
	}

	if report.SchemaVersion != PCCheckSchemaVersion {
		return nil, fmt.Errorf("unsupported SOPTRAZ pc-check schema %q; expected %q", report.SchemaVersion, PCCheckSchemaVersion)
	}
	if report.GeneratedAt.IsZero() {
		return nil, errors.New("pc-check generated_at is required")
	}
	if strings.TrimSpace(report.Status) == "" {
		return nil, errors.New("pc-check status is required")
	}
	if report.MutationsApplied == nil || report.ActiveNetworkTests == nil {
		return nil, errors.New("pc-check report must explicitly declare read-only and inactive-network flags")
	}
	if *report.MutationsApplied || *report.ActiveNetworkTests {
		return nil, errors.New("pc-check report is outside the expected read-only, inactive-network scope")
	}

	platform := normalizePlatform(report.Host.OS, report.Host.Platform)
	architecture := strings.ToLower(strings.TrimSpace(report.Host.Architecture))
	if platform == "" || architecture == "" {
		return nil, errors.New("pc-check host OS/platform and architecture are required")
	}

	asset := model.AssetRef{
		DeviceID:     deviceID,
		Platform:     platform,
		Architecture: architecture,
	}
	observedAt := report.GeneratedAt.UTC()
	collectedAt := time.Now().UTC()

	var observations []model.Observation
	add := func(name, path, unit, collector string, value any, availability model.Availability) error {
		if value == nil {
			availability = normalizeMissingAvailability(availability)
		}
		raw := json.RawMessage("null")
		if value != nil && (availability == model.AvailabilityAvailable || availability == model.AvailabilityPartial) {
			encoded, err := json.Marshal(value)
			if err != nil {
				return fmt.Errorf("encode %s: %w", name, err)
			}
			raw = encoded
		} else if availability == model.AvailabilityAvailable || availability == model.AvailabilityPartial {
			availability = model.AvailabilityUnknown
		}

		idBytes := make([]byte, 16)
		if _, err := rand.Read(idBytes); err != nil {
			return fmt.Errorf("generate observation ID: %w", err)
		}
		observations = append(observations, model.Observation{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            "obs-" + hex.EncodeToString(idBytes),
			Asset:         asset,
			Producer: model.ProducerRef{
				Product:           model.ProductSOPTRAZ,
				Component:         "pc-check",
				Version:           "schema-" + report.SchemaVersion,
				AdapterID:         "soptraz-pc-check-json",
				AdapterVersion:    "0.1.0",
				CollectorFamily:   collector,
				MeasurementPath:   "pc-check JSON " + path,
				IndependenceGroup: "unknown",
			},
			Metric: model.Metric{
				Name:         name,
				Value:        raw,
				Unit:         unit,
				Scope:        model.ScopeHost,
				Availability: availability,
			},
			ObservedAt:  observedAt,
			CollectedAt: collectedAt,
			SampleCount: 1,
			Coverage:    model.CoveragePartial,
			Limitations: []string{
				"SOPTRAZ pc-check is a one-shot diagnostic report; generated_at timestamps the report, not each module's individual sampling instant.",
				"Only allow-listed scalar summaries are imported; raw identifiers, paths, event text and free-text evidence are discarded.",
				"Underlying measurement independence has not been established; this observation cannot independently corroborate another collector.",
			},
		})
		return nil
	}

	systemAvailability := collectionAvailability(report.Collections.System)
	memoryAvailability := systemAvailability
	if !report.Memory.Available {
		memoryAvailability = model.AvailabilityUnknown
	}
	if err := addOptional("system.memory.used_percent", "$.memory.used_percent", "percent", "soptraz.fieldinventory", report.Memory.UsedPercent, memoryAvailability, add); err != nil {
		return nil, err
	}
	if err := addOptional("system.memory.used_bytes", "$.memory.used_bytes", "bytes", "soptraz.fieldinventory", report.Memory.UsedBytes, memoryAvailability, add); err != nil {
		return nil, err
	}
	if err := addOptional("system.memory.available_bytes", "$.memory.available_bytes", "bytes", "soptraz.fieldinventory", report.Memory.AvailableBytes, memoryAvailability, add); err != nil {
		return nil, err
	}
	if err := addOptional("system.memory.total_bytes", "$.memory.total_bytes", "bytes", "soptraz.fieldinventory", report.Memory.TotalBytes, memoryAvailability, add); err != nil {
		return nil, err
	}

	processAvailability := collectionAvailability(report.Collections.Processes)
	if err := add("system.processes.total", "$.processes.total", "count", "soptraz.processinventory", report.Processes.Total, processAvailability); err != nil {
		return nil, err
	}
	if err := add("system.processes.inspected", "$.processes.inspected", "count", "soptraz.processinventory", report.Processes.Inspected, processAvailability); err != nil {
		return nil, err
	}

	serviceAvailability := collectionAvailability(report.Collections.Services)
	if err := add("system.services.inspected", "$.services.inspected", "count", "soptraz.servicereport", report.Services.Inspected, serviceAvailability); err != nil {
		return nil, err
	}
	if err := add("system.services.returned", "$.services.returned", "count", "soptraz.servicereport", report.Services.Returned, serviceAvailability); err != nil {
		return nil, err
	}

	deviceAvailability := collectionAvailability(report.Collections.DeviceErrors)
	var deviceCount any
	if report.DeviceErrors != nil {
		deviceCount = report.DeviceErrors.Returned
	}
	if err := add("system.device_errors.returned", "$.device_errors.returned", "count", "soptraz.deviceerrors", deviceCount, deviceAvailability); err != nil {
		return nil, err
	}

	eventStatus := report.Collections.EventLogs
	if report.EventLogs != nil && report.EventLogs.CollectionStatus != "" {
		eventStatus = report.EventLogs.CollectionStatus
	}
	eventAvailability := collectionAvailability(eventStatus)
	var eventsReturned any
	var eventsInspected any
	if report.EventLogs != nil {
		eventsReturned = report.EventLogs.ReturnedCount
		eventsInspected = report.EventLogs.InspectedCount
	}
	if err := add("system.event_logs.returned", "$.event_logs.returned_count", "count", "soptraz.eventlogreport", eventsReturned, eventAvailability); err != nil {
		return nil, err
	}
	if err := add("system.event_logs.inspected", "$.event_logs.inspected_count", "count", "soptraz.eventlogreport", eventsInspected, eventAvailability); err != nil {
		return nil, err
	}

	findingCounts := map[string]int{
		"critical": 0,
		"warning":  0,
		"info":     0,
		"unknown":  0,
	}
	for _, finding := range report.Findings {
		severity := strings.ToLower(strings.TrimSpace(finding.Severity))
		if _, ok := findingCounts[severity]; ok {
			findingCounts[severity]++
		} else {
			findingCounts["unknown"]++
		}
	}
	findingsAvailability := model.AvailabilityUnknown
	if report.Findings != nil {
		findingsAvailability = model.AvailabilityAvailable
	}
	for _, severity := range []string{"critical", "warning", "info", "unknown"} {
		if err := add("diagnostic.findings."+severity, "$.findings[*].severity", "count", "soptraz.pccheck.assessment", findingCounts[severity], findingsAvailability); err != nil {
			return nil, err
		}
	}
	if err := add("diagnostic.status", "$.status", "state", "soptraz.pccheck.assessment", report.Status, model.AvailabilityAvailable); err != nil {
		return nil, err
	}

	return observations, nil
}

func addOptional[T any](
	name, path, unit, collector string,
	value *T,
	availability model.Availability,
	add func(string, string, string, string, any, model.Availability) error,
) error {
	if value == nil {
		return add(name, path, unit, collector, nil, model.AvailabilityUnknown)
	}
	return add(name, path, unit, collector, *value, availability)
}

func normalizeMissingAvailability(value model.Availability) model.Availability {
	if value == model.AvailabilityAvailable || value == model.AvailabilityPartial {
		return model.AvailabilityUnknown
	}
	return value
}

func collectionAvailability(status string) model.Availability {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "available":
		return model.AvailabilityAvailable
	case "partial":
		return model.AvailabilityPartial
	case "unsupported":
		return model.AvailabilityUnsupported
	case "permission_denied":
		return model.AvailabilityBlocked
	case "timed_out", "unavailable":
		return model.AvailabilityUnavailable
	default:
		return model.AvailabilityUnknown
	}
}

func normalizePlatform(osName, platform string) string {
	value := strings.ToLower(strings.TrimSpace(osName))
	if value == "" {
		value = strings.ToLower(strings.TrimSpace(platform))
	}
	switch {
	case strings.HasPrefix(value, "win"):
		return "windows"
	case strings.HasPrefix(value, "darwin"), strings.HasPrefix(value, "mac"):
		return "macos"
	case strings.HasPrefix(value, "linux"):
		return "linux"
	default:
		if len(value) <= 64 {
			return value
		}
		return ""
	}
}
