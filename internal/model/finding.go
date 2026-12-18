package model

import (
	"errors"
	"fmt"
	"time"
)

const FindingSchemaV1 = "signal.finding.v1"

type FindingKind string
type Severity string
type EvidenceRelation string
type Confidence string
type CausalAssessment string

const (
	FindingKindCondition         FindingKind = "condition"
	FindingKindTrend             FindingKind = "trend"
	FindingKindCorrelation       FindingKind = "correlation"
	FindingKindDiagnosticContext FindingKind = "diagnostic-context"

	SeverityInfo     Severity = "info"
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
	SeverityUnknown  Severity = "unknown"

	RelationCorroborated  EvidenceRelation = "corroborated"
	RelationComplementary EvidenceRelation = "complementary"
	RelationSingleSource  EvidenceRelation = "single-source"
	RelationConflicting   EvidenceRelation = "conflicting"
	RelationPartial       EvidenceRelation = "partial"
	RelationStale         EvidenceRelation = "stale"
	RelationUnknown       EvidenceRelation = "unknown"

	ConfidenceLow      Confidence = "low"
	ConfidenceMedium   Confidence = "medium"
	ConfidenceHigh     Confidence = "high"
	ConfidenceNotRated Confidence = "not-rated"

	CausalNotAssessed    CausalAssessment = "not-assessed"
	CausalNotEstablished CausalAssessment = "not-established"
)

type RuleRef struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

type Finding struct {
	SchemaVersion    string          `json:"schemaVersion"`
	ID               string          `json:"id"`
	AssetID          string          `json:"assetId"`
	Kind             FindingKind     `json:"kind"`
	Title            string          `json:"title"`
	Summary          string          `json:"summary"`
	Severity         Severity        `json:"severity"`
	EvidenceRelation EvidenceRelation `json:"evidenceRelation"`
	Confidence       Confidence      `json:"confidence"`
	CausalAssessment CausalAssessment `json:"causalAssessment"`
	ObservationIDs   []string        `json:"observationIds"`
	Limitations      []string        `json:"limitations,omitempty"`
	GeneratedAt      time.Time       `json:"generatedAt"`
	Rule             RuleRef         `json:"rule"`
}

func (f Finding) Validate() error {
	if f.SchemaVersion != FindingSchemaV1 {
		return fmt.Errorf("unsupported finding schemaVersion %q", f.SchemaVersion)
	}
	if err := requireLength("id", f.ID, 128); err != nil {
		return err
	}
	if err := requireLength("assetId", f.AssetID, 128); err != nil {
		return err
	}
	if err := requireLength("title", f.Title, 160); err != nil {
		return err
	}
	if err := requireLength("summary", f.Summary, 2000); err != nil {
		return err
	}
	switch f.Kind {
	case FindingKindCondition, FindingKindTrend, FindingKindCorrelation, FindingKindDiagnosticContext:
	default:
		return fmt.Errorf("unsupported finding kind %q", f.Kind)
	}
	switch f.Severity {
	case SeverityInfo, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical, SeverityUnknown:
	default:
		return fmt.Errorf("unsupported finding severity %q", f.Severity)
	}
	switch f.EvidenceRelation {
	case RelationCorroborated, RelationComplementary, RelationSingleSource,
		RelationConflicting, RelationPartial, RelationStale, RelationUnknown:
	default:
		return fmt.Errorf("unsupported evidence relation %q", f.EvidenceRelation)
	}
	switch f.Confidence {
	case ConfidenceLow, ConfidenceMedium, ConfidenceHigh, ConfidenceNotRated:
	default:
		return fmt.Errorf("unsupported finding confidence %q", f.Confidence)
	}
	switch f.CausalAssessment {
	case CausalNotAssessed, CausalNotEstablished:
	default:
		return fmt.Errorf("unsupported causal assessment %q", f.CausalAssessment)
	}
	if len(f.ObservationIDs) == 0 || len(f.ObservationIDs) > 128 {
		return errors.New("finding observationIds must contain between 1 and 128 IDs")
	}
	seen := make(map[string]struct{}, len(f.ObservationIDs))
	for i, id := range f.ObservationIDs {
		if err := requireLength(fmt.Sprintf("observationIds[%d]", i), id, 128); err != nil {
			return err
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("finding observationIds contains duplicate ID %q", id)
		}
		seen[id] = struct{}{}
	}
	if len(f.Limitations) > 32 {
		return errors.New("finding limitations must not contain more than 32 items")
	}
	for i, limitation := range f.Limitations {
		if len(limitation) == 0 {
			return fmt.Errorf("finding limitations[%d] must not be blank", i)
		}
	}
	if f.GeneratedAt.IsZero() {
		return errors.New("finding generatedAt is required")
	}
	if err := requireLength("rule.id", f.Rule.ID, 128); err != nil {
		return err
	}
	return requireLength("rule.version", f.Rule.Version, 64)
}
