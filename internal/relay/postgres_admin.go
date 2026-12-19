package relay

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// PostgresAdminStore performs one-off tenant/team/device and credential
// administration. Its database identity is separate from both the migrator
// and the long-running Relay runtime role.
type PostgresAdminStore struct {
	db *sql.DB
}

func NewPostgresAdminStore(db *sql.DB) (*PostgresAdminStore, error) {
	if db == nil {
		return nil, ErrPostgresDatabaseRequired
	}
	return &PostgresAdminStore{db: db}, nil
}

func (s *PostgresAdminStore) withTransaction(ctx context.Context, operation func(context.Context, *sql.Tx) error) error {
	if s == nil || s.db == nil {
		return ErrPostgresDatabaseRequired
	}
	if ctx == nil {
		return errors.New("PostgreSQL administration context is required")
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultPostgresIngestTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin PostgreSQL administration transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := operation(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit PostgreSQL administration transaction: %w", err)
	}
	return nil
}

func (s *PostgresAdminStore) CreateTenant(ctx context.Context, slug, displayName string, retentionDays int, now time.Time) (string, error) {
	var tenantID string
	err := s.withTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		tenantID, err = createPostgresTenantTx(ctx, tx, slug, displayName, retentionDays, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return tenantID, nil
}

func (s *PostgresAdminStore) CreateTeam(ctx context.Context, tenantID, slug, displayName string, now time.Time) (string, error) {
	var teamID string
	err := s.withTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		teamID, err = createPostgresTeamTx(ctx, tx, tenantID, slug, displayName, now)
		return err
	})
	if err != nil {
		return "", err
	}
	return teamID, nil
}

func (s *PostgresAdminStore) EnrollDevice(
	ctx context.Context,
	tenantID, teamID, deviceID, displayName, platform, architecture string,
	now time.Time,
) (string, uint64, error) {
	var token string
	var generation uint64
	err := s.withTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		token, generation, err = enrollPostgresDeviceTx(ctx, tx, tenantID, teamID, deviceID, displayName, platform, architecture, now)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return token, generation, nil
}

func (s *PostgresAdminStore) RotateCredential(ctx context.Context, tenantID, deviceID string, now time.Time) (string, uint64, error) {
	var token string
	var generation uint64
	err := s.withTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		token, generation, err = rotatePostgresCredentialTx(ctx, tx, tenantID, deviceID, now)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return token, generation, nil
}

func (s *PostgresAdminStore) RevokeCredential(ctx context.Context, tenantID, deviceID string, now time.Time) error {
	return s.withTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return revokePostgresCredentialTx(ctx, tx, tenantID, deviceID, now)
	})
}

