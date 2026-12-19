package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

const FleetSummarySchemaV1 = "signal.fleet.v1"

type FleetNodeStatus string

const (
	FleetNodeOnline  FleetNodeStatus = "online"
	FleetNodeStale   FleetNodeStatus = "stale"
	FleetNodeOffline FleetNodeStatus = "offline"
	FleetNodeUnknown FleetNodeStatus = "unknown"
)

type FleetSummary struct {
	SchemaVersion string             `json:"schemaVersion"`
	GeneratedAt   time.Time          `json:"generatedAt"`
	Nodes         []FleetNodeSummary `json:"nodes"`
}

type FleetNodeSummary struct {
	DeviceID string          `json:"deviceId"`
	Alias    string          `json:"alias,omitempty"`
	Platform string          `json:"platform,omitempty"`
	Status   FleetNodeStatus `json:"status"`
	LastSeen *time.Time      `json:"lastSeen"`
	Metrics  []FleetMetric   `json:"metrics"`
	Findings []Finding       `json:"findings"`
}

type FleetMetric struct {
	Name         string          `json:"name"`
	Value        json.RawMessage `json:"value"`
	Unit         string          `json:"unit"`
	Availability Availability    `json:"availability"`
	ObservedAt   time.Time       `json:"observedAt"`
}

// Validate checks the public fleet-summary bounds before an output adapter sends it.
func (s FleetSummary) Validate() error {
	if s.SchemaVersion != FleetSummarySchemaV1 {
		return fmt.Errorf("unsupported fleet schemaVersion %q", s.SchemaVersion)
	}
	if s.GeneratedAt.IsZero() {
		return fmt.Errorf("fleet generatedAt is required")
	}
	if s.Nodes == nil {
		return fmt.Errorf("fleet nodes must be an array")
	}
	if len(s.Nodes) > 500 {
		return fmt.Errorf("fleet nodes exceeds 500 entries")
	}

	seenDevices := make(map[string]struct{}, len(s.Nodes))
	for i, node := range s.Nodes {
		prefix := fmt.Sprintf("nodes[%d]", i)
		if err := requireLength(prefix+".deviceId", node.DeviceID, 128); err != nil {
			return err
		}
		if err := checkMaxLength(prefix+".alias", node.Alias, 128); err != nil {
			return err
		}
		if err := checkMaxLength(prefix+".platform", node.Platform, 64); err != nil {
			return err
		}
		switch node.Status {
		case FleetNodeOnline, FleetNodeStale, FleetNodeOffline, FleetNodeUnknown:
		default:
			return fmt.Errorf("%s.status has unsupported value %q", prefix, node.Status)
		}
		if node.LastSeen != nil && node.LastSeen.IsZero() {
			return fmt.Errorf("%s.lastSeen must be null or a timestamp", prefix)
		}
		if node.Metrics == nil || node.Findings == nil {
			return fmt.Errorf("%s.metrics and findings must be arrays", prefix)
		}
		if len(node.Metrics) > 64 {
			return fmt.Errorf("%s.metrics exceeds 64 entries", prefix)
		}
		if len(node.Findings) > 32 {
			return fmt.Errorf("%s.findings exceeds 32 entries", prefix)
		}
		if _, exists := seenDevices[node.DeviceID]; exists {
			return fmt.Errorf("fleet contains duplicate deviceId %q", node.DeviceID)
		}
		seenDevices[node.DeviceID] = struct{}{}

		seenMetrics := make(map[string]struct{}, len(node.Metrics))
		for metricIndex, metric := range node.Metrics {
			metricPrefix := fmt.Sprintf("%s.metrics[%d]", prefix, metricIndex)
			if err := requireLength(metricPrefix+".name", metric.Name, 128); err != nil {
				return err
			}
			if err := requireLength(metricPrefix+".unit", metric.Unit, 32); err != nil {
				return err
			}
			if _, exists := seenMetrics[metric.Name]; exists {
				return fmt.Errorf("%s contains duplicate metric %q", prefix, metric.Name)
			}
			seenMetrics[metric.Name] = struct{}{}
			switch metric.Availability {
			case AvailabilityAvailable, AvailabilityPartial, AvailabilityUnknown,
				AvailabilityUnavailable, AvailabilityUnsupported, AvailabilityBlocked, AvailabilityError:
			default:
				return fmt.Errorf("%s.availability has unsupported value %q", metricPrefix, metric.Availability)
			}
			value := bytes.TrimSpace(metric.Value)
			if len(value) == 0 || !json.Valid(value) || !isScalarJSON(value) {
				return fmt.Errorf("%s.value must be a JSON scalar", metricPrefix)
			}
			if (metric.Availability == AvailabilityAvailable || metric.Availability == AvailabilityPartial) && bytes.Equal(value, []byte("null")) {
				return fmt.Errorf("%s.value must not be null when available or partial", metricPrefix)
			}
			if metric.ObservedAt.IsZero() {
				return fmt.Errorf("%s.observedAt is required", metricPrefix)
			}
		}
		seenFindings := make(map[string]struct{}, len(node.Findings))
		for findingIndex, finding := range node.Findings {
			if err := finding.Validate(); err != nil {
				return fmt.Errorf("%s.findings[%d]: %w", prefix, findingIndex, err)
			}
			if finding.AssetID != node.DeviceID {
				return fmt.Errorf("%s.findings[%d].assetId does not match deviceId", prefix, findingIndex)
			}
			if _, exists := seenFindings[finding.ID]; exists {
				return fmt.Errorf("%s contains duplicate finding id %q", prefix, finding.ID)
			}
			seenFindings[finding.ID] = struct{}{}
		}
	}
	return nil
}
