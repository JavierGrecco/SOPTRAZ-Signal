package relay

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	PostgresSchemaVersion       = 3
	DefaultPostgresMaxOpenConns = 20
	DefaultPostgresMaxIdleConns = 5
	postgresMigrationLockID     = int64(0x5349474e414c)
	postgresMigrationMarker     = "-- signal-migration-statement"
)

var (
	ErrPostgresDatabaseRequired = errors.New("PostgreSQL database is required")
	ErrPostgresSchemaAhead      = errors.New("PostgreSQL schema version is newer than this Signal binary")
	ErrPostgresSchemaNotReady   = errors.New("PostgreSQL Relay schema is not current")
)

//go:embed postgres/migrations/*.sql
var postgresMigrationFiles embed.FS

// OpenPostgresDatabase opens a bounded pgx-backed database/sql pool and verifies
// connectivity before returning it. Remote URLs must explicitly use
// sslmode=verify-full; plaintext/insecure modes are only accepted for loopback
// development and local integration tests.
func OpenPostgresDatabase(ctx context.Context, databaseURL string) (*sql.DB, error) {
	if ctx == nil {
		return nil, errors.New("PostgreSQL connection context is required")
	}
	if strings.TrimSpace(databaseURL) == "" {
		return nil, errors.New("PostgreSQL connection URL is required")
	}
	if err := validatePostgresConnectionURL(databaseURL); err != nil {
		return nil, err
	}
	config, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection URL")
	}

	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(DefaultPostgresMaxOpenConns)
	db.SetMaxIdleConns(DefaultPostgresMaxIdleConns)
	db.SetConnMaxIdleTime(5 * time.Minute)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingContext); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	return db, nil
}

func validatePostgresConnectionURL(databaseURL string) error {
	parsed, err := url.Parse(databaseURL)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		return errors.New("PostgreSQL connection URL must use postgres:// or postgresql://")
	}
	host := parsed.Hostname()
	if host == "" {
		return errors.New("PostgreSQL connection URL must include a host")
	}
	ip := net.ParseIP(host)
	loopback := strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
	sslModes := parsed.Query()["sslmode"]
	if len(sslModes) > 1 {
		return errors.New("PostgreSQL connection URL must not repeat sslmode")
	}
	if !loopback && (len(sslModes) != 1 || sslModes[0] != "verify-full") {
		return errors.New("remote PostgreSQL connections require sslmode=verify-full")
	}
	return nil
}

// VerifyPostgresSchema checks that migrations have already been applied.
// Runtime Relay processes do not run DDL and must use a least-privilege role.
func VerifyPostgresSchema(ctx context.Context, db *sql.DB) error {
	if ctx == nil {
		return errors.New("PostgreSQL schema verification context is required")
	}
	if db == nil {
		return ErrPostgresDatabaseRequired
	}
	var currentVersion int
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM signal.schema_migrations").Scan(&currentVersion); err != nil {
		return fmt.Errorf("%w: %v", ErrPostgresSchemaNotReady, err)
	}
	if currentVersion > PostgresSchemaVersion {
		return fmt.Errorf("%w: database=%d binary=%d", ErrPostgresSchemaAhead, currentVersion, PostgresSchemaVersion)
	}
	if currentVersion != PostgresSchemaVersion {
		return fmt.Errorf("%w: database=%d required=%d; run signal relay migrate-postgres with the migration identity",
			ErrPostgresSchemaNotReady, currentVersion, PostgresSchemaVersion)
	}
	return nil
}

type postgresMigration struct {
	version int
	name    string
}

var postgresMigrations = []postgresMigration{
	{version: 1, name: "postgres/migrations/0001_multiteam_telemetry.sql"},
	{version: 2, name: "postgres/migrations/0002_node_credential_hash_policy.sql"},
	{version: 3, name: "postgres/migrations/0003_device_scoped_history_read.sql"},
}

// ApplyPostgresMigrations applies all pending embedded migrations in order in
// one transaction. A PostgreSQL advisory transaction lock serializes Relay
// instances starting against the same database.
func ApplyPostgresMigrations(ctx context.Context, db *sql.DB) error {
	if ctx == nil {
		return errors.New("PostgreSQL migration context is required")
	}
	if db == nil {
		return ErrPostgresDatabaseRequired
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin PostgreSQL migration transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", postgresMigrationLockID); err != nil {
		return fmt.Errorf("lock PostgreSQL migrations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS signal"); err != nil {
		return fmt.Errorf("create Signal PostgreSQL schema: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS signal.schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		return fmt.Errorf("create PostgreSQL migration ledger: %w", err)
	}

	var currentVersion int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM signal.schema_migrations").Scan(&currentVersion); err != nil {
		return fmt.Errorf("read PostgreSQL schema version: %w", err)
	}
	if currentVersion > PostgresSchemaVersion {
		return fmt.Errorf("%w: database=%d binary=%d", ErrPostgresSchemaAhead, currentVersion, PostgresSchemaVersion)
	}

	for _, migration := range postgresMigrations {
		if migration.version <= currentVersion {
			continue
		}
		if migration.version != currentVersion+1 {
			return fmt.Errorf("PostgreSQL migration sequence has a gap after version %d", currentVersion)
		}
		contents, err := postgresMigrationFiles.ReadFile(migration.name)
		if err != nil {
			return fmt.Errorf("read embedded PostgreSQL migration %d: %w", migration.version, err)
		}
		statements := splitPostgresMigration(string(contents))
		if len(statements) == 0 {
			return fmt.Errorf("embedded PostgreSQL migration %d contains no statements", migration.version)
		}
		for index, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("apply PostgreSQL migration %d statement %d: %w", migration.version, index+1, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO signal.schema_migrations (version) VALUES ($1)", migration.version); err != nil {
			return fmt.Errorf("record PostgreSQL migration %d: %w", migration.version, err)
		}
		currentVersion = migration.version
	}
	if currentVersion != PostgresSchemaVersion {
		return fmt.Errorf("PostgreSQL migration set ends at version %d, expected %d", currentVersion, PostgresSchemaVersion)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit PostgreSQL schema migrations: %w", err)
	}
	return nil
}

func splitPostgresMigration(contents string) []string {
	parts := strings.Split(contents, postgresMigrationMarker)
	statements := make([]string, 0, len(parts))
	for _, part := range parts {
		lines := strings.Split(part, "\n")
		firstSQL := 0
		for firstSQL < len(lines) {
			line := strings.TrimSpace(lines[firstSQL])
			if line != "" && !strings.HasPrefix(line, "--") {
				break
			}
			firstSQL++
		}
		statement := strings.TrimSpace(strings.Join(lines[firstSQL:], "\n"))
		if statement != "" {
			statements = append(statements, statement)
		}
	}
	return statements
}
