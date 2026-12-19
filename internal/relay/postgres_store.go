package relay

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	DefaultPostgresIngestTimeout = 15 * time.Second
	maxPostgresSequence          = uint64(1<<63 - 1)
)

var ErrPostgresAuthenticatedAcceptRequired = errors.New("PostgreSQL Relay requires credential-bound transactional acceptance")

// PostgresRelayStore authenticates Node credentials and stores accepted
// observations in PostgreSQL. The caller owns the database pool's lifetime.
type PostgresRelayStore struct {
	db *sql.DB
}

func NewPostgresRelayStore(db *sql.DB) (*PostgresRelayStore, error) {
	if db == nil {
		return nil, ErrPostgresDatabaseRequired
	}
	return &PostgresRelayStore{db: db}, nil
}

// Authenticate preserves the existing NodeCredentialVerifier contract.
func (s *PostgresRelayStore) Authenticate(token string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultPostgresIngestTimeout)
	defer cancel()
	return s.AuthenticateContext(ctx, token)
}

// AuthenticateContext performs a narrow credential-hash lookup. The RLS
// credential_hash policy reveals only the row matching this random bearer
// token's SHA-256 digest, without requiring an untrusted tenant ID.
func (s *PostgresRelayStore) AuthenticateContext(ctx context.Context, token string) (string, error) {
	if s == nil || s.db == nil || ctx == nil {
		return "", ErrInvalidNodeCredential
	}
	hash, hashHex, err := postgresCredentialHash(token)
	if err != nil {
		return "", ErrInvalidNodeCredential
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", ErrCredentialStoreUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	if err := setPostgresLocalSetting(ctx, tx, "signal.credential_hash", hashHex); err != nil {
		return "", ErrCredentialStoreUnavailable
	}
	var deviceID string
	err = tx.QueryRowContext(ctx, "SELECT device_id FROM signal.node_credentials WHERE token_hash = $1 AND revoked_at IS NULL", hash).Scan(&deviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidNodeCredential
	}
	if err != nil || validateRelayDeviceID(deviceID) != nil {
		return "", ErrCredentialStoreUnavailable
	}
	if err := tx.Commit(); err != nil {
		return "", ErrCredentialStoreUnavailable
	}
	return deviceID, nil
}

// Accept implements NodeBatchAcceptor but refuses unauthenticated use. The
// HTTP handler uses AcceptAuthenticated for this store.
func (s *PostgresRelayStore) Accept(NodeBatch, time.Time) error {
	return ErrPostgresAuthenticatedAcceptRequired
}

