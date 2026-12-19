package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultNodeHistoryPageSize = 250
	MaxNodeHistoryPageSize     = 500
	MaxNodeHistoryRange        = 31 * 24 * time.Hour
	MaxNodeHistoryCursorBytes  = 1024
)

var ErrInvalidNodeHistoryQuery = errors.New("invalid Node history query")

// NodeHistoryQuery is a bounded, device-scoped history request. From is
// inclusive and To is exclusive. Cursor fields are populated only by the
// strict HTTP cursor decoder.
type NodeHistoryQuery struct {
	From              time.Time
	To                time.Time
	MetricName        string
	Limit             int
	HasCursor         bool
	CursorObservedAt  time.Time
	CursorHistoryID   string
}

type NodeHistoryObservation struct {
	Observation json.RawMessage `json:"observation"`
	ReceivedAt  time.Time       `json:"receivedAt"`
}

type NodeHistoryPage struct {
	DeviceID     string                    `json:"deviceId"`
	From         time.Time                 `json:"from"`
	To           time.Time                 `json:"to"`
	MetricName   string                    `json:"metric,omitempty"`
	Observations []NodeHistoryObservation  `json:"observations"`
	NextCursor   string                    `json:"nextCursor,omitempty"`
}

// NodeHistoryQuerier exposes only the history belonging to the bearer
// credential's own device. It is deliberately separate from tenant-wide
// operator/admin reporting.
type NodeHistoryQuerier interface {
	QueryNodeHistory(string, string, NodeHistoryQuery) (NodeHistoryPage, error)
}

// NodeHistoryContextQuerier is the context-aware database implementation.
type NodeHistoryContextQuerier interface {
	QueryNodeHistoryContext(context.Context, string, string, NodeHistoryQuery) (NodeHistoryPage, error)
}

type nodeHistoryCursor struct {
	DeviceID       string    `json:"deviceId"`
	From           time.Time `json:"from"`
	To             time.Time `json:"to"`
	MetricName     string    `json:"metric,omitempty"`
	ObservedAt     time.Time `json:"observedAt"`
	HistoryID      string    `json:"historyId"`
}

func parseNodeHistoryQuery(values url.Values, deviceID string) (NodeHistoryQuery, error) {
	if err := validateRelayDeviceID(deviceID); err != nil {
		return NodeHistoryQuery{}, fmt.Errorf("%w: invalid device path", ErrInvalidNodeHistoryQuery)
	}
	allowed := map[string]struct{}{
		"from": {}, "to": {}, "metric": {}, "limit": {}, "cursor": {},
	}
	for key := range values {
		if _, ok := allowed[key]; !ok {
			return NodeHistoryQuery{}, fmt.Errorf("%w: unsupported query parameter %q", ErrInvalidNodeHistoryQuery, key)
		}
	}
	fromText, err := singleHistoryQueryValue(values, "from", true)
	if err != nil {
		return NodeHistoryQuery{}, err
	}
	toText, err := singleHistoryQueryValue(values, "to", true)
	if err != nil {
		return NodeHistoryQuery{}, err
	}
	from, err := time.Parse(time.RFC3339Nano, fromText)
	if err != nil {
		return NodeHistoryQuery{}, fmt.Errorf("%w: from must be RFC3339 with a timezone", ErrInvalidNodeHistoryQuery)
	}
	to, err := time.Parse(time.RFC3339Nano, toText)
	if err != nil {
		return NodeHistoryQuery{}, fmt.Errorf("%w: to must be RFC3339 with a timezone", ErrInvalidNodeHistoryQuery)
	}
	query := NodeHistoryQuery{
		From: from.UTC(),
		To:   to.UTC(),
		Limit: DefaultNodeHistoryPageSize,
	}
	metric, err := singleHistoryQueryValue(values, "metric", false)
	if err != nil {
		return NodeHistoryQuery{}, err
	}
	query.MetricName = strings.TrimSpace(metric)
	if len(query.MetricName) > 128 {
		return NodeHistoryQuery{}, fmt.Errorf("%w: metric exceeds 128 characters", ErrInvalidNodeHistoryQuery)
	}
	limitText, err := singleHistoryQueryValue(values, "limit", false)
	if err != nil {
		return NodeHistoryQuery{}, err
	}
	if limitText != "" {
		limit, parseErr := strconv.Atoi(limitText)
		if parseErr != nil || limit < 1 || limit > MaxNodeHistoryPageSize {
			return NodeHistoryQuery{}, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidNodeHistoryQuery, MaxNodeHistoryPageSize)
		}
		query.Limit = limit
	}
	if err := validateNodeHistoryQuery(query); err != nil {
		return NodeHistoryQuery{}, err
	}
	cursorText, err := singleHistoryQueryValue(values, "cursor", false)
	if err != nil {
		return NodeHistoryQuery{}, err
	}
	if cursorText != "" {
		cursor, err := decodeNodeHistoryCursor(cursorText)
		if err != nil {
			return NodeHistoryQuery{}, err
		}
		if cursor.DeviceID != deviceID ||
			!cursor.From.Equal(query.From) ||
			!cursor.To.Equal(query.To) ||
			cursor.MetricName != query.MetricName ||
			cursor.ObservedAt.Before(query.From) ||
			!cursor.ObservedAt.Before(query.To) {
			return NodeHistoryQuery{}, fmt.Errorf("%w: cursor does not match the requested device or filters", ErrInvalidNodeHistoryQuery)
		}
		query.HasCursor = true
		query.CursorObservedAt = cursor.ObservedAt.UTC()
		query.CursorHistoryID = cursor.HistoryID
	}
	return query, nil
}

