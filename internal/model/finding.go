package model

import (
	"fmt"
	"time"
)

const FindingSchemaV1 = "signal.finding.v1"

type FindingKind string

const (
	FindingKindCondition         FindingKind = "condition"
	FindingKindTrend             FindingKind = "trend"
	FindingKindCorrelation       FindingKind = "correlation"
	FindingKindDiagnosticContext FindingKind = "diagnostic-context"
)

type FindingSeverity string

const (
	FindingSeverityInfo     FindingSeverity = "info"
	FindingSeverityLow      FindingSeverity = "low"
	FindingSeverityMedium   FindingSeverity = "medium"
	FindingSeverityHigh     FindingSeverity = "high"
	FindingSeverityCritical FindingSeverity = "critical"
	FindingSeverityUnknown  FindingSeverity = "unknown"
)

type EvidenceRelation string

const (
	EvidenceCorroborated  EvidenceRelation = "corroborated"
	EvidenceComplementary EvidenceRelation = "complementary"
	EvidenceSingleSource  EvidenceRelation = "single-source"
	EvidenceConflicting   EvidenceRelation = "conflicting"
	EvidencePartial       EvidenceRelation = "partial"
	EvidenceStale         EvidenceRelation = "stale"
	EvidenceUnknown       EvidenceRelation = "unknown"
)

type FindingConfidence string

const (
	FindingConfidenceLow      FindingConfidence = "low"
	FindingConfidenceMedium   FindingConfidence = "medium"
	FindingConfidenceHigh     FindingConfidence = "high"
	FindingConfidenceNotRated FindingConfidence = "not-rated"
)

type CausalAssessment string

const (
	CausalNotAssessed    CausalAssessment = "not-assessed"
	CausalNotEstablished CausalAssessment = "not-established"
)

type FindingRule struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// Finding is a bounded, presentation-safe result of a reviewed Signal rule.
type Finding struct {
	SchemaVersion    string            `json:"schemaVersion"`
	ID               string            `json:"id"`
	AssetID          string            `json:"assetId"`
	Kind             FindingKind       `json:"kind"`
	Title            string            `json:"title"`
	Summary          string            `json:"summary"`
	Severity         FindingSeverity   `json:"severity"`
	EvidenceRelation EvidenceRelation  `json:"evidenceRelation"`
	Confidence       FindingConfidence `json:"confidence"`
	CausalAssessment CausalAssessment  `json:"causalAssessment"`
	ObservationIDs   []string          `json:"observationIds"`
	Limitations      []string          `json:"limitations,omitempty"`
	GeneratedAt      time.Time         `json:"generatedAt"`
	Rule             FindingRule       `json:"rule"`
}

func (f Finding) Validate() error {
	if f.SchemaVersion != FindingSchemaV1 {
		return fmt.Errorf("unsupported finding schemaVersion %q", f.SchemaVersion)
	}
	fields := []struct {
		name  string
		value string
		max   int
	}{
		{"id", f.ID, 128},
		{"assetId", f.AssetID, 128},
		{"title", f.Title, 160},
		{"summary", f.Summary, 2000},
		{"rule.id", f.Rule.ID, 128},
		{"rule.version", f.Rule.Version, 64},
	}
	for _, field := range fields {
		if err := requireLength(field.name, field.value, field.max); err != nil {
			return err
		}
	}
	switch f.Kind {
	case FindingKindCondition, FindingKindTrend, FindingKindCorrelation, FindingKindDiagnosticContext:
	default:
		return fmt.Errorf("unsupported finding kind %q", f.Kind)
	}
	switch f.Severity {
	case FindingSeverityInfo, FindingSeverityLow, FindingSeverityMedium, FindingSeverityHigh, FindingSeverityCritical, FindingSeverityUnknown:
	default:
		return fmt.Errorf("unsupported finding severity %q", f.Severity)
	}
	switch f.EvidenceRelation {
	case EvidenceCorroborated, EvidenceComplementary, EvidenceSingleSource, EvidenceConflicting, EvidencePartial, EvidenceStale, EvidenceUnknown:
	default:
		return fmt.Errorf("unsupported evidence relation %q", f.EvidenceRelation)
	}
	switch f.Confidence {
	case FindingConfidenceLow, FindingConfidenceMedium, FindingConfidenceHigh, FindingConfidenceNotRated:
	default:
		return fmt.Errorf("unsupported finding confidence %q", f.Confidence)
	}
	switch f.CausalAssessment {
	case CausalNotAssessed, CausalNotEstablished:
	default:
		return fmt.Errorf("unsupported causal assessment %q", f.CausalAssessment)
	}
	if len(f.ObservationIDs) < 1 || len(f.ObservationIDs) > 128 {
		return fmt.Errorf("finding observationIds must contain between 1 and 128 items")
	}
	seen := make(map[string]struct{}, len(f.ObservationIDs))
	for i, id := range f.ObservationIDs {
		if err := requireLength(fmt.Sprintf("observationIds[%d]", i), id, 128); err != nil {
			return err
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("finding observationIds contains duplicate %q", id)
		}
		seen[id] = struct{}{}
	}
	if len(f.Limitations) > 32 {
		return fmt.Errorf("finding limitations must not contain more than 32 items")
	}
	for i, limitation := range f.Limitations {
		if !required(limitation) {
			return fmt.Errorf("finding limitations[%d] must not be blank", i)
		}
	}
	if f.GeneratedAt.IsZero() {
		return fmt.Errorf("finding generatedAt is required")
	}
	return nil
}