// AcceptAuthenticated revalidates the presented credential under a row lock,
// validates replay position, and writes the batch ledger, immutable history,
// latest-state projection and replay position in one transaction. The HTTP
// handler sends its success ACK only after this method commits.
func (s *PostgresRelayStore) AcceptAuthenticated(ctx context.Context, token, expectedDeviceID string, batch NodeBatch, receivedAt time.Time) error {
	if s == nil || s.db == nil {
		return ErrPostgresDatabaseRequired
	}
	if ctx == nil {
		return errors.New("PostgreSQL ingest context is required")
	}
	if receivedAt.IsZero() {
		return errors.New("Relay receive time is required")
	}
	if err := ValidateAuthorizedNodeBatch(expectedDeviceID, expectedDeviceID, batch, receivedAt); err != nil {
		return err
	}
	hash, hashHex, err := postgresCredentialHash(token)
	if err != nil {
		return ErrInvalidNodeCredential
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultPostgresIngestTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("%w: begin PostgreSQL Node ingest transaction: %v", ErrRelayStatePersistence, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := acceptPostgresNodeBatch(ctx, tx, hash, hashHex, expectedDeviceID, batch, receivedAt.UTC()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit PostgreSQL Node ingest transaction: %v", ErrRelayStatePersistence, err)
	}
	return nil
}

const postgresNodeCredentialLockSeed = int64(0x5349474e414c)

func lockPostgresNodeCredential(ctx context.Context, tx *sql.Tx, tenantID, deviceID string) error {
	if tx == nil || tenantID == "" || deviceID == "" {
		return errors.New("tenant and device are required for credential lifecycle lock")
	}
	// A 64-bit advisory key is namespaced by the trusted server-side tenant and
	// device identifiers. Hash collisions only serialize unrelated devices;
	// they cannot grant access or weaken replay validation.
	_, err := tx.ExecContext(ctx,
		"SELECT pg_advisory_xact_lock(hashtextextended($1, $2))",
		tenantID+":"+deviceID, postgresNodeCredentialLockSeed)
	return err
}

func postgresCredentialHash(token string) ([]byte, string, error) {
	if err := ValidateNodeCredentialToken(token); err != nil {
		return nil, "", ErrInvalidNodeCredential
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != NodeCredentialBytes {
		return nil, "", ErrInvalidNodeCredential
	}
	digest := sha256.Sum256(raw)
	return append([]byte(nil), digest[:]...), hex.EncodeToString(digest[:]), nil
}

func setPostgresLocalSetting(ctx context.Context, tx *sql.Tx, name, value string) error {
	if name == "" {
		return errors.New("PostgreSQL setting name is required")
	}
	_, err := tx.ExecContext(ctx, "SELECT set_config($1, $2, TRUE)", name, value)
	return err
}

func acceptPostgresNodeBatch(ctx context.Context, tx *sql.Tx, tokenHash []byte, tokenHashHex, expectedDeviceID string, batch NodeBatch, receivedAt time.Time) error {
	if tx == nil {
		return errors.New("PostgreSQL ingest transaction is required")
	}
	if batch.DeviceID != expectedDeviceID || expectedDeviceID == "" {
		return ErrNodeIdentityMismatch
	}
	if batch.Sequence > maxPostgresSequence {
		return fmt.Errorf("%w: sequence exceeds PostgreSQL BIGINT capacity", ErrReplayRejected)
	}
	if err := setPostgresLocalSetting(ctx, tx, "signal.credential_hash", tokenHashHex); err != nil {
		return fmt.Errorf("%w: scope credential lookup: %v", ErrRelayStatePersistence, err)
	}

	// The hash policy permits one narrow pre-tenant lookup. It does not grant
	// visibility of other credential rows.
	var tenantID, deviceID string
	var firstGeneration int64
	var firstRevokedAt sql.NullTime
	err := tx.QueryRowContext(ctx, "SELECT tenant_id::text, device_id, generation, revoked_at FROM signal.node_credentials WHERE token_hash = $1", tokenHash).
		Scan(&tenantID, &deviceID, &firstGeneration, &firstRevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidNodeCredential
	}
	if err != nil {
		return fmt.Errorf("%w: resolve Node credential tenant: %v", ErrRelayStatePersistence, err)
	}
	if deviceID != expectedDeviceID || firstRevokedAt.Valid {
		return ErrInvalidNodeCredential
	}
	if firstGeneration <= 0 || tenantID == "" {
		return fmt.Errorf("%w: stored Node credential metadata is invalid", ErrRelayStatePersistence)
	}
	if err := setPostgresLocalSetting(ctx, tx, "signal.tenant_id", tenantID); err != nil {
		return fmt.Errorf("%w: scope tenant transaction: %v", ErrRelayStatePersistence, err)
	}
	// Bind read access to the credential-owned device. The restrictive history
	// RLS policy requires this server-derived setting in addition to tenant scope.
	if err := setPostgresLocalSetting(ctx, tx, "signal.device_id", deviceID); err != nil {
		return fmt.Errorf("%w: scope device transaction: %v", ErrRelayStatePersistence, err)
	}

	// Serialize every ingest and credential lifecycle change for this
	// tenant/device without granting the Relay role UPDATE on credentials.
	// Provision/rotate/revoke operations must acquire this same transaction lock.
	if err := lockPostgresNodeCredential(ctx, tx, tenantID, deviceID); err != nil {
		return fmt.Errorf("%w: lock Node credential lifecycle: %v", ErrRelayStatePersistence, err)
	}
	var lockedHash []byte
	var lockedGeneration int64
	var revokedAt sql.NullTime
	err = tx.QueryRowContext(ctx, "SELECT token_hash, generation, revoked_at FROM signal.node_credentials WHERE tenant_id = $1::uuid AND device_id = $2", tenantID, deviceID).
		Scan(&lockedHash, &lockedGeneration, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidNodeCredential
	}
	if err != nil {
		return fmt.Errorf("%w: revalidate Node credential: %v", ErrRelayStatePersistence, err)
	}
	if revokedAt.Valid || lockedGeneration != firstGeneration || subtle.ConstantTimeCompare(lockedHash, tokenHash) != 1 {
		return ErrInvalidNodeCredential
	}

	var teamID, deviceStatus, teamStatus, tenantStatus string
	err = tx.QueryRowContext(ctx, "SELECT d.team_id::text, d.status, t.status, tenant.status FROM signal.devices d JOIN signal.teams t ON t.tenant_id = d.tenant_id AND t.team_id = d.team_id JOIN signal.tenants tenant ON tenant.tenant_id = d.tenant_id WHERE d.tenant_id = $1::uuid AND d.device_id = $2", tenantID, deviceID).
		Scan(&teamID, &deviceStatus, &teamStatus, &tenantStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidNodeCredential
	}
	if err != nil {
		return fmt.Errorf("%w: resolve Node device/team: %v", ErrRelayStatePersistence, err)
	}
	if tenantStatus != "active" {
		return ErrTenantInactive
	}
	if deviceStatus != "active" || teamStatus != "active" {
		return ErrInvalidNodeCredential
	}

	var historyEnabled bool
	var retentionDays int
	err = tx.QueryRowContext(ctx,
		"SELECT history_enabled, history_retention_days FROM signal.tenant_data_policies WHERE tenant_id = $1::uuid",
		tenantID,
	).Scan(&historyEnabled, &retentionDays)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: tenant history policy is missing", ErrRelayStatePersistence)
	}
	if err != nil {
		return fmt.Errorf("%w: read tenant history policy: %v", ErrRelayStatePersistence, err)
	}
	if retentionDays < 1 || retentionDays > 3650 {
		return fmt.Errorf("%w: tenant history retention is invalid", ErrRelayStatePersistence)
	}

	positions := make(map[string]replayPosition, 1)
	var previousSession string
	var previousSequence int64
	var previousSentAt time.Time
	err = tx.QueryRowContext(ctx, "SELECT session_id, sequence_no, sent_at FROM signal.node_replay_state WHERE tenant_id = $1::uuid AND device_id = $2 FOR UPDATE", tenantID, deviceID).
		Scan(&previousSession, &previousSequence, &previousSentAt)
	if err == nil {
		if previousSequence <= 0 {
			return fmt.Errorf("%w: stored replay sequence is invalid", ErrRelayStatePersistence)
		}
		positions[deviceID] = replayPosition{sessionID: previousSession, sequence: uint64(previousSequence), sentAt: previousSentAt}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: read Node replay position: %v", ErrRelayStatePersistence, err)
	}
	if err := validateReplayAdvance(positions, batch, receivedAt); err != nil {
		return err
	}

	incoming := make(map[metricIdentity]model.Observation, len(batch.Observations))
	for _, observation := range batch.Observations {
		key := identityForMetric(observation)
		if _, exists := incoming[key]; exists {
			return ErrDuplicateMetricIdentity
		}
		incoming[key] = observation
	}
	latestKeys, err := postgresLatestMetricIdentities(ctx, tx, tenantID, deviceID)
	if err != nil {
		return fmt.Errorf("%w: read latest metric identities: %v", ErrRelayStatePersistence, err)
	}
	for key := range incoming {
		latestKeys[key] = struct{}{}
	}
	if len(latestKeys) > MaxNodeStoredObservations {
		return fmt.Errorf("%w: latest observations exceed %d entries", ErrNodeStateCapacity, MaxNodeStoredObservations)
	}

	var batchID string
	if historyEnabled {
		err = tx.QueryRowContext(ctx, "INSERT INTO signal.node_ingest_batches (tenant_id, team_id, device_id, session_id, sequence_no, protocol_version, sent_at, received_at, observation_count) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9) RETURNING batch_id::text",
			tenantID, teamID, deviceID, batch.SessionID, int64(batch.Sequence), batch.SchemaVersion, batch.SentAt.UTC(), receivedAt, len(batch.Observations)).
			Scan(&batchID)
		if err != nil {
			return fmt.Errorf("%w: insert Node ingest ledger: %v", ErrRelayStatePersistence, err)
		}
	}

	for _, observation := range batch.Observations {
		if historyEnabled {
			if err := insertPostgresObservationHistory(ctx, tx, tenantID, teamID, deviceID, batchID, batch, observation, receivedAt); err != nil {
				return fmt.Errorf("%w: insert immutable Node observation: %v", ErrRelayStatePersistence, err)
			}
		}
		if err := upsertPostgresLatestObservation(ctx, tx, tenantID, teamID, deviceID, observation, receivedAt); err != nil {
			return fmt.Errorf("%w: update latest Node observation: %v", ErrRelayStatePersistence, err)
		}
	}

	_, err = tx.ExecContext(ctx, "INSERT INTO signal.node_replay_state (tenant_id, device_id, session_id, sequence_no, sent_at, received_at) VALUES ($1::uuid, $2, $3, $4, $5, $6) ON CONFLICT (tenant_id, device_id) DO UPDATE SET session_id = EXCLUDED.session_id, sequence_no = EXCLUDED.sequence_no, sent_at = EXCLUDED.sent_at, received_at = EXCLUDED.received_at",
		tenantID, deviceID, batch.SessionID, int64(batch.Sequence), batch.SentAt.UTC(), receivedAt)
	if err != nil {
		return fmt.Errorf("%w: update Node replay position: %v", ErrRelayStatePersistence, err)
	}
	return nil
}

func postgresLatestMetricIdentities(ctx context.Context, tx *sql.Tx, tenantID, deviceID string) (map[metricIdentity]struct{}, error) {
	rows, err := tx.QueryContext(ctx, "SELECT producer_product, adapter_id, measurement_path, metric_name, metric_scope, scope_id FROM signal.node_latest_observations WHERE tenant_id = $1::uuid AND device_id = $2", tenantID, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[metricIdentity]struct{})
	for rows.Next() {
		var key metricIdentity
		if err := rows.Scan(&key.product, &key.adapterID, &key.measurementPath, &key.name, &key.scope, &key.scopeID); err != nil {
			return nil, err
		}
		result[key] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func insertPostgresObservationHistory(ctx context.Context, tx *sql.Tx, tenantID, teamID, deviceID, batchID string, batch NodeBatch, observation model.Observation, receivedAt time.Time) error {
	observationJSON, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	limitations := observation.Limitations
	if limitations == nil {
		limitations = []string{}
	}
	limitationsJSON, err := json.Marshal(limitations)
	if err != nil {
		return err
	}
	var windowStart, windowEnd any
	if observation.Window != nil {
		windowStart = observation.Window.Start.UTC()
		windowEnd = observation.Window.End.UTC()
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO signal.node_observation_history (tenant_id, team_id, device_id, batch_id, session_id, sequence_no, observation_id, producer_product, producer_component, producer_version, adapter_id, adapter_version, collector_family, measurement_path, independence_group, metric_name, metric_unit, metric_scope, scope_id, availability, value_json, observed_at, collected_at, received_at, window_start, window_end, sample_count, coverage, limitations, observation_json) VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21::jsonb, $22, $23, $24, $25, $26, $27, $28, $29::jsonb, $30::jsonb)",
		tenantID, teamID, deviceID, batchID, batch.SessionID, int64(batch.Sequence), observation.ID,
		string(observation.Producer.Product), observation.Producer.Component, observation.Producer.Version,
		observation.Producer.AdapterID, observation.Producer.AdapterVersion, observation.Producer.CollectorFamily,
		observation.Producer.MeasurementPath, observation.Producer.IndependenceGroup,
		observation.Metric.Name, observation.Metric.Unit, string(observation.Metric.Scope), observation.Metric.ScopeID,
		string(observation.Metric.Availability), string(observation.Metric.Value),
		observation.ObservedAt.UTC(), observation.CollectedAt.UTC(), receivedAt, windowStart, windowEnd,
		observation.SampleCount, string(observation.Coverage), string(limitationsJSON), string(observationJSON))
	return err
}

func upsertPostgresLatestObservation(ctx context.Context, tx *sql.Tx, tenantID, teamID, deviceID string, observation model.Observation, receivedAt time.Time) error {
	observationJSON, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO signal.node_latest_observations (tenant_id, team_id, device_id, producer_product, adapter_id, measurement_path, metric_name, metric_scope, scope_id, availability, value_json, metric_unit, observed_at, collected_at, received_at, observation_json) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $14, $15, $16::jsonb) ON CONFLICT (tenant_id, device_id, producer_product, adapter_id, measurement_path, metric_name, metric_scope, scope_id) DO UPDATE SET team_id = EXCLUDED.team_id, availability = EXCLUDED.availability, value_json = EXCLUDED.value_json, metric_unit = EXCLUDED.metric_unit, observed_at = EXCLUDED.observed_at, collected_at = EXCLUDED.collected_at, received_at = EXCLUDED.received_at, observation_json = EXCLUDED.observation_json WHERE EXCLUDED.observed_at > signal.node_latest_observations.observed_at OR (EXCLUDED.observed_at = signal.node_latest_observations.observed_at AND EXCLUDED.collected_at > signal.node_latest_observations.collected_at)",
		tenantID, teamID, deviceID, string(observation.Producer.Product), observation.Producer.AdapterID,
		observation.Producer.MeasurementPath, observation.Metric.Name, string(observation.Metric.Scope),
		observation.Metric.ScopeID, string(observation.Metric.Availability), string(observation.Metric.Value),
		observation.Metric.Unit, observation.ObservedAt.UTC(), observation.CollectedAt.UTC(), receivedAt, string(observationJSON))
	return err
}
