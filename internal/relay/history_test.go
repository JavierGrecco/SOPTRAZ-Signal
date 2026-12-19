package relay

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestParseNodeHistoryQueryBoundsAndDefaults(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	values := url.Values{
		"from": {now.Add(-24 * time.Hour).Format(time.RFC3339Nano)},
		"to":   {now.Format(time.RFC3339Nano)},
	}
	query, err := parseNodeHistoryQuery(values, "device-01")
	if err != nil {
		t.Fatalf("parse valid history query: %v", err)
	}
	if query.Limit != DefaultNodeHistoryPageSize || query.HasCursor {
		t.Fatalf("default history query limit=%d cursor=%v; want %d and false", query.Limit, query.HasCursor, DefaultNodeHistoryPageSize)
	}
	if !query.From.Equal(now.Add(-24*time.Hour)) || !query.To.Equal(now) {
		t.Fatalf("parsed history range from=%s to=%s", query.From, query.To)
	}
}

func TestParseNodeHistoryQueryRejectsInvalidRequests(t *testing.T) {
	baseFrom := "2026-12-01T00:00:00Z"
	baseTo := "2026-12-02T00:00:00Z"
	tests := []struct {
		name   string
		values url.Values
	}{
		{name: "missing from", values: url.Values{"to": {baseTo}}},
		{name: "missing to", values: url.Values{"from": {baseFrom}}},
		{name: "duplicate from", values: url.Values{"from": {baseFrom, baseFrom}, "to": {baseTo}}},
		{name: "invalid timestamp", values: url.Values{"from": {"yesterday"}, "to": {baseTo}}},
		{name: "non increasing range", values: url.Values{"from": {baseTo}, "to": {baseFrom}}},
		{name: "range exceeds 31 days", values: url.Values{"from": {"2026-10-01T00:00:00Z"}, "to": {baseTo}}},
		{name: "zero limit", values: url.Values{"from": {baseFrom}, "to": {baseTo}, "limit": {"0"}}},
		{name: "limit too large", values: url.Values{"from": {baseFrom}, "to": {baseTo}, "limit": {"501"}}},
		{name: "unknown parameter", values: url.Values{"from": {baseFrom}, "to": {baseTo}, "tenantId": {"tenant-untrusted"}}},
		{name: "empty metric", values: url.Values{"from": {baseFrom}, "to": {baseTo}, "metric": {" "}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseNodeHistoryQuery(test.values, "device-01"); err == nil {
				t.Fatal("expected invalid history query to be rejected")
			} else if !strings.Contains(err.Error(), ErrInvalidNodeHistoryQuery.Error()) {
				t.Fatalf("error %v does not wrap the history query validation sentinel", err)
			}
		})
	}
	if _, err := parseNodeHistoryQuery(url.Values{"from": {baseFrom}, "to": {baseTo}}, "../other-device"); err == nil {
		t.Fatal("invalid device path was accepted")
	}
}

func TestNodeHistoryCursorBindsDeviceAndFilters(t *testing.T) {
	from := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	values := url.Values{
		"from":   {from.Format(time.RFC3339Nano)},
		"to":     {to.Format(time.RFC3339Nano)},
		"metric": {"cpu.utilization"},
		"limit":  {"1"},
	}
	query, err := parseNodeHistoryQuery(values, "device-01")
	if err != nil {
		t.Fatalf("parse first page query: %v", err)
	}
	historyID := "00000000-0000-0000-0000-000000000001"
	observedAt := from.Add(30 * time.Minute)
	cursor, err := encodeNodeHistoryCursor("device-01", query, observedAt, historyID)
	if err != nil {
		t.Fatalf("encode history cursor: %v", err)
	}
	values.Set("cursor", cursor)
	secondPage, err := parseNodeHistoryQuery(values, "device-01")
	if err != nil {
		t.Fatalf("parse cursor page: %v", err)
	}
	if !secondPage.HasCursor || !secondPage.CursorObservedAt.Equal(observedAt) || secondPage.CursorHistoryID != historyID {
		t.Fatalf("cursor was not restored: %+v", secondPage)
	}
	if _, err := parseNodeHistoryQuery(values, "device-02"); err == nil {
		t.Fatal("cursor created for another device was accepted")
	}
	changedMetric := url.Values{}
	for key, items := range values {
		changedMetric[key] = append([]string(nil), items...)
	}
	changedMetric.Set("metric", "memory.used")
	if _, err := parseNodeHistoryQuery(changedMetric, "device-01"); err == nil {
		t.Fatal("cursor was accepted with a different metric filter")
	}
	invalid := url.Values{}
	for key, items := range values {
		invalid[key] = append([]string(nil), items...)
	}
	invalid.Set("cursor", "not-base64")
	if _, err := parseNodeHistoryQuery(invalid, "device-01"); err == nil {
		t.Fatal("invalid cursor encoding was accepted")
	}
}

func TestNodeHistoryDevicePath(t *testing.T) {
	if id, ok := nodeHistoryDeviceIDFromPath("/v1/nodes/device-01/history"); !ok || id != "device-01" {
		t.Fatalf("valid history path parsed as %q, %v", id, ok)
	}
	for _, path := range []string{
		"/v1/nodes/device-01/observations",
		"/v1/nodes//history",
		"/v1/nodes/device-01/history/extra",
		"/v1/nodes/../history",
	} {
		if _, ok := nodeHistoryDeviceIDFromPath(path); ok {
			t.Errorf("invalid history path %q was accepted", path)
		}
	}
}
