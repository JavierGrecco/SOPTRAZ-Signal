package relay

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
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

func TestPostgresAuthenticateReportsUnavailableDatabase(t *testing.T) {
	db, err := sql.Open("pgx", "postgres://localhost:5432/signal")
	if err != nil {
		t.Fatalf("open closed-database test pool: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close test pool: %v", err)
	}
	store, err := NewPostgresRelayStore(db)
	if err != nil {
		t.Fatalf("construct PostgreSQL store: %v", err)
	}
	if err := VerifyPostgresSchema(context.Background(), db); !errors.Is(err, ErrPostgresSchemaNotReady) {
		t.Fatalf("closed database schema verification error = %v, want ErrPostgresSchemaNotReady", err)
	}
	if _, err := store.AuthenticateContext(context.Background(), postgresTestCredential(t)); !errors.Is(err, ErrCredentialStoreUnavailable) {
		t.Fatalf("database outage error = %v, want ErrCredentialStoreUnavailable", err)
	}
	if _, err := store.AuthenticateContext(context.Background(), "not-a-valid-token"); !errors.Is(err, ErrInvalidNodeCredential) {
		t.Fatalf("invalid token error = %v, want ErrInvalidNodeCredential", err)
	}
	if err := store.Accept(NodeBatch{}, time.Now()); !errors.Is(err, ErrPostgresAuthenticatedAcceptRequired) {
		t.Fatalf("unauthenticated Accept error = %v, want ErrPostgresAuthenticatedAcceptRequired", err)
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
	if err := VerifyPostgresSchema(ctx, db); err != nil {
		t.Fatalf("verify current runtime schema: %v", err)
	}

	var version int
	if err := db.QueryRowContext(ctx, "SELECT MAX(version) FROM signal.schema_migrations").Scan(&version); err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if version != PostgresSchemaVersion {
		t.Fatalf("schema version = %d, want %d", version, PostgresSchemaVersion)
	}

	// Simulate an installation running schema v1. The credential lookup and
	// device-scoped history read rules must arrive through migrations 0002/0003;
	// released migration 0001 is never edited in place.
	if _, err := db.ExecContext(ctx, "DROP POLICY credential_hash_lookup ON signal.node_credentials"); err != nil {
		t.Fatalf("remove v2 credential policy for upgrade test: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DROP POLICY node_history_device_read ON signal.node_observation_history"); err != nil {
		t.Fatalf("remove v3 history policy for upgrade test: %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM signal.schema_migrations WHERE version >= 2"); err != nil {
		t.Fatalf("rewind migration ledger to v1: %v", err)
	}
	if err := ApplyPostgresMigrations(ctx, db); err != nil {
		t.Fatalf("upgrade existing PostgreSQL v1 schema to latest: %v", err)
	}
	var credentialPolicyCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM pg_policies WHERE schemaname = 'signal' AND tablename = 'node_credentials' AND policyname = 'credential_hash_lookup'").Scan(&credentialPolicyCount); err != nil {
		t.Fatalf("verify incremental credential policy: %v", err)
	}
	if credentialPolicyCount != 1 {
		t.Fatalf("credential hash policy count = %d, want 1 after v1 to v3 upgrade", credentialPolicyCount)
	}
	var historyPolicyPermissive string
	if err := db.QueryRowContext(ctx, "SELECT permissive FROM pg_policies WHERE schemaname = 'signal' AND tablename = 'node_observation_history' AND policyname = 'node_history_device_read'").Scan(&historyPolicyPermissive); err != nil {
		t.Fatalf("verify device-scoped history policy: %v", err)
	}
	if historyPolicyPermissive != "RESTRICTIVE" {
		t.Fatalf("history read RLS policy permissive=%q, want RESTRICTIVE", historyPolicyPermissive)
	}
	if err := db.QueryRowContext(ctx, "SELECT MAX(version) FROM signal.schema_migrations").Scan(&version); err != nil {
		t.Fatalf("read upgraded schema version: %v", err)
	}
	if version != PostgresSchemaVersion {
		t.Fatalf("upgraded schema version=%d, want %d", version, PostgresSchemaVersion)
	}

	for _, table := range []string{"tenants", "teams", "tenant_data_policies", "devices", "node_credentials", "node_replay_state", "node_ingest_batches", "node_observation_history", "node_latest_observations", "principals", "role_assignments", "audit_events"} {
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
	tokenA := postgresTestCredential(t)
	tokenB := postgresTestCredential(t)
	hashA, _, err := postgresCredentialHash(tokenA)
	if err != nil {
		t.Fatalf("hash test credential A: %v", err)
	}
	hashB, _, err := postgresCredentialHash(tokenB)
	if err != nil {
		t.Fatalf("hash test credential B: %v", err)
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

	if _, err := db.ExecContext(ctx, "INSERT INTO signal.node_credentials (tenant_id, device_id, token_hash, generation, issued_at) VALUES ($1::uuid, $2, $3, 1, $4)", tenantA, "test-device-a", hashA, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("insert tenant A credential: %v", err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO signal.node_credentials (tenant_id, device_id, token_hash, generation, issued_at) VALUES ($1::uuid, $2, $3, 1, $4)", tenantB, "test-device-b", hashB, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("insert tenant B credential: %v", err)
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
	if _, err := db.ExecContext(ctx, "GRANT INSERT ON signal.node_ingest_batches, signal.node_observation_history TO "+quotedRole); err != nil {
		t.Fatalf("grant immutable ingest INSERT privileges: %v", err)
	}
	if _, err := db.ExecContext(ctx, "GRANT INSERT, UPDATE ON signal.node_replay_state, signal.node_latest_observations TO "+quotedRole); err != nil {
		t.Fatalf("grant latest/replay write privileges: %v", err)
	}
	for _, privilege := range []struct {
		table string
		name  string
		want  bool
	}{
		{table: "signal.node_credentials", name: "UPDATE", want: false},
		{table: "signal.node_observation_history", name: "DELETE", want: false},
		{table: "signal.node_ingest_batches", name: "UPDATE", want: false},
		{table: "signal.node_latest_observations", name: "UPDATE", want: true},
	} {
		var allowed bool
		if err := db.QueryRowContext(ctx, "SELECT has_table_privilege($1, $2, $3)", role, privilege.table, privilege.name).Scan(&allowed); err != nil {
			t.Fatalf("inspect %s on %s: %v", privilege.name, privilege.table, err)
		}
		if allowed != privilege.want {
			t.Errorf("runtime role privilege %s on %s = %v, want %v", privilege.name, privilege.table, allowed, privilege.want)
		}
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

	// The credential-hash policy permits a token lookup before the tenant
	// identity is known, but does not expose either tenant's other credentials.
	t.Run("credential hash lookup is narrow and tenant independent", func(t *testing.T) {
		tx, err := connection.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("begin credential lookup transaction: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		_, hashHex, err := postgresCredentialHash(tokenA)
		if err != nil {
			t.Fatalf("hash token A: %v", err)
		}
		if err := setPostgresLocalSetting(ctx, tx, "signal.credential_hash", hashHex); err != nil {
			t.Fatalf("set credential hash scope: %v", err)
		}
		var device string
		if err := tx.QueryRowContext(ctx, "SELECT device_id FROM signal.node_credentials").Scan(&device); err != nil {
			t.Fatalf("lookup matching credential: %v", err)
		}
		if device != "test-device-a" {
			t.Fatalf("credential lookup returned device %q, want tenant A device", device)
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM signal.devices").Scan(&visible); err != nil {
			t.Fatalf("credential hash must not expose device rows: %v", err)
		}
		if visible != 0 {
			t.Fatalf("credential hash exposed %d device rows without tenant scope, want 0", visible)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit credential lookup transaction: %v", err)
		}
	})

	t.Run("transactional ingest stores history and preserves latest ordering", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		first := postgresTestNodeBatch("test-device-a", 1, now.Add(-2*time.Second), now.Add(-3*time.Second), now.Add(-2500*time.Millisecond), "42", model.AvailabilityAvailable, "history-cpu-1")
		tx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin first ingest transaction: %v", err)
		}
		_, hashHex, err := postgresCredentialHash(tokenA)
		if err != nil {
			t.Fatalf("hash token A: %v", err)
		}
		hash, _, _ := postgresCredentialHash(tokenA)
		if err := acceptPostgresNodeBatch(ctx, tx, hash, hashHex, "test-device-a", first, now); err != nil {
			_ = tx.Rollback()
			t.Fatalf("accept first batch: %v", err)
		}
		var historyCount, latestCount, batchCount int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_observation_history").Scan(&historyCount); err != nil {
			t.Fatalf("count first history row: %v", err)
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_latest_observations").Scan(&latestCount); err != nil {
			t.Fatalf("count first latest row: %v", err)
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_ingest_batches").Scan(&batchCount); err != nil {
			t.Fatalf("count first batch ledger row: %v", err)
		}
		if historyCount != 1 || latestCount != 1 || batchCount != 1 {
			t.Fatalf("first ingest counts history=%d latest=%d batches=%d, want 1 each", historyCount, latestCount, batchCount)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit first ingest transaction: %v", err)
		}

		duplicateTx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin replay transaction: %v", err)
		}
		if err := acceptPostgresNodeBatch(ctx, duplicateTx, hash, hashHex, "test-device-a", first, now); !errors.Is(err, ErrReplayRejected) {
			_ = duplicateTx.Rollback()
			t.Fatalf("replayed batch error = %v, want ErrReplayRejected", err)
		}
		_ = duplicateTx.Rollback()

		// Revoke history INSERT for one attempt. The batch ledger insert happens
		// first; its rollback must leave replay and latest state unchanged.
		if _, err := db.ExecContext(ctx, "REVOKE INSERT ON signal.node_observation_history FROM "+quotedRole); err != nil {
			t.Fatalf("revoke history insert for rollback test: %v", err)
		}
		late := postgresTestNodeBatch("test-device-a", 2, now.Add(-time.Second), now.Add(-4*time.Second), now.Add(-500*time.Millisecond), "null", model.AvailabilityUnavailable, "history-cpu-late")
		failedTx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin forced rollback transaction: %v", err)
		}
		if err := acceptPostgresNodeBatch(ctx, failedTx, hash, hashHex, "test-device-a", late, now.Add(time.Second)); !errors.Is(err, ErrRelayStatePersistence) {
			_ = failedTx.Rollback()
			t.Fatalf("forced history write error = %v, want ErrRelayStatePersistence", err)
		}
		_ = failedTx.Rollback()
		if _, err := db.ExecContext(ctx, "GRANT INSERT ON signal.node_observation_history TO "+quotedRole); err != nil {
			t.Fatalf("restore history insert privilege: %v", err)
		}

		verifyTx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin post-rollback verification transaction: %v", err)
		}
		if _, err := verifyTx.ExecContext(ctx, "SELECT set_config('signal.tenant_id', $1, true)", tenantA); err != nil {
			_ = verifyTx.Rollback()
			t.Fatalf("set tenant for post-rollback verification: %v", err)
		}
		var replaySequence int64
		if err := verifyTx.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_ingest_batches").Scan(&batchCount); err != nil {
			t.Fatalf("count batch ledger after rollback: %v", err)
		}
		if err := verifyTx.QueryRowContext(ctx, "SELECT sequence_no FROM signal.node_replay_state WHERE device_id = 'test-device-a'").Scan(&replaySequence); err != nil {
			t.Fatalf("read replay sequence after rollback: %v", err)
		}
		if batchCount != 1 || replaySequence != 1 {
			t.Fatalf("rollback left batches=%d sequence=%d, want 1 and 1", batchCount, replaySequence)
		}
		if err := verifyTx.Commit(); err != nil {
			t.Fatalf("commit post-rollback verification: %v", err)
		}

		lateTx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin late observation transaction: %v", err)
		}
		if err := acceptPostgresNodeBatch(ctx, lateTx, hash, hashHex, "test-device-a", late, now.Add(time.Second)); err != nil {
			_ = lateTx.Rollback()
			t.Fatalf("accept late observation: %v", err)
		}
		if err := lateTx.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_observation_history").Scan(&historyCount); err != nil {
			t.Fatalf("count historical observations: %v", err)
		}
		var latestValue, latestAvailability string
		if err := lateTx.QueryRowContext(ctx, "SELECT value_json::text, availability FROM signal.node_latest_observations WHERE device_id = 'test-device-a'").Scan(&latestValue, &latestAvailability); err != nil {
			t.Fatalf("read latest observation: %v", err)
		}
		var nullHistory int
		if err := lateTx.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_observation_history WHERE availability = 'unavailable' AND value_json = 'null'::jsonb").Scan(&nullHistory); err != nil {
			t.Fatalf("count unavailable historical observation: %v", err)
		}
		if historyCount != 2 || latestValue != "42" || latestAvailability != "available" || nullHistory != 1 {
			t.Fatalf("late sample results history=%d latest=%s/%s unavailableHistory=%d; want 2, 42/available, 1", historyCount, latestValue, latestAvailability, nullHistory)
		}

		// Read history as the restricted runtime role. The transaction already
		// has the server-derived tenant and device RLS settings from ingestion.
		queryValues := url.Values{
			"from":   {now.Add(-5 * time.Second).Format(time.RFC3339Nano)},
			"to":     {now.Add(2 * time.Second).Format(time.RFC3339Nano)},
			"metric": {"cpu.utilization"},
			"limit":  {"1"},
		}
		historyQuery, err := parseNodeHistoryQuery(queryValues, "test-device-a")
		if err != nil {
			t.Fatalf("parse bounded history query: %v", err)
		}
		firstPage, err := queryPostgresNodeHistoryPage(ctx, lateTx, "test-device-a", historyQuery)
		if err != nil {
			t.Fatalf("query first device history page: %v", err)
		}
		if len(firstPage.Observations) != 1 || firstPage.NextCursor == "" {
			t.Fatalf("first history page observations=%d nextCursor-empty=%v; want 1 and cursor", len(firstPage.Observations), firstPage.NextCursor == "")
		}
		var firstObservation model.Observation
		if err := json.Unmarshal(firstPage.Observations[0].Observation, &firstObservation); err != nil {
			t.Fatalf("decode first history observation: %v", err)
		}
		if firstObservation.ID != "history-cpu-1" {
			t.Fatalf("first history observation id=%q, want history-cpu-1", firstObservation.ID)
		}
		queryValues.Set("cursor", firstPage.NextCursor)
		secondQuery, err := parseNodeHistoryQuery(queryValues, "test-device-a")
		if err != nil {
			t.Fatalf("parse second history query: %v", err)
		}
		secondPage, err := queryPostgresNodeHistoryPage(ctx, lateTx, "test-device-a", secondQuery)
		if err != nil {
			t.Fatalf("query second device history page: %v", err)
		}
		if len(secondPage.Observations) != 1 || secondPage.NextCursor != "" {
			t.Fatalf("second history page observations=%d nextCursor=%q; want 1 and no further cursor", len(secondPage.Observations), secondPage.NextCursor)
		}
		var secondObservation model.Observation
		if err := json.Unmarshal(secondPage.Observations[0].Observation, &secondObservation); err != nil {
			t.Fatalf("decode second history observation: %v", err)
		}
		if secondObservation.ID != "history-cpu-late" || secondObservation.Metric.Availability != model.AvailabilityUnavailable || string(secondObservation.Metric.Value) != "null" {
			t.Fatalf("second historical observation lost late/unavailable provenance: %+v", secondObservation)
		}

		if err := lateTx.Commit(); err != nil {
			t.Fatalf("commit late observation transaction: %v", err)
		}

		wrongDeviceTx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin wrong-device RLS assertion: %v", err)
		}
		if _, err := wrongDeviceTx.ExecContext(ctx, "SELECT set_config('signal.tenant_id', $1, true), set_config('signal.device_id', $2, true)", tenantA, "test-device-a-other"); err != nil {
			_ = wrongDeviceTx.Rollback()
			t.Fatalf("set non-matching device RLS context: %v", err)
		}
		wrongDevicePage, err := queryPostgresNodeHistoryPage(ctx, wrongDeviceTx, "test-device-a", historyQuery)
		if err != nil {
			_ = wrongDeviceTx.Rollback()
			t.Fatalf("query history with mismatched RLS device: %v", err)
		}
		if len(wrongDevicePage.Observations) != 0 {
			_ = wrongDeviceTx.Rollback()
			t.Fatalf("device-scoped history RLS exposed %d observations to another device context", len(wrongDevicePage.Observations))
		}
		if err := wrongDeviceTx.Commit(); err != nil {
			t.Fatalf("commit wrong-device RLS assertion: %v", err)
		}
	})

	t.Run("Node history read enforces tenant enabled and retention policy", func(t *testing.T) {
		store, err := NewPostgresRelayStore(db)
		if err != nil {
			t.Fatalf("create PostgreSQL history store: %v", err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		query := NodeHistoryQuery{From: now.Add(-5 * time.Second), To: now.Add(5 * time.Second), Limit: 10}
		page, err := store.QueryNodeHistoryContext(ctx, tokenA, "test-device-a", query)
		if err != nil {
			t.Fatalf("query tenant-enabled device history: %v", err)
		}
		if len(page.Observations) != 2 {
			t.Fatalf("history observations=%d, want 2", len(page.Observations))
		}

		if _, err := db.ExecContext(ctx, "UPDATE signal.tenant_data_policies SET history_enabled = FALSE WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("disable tenant history policy for test: %v", err)
		}
		disabledBatch := postgresTestNodeBatch("test-device-a", 3, now, now.Add(-time.Second), now.Add(-500*time.Millisecond), "75", model.AvailabilityAvailable, "history-cpu-disabled")
		if err := store.AcceptAuthenticated(ctx, tokenA, "test-device-a", disabledBatch, now); err != nil {
			t.Fatalf("ingest latest state while history is disabled: %v", err)
		}
		var retainedHistory, retainedBatches int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_observation_history WHERE device_id = 'test-device-a'").Scan(&retainedHistory); err != nil {
			t.Fatalf("count history while disabled: %v", err)
		}
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_ingest_batches WHERE device_id = 'test-device-a'").Scan(&retainedBatches); err != nil {
			t.Fatalf("count batch ledger while disabled: %v", err)
		}
		var latestDisabledValue string
		if err := db.QueryRowContext(ctx, "SELECT value_json::text FROM signal.node_latest_observations WHERE device_id = 'test-device-a' AND metric_name = 'cpu.utilization'").Scan(&latestDisabledValue); err != nil {
			t.Fatalf("read latest state while history is disabled: %v", err)
		}
		if retainedHistory != 2 || retainedBatches != 2 || latestDisabledValue != "75" {
			t.Fatalf("history-disabled ingest left history=%d batches=%d latest=%s; want 2, 2, 75", retainedHistory, retainedBatches, latestDisabledValue)
		}
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), "UPDATE signal.tenant_data_policies SET history_enabled = TRUE, history_retention_days = 1 WHERE tenant_id = $1::uuid", tenantA)
		})
		if _, err := store.QueryNodeHistoryContext(ctx, tokenA, "test-device-a", query); !errors.Is(err, ErrNodeHistoryDisabled) {
			t.Fatalf("disabled history query error=%v, want ErrNodeHistoryDisabled", err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.tenant_data_policies SET history_enabled = TRUE, history_retention_days = 1 WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("set one-day tenant history retention: %v", err)
		}
		outsideRetention := NodeHistoryQuery{
			From: now.Add(-48 * time.Hour), To: now.Add(-47 * time.Hour), Limit: 10,
		}
		if _, err := store.QueryNodeHistoryContext(ctx, tokenA, "test-device-a", outsideRetention); !errors.Is(err, ErrNodeHistoryOutsideRetention) {
			t.Fatalf("outside-retention query error=%v, want ErrNodeHistoryOutsideRetention", err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.tenant_data_policies SET history_enabled = TRUE, history_retention_days = 1 WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("set one-day retention for physical purge test: %v", err)
		}
		oldObservationBatches := []NodeBatch{
			postgresTestNodeBatch("test-device-a", 4, now.Add(time.Second), now.Add(-48*time.Hour), now.Add(-47*time.Hour), "30", model.AvailabilityAvailable, "history-cpu-expired-1"),
			postgresTestNodeBatch("test-device-a", 5, now.Add(2*time.Second), now.Add(-49*time.Hour), now.Add(-48*time.Hour), "31", model.AvailabilityAvailable, "history-cpu-expired-2"),
			postgresTestNodeBatch("test-device-a", 6, now.Add(3*time.Second), now.Add(-50*time.Hour), now.Add(-49*time.Hour), "32", model.AvailabilityAvailable, "history-cpu-expired-3"),
		}
		for index, oldBatch := range oldObservationBatches {
			if err := store.AcceptAuthenticated(ctx, tokenA, "test-device-a", oldBatch, now.Add(time.Duration(index+2)*time.Second)); err != nil {
				t.Fatalf("ingest old observation %d before retention purge: %v", index+1, err)
			}
		}
	})

	t.Run("inactive tenant rejects ingest and history reads", func(t *testing.T) {
		store, err := NewPostgresRelayStore(db)
		if err != nil {
			t.Fatalf("create PostgreSQL Relay store: %v", err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.tenants SET status = 'suspended' WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("suspend tenant for runtime policy test: %v", err)
		}
		defer func() {
			_, _ = db.ExecContext(context.Background(), "UPDATE signal.tenants SET status = 'active' WHERE tenant_id = $1::uuid", tenantA)
		}()

		now := time.Now().UTC().Truncate(time.Microsecond)
		batch := postgresTestNodeBatch("test-device-a", 7, now.Add(5*time.Second), now.Add(4*time.Second), now.Add(4*time.Second), "99", model.AvailabilityAvailable, "history-cpu-suspended-tenant")
		if err := store.AcceptAuthenticated(ctx, tokenA, "test-device-a", batch, now.Add(6*time.Second)); !errors.Is(err, ErrTenantInactive) {
			t.Fatalf("ingest into suspended tenant error=%v, want ErrTenantInactive", err)
		}
		query := NodeHistoryQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour), Limit: 10}
		if _, err := store.QueryNodeHistoryContext(ctx, tokenA, "test-device-a", query); !errors.Is(err, ErrTenantInactive) {
			t.Fatalf("history read from suspended tenant error=%v, want ErrTenantInactive", err)
		}

		adminStore, err := NewPostgresAdminStore(db)
		if err != nil {
			t.Fatalf("create PostgreSQL admin store: %v", err)
		}
		if _, err := adminStore.CreateTeam(ctx, tenantA, "suspended-team", "Suspended Team", now); !errors.Is(err, ErrTenantInactive) {
			t.Fatalf("team creation in suspended tenant error=%v, want ErrTenantInactive", err)
		}
		if _, _, err := adminStore.EnrollDevice(ctx, tenantA, teamA, "suspended-device", "Suspended Device", "linux", "amd64", now); !errors.Is(err, ErrTenantInactive) {
			t.Fatalf("device enrollment in suspended tenant error=%v, want ErrTenantInactive", err)
		}

		if _, err := db.ExecContext(ctx, "UPDATE signal.tenants SET status = 'active' WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("reactivate tenant for team-state test: %v", err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.teams SET status = 'suspended' WHERE tenant_id = $1::uuid AND team_id = $2::uuid", tenantA, teamA); err != nil {
			t.Fatalf("suspend team for provisioning policy test: %v", err)
		}
		if _, _, err := adminStore.EnrollDevice(ctx, tenantA, teamA, "suspended-team-device", "Suspended Team Device", "linux", "amd64", now); !errors.Is(err, ErrTeamInactive) {
			t.Fatalf("device enrollment in suspended team error=%v, want ErrTeamInactive", err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.teams SET status = 'active' WHERE tenant_id = $1::uuid AND team_id = $2::uuid", tenantA, teamA); err != nil {
			t.Fatalf("reactivate team after provisioning policy test: %v", err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.tenants SET status = 'suspended' WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("restore suspended tenant status for defer cleanup: %v", err)
		}

		var replaySequence int64
		if err := db.QueryRowContext(ctx, "SELECT sequence_no FROM signal.node_replay_state WHERE tenant_id = $1::uuid AND device_id = 'test-device-a'", tenantA).Scan(&replaySequence); err != nil {
			t.Fatalf("read replay state after rejected suspended-tenant ingest: %v", err)
		}
		if replaySequence != 6 {
			t.Fatalf("suspended-tenant ingest advanced replay sequence to %d, want 6", replaySequence)
		}
	})

	t.Run("least-privilege retention role purges only expired tenant history", func(t *testing.T) {
		retentionRole := "signal_retention_test_" + uniqueSuffix(t)
		quotedRetentionRole := `"` + retentionRole + `"`
		password := "retention-" + uniqueSuffix(t)
		var databaseName string
		if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&databaseName); err != nil {
			t.Fatalf("read PostgreSQL integration database name: %v", err)
		}
		quotedDatabaseName := `"` + strings.ReplaceAll(databaseName, `"`, `""`) + `"`
		if _, err := db.ExecContext(ctx, "CREATE ROLE "+quotedRetentionRole+" LOGIN PASSWORD '"+password+"' NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOBYPASSRLS"); err != nil {
			t.Fatalf("create retention role: %v", err)
		}
		defer func() {
			_, _ = db.ExecContext(context.Background(), "REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA signal FROM "+quotedRetentionRole)
			_, _ = db.ExecContext(context.Background(), "REVOKE USAGE ON SCHEMA signal FROM "+quotedRetentionRole)
			_, _ = db.ExecContext(context.Background(), "REVOKE CONNECT ON DATABASE "+quotedDatabaseName+" FROM "+quotedRetentionRole)
			_, _ = db.ExecContext(context.Background(), "DROP ROLE "+quotedRetentionRole)
		}()
		if _, err := db.ExecContext(ctx, "GRANT CONNECT ON DATABASE "+quotedDatabaseName+" TO "+quotedRetentionRole); err != nil {
			t.Fatalf("grant retention database connect: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT USAGE ON SCHEMA signal TO "+quotedRetentionRole); err != nil {
			t.Fatalf("grant retention schema usage: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT SELECT ON signal.schema_migrations TO "+quotedRetentionRole); err != nil {
			t.Fatalf("grant retention schema-version read: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT SELECT ON signal.tenant_data_policies, signal.devices, signal.node_observation_history, signal.node_ingest_batches TO "+quotedRetentionRole); err != nil {
			t.Fatalf("grant retention table reads: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT DELETE ON signal.node_observation_history, signal.node_ingest_batches TO "+quotedRetentionRole); err != nil {
			t.Fatalf("grant retention deletes: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT INSERT ON signal.audit_events TO "+quotedRetentionRole); err != nil {
			t.Fatalf("grant retention audit inserts: %v", err)
		}

		var bypassRLS, superuser, latestRead, credentialRead, historyDelete, historyUpdate, batchUpdate bool
		if err := db.QueryRowContext(ctx, "SELECT rolbypassrls, rolsuper FROM pg_roles WHERE rolname = $1", retentionRole).Scan(&bypassRLS, &superuser); err != nil {
			t.Fatalf("inspect retention role attributes: %v", err)
		}
		if bypassRLS || superuser {
			t.Fatalf("retention role bypassRLS=%v superuser=%v; both must be false", bypassRLS, superuser)
		}
		if err := db.QueryRowContext(ctx, "SELECT has_table_privilege($1, 'signal.node_latest_observations', 'SELECT'), has_table_privilege($1, 'signal.node_credentials', 'SELECT'), has_table_privilege($1, 'signal.node_observation_history', 'DELETE'), has_table_privilege($1, 'signal.node_observation_history', 'UPDATE'), has_table_privilege($1, 'signal.node_ingest_batches', 'UPDATE')", retentionRole).Scan(&latestRead, &credentialRead, &historyDelete, &historyUpdate, &batchUpdate); err != nil {
			t.Fatalf("inspect retention table grants: %v", err)
		}
		if latestRead || credentialRead || !historyDelete || historyUpdate || batchUpdate {
			t.Fatalf("retention privileges latestRead=%v credentialRead=%v historyDelete=%v historyUpdate=%v batchUpdate=%v; want false, false, true, false, false", latestRead, credentialRead, historyDelete, historyUpdate, batchUpdate)
		}

		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatalf("parse PostgreSQL integration DSN for retention role: %v", err)
		}
		parsed.User = url.UserPassword(retentionRole, password)
		retentionDB, err := OpenPostgresDatabase(ctx, parsed.String())
		if err != nil {
			t.Fatalf("connect using least-privilege retention role: %v", err)
		}
		defer func() { _ = retentionDB.Close() }()
		store, err := NewPostgresRetentionStore(retentionDB)
		if err != nil {
			t.Fatalf("construct PostgreSQL retention store: %v", err)
		}
		firstPass, err := store.PurgeTenant(ctx, tenantA, time.Now().UTC(), 1, 1)
		if err != nil {
			t.Fatalf("run first bounded tenant history purge: %v", err)
		}
		if firstPass.RetentionDays != 1 || firstPass.DevicesScanned != 1 ||
			firstPass.HistoryRowsDeleted != 1 || firstPass.IngestBatchesDeleted != 1 ||
			firstPass.BatchesProcessed != 1 || !firstPass.MorePending {
			t.Fatalf("unexpected first bounded retention result: %+v", firstPass)
		}
		result, err := store.PurgeTenant(ctx, tenantA, time.Now().UTC(), 10, 10)
		if err != nil {
			t.Fatalf("complete remaining tenant history purge: %v", err)
		}
		if result.RetentionDays != 1 || result.DevicesScanned != 1 ||
			result.HistoryRowsDeleted != 2 || result.IngestBatchesDeleted != 2 ||
			result.BatchesProcessed != 1 || result.MorePending {
			t.Fatalf("unexpected second retention result: %+v", result)
		}
		var historyCount, batchCount int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_observation_history WHERE tenant_id = $1::uuid AND device_id = 'test-device-a'", tenantA).Scan(&historyCount); err != nil {
			t.Fatalf("verify retained history rows: %v", err)
		}
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM signal.node_ingest_batches WHERE tenant_id = $1::uuid AND device_id = 'test-device-a'", tenantA).Scan(&batchCount); err != nil {
			t.Fatalf("verify retained ingest batches: %v", err)
		}
		var latestValue string
		if err := db.QueryRowContext(ctx, "SELECT value_json::text FROM signal.node_latest_observations WHERE tenant_id = $1::uuid AND device_id = 'test-device-a' AND metric_name = 'cpu.utilization'", tenantA).Scan(&latestValue); err != nil {
			t.Fatalf("verify latest snapshot after retention: %v", err)
		}
		if historyCount != 2 || batchCount != 2 || latestValue != "75" {
			t.Fatalf("retention result history=%d batches=%d latest=%s; want 2, 2, 75", historyCount, batchCount, latestValue)
		}
		var replaySequence int64
		if err := db.QueryRowContext(ctx, "SELECT sequence_no FROM signal.node_replay_state WHERE tenant_id = $1::uuid AND device_id = 'test-device-a'", tenantA).Scan(&replaySequence); err != nil {
			t.Fatalf("verify replay position after retention: %v", err)
		}
		if replaySequence != 6 {
			t.Fatalf("retention purger changed replay sequence to %d, want 6", replaySequence)
		}
		var auditCount int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM signal.audit_events WHERE tenant_id = $1::uuid AND action = 'history.retention_purged' AND target_id = 'test-device-a'", tenantA).Scan(&auditCount); err != nil {
			t.Fatalf("verify retention audit event: %v", err)
		}
		if auditCount != 2 {
			t.Fatalf("retention audit events=%d, want 2 (one per committed purge chunk)", auditCount)
		}
		if _, err := db.ExecContext(ctx, "UPDATE signal.tenant_data_policies SET history_enabled = TRUE, history_retention_days = 90 WHERE tenant_id = $1::uuid", tenantA); err != nil {
			t.Fatalf("restore tenant policy after retention test: %v", err)
		}
	})

	t.Run("least-privilege admin role provisions and rotates credentials", func(t *testing.T) {
		adminRole := "signal_admin_test_" + uniqueSuffix(t)
		quotedAdminRole := `"` + adminRole + `"`
		if _, err := db.ExecContext(ctx, "CREATE ROLE "+quotedAdminRole+" NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT BYPASSRLS"); err != nil {
			t.Fatalf("create isolated admin role: %v", err)
		}
		defer func() {
			_, _ = connection.ExecContext(context.Background(), "RESET ROLE")
			_, _ = db.ExecContext(context.Background(), "REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA signal FROM "+quotedAdminRole)
			_, _ = db.ExecContext(context.Background(), "REVOKE USAGE ON SCHEMA signal FROM "+quotedAdminRole)
			_, _ = db.ExecContext(context.Background(), "DROP ROLE "+quotedAdminRole)
		}()
		if _, err := db.ExecContext(ctx, "GRANT USAGE ON SCHEMA signal TO "+quotedAdminRole); err != nil {
			t.Fatalf("grant admin schema usage: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT SELECT ON signal.schema_migrations, signal.tenants, signal.teams, signal.tenant_data_policies, signal.devices, signal.node_credentials TO "+quotedAdminRole); err != nil {
			t.Fatalf("grant admin registry reads: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT INSERT ON signal.tenants, signal.teams, signal.tenant_data_policies, signal.devices, signal.audit_events TO "+quotedAdminRole); err != nil {
			t.Fatalf("grant admin provisioning inserts: %v", err)
		}
		if _, err := db.ExecContext(ctx, "GRANT INSERT, UPDATE ON signal.node_credentials TO "+quotedAdminRole); err != nil {
			t.Fatalf("grant credential enrollment and lifecycle updates: %v", err)
		}

		var bypassRLS, superuser bool
		if err := db.QueryRowContext(ctx, "SELECT rolbypassrls, rolsuper FROM pg_roles WHERE rolname = $1", adminRole).Scan(&bypassRLS, &superuser); err != nil {
			t.Fatalf("inspect admin role attributes: %v", err)
		}
		if !bypassRLS || superuser {
			t.Fatalf("admin role bypassRLS=%v superuser=%v; want BYPASSRLS and not superuser", bypassRLS, superuser)
		}
		var historyRead, latestWrite bool
		if err := db.QueryRowContext(ctx, "SELECT has_table_privilege($1, 'signal.node_observation_history', 'SELECT'), has_table_privilege($1, 'signal.node_latest_observations', 'UPDATE')", adminRole).Scan(&historyRead, &latestWrite); err != nil {
			t.Fatalf("inspect telemetry privileges for admin role: %v", err)
		}
		if historyRead || latestWrite {
			t.Fatalf("admin role telemetry privileges historyRead=%v latestWrite=%v; both must be false", historyRead, latestWrite)
		}

		if _, err := connection.ExecContext(ctx, "RESET ROLE"); err != nil {
			t.Fatalf("reset runtime RLS role before admin checks: %v", err)
		}
		if _, err := connection.ExecContext(ctx, "SET ROLE "+quotedAdminRole); err != nil {
			t.Fatalf("assume one-off admin role: %v", err)
		}
		tx, err := connection.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin administration lifecycle transaction: %v", err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		slugSuffix := uniqueSuffix(t)
		tenantID, err := createPostgresTenantTx(ctx, tx, "admin-"+slugSuffix, "Admin Test Tenant", 90, now)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("create tenant using admin role: %v", err)
		}
		teamID, err := createPostgresTeamTx(ctx, tx, tenantID, "ops", "Operations", now)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("create team using admin role: %v", err)
		}
		deviceID := "admin-" + slugSuffix
		firstToken, generation, err := enrollPostgresDeviceTx(ctx, tx, tenantID, teamID, deviceID, "Test Device", "linux", "amd64", now)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("enroll device using admin role: %v", err)
		}
		if generation != 1 || firstToken == "" {
			_ = tx.Rollback()
			t.Fatalf("initial device credential generation=%d token-empty=%v", generation, firstToken == "")
		}
		beforeRotation, err := listPostgresCredentialsTx(ctx, tx, tenantID, deviceID)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("list device credential metadata: %v", err)
		}
		if len(beforeRotation) != 1 || beforeRotation[0].Generation != 1 || beforeRotation[0].RevokedAt != nil {
			_ = tx.Rollback()
			t.Fatalf("unexpected initial credential metadata: %+v", beforeRotation)
		}
		secondToken, generation, err := rotatePostgresCredentialTx(ctx, tx, tenantID, deviceID, now.Add(time.Second))
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("rotate device credential using admin role: %v", err)
		}
		if generation != 2 || secondToken == "" || secondToken == firstToken {
			_ = tx.Rollback()
			t.Fatalf("rotation generation=%d tokenEmpty=%v tokenUnchanged=%v", generation, secondToken == "", secondToken == firstToken)
		}
		if err := revokePostgresCredentialTx(ctx, tx, tenantID, deviceID, now.Add(2*time.Second)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("revoke device credential using admin role: %v", err)
		}
		if err := revokePostgresCredentialTx(ctx, tx, tenantID, deviceID, now.Add(3*time.Second)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("repeat credential revocation should be idempotent: %v", err)
		}
		afterRevoke, err := listPostgresCredentialsTx(ctx, tx, tenantID, deviceID)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("list revoked credential metadata: %v", err)
		}
		if len(afterRevoke) != 1 || afterRevoke[0].Generation != 2 || afterRevoke[0].RevokedAt == nil {
			_ = tx.Rollback()
			t.Fatalf("unexpected revoked credential metadata: %+v", afterRevoke)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit administration lifecycle transaction: %v", err)
		}
		if _, err := connection.ExecContext(ctx, "RESET ROLE"); err != nil {
			t.Fatalf("reset admin role after lifecycle transaction: %v", err)
		}

		store, err := NewPostgresRelayStore(db)
		if err != nil {
			t.Fatalf("create verifier for revoked token check: %v", err)
		}
		if _, err := store.AuthenticateContext(ctx, firstToken); !errors.Is(err, ErrInvalidNodeCredential) {
			t.Fatalf("pre-rotation token error=%v, want ErrInvalidNodeCredential", err)
		}
		if _, err := store.AuthenticateContext(ctx, secondToken); !errors.Is(err, ErrInvalidNodeCredential) {
			t.Fatalf("revoked token error=%v, want ErrInvalidNodeCredential", err)
		}
		var auditCount int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM signal.audit_events WHERE tenant_id = $1::uuid", tenantID).Scan(&auditCount); err != nil {
			t.Fatalf("count tenant admin audit events: %v", err)
		}
		if auditCount != 5 {
			t.Fatalf("administration audit events=%d, want tenant/team/enroll/rotate/revoke (5)", auditCount)
		}
	})
}