func (s *PostgresAdminStore) ListCredentials(ctx context.Context, tenantID, deviceID string) ([]CredentialInfo, error) {
	var result []CredentialInfo
	err := s.withTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		result, err = listPostgresCredentialsTx(ctx, tx, tenantID, deviceID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func createPostgresTenantTx(ctx context.Context, tx *sql.Tx, slug, displayName string, retentionDays int, now time.Time) (string, error) {
	if tx == nil {
		return "", errors.New("PostgreSQL administration transaction is required")
	}
	if err := validatePostgresAdminSlug("tenant slug", slug); err != nil {
		return "", err
	}
	if err := validatePostgresAdminLabel("tenant display name", displayName, 200); err != nil {
		return "", err
	}
	if retentionDays < 1 || retentionDays > 3650 {
		return "", errors.New("history retention days must be between 1 and 3650")
	}
	if now.IsZero() {
		return "", errors.New("tenant creation time is required")
	}
	var tenantID string
	if err := tx.QueryRowContext(ctx,
		"INSERT INTO signal.tenants (slug, display_name) VALUES ($1, $2) RETURNING tenant_id::text",
		slug, strings.TrimSpace(displayName)).Scan(&tenantID); err != nil {
		return "", fmt.Errorf("create PostgreSQL tenant: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO signal.tenant_data_policies (tenant_id, history_enabled, history_retention_days, updated_at) VALUES ($1::uuid, TRUE, $2, $3)",
		tenantID, retentionDays, now.UTC()); err != nil {
		return "", fmt.Errorf("create tenant history policy: %w", err)
	}
	if err := insertPostgresAdminAudit(ctx, tx, tenantID, "tenant.created", "tenant", tenantID, map[string]any{
		"slug": slug, "historyRetentionDays": retentionDays,
	}, now); err != nil {
		return "", err
	}
	return tenantID, nil
}

func createPostgresTeamTx(ctx context.Context, tx *sql.Tx, tenantID, slug, displayName string, now time.Time) (string, error) {
	if tx == nil {
		return "", errors.New("PostgreSQL administration transaction is required")
	}
	if err := requireBatchField("tenantId", tenantID, 64); err != nil {
		return "", err
	}
	if err := requireActivePostgresTenant(ctx, tx, tenantID); err != nil {
		return "", err
	}
	if err := validatePostgresAdminSlug("team slug", slug); err != nil {
		return "", err
	}
	if err := validatePostgresAdminLabel("team display name", displayName, 200); err != nil {
		return "", err
	}
	if now.IsZero() {
		return "", errors.New("team creation time is required")
	}
	var teamID string
	if err := tx.QueryRowContext(ctx,
		"INSERT INTO signal.teams (tenant_id, slug, display_name) VALUES ($1::uuid, $2, $3) RETURNING team_id::text",
		tenantID, slug, strings.TrimSpace(displayName)).Scan(&teamID); err != nil {
		return "", fmt.Errorf("create PostgreSQL team: %w", err)
	}
	if err := insertPostgresAdminAudit(ctx, tx, tenantID, "team.created", "team", teamID, map[string]any{
		"slug": slug,
	}, now); err != nil {
		return "", err
	}
	return teamID, nil
}

func requireActivePostgresTenant(ctx context.Context, tx *sql.Tx, tenantID string) error {
	var status string
	err := tx.QueryRowContext(ctx,
		"SELECT status FROM signal.tenants WHERE tenant_id = $1::uuid",
		tenantID,
	).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("tenant does not exist")
	}
	if err != nil {
		return fmt.Errorf("read tenant status: %w", err)
	}
	if status != "active" {
		return ErrTenantInactive
	}
	return nil
}

func requireActivePostgresTenantAndTeam(ctx context.Context, tx *sql.Tx, tenantID, teamID string) error {
	if err := requireActivePostgresTenant(ctx, tx, tenantID); err != nil {
		return err
	}
	var status string
	err := tx.QueryRowContext(ctx,
		"SELECT status FROM signal.teams WHERE tenant_id = $1::uuid AND team_id = $2::uuid",
		tenantID, teamID,
	).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("team does not belong to the tenant or does not exist")
	}
	if err != nil {
		return fmt.Errorf("read team status: %w", err)
	}
	if status != "active" {
		return ErrTeamInactive
	}
	return nil
}

func enrollPostgresDeviceTx(
	ctx context.Context,
	tx *sql.Tx,
	tenantID, teamID, deviceID, displayName, platform, architecture string,
	now time.Time,
) (string, uint64, error) {
	if tx == nil {
		return "", 0, errors.New("PostgreSQL administration transaction is required")
	}
	if err := requireBatchField("tenantId", tenantID, 64); err != nil {
		return "", 0, err
	}
	if err := requireBatchField("teamId", teamID, 64); err != nil {
		return "", 0, err
	}
	if err := requireActivePostgresTenantAndTeam(ctx, tx, tenantID, teamID); err != nil {
		return "", 0, err
	}
	if err := validateRelayDeviceID(deviceID); err != nil {
		return "", 0, err
	}
	if strings.TrimSpace(displayName) == "" {
		displayName = deviceID
	}
	if err := validatePostgresAdminLabel("device display name", displayName, 200); err != nil {
		return "", 0, err
	}
	if err := validatePostgresOptionalLabel("device platform", platform, 64); err != nil {
		return "", 0, err
	}
	if err := validatePostgresOptionalLabel("device architecture", architecture, 32); err != nil {
		return "", 0, err
	}
	if now.IsZero() {
		return "", 0, errors.New("device enrollment time is required")
	}
	if err := lockPostgresNodeCredential(ctx, tx, tenantID, deviceID); err != nil {
		return "", 0, fmt.Errorf("lock Node credential lifecycle: %w", err)
	}
	token, tokenHashHex, err := newNodeCredential()
	if err != nil {
		return "", 0, err
	}
	tokenHash, err := hex.DecodeString(tokenHashHex)
	if err != nil {
		return "", 0, fmt.Errorf("decode generated Node credential verifier: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO signal.devices (tenant_id, team_id, device_id, display_name, platform, architecture) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6)",
		tenantID, teamID, deviceID, strings.TrimSpace(displayName), strings.TrimSpace(platform), strings.TrimSpace(architecture)); err != nil {
		return "", 0, fmt.Errorf("create PostgreSQL device: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO signal.node_credentials (tenant_id, device_id, token_hash, generation, issued_at) VALUES ($1::uuid, $2, $3, 1, $4)",
		tenantID, deviceID, tokenHash, now.UTC()); err != nil {
		return "", 0, fmt.Errorf("create PostgreSQL Node credential: %w", err)
	}
	if err := insertPostgresAdminAudit(ctx, tx, tenantID, "device.enrolled", "device", deviceID, map[string]any{
		"teamId": teamID, "credentialGeneration": 1,
	}, now); err != nil {
		return "", 0, err
	}
	return token, 1, nil
}

func rotatePostgresCredentialTx(ctx context.Context, tx *sql.Tx, tenantID, deviceID string, now time.Time) (string, uint64, error) {
	if tx == nil {
		return "", 0, errors.New("PostgreSQL administration transaction is required")
	}
	if err := requireBatchField("tenantId", tenantID, 64); err != nil {
		return "", 0, err
	}
	if err := validateRelayDeviceID(deviceID); err != nil {
		return "", 0, err
	}
	if now.IsZero() {
		return "", 0, errors.New("credential rotation time is required")
	}
	if err := lockPostgresNodeCredential(ctx, tx, tenantID, deviceID); err != nil {
		return "", 0, fmt.Errorf("lock Node credential lifecycle: %w", err)
	}
	var generation int64
	if err := tx.QueryRowContext(ctx,
		"SELECT generation FROM signal.node_credentials WHERE tenant_id = $1::uuid AND device_id = $2",
		tenantID, deviceID).Scan(&generation); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, ErrInvalidNodeCredential
		}
		return "", 0, fmt.Errorf("read current Node credential generation: %w", err)
	}
	if generation <= 0 || generation >= math.MaxInt64 {
		return "", 0, errors.New("Node credential generation cannot be incremented")
	}
	token, tokenHashHex, err := newNodeCredential()
	if err != nil {
		return "", 0, err
	}
	tokenHash, err := hex.DecodeString(tokenHashHex)
	if err != nil {
		return "", 0, fmt.Errorf("decode generated Node credential verifier: %w", err)
	}
	generation++
	if _, err := tx.ExecContext(ctx,
		"UPDATE signal.node_credentials SET token_hash = $1, generation = $2, issued_at = $3, revoked_at = NULL WHERE tenant_id = $4::uuid AND device_id = $5",
		tokenHash, generation, now.UTC(), tenantID, deviceID); err != nil {
		return "", 0, fmt.Errorf("rotate PostgreSQL Node credential: %w", err)
	}
	if err := insertPostgresAdminAudit(ctx, tx, tenantID, "credential.rotated", "device", deviceID, map[string]any{
		"generation": generation,
	}, now); err != nil {
		return "", 0, err
	}
	return token, uint64(generation), nil
}

func revokePostgresCredentialTx(ctx context.Context, tx *sql.Tx, tenantID, deviceID string, now time.Time) error {
	if tx == nil {
		return errors.New("PostgreSQL administration transaction is required")
	}
	if err := requireBatchField("tenantId", tenantID, 64); err != nil {
		return err
	}
	if err := validateRelayDeviceID(deviceID); err != nil {
		return err
	}
	if now.IsZero() {
		return errors.New("credential revocation time is required")
	}
	if err := lockPostgresNodeCredential(ctx, tx, tenantID, deviceID); err != nil {
		return fmt.Errorf("lock Node credential lifecycle: %w", err)
	}
	var generation int64
	var revokedAt sql.NullTime
	if err := tx.QueryRowContext(ctx,
		"SELECT generation, revoked_at FROM signal.node_credentials WHERE tenant_id = $1::uuid AND device_id = $2",
		tenantID, deviceID).Scan(&generation, &revokedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidNodeCredential
		}
		return fmt.Errorf("read Node credential before revocation: %w", err)
	}
	if revokedAt.Valid {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE signal.node_credentials SET revoked_at = $1 WHERE tenant_id = $2::uuid AND device_id = $3",
		now.UTC(), tenantID, deviceID); err != nil {
		return fmt.Errorf("revoke PostgreSQL Node credential: %w", err)
	}
	return insertPostgresAdminAudit(ctx, tx, tenantID, "credential.revoked", "device", deviceID, map[string]any{
		"generation": generation,
	}, now)
}

