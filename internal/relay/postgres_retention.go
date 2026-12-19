package relay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	DefaultPostgresRetentionBatchSize  = 1000
	MaxPostgresRetentionBatchSize      = 5000
	DefaultPostgresRetentionMaxBatches = 100
	MaxPostgresRetentionMaxBatches     = 1000
	DefaultPostgresRetentionTimeout    = 2 * time.Minute
)

type PostgresRetentionStore struct {
	db *sql.DB
}

type PostgresRetentionResult struct {
	TenantID             string    `json:"tenantId"`
	RetentionDays        int       `json:"historyRetentionDays"`
	Cutoff               time.Time `json:"cutoff"`
	DevicesScanned       int       `json:"devicesScanned"`
	HistoryRowsDeleted   int64     `json:"historyRowsDeleted"`
	IngestBatchesDeleted int64     `json:"ingestBatchesDeleted"`
	BatchesProcessed     int       `json:"batchesProcessed"`
	MorePending          bool      `json:"morePending"`
}

func NewPostgresRetentionStore(db *sql.DB) (*PostgresRetentionStore, error) {
	if db == nil {
		return nil, ErrPostgresDatabaseRequired
	}
	return &PostgresRetentionStore{db: db}, nil
}

// PurgeTenant removes observations older than that tenant's configured finite
// retention window. Work is bounded by batchSize * maxBatches and each chunk
// commits independently. It leaves latest-state and replay projections intact.
func (s *PostgresRetentionStore) PurgeTenant(
	ctx context.Context,
	tenantID string,
	now time.Time,
	batchSize int,
	maxBatches int,
) (PostgresRetentionResult, error) {
	result := PostgresRetentionResult{TenantID: tenantID}
	if s == nil || s.db == nil {
		return result, ErrPostgresDatabaseRequired
	}
	if ctx == nil {
		return result, errors.New("PostgreSQL retention context is required")
	}
	if !isCanonicalPostgresUUID(tenantID) {
		return result, errors.New("tenant ID must be a canonical lowercase UUID")
	}
	if now.IsZero() {
		return result, errors.New("retention evaluation time is required")
	}
	if batchSize < 1 || batchSize > MaxPostgresRetentionBatchSize {
		return result, fmt.Errorf("retention batch size must be between 1 and %d", MaxPostgresRetentionBatchSize)
	}
	if maxBatches < 1 || maxBatches > MaxPostgresRetentionMaxBatches {
		return result, fmt.Errorf("retention max batches must be between 1 and %d", MaxPostgresRetentionMaxBatches)
	}

	ctx, cancel := context.WithTimeout(ctx, DefaultPostgresRetentionTimeout)
	defer cancel()
	now = now.UTC()

	var retentionDays int
	devices := make([]string, 0)
	readTx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, fmt.Errorf("begin PostgreSQL retention policy read: %w", err)
	}
	defer func() { _ = readTx.Rollback() }()
	if err := setPostgresLocalSetting(ctx, readTx, "signal.tenant_id", tenantID); err != nil {
		return result, fmt.Errorf("scope PostgreSQL retention tenant: %w", err)
	}
	if err := readTx.QueryRowContext(ctx,
		"SELECT history_retention_days FROM signal.tenant_data_policies WHERE tenant_id = $1::uuid",
		tenantID,
	).Scan(&retentionDays); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return result, errors.New("tenant history retention policy was not found")
		}
		return result, fmt.Errorf("read tenant retention policy: %w", err)
	}
	if retentionDays < 1 || retentionDays > 3650 {
		return result, errors.New("tenant history retention policy is outside the supported range")
	}
	rows, err := readTx.QueryContext(ctx,
		"SELECT device_id FROM signal.devices WHERE tenant_id = $1::uuid ORDER BY device_id",
		tenantID,
	)
	if err != nil {
		return result, fmt.Errorf("list tenant devices for retention: %w", err)
	}
	for rows.Next() {
		var deviceID string
		if err := rows.Scan(&deviceID); err != nil {
			_ = rows.Close()
			return result, fmt.Errorf("read tenant device for retention: %w", err)
		}
		devices = append(devices, deviceID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return result, fmt.Errorf("iterate tenant devices for retention: %w", err)
	}
	if err := rows.Close(); err != nil {
		return result, fmt.Errorf("close tenant device retention rows: %w", err)
	}
	if err := readTx.Commit(); err != nil {
		return result, fmt.Errorf("commit tenant retention policy read: %w", err)
	}

	cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	result.RetentionDays = retentionDays
	result.Cutoff = cutoff
	result.DevicesScanned = len(devices)

	for _, deviceID := range devices {
		for result.BatchesProcessed < maxBatches {
			tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				return result, fmt.Errorf("begin retention batch for device %s: %w", deviceID, err)
			}
			if err := setPostgresLocalSetting(ctx, tx, "signal.tenant_id", tenantID); err != nil {
				_ = tx.Rollback()
				return result, fmt.Errorf("scope retention tenant: %w", err)
			}
			if err := setPostgresLocalSetting(ctx, tx, "signal.device_id", deviceID); err != nil {
				_ = tx.Rollback()
				return result, fmt.Errorf("scope retention device: %w", err)
			}
			// Serialize retention workers for one tenant without granting UPDATE
			// on the immutable observation history table.
			if err := lockPostgresTenantRetention(ctx, tx, tenantID); err != nil {
				_ = tx.Rollback()
				return result, fmt.Errorf("lock tenant retention batch: %w", err)
			}

			var deletedHistory, deletedBatches int64
			err = tx.QueryRowContext(ctx, `
				WITH expired AS MATERIALIZED (
					SELECT history_id, batch_id
					FROM signal.node_observation_history
				WHERE tenant_id = $1::uuid
				  AND device_id = $2
				  AND observed_at < $3
				ORDER BY observed_at ASC, history_id ASC
				LIMIT $4
								),
				deleted_history AS (
					DELETE FROM signal.node_observation_history h
					USING expired e
					WHERE h.tenant_id = $1::uuid
				  AND h.device_id = $2
				  AND h.history_id = e.history_id
				RETURNING h.history_id, h.batch_id
				),
				candidate_batches AS (
					SELECT DISTINCT batch_id FROM deleted_history
				),
				deleted_batches AS (
					DELETE FROM signal.node_ingest_batches b
					USING candidate_batches c
					WHERE b.tenant_id = $1::uuid
				  AND b.device_id = $2
				  AND b.batch_id = c.batch_id
				  AND NOT EXISTS (
					SELECT 1 FROM signal.node_observation_history h
					WHERE h.tenant_id = $1::uuid
					  AND h.device_id = $2
					  AND h.batch_id = b.batch_id
						AND NOT EXISTS (
							SELECT 1 FROM deleted_history d
							WHERE d.history_id = h.history_id
						)
				  )
				RETURNING b.batch_id
				)
				SELECT
					(SELECT count(*) FROM deleted_history),
					(SELECT count(*) FROM deleted_batches)
			`, tenantID, deviceID, cutoff, batchSize).Scan(&deletedHistory, &deletedBatches)
			if err != nil {
				_ = tx.Rollback()
				return result, fmt.Errorf("purge expired history for device %s: %w", deviceID, err)
			}
			if deletedHistory > 0 {
				if err := insertPostgresAdminAudit(ctx, tx, tenantID, "history.retention_purged", "device", deviceID, map[string]any{
					"cutoff": cutoff, "historyRowsDeleted": deletedHistory,
					"ingestBatchesDeleted": deletedBatches,
				}, now); err != nil {
					_ = tx.Rollback()
					return result, err
				}
			}
			if err := tx.Commit(); err != nil {
				return result, fmt.Errorf("commit retention batch for device %s: %w", deviceID, err)
			}

			result.HistoryRowsDeleted += deletedHistory
			result.IngestBatchesDeleted += deletedBatches
			if deletedHistory == 0 {
				break
			}
			result.BatchesProcessed++
			if deletedHistory < int64(batchSize) {
				break
			}
		}
		if result.BatchesProcessed >= maxBatches {
			result.MorePending, err = s.hasExpiredHistory(ctx, tenantID, deviceID, cutoff)
			if err != nil {
				return result, err
			}
			if result.MorePending {
				return result, nil
			}
		}
	}

	return result, nil
}

func (s *PostgresRetentionStore) hasExpiredHistory(ctx context.Context, tenantID, deviceID string, cutoff time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("begin retention remainder check: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := setPostgresLocalSetting(ctx, tx, "signal.tenant_id", tenantID); err != nil {
		return false, err
	}
	if err := setPostgresLocalSetting(ctx, tx, "signal.device_id", deviceID); err != nil {
		return false, err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM signal.node_observation_history WHERE tenant_id = $1::uuid AND device_id = $2 AND observed_at < $3)",
		tenantID, deviceID, cutoff,
	).Scan(&exists); err != nil {
		return false, fmt.Errorf("check remaining expired history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit retention remainder check: %w", err)
	}
	return exists, nil
}

const postgresRetentionLockSeed = int64(0x524554454e54494f)

func lockPostgresTenantRetention(ctx context.Context, tx *sql.Tx, tenantID string) error {
	if tx == nil || tenantID == "" {
		return errors.New("tenant and transaction are required for retention lock")
	}
	_, err := tx.ExecContext(ctx,
		"SELECT pg_advisory_xact_lock(hashtextextended($1, $2))",
		tenantID, postgresRetentionLockSeed)
	return err
}
