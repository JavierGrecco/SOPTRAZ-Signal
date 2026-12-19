package relay

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSplitPostgresMigration(t *testing.T) {
	input := `-- migration header
-- signal-migration-statement
CREATE TABLE signal.first_table (id INTEGER PRIMARY KEY);
-- signal-migration-statement
CREATE TABLE signal.second_table (id INTEGER PRIMARY KEY);
`
	statements := splitPostgresMigration(input)
	if len(statements) != 2 {
		t.Fatalf("expected 2 SQL statements, got %d: %#v", len(statements), statements)
	}
	if !strings.HasPrefix(statements[0], "CREATE TABLE signal.first_table") {
		t.Fatalf("first statement was not split correctly: %q", statements[0])
	}
	if !strings.HasPrefix(statements[1], "CREATE TABLE signal.second_table") {
		t.Fatalf("second statement was not split correctly: %q", statements[1])
	}
}

func TestApplyPostgresMigrationsRequiresDatabase(t *testing.T) {
	if err := ApplyPostgresMigrations(context.Background(), nil); err != ErrPostgresDatabaseRequired {
		t.Fatalf("expected ErrPostgresDatabaseRequired, got %v", err)
	}
}

func TestValidatePostgresConnectionURL(t *testing.T) {
	tests := []struct {
		name    string
		dsn     string
		wantErr bool
	}{
		{name: "local plaintext development", dsn: "postgres://localhost:5432/signal?sslmode=disable"},
		{name: "local IPv6 development", dsn: "postgres://[::1]:5432/signal?sslmode=disable"},
		{name: "remote verified TLS", dsn: "postgres://signal:secret@db.example.test:5432/signal?sslmode=verify-full"},
		{name: "remote without TLS mode", dsn: "postgres://signal:secret@db.example.test:5432/signal", wantErr: true},
		{name: "remote permissive TLS", dsn: "postgres://signal:secret@db.example.test:5432/signal?sslmode=require", wantErr: true},
		{name: "repeated SSL mode", dsn: "postgres://signal:secret@db.example.test:5432/signal?sslmode=verify-full&sslmode=disable", wantErr: true},
		{name: "invalid scheme", dsn: "mysql://localhost/signal", wantErr: true},
		{name: "missing host", dsn: "postgres:///signal", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validatePostgresConnectionURL(test.dsn)
			if (err != nil) != test.wantErr {
				t.Fatalf("validatePostgresConnectionURL() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestPostgresSchemaIntegration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("SIGNAL_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("SIGNAL_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	db, err := OpenPostgresDatabase(ctx, dsn)
	if err != nil {
		t.Fatalf("open PostgreSQL test database: %v", err)
	}
	defer func() { _ = db.Close() }()

	if err := ApplyPostgresMigrations(ctx, db); err != nil {
		t.Fatalf("apply PostgreSQL migrations: %v", err)
	}
	if err := ApplyPostgresMigrations(ctx, db); err != nil {
		t.Fatalf("second migration run should be idempotent: %v", err)
	}

	var version int
	if err := db.QueryRowContext(ctx, "SELECT MAX(version) FROM signal.schema_migrations").Scan(&version); err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if version != PostgresSchemaVersion {
		t.Fatalf("schema version = %d, want %d", version, PostgresSchemaVersion)
	}

	for _, table := range []string{"tenants", "devices", "node_ingest_batches", "node_observation_history", "node_latest_observations"} {
		var enabled, forced bool
		query := `
			SELECT c.relrowsecurity, c.relforcerowsecurity
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'signal' AND c.relname = $1
		`
		if err := db.QueryRowContext(ctx, query, table).Scan(&enabled, &forced); err != nil {
			t.Fatalf("read RLS flags for %s: %v", table, err)
		}
		if !enabled || !forced {
			t.Errorf("table %s RLS flags enabled=%v forced=%v; both must be true", table, enabled, forced)
		}
	}

	var tenantA, tenantB string
	if err := db.QueryRowContext(ctx, "INSERT INTO signal.tenants (slug, display_name) VALUES ($1, $2) RETURNING tenant_id::text", "test-a-"+uniqueSuffix(t), "Tenant A").Scan(&tenantA); err != nil {
		t.Fatalf("insert tenant A: %v", err)
	}
	if err := db.QueryRowContext(ctx, "INSERT INTO signal.tenants (slug, display_name) VALUES ($1, $2) RETURNING tenant_id::text", "test-b-"+uniqueSuffix(t), "Tenant B").Scan(&tenantB); err != nil {
		t.Fatalf("insert tenant B: %v", err)
	}

	var teamA, teamB string
	if err := db.QueryRowContext(ctx, "INSERT INTO signal.teams (tenant_id, slug, display_name) VALUES ($1, 'ops', 'Operations') RETURNING team_id::text", tenantA).Scan(&teamA); err != nil {
		t.Fatalf("insert team A: %v", err)
	}
	if err := db.QueryRowContext(ctx, "INSERT INTO signal.teams (tenant_id, slug, display_name) VALUES ($1, 'ops', 'Operations') RETURNING team_id::text", tenantB).Scan(&teamB); err != nil {
		t.Fatalf("insert team B: %v", err)
	}
	for _, pair := range []struct{ tenant, team, device string }{
		{tenant: tenantA, team: teamA, device: "test-device-a"},
		{tenant: tenantB, team: teamB, device: "test-device-b"},
	} {
		if _, err := db.ExecContext(ctx, "INSERT INTO signal.devices (tenant_id, team_id, device_id) VALUES ($1, $2, $3)", pair.tenant, pair.team, pair.device); err != nil {
			t.Fatalf("insert device %s: %v", pair.device, err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO signal.tenant_data_policies (tenant_id, history_retention_days) VALUES ($1, 90)", pair.tenant); err != nil {
			t.Fatalf("insert retention policy for %s: %v", pair.tenant, err)
		}
	}

	role := "signal_rls_test_" + uniqueSuffix(t)
	quotedRole := `"` + role + `"`
	if _, err := db.ExecContext(ctx, "CREATE ROLE "+quotedRole+" NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS"); err != nil {
		t.Fatalf("create least-privilege RLS test role: %v", err)
	}
	defer func() {
		_, _ = db.ExecContext(context.Background(), "REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA signal FROM "+quotedRole)
		_, _ = db.ExecContext(context.Background(), "REVOKE USAGE ON SCHEMA signal FROM "+quotedRole)
		_, _ = db.ExecContext(context.Background(), "DROP ROLE "+quotedRole)
	}()
	if _, err := db.ExecContext(ctx, "GRANT USAGE ON SCHEMA signal TO "+quotedRole); err != nil {
		t.Fatalf("grant schema usage: %v", err)
	}
	if _, err := db.ExecContext(ctx, "GRANT SELECT ON signal.tenants, signal.teams, signal.tenant_data_policies, signal.devices, signal.node_credentials, signal.node_replay_state, signal.node_ingest_batches, signal.node_observation_history, signal.node_latest_observations, signal.principals, signal.role_assignments, signal.audit_events TO "+quotedRole); err != nil {
		t.Fatalf("grant tenant data reads: %v", err)
	}

	connection, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("reserve connection for RLS assertions: %v", err)
	}
	defer func() {
		_, _ = connection.ExecContext(context.Background(), "RESET ROLE")
		_ = connection.Close()
	}()
	if _, err := connection.ExecContext(ctx, "SET ROLE "+quotedRole); err != nil {
		t.Fatalf("set RLS test role: %v", err)
	}
	var visible int
	if err := connection.QueryRowContext(ctx, "SELECT count(*) FROM signal.tenants").Scan(&visible); err != nil {
		t.Fatalf("query with missing tenant context: %v", err)
	}
	if visible != 0 {
		t.Fatalf("missing tenant context exposed %d tenants, want 0", visible)
	}
	for _, tenant := range []struct {
		name string
		id   string
	}{
		{name: "tenant A", id: tenantA},
		{name: "tenant B", id: tenantB},
	} {
		t.Run(tenant.name, func(t *testing.T) {
			tx, err := connection.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin tenant transaction: %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, "SELECT set_config('signal.tenant_id', $1, true)", tenant.id); err != nil {
				t.Fatalf("set transaction-local tenant context: %v", err)
			}
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM signal.tenants").Scan(&visible); err != nil {
				t.Fatalf("query tenant scope: %v", err)
			}
			if visible != 1 {
				t.Fatalf("tenant context exposed %d tenants, want 1", visible)
			}
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM signal.devices").Scan(&visible); err != nil {
				t.Fatalf("query tenant devices: %v", err)
			}
			if visible != 1 {
				t.Fatalf("tenant context exposed %d devices, want 1", visible)
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("commit tenant-scoped transaction: %v", err)
			}
		})
		if err := connection.QueryRowContext(ctx, "SELECT count(*) FROM signal.tenants").Scan(&visible); err != nil {
			t.Fatalf("query without context after %s: %v", tenant.name, err)
		}
		if visible != 0 {
			t.Fatalf("tenant context leaked after %s; visible tenants=%d", tenant.name, visible)
		}
	}
}

func uniqueSuffix(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("generate test suffix: %v", err)
	}
	return hex.EncodeToString(raw)
}