func listPostgresCredentialsTx(ctx context.Context, tx *sql.Tx, tenantID, deviceID string) ([]CredentialInfo, error) {
	if tx == nil {
		return nil, errors.New("PostgreSQL administration transaction is required")
	}
	if err := requireBatchField("tenantId", tenantID, 64); err != nil {
		return nil, err
	}
	if deviceID != "" {
		if err := validateRelayDeviceID(deviceID); err != nil {
			return nil, err
		}
	}
	query := "SELECT device_id, generation, issued_at, revoked_at FROM signal.node_credentials WHERE tenant_id = $1::uuid"
	args := []any{tenantID}
	if deviceID != "" {
		query += " AND device_id = $2"
		args = append(args, deviceID)
	}
	query += " ORDER BY device_id"
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list PostgreSQL Node credentials: %w", err)
	}
	defer rows.Close()
	result := make([]CredentialInfo, 0)
	for rows.Next() {
		var item CredentialInfo
		var generation int64
		if err := rows.Scan(&item.DeviceID, &generation, &item.IssuedAt, &item.RevokedAt); err != nil {
			return nil, fmt.Errorf("read PostgreSQL Node credential metadata: %w", err)
		}
		if generation <= 0 {
			return nil, errors.New("stored PostgreSQL Node credential generation is invalid")
		}
		item.Generation = uint64(generation)
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate PostgreSQL Node credential metadata: %w", err)
	}
	return result, nil
}

