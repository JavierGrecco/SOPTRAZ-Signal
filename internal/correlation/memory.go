package correlation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	MemoryUsageRuleID      = "memory-usage.phonebox-soptraz"
	MemoryUsageRuleVersion = "1.0.0"
	bytesPerGiB            = 1024 * 1024 * 1024
)

const (
	defaultMaxAge            = 5 * time.Minute
	defaultMaxObservedSkew   = 2 * time.Minute
	defaultFutureTolerance   = 30 * time.Second
	defaultAbsoluteTolerance = 0.25
	defaultRelativeTolerance = 0.10
)

type Config struct {
	MaxAge               time.Duration
	MaxObservedSkew      time.Duration
	FutureTolerance      time.Duration
	AbsoluteToleranceGiB float64
	RelativeTolerance    float64
	Now                  func() time.Time
}

type Engine struct {
	config Config
}

func NewEngine(config Config) *Engine {
	if config.MaxAge <= 0 {
		config.MaxAge = defaultMaxAge
	}
	if config.MaxObservedSkew <= 0 {
		config.MaxObservedSkew = defaultMaxObservedSkew
	}
	if config.FutureTolerance <= 0 {
		config.FutureTolerance = defaultFutureTolerance
	}
	if config.AbsoluteToleranceGiB <= 0 {
		config.AbsoluteToleranceGiB = defaultAbsoluteTolerance
	}
	if config.RelativeTolerance <= 0 || config.RelativeTolerance >= 1 {
		config.RelativeTolerance = defaultRelativeTolerance
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Engine{config: config}
}

// Evaluate compares only PhoneBox memory.used (GiB) with SOPTRAZ
// system.memory.used_bytes (bytes). All other metric pairs are ignored.
func (e *Engine) Evaluate(observations []model.Observation) ([]model.Finding, error) {
	if e == nil {
		return nil, errors.New("correlation engine is nil")
	}
	now := e.config.Now().UTC()
	if now.IsZero() {
		return nil, errors.New("correlation evaluation time is required")
	}

	type memoryPair struct {
		phonebox *model.Observation
		soptraz  *model.Observation
	}
	byAsset := make(map[string]*memoryPair)
	for i := range observations {
		observation := &observations[i]
		isPhoneBox := observation.Producer.Product == model.ProductPhoneBox && observation.Metric.Name == "memory.used"
		isSOPTRAZ := observation.Producer.Product == model.ProductSOPTRAZ && observation.Metric.Name == "system.memory.used_bytes"
		if !isPhoneBox && !isSOPTRAZ {
			continue
		}
		if err := observation.Validate(); err != nil {
			return nil, fmt.Errorf("observation %q is invalid: %w", observation.ID, err)
		}
		if observation.Metric.Scope != model.ScopeHost {
			continue
		}

		pair := byAsset[observation.Asset.DeviceID]
		if pair == nil {
			pair = &memoryPair{}
			byAsset[observation.Asset.DeviceID] = pair
		}
		if isPhoneBox && newer(observation, pair.phonebox) {
			pair.phonebox = observation
		}
		if isSOPTRAZ && newer(observation, pair.soptraz) {
			pair.soptraz = observation
		}
	}

	assetIDs := make([]string, 0, len(byAsset))
	for assetID := range byAsset {
		assetIDs = append(assetIDs, assetID)
	}
	sort.Strings(assetIDs)

	findings := make([]model.Finding, 0, len(assetIDs))
	for _, assetID := range assetIDs {
		pair := byAsset[assetID]
		finding := e.compare(assetID, pair.phonebox, pair.soptraz, now)
		if err := finding.Validate(); err != nil {
			return nil, fmt.Errorf("generated finding for asset %q is invalid: %w", assetID, err)
		}
		findings = append(findings, finding)
	}
	return findings, nil
}

func (e *Engine) compare(assetID string, phonebox, soptraz *model.Observation, now time.Time) model.Finding {
	ids := observationIDs(phonebox, soptraz)
	base := model.Finding{
		SchemaVersion: model.FindingSchemaV1,
		AssetID: assetID,
		Kind: model.FindingKindCorrelation,
		Severity: model.SeverityInfo,
		EvidenceRelation: model.RelationPartial,
		Confidence: model.ConfidenceLow,
		CausalAssessment: model.CausalNotEstablished,
		ObservationIDs: ids,
		Limitations: mergeLimitations(phonebox, soptraz),
		GeneratedAt: now,
		Rule: model.RuleRef{ID: MemoryUsageRuleID, Version: MemoryUsageRuleVersion},
	}

	if phonebox == nil || soptraz == nil {
		present := phonebox
		source := "PhoneBox"
		if present == nil {
			present = soptraz
			source = "SOPTRAZ"
		}
		base.EvidenceRelation = model.RelationSingleSource
		base.Confidence = model.ConfidenceNotRated
		base.Title = "Memory usage has single-source evidence"
		base.Summary = fmt.Sprintf("Only %s supplied a host memory-used observation for this device; cross-source comparison is not possible.", source)
		if stale(present, now, e.config) {
			base.EvidenceRelation = model.RelationStale
			base.Title = "Memory usage evidence is stale"
			base.Summary = fmt.Sprintf("The only available %s memory-used observation is older than the %s freshness limit.", source, e.config.MaxAge)
		}
		base.ID = findingID(assetID, ids, base.EvidenceRelation)
		return base
	}

	if stale(phonebox, now, e.config) || stale(soptraz, now, e.config) {
		base.EvidenceRelation = model.RelationStale
		base.Confidence = model.ConfidenceNotRated
		base.Title = "Memory usage evidence is stale"
		base.Summary = fmt.Sprintf("At least one memory-used observation is older than the %s freshness limit; no comparison was made.", e.config.MaxAge)
		base.ID = findingID(assetID, ids, base.EvidenceRelation)
		return base
	}
	if future(phonebox, now, e.config) || future(soptraz, now, e.config) {
		return partialFinding(base, "Memory readings contain a future timestamp beyond the allowed clock tolerance; no comparison was made.", "Source timestamps may be affected by clock skew.")
	}
	if phonebox.Asset.Platform != soptraz.Asset.Platform {
		return partialFinding(base, "The producers identify different platforms for the same device ID; asset identity must be reconciled before comparison.")
	}
	if phonebox.Metric.Scope != soptraz.Metric.Scope || phonebox.Metric.ScopeID != soptraz.Metric.ScopeID {
		return partialFinding(base, "The memory observations have different scopes; host and scoped measurements are not interchangeable.")
	}
	if absDuration(phonebox.ObservedAt.Sub(soptraz.ObservedAt)) > e.config.MaxObservedSkew {
		return partialFinding(base, fmt.Sprintf("The source timestamps differ by more than the %s comparison window; values were not compared.", e.config.MaxObservedSkew))
	}
	if !windowsComparable(phonebox, soptraz) {
		return partialFinding(base, "The source measurement windows do not overlap sufficiently for a comparison.")
	}
	if !usable(phonebox) || !usable(soptraz) {
		return partialFinding(base, "At least one memory-used value is unavailable, null or not numeric; unknown data is not treated as zero.")
	}
	if phonebox.Metric.Unit != "GiB" || soptraz.Metric.Unit != "bytes" {
		return partialFinding(base, fmt.Sprintf("Unsupported units for the reviewed memory rule: PhoneBox=%q, SOPTRAZ=%q; expected GiB and bytes.", phonebox.Metric.Unit, soptraz.Metric.Unit))
	}

	phoneboxValue, err := scalarNumber(phonebox.Metric.Value)
	if err != nil || phoneboxValue < 0 {
		return partialFinding(base, "PhoneBox memory-used value must be a finite, non-negative JSON number.")
	}
	soptrazBytes, err := scalarNumber(soptraz.Metric.Value)
	if err != nil || soptrazBytes < 0 {
		return partialFinding(base, "SOPTRAZ memory-used value must be a finite, non-negative JSON number.")
	}
	soptrazValue := soptrazBytes / bytesPerGiB
	difference := math.Abs(phoneboxValue - soptrazValue)
	tolerance := math.Max(e.config.AbsoluteToleranceGiB, math.Max(math.Abs(phoneboxValue), math.Abs(soptrazValue))*e.config.RelativeTolerance)

	if difference > tolerance {
		base.EvidenceRelation = model.RelationConflicting
		base.Severity = model.SeverityMedium
		base.Title = "Memory usage readings disagree"
		base.Summary = fmt.Sprintf("PhoneBox reports %.2f GiB used and SOPTRAZ reports %.2f GiB used (difference %.2f GiB; allowed tolerance %.2f GiB). The readings conflict under rule %s.", phoneboxValue, soptrazValue, difference, tolerance, MemoryUsageRuleVersion)
		if phonebox.Coverage != model.CoverageComplete || soptraz.Coverage != model.CoverageComplete {
			base.Confidence = model.ConfidenceLow
			base.Limitations = appendUnique(base.Limitations, "At least one source marks its overall collection coverage as partial or unknown; treat this discrepancy as provisional.")
		} else if !independent(phonebox, soptraz) {
			base.Confidence = model.ConfidenceLow
			base.Limitations = appendUnique(base.Limitations, "Measurement independence is not established; the disagreement is reported but must not be interpreted as independent corroboration.")
		} else {
			base.Confidence = model.ConfidenceMedium
		}
	} else if phonebox.Coverage == model.CoverageComplete && soptraz.Coverage == model.CoverageComplete && independent(phonebox, soptraz) {
		base.EvidenceRelation = model.RelationCorroborated
		base.Confidence = model.ConfidenceHigh
		base.Title = "Memory usage readings agree"
		base.Summary = fmt.Sprintf("PhoneBox and SOPTRAZ report host memory use within %.2f GiB tolerance (PhoneBox %.2f GiB; SOPTRAZ %.2f GiB).", tolerance, phoneboxValue, soptrazValue)
	} else {
		base.EvidenceRelation = model.RelationPartial
		base.Confidence = model.ConfidenceLow
		base.Title = "Memory usage readings are consistent but incomplete"
		base.Summary = fmt.Sprintf("PhoneBox reports %.2f GiB and SOPTRAZ reports %.2f GiB used (difference %.2f GiB, tolerance %.2f GiB). The values are close, but coverage or measurement independence is insufficient for corroboration.", phoneboxValue, soptrazValue, difference, tolerance)
		if phonebox.Coverage != model.CoverageComplete || soptraz.Coverage != model.CoverageComplete {
			base.Limitations = appendUnique(base.Limitations, "At least one source marks its overall collection coverage as partial or unknown.")
		}
		if !independent(phonebox, soptraz) {
			base.Limitations = appendUnique(base.Limitations, "The underlying measurement groups are equal or unknown; two adapters alone do not establish independent evidence.")
		}
	}
	base.ID = findingID(assetID, ids, base.EvidenceRelation)
	return base
}

func partialFinding(base model.Finding, summary string, limitations ...string) model.Finding {
	base.EvidenceRelation = model.RelationPartial
	base.Confidence = model.ConfidenceLow
	base.Title = "Memory usage comparison is incomplete"
	base.Summary = summary
	for _, limitation := range limitations {
		base.Limitations = appendUnique(base.Limitations, limitation)
	}
	base.ID = findingID(base.AssetID, base.ObservationIDs, base.EvidenceRelation)
	return base
}

func newer(candidate, current *model.Observation) bool {
	if current == nil || candidate.ObservedAt.After(current.ObservedAt) {
		return true
	}
	if candidate.ObservedAt.Equal(current.ObservedAt) {
		return candidate.CollectedAt.After(current.CollectedAt) || (candidate.CollectedAt.Equal(current.CollectedAt) && candidate.ID > current.ID)
	}
	return false
}

func observationIDs(phonebox, soptraz *model.Observation) []string {
	ids := make([]string, 0, 2)
	if phonebox != nil {
		ids = append(ids, phonebox.ID)
	}
	if soptraz != nil {
		ids = append(ids, soptraz.ID)
	}
	sort.Strings(ids)
	return ids
}

func findingID(assetID string, ids []string, relation model.EvidenceRelation) string {
	payload := MemoryUsageRuleID + "\x00" + MemoryUsageRuleVersion + "\x00" + assetID + "\x00" + string(relation)
	for _, id := range ids {
		payload += "\x00" + id
	}
	digest := sha256.Sum256([]byte(payload))
	return "finding-" + hex.EncodeToString(digest[:12])
}

func mergeLimitations(phonebox, soptraz *model.Observation) []string {
	result := make([]string, 0, 8)
	for _, observation := range []*model.Observation{phonebox, soptraz} {
		if observation == nil {
			continue
		}
		for _, limitation := range observation.Limitations {
			result = appendUnique(result, limitation)
		}
	}
	return result
}

func appendUnique(items []string, value string) []string {
	for _, item := range items {
		if item == value {
			return items
		}
	}
	if len(items) < 32 {
		return append(items, value)
	}
	return items
}

func stale(observation *model.Observation, now time.Time, config Config) bool {
	return now.Sub(observation.ObservedAt) > config.MaxAge
}

func future(observation *model.Observation, now time.Time, config Config) bool {
	return observation.ObservedAt.Sub(now) > config.FutureTolerance
}

func usable(observation *model.Observation) bool {
	return (observation.Metric.Availability == model.AvailabilityAvailable || observation.Metric.Availability == model.AvailabilityPartial) && len(observation.Metric.Value) > 0 && string(observation.Metric.Value) != "null"
}

func scalarNumber(raw json.RawMessage) (float64, error) {
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return 0, err
	}
	value, err := number.Float64()
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errors.New("not a finite number")
	}
	return value, nil
}

func independent(phonebox, soptraz *model.Observation) bool {
	left := phonebox.Producer.IndependenceGroup
	right := soptraz.Producer.IndependenceGroup
	return left != "" && right != "" && left != "unknown" && right != "unknown" && left != right
}

func windowsComparable(left, right *model.Observation) bool {
	if left.Window == nil && right.Window == nil {
		return true
	}
	if left.Window == nil || right.Window == nil {
		return false
	}
	return !left.Window.End.Before(right.Window.Start) && !right.Window.End.Before(left.Window.Start)
}

func absDuration(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}