func singleHistoryQueryValue(values url.Values, name string, required bool) (string, error) {
	items, exists := values[name]
	if !exists {
		if required {
			return "", fmt.Errorf("%w: %s is required", ErrInvalidNodeHistoryQuery, name)
		}
		return "", nil
	}
	if len(items) != 1 || strings.TrimSpace(items[0]) == "" {
		return "", fmt.Errorf("%w: %s must appear exactly once and be non-empty", ErrInvalidNodeHistoryQuery, name)
	}
	return strings.TrimSpace(items[0]), nil
}

func validateNodeHistoryQuery(query NodeHistoryQuery) error {
	if query.From.IsZero() || query.To.IsZero() || !query.To.After(query.From) {
		return fmt.Errorf("%w: from must precede to", ErrInvalidNodeHistoryQuery)
	}
	if query.To.Sub(query.From) > MaxNodeHistoryRange {
		return fmt.Errorf("%w: requested range must not exceed 31 days", ErrInvalidNodeHistoryQuery)
	}
	if query.Limit < 1 || query.Limit > MaxNodeHistoryPageSize {
		return fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidNodeHistoryQuery, MaxNodeHistoryPageSize)
	}
	if len(query.MetricName) > 128 {
		return fmt.Errorf("%w: metric exceeds 128 characters", ErrInvalidNodeHistoryQuery)
	}
	if query.HasCursor {
		if query.CursorObservedAt.IsZero() || !isCanonicalPostgresUUID(query.CursorHistoryID) {
			return fmt.Errorf("%w: cursor position is invalid", ErrInvalidNodeHistoryQuery)
		}
	}
	return nil
}

func encodeNodeHistoryCursor(deviceID string, query NodeHistoryQuery, observedAt time.Time, historyID string) (string, error) {
	if !isCanonicalPostgresUUID(historyID) {
		return "", errors.New("history row has an invalid UUID")
	}
	data, err := json.Marshal(nodeHistoryCursor{
		DeviceID: deviceID, From: query.From.UTC(), To: query.To.UTC(),
		MetricName: query.MetricName, ObservedAt: observedAt.UTC(), HistoryID: historyID,
	})
	if err != nil {
		return "", fmt.Errorf("encode Node history cursor: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	if len(encoded) > MaxNodeHistoryCursorBytes {
		return "", errors.New("encoded Node history cursor exceeds size limit")
	}
	return encoded, nil
}

func decodeNodeHistoryCursor(encoded string) (nodeHistoryCursor, error) {
	if len(encoded) == 0 || len(encoded) > MaxNodeHistoryCursorBytes {
		return nodeHistoryCursor{}, fmt.Errorf("%w: cursor size is invalid", ErrInvalidNodeHistoryQuery)
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nodeHistoryCursor{}, fmt.Errorf("%w: cursor encoding is invalid", ErrInvalidNodeHistoryQuery)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var cursor nodeHistoryCursor
	if err := decoder.Decode(&cursor); err != nil {
		return nodeHistoryCursor{}, fmt.Errorf("%w: cursor payload is invalid", ErrInvalidNodeHistoryQuery)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nodeHistoryCursor{}, fmt.Errorf("%w: cursor has trailing data", ErrInvalidNodeHistoryQuery)
	}
	if validateRelayDeviceID(cursor.DeviceID) != nil || !isCanonicalPostgresUUID(cursor.HistoryID) ||
		cursor.From.IsZero() || cursor.To.IsZero() || cursor.ObservedAt.IsZero() {
		return nodeHistoryCursor{}, fmt.Errorf("%w: cursor payload is incomplete", ErrInvalidNodeHistoryQuery)
	}
	return cursor, nil
}

func isCanonicalPostgresUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	for index, char := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f')) {
			return false
		}
	}
	return true
}

func nodeHistoryDeviceIDFromPath(path string) (string, bool) {
	segments := strings.Split(path, "/")
	if len(segments) != 5 || segments[0] != "" ||
		segments[1] != "v1" || segments[2] != "nodes" ||
		segments[4] != "history" || validateRelayDeviceID(segments[3]) != nil {
		return "", false
	}
	return segments[3], true
}