func insertPostgresAdminAudit(ctx context.Context, tx *sql.Tx, tenantID, action, targetType, targetID string, metadata any, now time.Time) error {
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("encode PostgreSQL administration audit metadata: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO signal.audit_events (tenant_id, action, target_type, target_id, occurred_at, metadata) VALUES ($1::uuid, $2, $3, $4, $5, $6::jsonb)",
		tenantID, action, targetType, targetID, now.UTC(), string(encoded)); err != nil {
		return fmt.Errorf("write PostgreSQL administration audit event: %w", err)
	}
	return nil
}

func validatePostgresAdminSlug(field, value string) error {
	if err := requireBatchField(field, value, 64); err != nil {
		return err
	}
	if value[0] == '-' || value[len(value)-1] == '-' {
		return fmt.Errorf("%s must start and end with a lowercase letter or digit", field)
	}
	for _, char := range value {
		if !((char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-') {
			return fmt.Errorf("%s must use lowercase ASCII letters, digits and hyphens only", field)
		}
	}
	return nil
}

func validatePostgresAdminLabel(field, value string, max int) error {
	if err := requireBatchField(field, value, max); err != nil {
		return err
	}
	return nil
}

func validatePostgresOptionalLabel(field, value string, max int) error {
	if len(value) > max {
		return fmt.Errorf("%s exceeds %d characters", field, max)
	}
	return nil
}