func postgresTestCredential(t *testing.T) string {
	t.Helper()
	raw := make([]byte, NodeCredentialBytes)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("generate test credential: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func postgresTestNodeBatch(deviceID string, sequence uint64, sentAt, observedAt, collectedAt time.Time, value string, availability model.Availability, observationID string) NodeBatch {
	return NodeBatch{
		SchemaVersion: NodeBatchSchemaV1,
		DeviceID:      deviceID,
		SessionID:     "test-session-0123456789",
		Sequence:      sequence,
		SentAt:        sentAt,
		Observations: []model.Observation{{
			SchemaVersion: model.ObservationSchemaV1,
			ID:            observationID,
			Asset:         model.AssetRef{DeviceID: deviceID, Platform: "linux", Architecture: "amd64"},
			Producer: model.ProducerRef{
				Product: model.ProductPhoneBox, Component: "phonebox-agent", Version: "0.11.7",
				AdapterID: "phonebox", AdapterVersion: "1", CollectorFamily: "system",
				MeasurementPath: "/api/state/pc", IndependenceGroup: "os-counters",
			},
			Metric: model.Metric{
				Name: "cpu.utilization", Value: json.RawMessage(value), Unit: "percent",
				Scope: model.ScopeHost, Availability: availability,
			},
			ObservedAt: observedAt, CollectedAt: collectedAt, SampleCount: 1, Coverage: model.CoverageComplete,
		}},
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
