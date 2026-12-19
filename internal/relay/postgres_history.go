package relay

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// QueryNodeHistoryContext returns a bounded page belonging only to the device
// bound to token. Credential identity, tenant scope and device scope all come
// from trusted database rows; caller-supplied tenant IDs are never accepted.
func (s *PostgresRelayStore) QueryNodeHistoryContext(
	ctx context.Context,
	token string,
	expectedDeviceID string,
	query NodeHistoryQuery,
) (NodeHistoryPage, error) {
	if s == nil || s.db == nil {
		return NodeHistoryPage{}, ErrPostgresDatabaseRequired
	}
	if ctx == nil {
		return NodeHistoryPage{}, errors.New("PostgreSQL history query context is required")
	}
	if err := validateRelayDeviceID(expectedDeviceID); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: invalid device path", ErrInvalidNodeHistoryQuery)
	}
	if err := validateNodeHistoryQuery(query); err != nil {
		return NodeHistoryPage{}, err
	}
	tokenHash, tokenHashHex, err := postgresCredentialHash(token)
	if err != nil {
		return NodeHistoryPage{}, ErrInvalidNodeCredential
	}

	ctx, cancel := context.WithTimeout(ctx, DefaultPostgresIngestTimeout)
	defer cancel()
	// This transaction performs only SELECTs and transaction-scoped advisory
	// locks. It is not declared READ ONLY because pg_advisory_xact_lock is used
	// to order the read against concurrent credential rotation/revocation.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: begin Node history query: %v", ErrRelayStatePersistence, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := setPostgresLocalSetting(ctx, tx, "signal.credential_hash", tokenHashHex); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: scope Node credential lookup: %v", ErrRelayStatePersistence, err)
	}

	var tenantID, deviceID string
	var firstGeneration int64
	var firstRevokedAt sql.NullTime
	err = tx.QueryRowContext(ctx,
		"SELECT tenant_id::text, device_id, generation, revoked_at FROM signal.node_credentials WHERE token_hash = $1",
		tokenHash,
	).Scan(&tenantID, &deviceID, &firstGeneration, &firstRevokedAt)
	if errors.Is(err, sql.ErrNoRows) || firstRevokedAt.Valid {
		return NodeHistoryPage{}, ErrInvalidNodeCredential
	}
	if err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: resolve Node history credential: %v", ErrRelayStatePersistence, err)
	}
	if deviceID != expectedDeviceID {
		return NodeHistoryPage{}, ErrNodeIdentityMismatch
	}
	if firstGeneration <= 0 || tenantID == "" {
		return NodeHistoryPage{}, fmt.Errorf("%w: stored Node credential metadata is invalid", ErrRelayStatePersistence)
	}
	if err := setPostgresLocalSetting(ctx, tx, "signal.tenant_id", tenantID); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: scope history tenant: %v", ErrRelayStatePersistence, err)
	}
	if err := lockPostgresNodeCredential(ctx, tx, tenantID, deviceID); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: lock history credential lifecycle: %v", ErrRelayStatePersistence, err)
	}

	var currentHash []byte
	var currentGeneration int64
	var revokedAt sql.NullTime
	err = tx.QueryRowContext(ctx,
		"SELECT token_hash, generation, revoked_at FROM signal.node_credentials WHERE tenant_id = $1::uuid AND device_id = $2",
		tenantID, deviceID,
	).Scan(&currentHash, &currentGeneration, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) || revokedAt.Valid {
		return NodeHistoryPage{}, ErrInvalidNodeCredential
	}
	if err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: revalidate Node history credential: %v", ErrRelayStatePersistence, err)
	}
	if currentGeneration != firstGeneration || subtle.ConstantTimeCompare(currentHash, tokenHash) != 1 {
		return NodeHistoryPage{}, ErrInvalidNodeCredential
	}

	var deviceStatus, teamStatus, tenantStatus string
	err = tx.QueryRowContext(ctx,
		"SELECT d.status, t.status, tenant.status FROM signal.devices d JOIN signal.teams t ON t.tenant_id = d.tenant_id AND t.team_id = d.team_id JOIN signal.tenants tenant ON tenant.tenant_id = d.tenant_id WHERE d.tenant_id = $1::uuid AND d.device_id = $2",
		tenantID, deviceID,
	).Scan(&deviceStatus, &teamStatus, &tenantStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeHistoryPage{}, ErrInvalidNodeCredential
	}
	if err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: resolve Node history device/team: %v", ErrRelayStatePersistence, err)
	}
	if tenantStatus != "active" {
		return NodeHistoryPage{}, ErrTenantInactive
	}
	if deviceStatus != "active" || teamStatus != "active" {
		return NodeHistoryPage{}, ErrInvalidNodeCredential
	}
	if err := setPostgresLocalSetting(ctx, tx, "signal.device_id", deviceID); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: scope history device: %v", ErrRelayStatePersistence, err)
	}

	var historyEnabled bool
	var retentionDays int
	var retentionCutoff time.Time
	err = tx.QueryRowContext(ctx,
		"SELECT history_enabled, history_retention_days, now() - make_interval(days => history_retention_days) FROM signal.tenant_data_policies WHERE tenant_id = $1::uuid",
		tenantID,
	).Scan(&historyEnabled, &retentionDays, &retentionCutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeHistoryPage{}, fmt.Errorf("%w: tenant history policy is missing", ErrRelayStatePersistence)
	}
	if err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: read tenant history policy: %v", ErrRelayStatePersistence, err)
	}
	if !historyEnabled {
		return NodeHistoryPage{}, ErrNodeHistoryDisabled
	}
	if retentionDays < 1 || retentionDays > 3650 {
		return NodeHistoryPage{}, fmt.Errorf("%w: tenant history retention is invalid", ErrRelayStatePersistence)
	}
	if query.From.Before(retentionCutoff.UTC()) {
		return NodeHistoryPage{}, ErrNodeHistoryOutsideRetention
	}

	page, err := queryPostgresNodeHistoryPage(ctx, tx, deviceID, query)
	if err != nil {
		return NodeHistoryPage{}, err
	}
	if err := tx.Commit(); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: commit Node history query: %v", ErrRelayStatePersistence, err)
	}
	return page, nil
}

