package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

// BuildSingleHostFleetSummary creates a bounded local PhoneBox summary and may
// enrich it with an explicitly imported SOPTRAZ report for the same host. The
// PhoneBox-only path is valid; no diagnostic finding is invented when Field is
// absent. It never compares like-named metrics or infers corroboration.
func BuildSingleHostFleetSummary(
	phoneBoxObservations []model.Observation,
	diagnosticObservations []model.Observation,
	generatedAt time.Time,
) (model.FleetSummary, error) {
	if generatedAt.IsZero() {
		return model.FleetSummary{}, errors.New("fleet generatedAt is required")
	}
	if len(phoneBoxObservations) == 0 {
		return model.FleetSummary{}, errors.New("at least one fresh PhoneBox observation is required")
	}
	asset := phoneBoxObservations[0].Asset
	if asset.DeviceID == "" || asset.Platform == "" || asset.Architecture == "" {
		return model.FleetSummary{}, errors.New("PhoneBox asset deviceId, platform and architecture are required")
	}

	combined := make([]model.Observation, 0, len(phoneBoxObservations)+len(diagnosticObservations))
	seenIDs := make(map[string]struct{}, cap(combined))
	for index, observation := range phoneBoxObservations {
		if err := validateSingleHostObservation(observation, model.ProductPhoneBox, asset, "PhoneBox", index); err != nil {
			return model.FleetSummary{}, err
		}
		if _, exists := seenIDs[observation.ID]; exists {
			return model.FleetSummary{}, fmt.Errorf("duplicate observation ID %q", observation.ID)
		}
		seenIDs[observation.ID] = struct{}{}
		combined = append(combined, observation)
	}
	for index, observation := range diagnosticObservations {
		if err := validateSingleHostObservation(observation, model.ProductSOPTRAZ, asset, "SOPTRAZ", index); err != nil {
			return model.FleetSummary{}, err
		}
		if _, exists := seenIDs[observation.ID]; exists {
			return model.FleetSummary{}, fmt.Errorf("duplicate observation ID %q", observation.ID)
		}
		seenIDs[observation.ID] = struct{}{}
		combined = append(combined, observation)
	}

	store := NewStore()
	if err := store.Apply(combined); err != nil {
		return model.FleetSummary{}, fmt.Errorf("validate and stage single-host observations: %w", err)
	}
	snapshot := store.Snapshot()

	metrics := make([]model.FleetMetric, 0, len(snapshot))
	metricNames := make(map[string]struct{}, len(snapshot))
	var lastSeen time.Time
	for _, observation := range snapshot {
		if _, exists := metricNames[observation.Metric.Name]; exists {
			return model.FleetSummary{}, fmt.Errorf("multiple producers supplied fleet metric %q; source-qualified mapping is required", observation.Metric.Name)
		}
		metricNames[observation.Metric.Name] = struct{}{}
		metrics = append(metrics, model.FleetMetric{
			Name:         observation.Metric.Name,
			Value:        append(json.RawMessage(nil), observation.Metric.Value...),
			Unit:         observation.Metric.Unit,
			Availability: observation.Metric.Availability,
			ObservedAt:   observation.ObservedAt,
		})
		if observation.Producer.Product == model.ProductPhoneBox && observation.CollectedAt.After(lastSeen) {
			lastSeen = observation.CollectedAt
		}
	}
	sort.Slice(metrics, func(i, j int) bool { return metrics[i].Name < metrics[j].Name })
	if lastSeen.IsZero() {
		return model.FleetSummary{}, errors.New("fresh PhoneBox collection time is required for fleet lastSeen")
	}

	findings := make([]model.Finding, 0)
	if len(diagnosticObservations) > 0 {
		var findingsErr error
		findings, findingsErr = buildSOPTRAZContextFindings(snapshot, generatedAt.UTC())
		if findingsErr != nil {
			return model.FleetSummary{}, findingsErr
		}
	}
	lastSeen = lastSeen.UTC()
	summary := model.FleetSummary{
		SchemaVersion: model.FleetSummarySchemaV1,
		GeneratedAt:   generatedAt.UTC(),
		Nodes: []model.FleetNodeSummary{{
			DeviceID: asset.DeviceID,
			Alias:    asset.Alias,
			Platform: asset.Platform,
			Status:   model.FleetNodeOnline,
			LastSeen: &lastSeen,
			Metrics:  metrics,
			Findings: findings,
		}},
	}
	if err := summary.Validate(); err != nil {
		return model.FleetSummary{}, fmt.Errorf("validate built fleet summary: %w", err)
	}
	return summary, nil
}

func validateSingleHostObservation(
	observation model.Observation,
	expectedProduct model.Product,
	asset model.AssetRef,
	label string,
	index int,
) error {
	if err := observation.Validate(); err != nil {
		return fmt.Errorf("%s observation %d is invalid: %w", label, index, err)
	}
	if observation.Producer.Product != expectedProduct {
		return fmt.Errorf("%s observation %d has producer product %q, want %q", label, index, observation.Producer.Product, expectedProduct)
	}
	if observation.Asset.DeviceID != asset.DeviceID ||
		observation.Asset.Platform != asset.Platform ||
		observation.Asset.Architecture != asset.Architecture {
		return fmt.Errorf("%s observation %d does not match the PhoneBox host identity", label, index)
	}
	return nil
}

func buildSOPTRAZContextFindings(observations []model.Observation, generatedAt time.Time) ([]model.Finding, error) {
	var statusObservation *model.Observation
	for index := range observations {
		observation := &observations[index]
		if observation.Producer.Product == model.ProductSOPTRAZ && observation.Metric.Name == "diagnostic.status" {
			if observation.Metric.Availability != model.AvailabilityAvailable && observation.Metric.Availability != model.AvailabilityPartial {
				return nil, errors.New("SOPTRAZ diagnostic.status is not available")
			}
			statusObservation = observation
			break
		}
	}
	if statusObservation == nil {
		return nil, errors.New("SOPTRAZ diagnostic.status observation is required")
	}

	digest := sha256.Sum256([]byte(statusObservation.ID))
	finding := model.Finding{
		SchemaVersion:    model.FindingSchemaV1,
		ID:               "finding-soptraz-context-" + hex.EncodeToString(digest[:8]),
		AssetID:          statusObservation.Asset.DeviceID,
		Kind:             model.FindingKindDiagnosticContext,
		Title:            "SOPTRAZ pc-check context",
		Summary:          "An explicitly imported SOPTRAZ pc-check v1.4.0 report is attached as single-source diagnostic context. No cross-source corroboration or causal conclusion is claimed.",
		Severity:         model.FindingSeverityUnknown,
		EvidenceRelation: model.EvidenceSingleSource,
		Confidence:       model.FindingConfidenceNotRated,
		CausalAssessment: model.CausalNotEstablished,
		ObservationIDs:   []string{statusObservation.ID},
		Limitations: []string{
			"SOPTRAZ pc-check is a one-shot report, not a continuous telemetry stream.",
			"Measurement independence from PhoneBox has not been established.",
			"This context entry does not infer a cause or prescribe remediation.",
		},
		GeneratedAt: generatedAt,
		Rule:        model.FindingRule{ID: "soptraz-pc-check-context", Version: "1"},
	}
	if err := finding.Validate(); err != nil {
		return nil, fmt.Errorf("validate SOPTRAZ context finding: %w", err)
	}
	return []model.Finding{finding}, nil
}