// queryPostgresNodeHistoryPage assumes the caller has already bound trusted
// tenant_id and device_id transaction settings. RLS independently enforces
// those settings even if a future query accidentally omits a device predicate.
func queryPostgresNodeHistoryPage(ctx context.Context, tx *sql.Tx, deviceID string, query NodeHistoryQuery) (NodeHistoryPage, error) {
	if tx == nil {
		return NodeHistoryPage{}, errors.New("PostgreSQL history transaction is required")
	}
	if err := validateNodeHistoryQuery(query); err != nil {
		return NodeHistoryPage{}, err
	}
	var cursorObservedAt any
	var cursorHistoryID any
	if query.HasCursor {
		cursorObservedAt = query.CursorObservedAt.UTC()
		cursorHistoryID = query.CursorHistoryID
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT history_id::text, observation_json, observed_at, received_at
		FROM signal.node_observation_history
		WHERE tenant_id = NULLIF(current_setting('signal.tenant_id', TRUE), '')::uuid
		  AND device_id = $1
		  AND observed_at >= $2
		  AND observed_at < $3
		  AND ($4::text = '' OR metric_name = $4)
		  AND ($5::timestamptz IS NULL OR (observed_at, history_id) < ($5::timestamptz, $6::uuid))
		ORDER BY observed_at DESC, history_id DESC
		LIMIT $7
	`, deviceID, query.From.UTC(), query.To.UTC(), query.MetricName,
		cursorObservedAt, cursorHistoryID, query.Limit+1)
	if err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: query Node observation history: %v", ErrRelayStatePersistence, err)
	}
	defer rows.Close()

	page := NodeHistoryPage{
		DeviceID: deviceID, From: query.From.UTC(), To: query.To.UTC(),
		MetricName: query.MetricName, Observations: make([]NodeHistoryObservation, 0, query.Limit),
	}
	hasMore := false
	var lastObservedAt time.Time
	var lastHistoryID string
	for rows.Next() {
		var historyID string
		var observationJSON []byte
		var observedAt, receivedAt time.Time
		if err := rows.Scan(&historyID, &observationJSON, &observedAt, &receivedAt); err != nil {
			return NodeHistoryPage{}, fmt.Errorf("%w: read Node history row: %v", ErrRelayStatePersistence, err)
		}
		if len(page.Observations) == query.Limit {
			hasMore = true
			break
		}
		if !json.Valid(observationJSON) || !isCanonicalPostgresUUID(historyID) {
			return NodeHistoryPage{}, fmt.Errorf("%w: stored Node history row is invalid", ErrRelayStatePersistence)
		}
		page.Observations = append(page.Observations, NodeHistoryObservation{
			Observation: append(json.RawMessage(nil), observationJSON...),
			ReceivedAt:  receivedAt.UTC(),
		})
		lastObservedAt = observedAt.UTC()
		lastHistoryID = historyID
	}
	if err := rows.Err(); err != nil {
		return NodeHistoryPage{}, fmt.Errorf("%w: iterate Node history rows: %v", ErrRelayStatePersistence, err)
	}
	if hasMore && len(page.Observations) > 0 {
		page.NextCursor, err = encodeNodeHistoryCursor(deviceID, query, lastObservedAt, lastHistoryID)
		if err != nil {
			return NodeHistoryPage{}, fmt.Errorf("%w: create next page cursor: %v", ErrRelayStatePersistence, err)
		}
	}
	return page, nil
}
