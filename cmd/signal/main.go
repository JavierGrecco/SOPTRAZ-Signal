package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	signals "os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/phonebox"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/node"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
)

const version = "0.1.0-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "version":
		_, _ = fmt.Fprintln(stdout, "SOPTRAZ Signal", version)
		return 0
	case "validate-observation":
		if len(args) != 2 {
			_, _ = fmt.Fprintln(stderr, "usage: signal validate-observation <file|->")
			return 2
		}
		input, closeInput, err := openInput(args[1])
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "open observation: %v\n", err)
			return 1
		}
		if closeInput != nil {
			defer func() { _ = closeInput() }()
		}

		observation, err := model.DecodeObservation(input)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "invalid observation: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "valid observation: %s (%s)\n", observation.ID, observation.Metric.Name)
		return 0
	case "import-soptraz-telemetry":
		return runImportSOPTRAZTelemetry(args[1:], stdout, stderr)
	case "watch-soptraz-telemetry":
		return runWatchSOPTRAZTelemetry(args[1:], os.Stdin, stdout, stderr)
	case "import-pc-check":
		if len(args) != 3 {
			_, _ = fmt.Fprintln(stderr, "usage: signal import-pc-check <file|-> <device-id>")
			return 2
		}
		input, closeInput, err := openInput(args[1])
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "open pc-check report: %v\n", err)
			return 1
		}
		if closeInput != nil {
			defer func() { _ = closeInput() }()
		}

		observations, err := soptraz.ImportPCCheck(input, args[2])
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "import pc-check report: %v\n", err)
			return 1
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(observations); err != nil {
			_, _ = fmt.Fprintf(stderr, "write observations: %v\n", err)
			return 1
		}
		return 0
	case "watch-phonebox":
		return runPhoneBoxWatch(args[1:], stdout, stderr)
	case "publish-fleet":
		return runPublishFleet(args[1:], stdout, stderr)
	case "relay":
		return runRelay(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command: %s\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func runRelay(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		_, _ = fmt.Fprintln(stderr, "usage: signal relay <admin|credential|serve|migrate-postgres|retention> ...")
		return 2
	}
	switch args[0] {
	case "admin":
		return runRelayAdmin(args[1:], stdout, stderr)
	case "credential":
		return runRelayCredential(args[1:], stdout, stderr)
	case "serve":
		return runRelayServe(args[1:], stdout, stderr)
	case "migrate-postgres":
		return runRelayMigratePostgres(args[1:], stdout, stderr)
	case "retention":
		return runRelayRetention(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown relay command: %s\n", args[0])
		_, _ = fmt.Fprintln(stderr, "usage: signal relay <admin|credential|serve|migrate-postgres|retention> ...")
		return 2
	}
}

func runRelayAdmin(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		_, _ = fmt.Fprintln(stderr, "usage: signal relay admin <tenant create|team create|device enroll|credential rotate|revoke|list> [flags]")
		return 2
	}
	group, action := args[0], args[1]
	flags := flag.NewFlagSet("relay admin "+group+" "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	var slug, displayName, tenantID, teamID, deviceID, platform, architecture *string
	var retentionDays *int
	switch {
	case group == "tenant" && action == "create":
		slug = flags.String("slug", "", "lowercase tenant slug (required)")
		displayName = flags.String("display-name", "", "tenant display name (required)")
		retentionDays = flags.Int("retention-days", 90, "history retention days (1–3650)")
	case group == "team" && action == "create":
		tenantID = flags.String("tenant-id", "", "parent tenant UUID (required)")
		slug = flags.String("slug", "", "lowercase team slug (required)")
		displayName = flags.String("display-name", "", "team display name (required)")
	case group == "device" && action == "enroll":
		tenantID = flags.String("tenant-id", "", "tenant UUID (required)")
		teamID = flags.String("team-id", "", "team UUID (required)")
		deviceID = flags.String("device-id", "", "opaque device ID (required)")
		displayName = flags.String("display-name", "", "optional device display name")
		platform = flags.String("platform", "", "device platform (optional)")
		architecture = flags.String("architecture", "", "device architecture (optional)")
	case group == "credential" && (action == "rotate" || action == "revoke" || action == "list"):
		tenantID = flags.String("tenant-id", "", "tenant UUID (required)")
		deviceID = flags.String("device-id", "", "device ID (required except for list)")
	default:
		_, _ = fmt.Fprintf(stderr, "unsupported Relay administration action: %s %s\n", group, action)
		return 2
	}
	if err := flags.Parse(args[2:]); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "Relay admin commands do not accept positional arguments")
		return 2
	}
	if group == "tenant" || group == "team" {
		if slug == nil || strings.TrimSpace(*slug) == "" || displayName == nil || strings.TrimSpace(*displayName) == "" {
			_, _ = fmt.Fprintln(stderr, "tenant/team creation requires --slug and --display-name")
			return 2
		}
	}
	if tenantID != nil && strings.TrimSpace(*tenantID) == "" {
		_, _ = fmt.Fprintln(stderr, "this Relay admin command requires --tenant-id")
		return 2
	}
	if teamID != nil && strings.TrimSpace(*teamID) == "" {
		_, _ = fmt.Fprintln(stderr, "device enrollment requires --team-id")
		return 2
	}
	if deviceID != nil && strings.TrimSpace(*deviceID) == "" && action != "list" {
		_, _ = fmt.Fprintln(stderr, "this Relay admin command requires --device-id")
		return 2
	}
	if retentionDays != nil && (*retentionDays < 1 || *retentionDays > 3650) {
		_, _ = fmt.Fprintln(stderr, "--retention-days must be between 1 and 3650")
		return 2
	}

	adminURL := strings.TrimSpace(os.Getenv("SIGNAL_ADMIN_DATABASE_URL"))
	if adminURL == "" {
		_, _ = fmt.Fprintln(stderr, "PostgreSQL administration URL is required; set SIGNAL_ADMIN_DATABASE_URL in the one-off admin environment")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := relay.OpenPostgresDatabase(ctx, adminURL)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "connect to PostgreSQL administration database: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()
	if err := relay.VerifyPostgresSchema(ctx, db); err != nil {
		_, _ = fmt.Fprintf(stderr, "PostgreSQL Relay schema is not ready: %v\n", err)
		return 1
	}
	store, err := relay.NewPostgresAdminStore(db)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure PostgreSQL administration store: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	now := time.Now().UTC()

	switch {
	case group == "tenant" && action == "create":
		id, err := store.CreateTenant(ctx, strings.TrimSpace(*slug), strings.TrimSpace(*displayName), *retentionDays, now)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "create PostgreSQL tenant: %v\n", err)
			return 1
		}
		response := struct {
			TenantID      string `json:"tenantId"`
			Slug          string `json:"slug"`
			DisplayName   string `json:"displayName"`
			RetentionDays int    `json:"historyRetentionDays"`
		}{TenantID: id, Slug: strings.TrimSpace(*slug), DisplayName: strings.TrimSpace(*displayName), RetentionDays: *retentionDays}
		if err := encoder.Encode(response); err != nil {
			_, _ = fmt.Fprintf(stderr, "write tenant creation response: %v\n", err)
			return 1
		}
	case group == "team" && action == "create":
		id, err := store.CreateTeam(ctx, strings.TrimSpace(*tenantID), strings.TrimSpace(*slug), strings.TrimSpace(*displayName), now)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "create PostgreSQL team: %v\n", err)
			return 1
		}
		response := struct {
			TenantID    string `json:"tenantId"`
			TeamID      string `json:"teamId"`
			Slug        string `json:"slug"`
			DisplayName string `json:"displayName"`
		}{TenantID: strings.TrimSpace(*tenantID), TeamID: id, Slug: strings.TrimSpace(*slug), DisplayName: strings.TrimSpace(*displayName)}
		if err := encoder.Encode(response); err != nil {
			_, _ = fmt.Fprintf(stderr, "write team creation response: %v\n", err)
			return 1
		}
	case group == "device" && action == "enroll":
		token, generation, err := store.EnrollDevice(ctx, strings.TrimSpace(*tenantID), strings.TrimSpace(*teamID),
			strings.TrimSpace(*deviceID), strings.TrimSpace(*displayName), strings.TrimSpace(*platform), strings.TrimSpace(*architecture), now)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "enroll PostgreSQL device: %v\n", err)
			return 1
		}
		response := struct {
			TenantID   string `json:"tenantId"`
			TeamID     string `json:"teamId"`
			DeviceID   string `json:"deviceId"`
			Generation uint64 `json:"generation"`
			Credential string `json:"credential"`
			Notice     string `json:"notice"`
		}{TenantID: strings.TrimSpace(*tenantID), TeamID: strings.TrimSpace(*teamID), DeviceID: strings.TrimSpace(*deviceID),
			Generation: generation, Credential: token, Notice: "shown once; store in a protected secret manager"}
		if err := encoder.Encode(response); err != nil {
			_, _ = fmt.Fprintf(stderr, "write one-time device credential response: %v; rotate the credential to issue a new token\n", err)
			return 1
		}
	case group == "credential" && action == "rotate":
		token, generation, err := store.RotateCredential(ctx, strings.TrimSpace(*tenantID), strings.TrimSpace(*deviceID), now)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "rotate PostgreSQL Node credential: %v\n", err)
			return 1
		}
		response := struct {
			TenantID   string `json:"tenantId"`
			DeviceID   string `json:"deviceId"`
			Generation uint64 `json:"generation"`
			Credential string `json:"credential"`
			Notice     string `json:"notice"`
		}{TenantID: strings.TrimSpace(*tenantID), DeviceID: strings.TrimSpace(*deviceID), Generation: generation,
			Credential: token, Notice: "shown once; store in a protected secret manager"}
		if err := encoder.Encode(response); err != nil {
			_, _ = fmt.Fprintf(stderr, "write one-time rotated credential response: %v; rotate again to issue a new token\n", err)
			return 1
		}
	case group == "credential" && action == "revoke":
		if err := store.RevokeCredential(ctx, strings.TrimSpace(*tenantID), strings.TrimSpace(*deviceID), now); err != nil {
			_, _ = fmt.Fprintf(stderr, "revoke PostgreSQL Node credential: %v\n", err)
			return 1
		}
		if err := encoder.Encode(map[string]string{"tenantId": strings.TrimSpace(*tenantID), "deviceId": strings.TrimSpace(*deviceID), "status": "revoked"}); err != nil {
			_, _ = fmt.Fprintf(stderr, "write credential revocation response: %v\n", err)
			return 1
		}
	case group == "credential" && action == "list":
		items, err := store.ListCredentials(ctx, strings.TrimSpace(*tenantID), strings.TrimSpace(*deviceID))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "list PostgreSQL Node credentials: %v\n", err)
			return 1
		}
		if err := encoder.Encode(items); err != nil {
			_, _ = fmt.Fprintf(stderr, "write credential metadata: %v\n", err)
			return 1
		}
	}
	return 0
}

func runRelayRetention(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || args[0] != "purge" {
		_, _ = fmt.Fprintln(stderr, "usage: signal relay retention purge --tenant-id <uuid> [--batch-size 1000] [--max-batches 100]")
		return 2
	}
	flags := flag.NewFlagSet("relay retention purge", flag.ContinueOnError)
	flags.SetOutput(stderr)
	tenantID := flags.String("tenant-id", "", "tenant UUID to purge using its configured history retention policy (required)")
	batchSize := flags.Int("batch-size", relay.DefaultPostgresRetentionBatchSize, "maximum expired observations per transaction (1–5000)")
	maxBatches := flags.Int("max-batches", relay.DefaultPostgresRetentionMaxBatches, "maximum transactions per invocation (1–1000)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "relay retention purge does not accept positional arguments")
		return 2
	}
	if !isCanonicalTenantID(strings.TrimSpace(*tenantID)) {
		_, _ = fmt.Fprintln(stderr, "--tenant-id must be a canonical lowercase UUID")
		return 2
	}
	if *batchSize < 1 || *batchSize > relay.MaxPostgresRetentionBatchSize {
		_, _ = fmt.Fprintf(stderr, "--batch-size must be between 1 and %d\n", relay.MaxPostgresRetentionBatchSize)
		return 2
	}
	if *maxBatches < 1 || *maxBatches > relay.MaxPostgresRetentionMaxBatches {
		_, _ = fmt.Fprintf(stderr, "--max-batches must be between 1 and %d\n", relay.MaxPostgresRetentionMaxBatches)
		return 2
	}
	connectionURL := strings.TrimSpace(os.Getenv("SIGNAL_RETENTION_DATABASE_URL"))
	if connectionURL == "" {
		_, _ = fmt.Fprintln(stderr, "PostgreSQL retention URL is required; set SIGNAL_RETENTION_DATABASE_URL in the one-off retention environment")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), relay.DefaultPostgresRetentionTimeout)
	defer cancel()
	db, err := relay.OpenPostgresDatabase(ctx, connectionURL)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "connect to PostgreSQL retention database: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()
	if err := relay.VerifyPostgresSchema(ctx, db); err != nil {
		_, _ = fmt.Fprintf(stderr, "PostgreSQL Relay schema is not ready: %v\n", err)
		return 1
	}
	store, err := relay.NewPostgresRetentionStore(db)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure PostgreSQL retention store: %v\n", err)
		return 1
	}
	result, err := store.PurgeTenant(ctx, strings.TrimSpace(*tenantID), time.Now().UTC(), *batchSize, *maxBatches)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "purge PostgreSQL tenant history: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		_, _ = fmt.Fprintf(stderr, "write PostgreSQL retention result: %v\n", err)
		return 1
	}
	return 0
}

func isCanonicalTenantID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, char := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if char != '-' {
				return false
			}
			continue
		}
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f')) {
			return false
		}
	}
	return true
}

func runRelayMigratePostgres(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("relay migrate-postgres", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || flags.NFlag() != 0 {
		_, _ = fmt.Fprintln(stderr, "relay migrate-postgres takes no arguments; set SIGNAL_MIGRATOR_DATABASE_URL in the migration environment")
		return 2
	}

	connectionURL := strings.TrimSpace(os.Getenv("SIGNAL_MIGRATOR_DATABASE_URL"))
	if connectionURL == "" {
		_, _ = fmt.Fprintln(stderr, "PostgreSQL URL is required; set SIGNAL_MIGRATOR_DATABASE_URL in the migration environment")
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := relay.OpenPostgresDatabase(ctx, connectionURL)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "connect to PostgreSQL: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()
	if err := relay.ApplyPostgresMigrations(ctx, db); err != nil {
		_, _ = fmt.Fprintf(stderr, "apply PostgreSQL Relay migrations: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "PostgreSQL Relay schema is current (version %d).\n", relay.PostgresSchemaVersion)
	return 0
}

func runRelayServe(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("relay serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	storageMode := flags.String("storage", "file", "Relay persistence backend: file (single-process pilot) or postgres (shared transactional storage)")
	listenAddress := flags.String("listen", "127.0.0.1:8443", "TLS listen address (default: loopback only)")
	allowRemote := flags.Bool("allow-remote", false, "allow binding to non-loopback interfaces (requires explicit TLS/network firewall configuration)")
	credentialPath := flags.String("credential-file", "", "private per-node credential store path (required for --storage file)")
	statePath := flags.String("state-file", "", "private combined Relay state file path (required for --storage file)")
	certificateFile := flags.String("tls-cert", "", "TLS server certificate PEM file (required)")
	privateKeyFile := flags.String("tls-key", "", "TLS server private key PEM file (required)")
	maxConcurrent := flags.Int("max-concurrent", relay.DefaultRelayMaxConcurrent, "maximum concurrent ingest requests")
	requestsPerMinute := flags.Float64("requests-per-minute", relay.DefaultRelayRequestsPerMinute, "per-node request rate")
	requestBurst := flags.Int("request-burst", relay.DefaultRelayRequestBurst, "per-node request burst")
	phoneBoxPublish := flags.Bool("phonebox-publish", false, "opt in to publishing the fleet summary to a PhoneBox Agent on loopback (file storage only)")
	phoneBoxPort := flags.Int("phonebox-port", phonebox.DefaultAgentPort, "local PhoneBox Agent port (used only with --phonebox-publish)")
	phoneBoxInterval := flags.Duration("phonebox-publish-interval", DefaultRelayPhoneBoxPublishInterval, "local PhoneBox fleet refresh interval (10s–1m)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "relay serve does not accept positional arguments")
		return 2
	}
	mode := strings.ToLower(strings.TrimSpace(*storageMode))
	if mode != "file" && mode != "postgres" {
		_, _ = fmt.Fprintln(stderr, "--storage must be either file or postgres")
		return 2
	}
	if !*allowRemote && !isLoopbackRelayListenAddress(*listenAddress) {
		_, _ = fmt.Fprintln(stderr, "non-loopback Relay binding requires explicit --allow-remote")
		return 2
	}
	if mode == "file" {
		if strings.TrimSpace(*credentialPath) == "" || strings.TrimSpace(*statePath) == "" {
			_, _ = fmt.Fprintln(stderr, "relay serve --storage file requires --credential-file and --state-file")
			return 2
		}
		if strings.TrimSpace(*certificateFile) == "" || strings.TrimSpace(*privateKeyFile) == "" {
			_, _ = fmt.Fprintln(stderr, "relay serve requires --tls-cert and --tls-key")
			return 2
		}
	} else {
		if strings.TrimSpace(*credentialPath) != "" || strings.TrimSpace(*statePath) != "" {
			_, _ = fmt.Fprintln(stderr, "--credential-file and --state-file are only valid with --storage file")
			return 2
		}
		if *phoneBoxPublish {
			_, _ = fmt.Fprintln(stderr, "--phonebox-publish is currently supported only with --storage file")
			return 2
		}
		if strings.TrimSpace(*certificateFile) == "" || strings.TrimSpace(*privateKeyFile) == "" {
			_, _ = fmt.Fprintln(stderr, "relay serve requires --tls-cert and --tls-key")
			return 2
		}
	}
	if !*phoneBoxPublish {
		if *phoneBoxPort != phonebox.DefaultAgentPort || *phoneBoxInterval != DefaultRelayPhoneBoxPublishInterval {
			_, _ = fmt.Fprintln(stderr, "--phonebox-port and --phonebox-publish-interval require --phonebox-publish")
			return 2
		}
	} else if *phoneBoxInterval < MinRelayPhoneBoxPublishInterval || *phoneBoxInterval > MaxRelayPhoneBoxPublishInterval {
		_, _ = fmt.Fprintf(stderr, "--phonebox-publish-interval must be between %s and %s\n", MinRelayPhoneBoxPublishInterval, MaxRelayPhoneBoxPublishInterval)
		return 2
	}

	var verifier relay.NodeCredentialVerifier
	var stateAcceptor relay.NodeBatchAcceptor
	var fileCredentials *relay.FileCredentialStore
	var fileState *relay.FileRelayStateStore
	switch mode {
	case "file":
		credentials, err := relay.OpenFileCredentialStore(*credentialPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "open Relay credential store: %v\n", err)
			return 1
		}
		fileCredentials = credentials
		defer func() { _ = fileCredentials.Close() }()

		state, err := relay.OpenFileRelayStateStore(*statePath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "open Relay state store: %v\n", err)
			return 1
		}
		fileState = state
		defer func() { _ = fileState.Close() }()
		verifier = fileCredentials
		stateAcceptor = fileState

	case "postgres":
		connectionURL := strings.TrimSpace(os.Getenv("SIGNAL_DATABASE_URL"))
		if connectionURL == "" {
			_, _ = fmt.Fprintln(stderr, "PostgreSQL runtime URL is required; set SIGNAL_DATABASE_URL in the Relay service environment")
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		db, err := relay.OpenPostgresDatabase(ctx, connectionURL)
		if err != nil {
			cancel()
			_, _ = fmt.Fprintf(stderr, "connect to PostgreSQL runtime database: %v\n", err)
			return 1
		}
		if err := relay.VerifyPostgresSchema(ctx, db); err != nil {
			cancel()
			_ = db.Close()
			_, _ = fmt.Fprintf(stderr, "PostgreSQL Relay schema is not ready: %v\n", err)
			return 1
		}
		cancel()
		store, err := relay.NewPostgresRelayStore(db)
		if err != nil {
			_ = db.Close()
			_, _ = fmt.Fprintf(stderr, "configure PostgreSQL Relay store: %v\n", err)
			return 1
		}
		defer func() { _ = db.Close() }()
		verifier = store
		stateAcceptor = store
	}

	handler, err := relay.NewNodeIngestHandler(relay.NodeIngestConfig{
		Verifier:          verifier,
		State:             stateAcceptor,
		MaxConcurrent:     *maxConcurrent,
		RequestsPerMinute: *requestsPerMinute,
		RequestBurst:      *requestBurst,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure Relay ingest: %v\n", err)
		return 2
	}
	var fleetPublisher relayFleetSummaryPublisher
	if *phoneBoxPublish {
		localPhoneBox, err := phonebox.NewClient(*phoneBoxPort)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "configure local PhoneBox fleet publisher: %v\n", err)
			return 2
		}
		fleetPublisher = localPhoneBox
	}
	server, err := relay.NewTLSRelayServer(*listenAddress, *certificateFile, *privateKeyFile, handler)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure Relay TLS server: %v\n", err)
		return 2
	}
	listener, err := net.Listen("tcp", *listenAddress)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "listen for Relay TLS traffic: %v\n", err)
		return 1
	}

	ctx, stop := signals.NotifyContext(context.Background(), relayShutdownSignals()...)
	var publisherDone chan struct{}
	if fleetPublisher != nil {
		publisherDone = make(chan struct{})
		go func() {
			defer close(publisherDone)
			source := relayCredentialBackedFleetSource{state: fileState, credentials: fileCredentials}
			if err := runRelayPhoneBoxPublisher(ctx, source, fleetPublisher, *phoneBoxInterval, stderr); err != nil && ctx.Err() == nil {
				_, _ = fmt.Fprintf(stderr, "configure Relay PhoneBox publisher: %v\n", err)
			}
		}()
		_, _ = fmt.Fprintf(stdout, "Local PhoneBox fleet publication enabled on loopback port %d (refresh %s, push TTL %s)\n",
			*phoneBoxPort, *phoneBoxInterval, phonebox.DefaultFleetPushTTL)
	}
	defer func() {
		stop()
		if publisherDone != nil {
			<-publisherDone
		}
	}()
	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- server.ServeTLS(listener, "", "")
	}()
	_, _ = fmt.Fprintf(stdout, "Signal Relay HTTPS ingest listening on %s\n", listener.Addr())
	if mode == "postgres" {
		_, _ = fmt.Fprintln(stdout, "Storage: PostgreSQL shared transactional backend.")
	} else {
		_, _ = fmt.Fprintln(stdout, "Storage: single-process file pilot.")
	}
	_, _ = fmt.Fprintln(stdout, "Only authenticated Node observation batches are accepted; remote commands are not supported.")
	select {
	case err := <-serveErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			_, _ = fmt.Fprintf(stderr, "Relay TLS server stopped: %v\n", err)
			return 1
		}
		return 0
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			_, _ = fmt.Fprintf(stderr, "graceful Relay shutdown failed: %v\n", err)
			_ = server.Close()
			return 1
		}
		err := <-serveErrors
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			_, _ = fmt.Fprintf(stderr, "Relay TLS server stopped: %v\n", err)
			return 1
		}
		return 0
	}
}

func isLoopbackRelayListenAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func runRelayCredential(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		_, _ = fmt.Fprintln(stderr, "usage: signal relay credential <enroll|rotate|revoke|list> --state-file <path> [--device-id <id>]")
		return 2
	}
	action := args[0]
	switch action {
	case "enroll", "rotate", "revoke", "list":
	default:
		_, _ = fmt.Fprintf(stderr, "unknown credential action: %s\n", action)
		return 2
	}

	flags := flag.NewFlagSet("relay credential "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	statePath := flags.String("state-file", "", "private credential store path (required)")
	deviceID := flags.String("device-id", "", "opaque device identifier (required except for list)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "relay credential does not accept positional arguments")
		return 2
	}
	if strings.TrimSpace(*statePath) == "" {
		_, _ = fmt.Fprintln(stderr, "relay credential requires --state-file")
		return 2
	}
	if action != "list" && strings.TrimSpace(*deviceID) == "" {
		_, _ = fmt.Fprintf(stderr, "relay credential %s requires --device-id\n", action)
		return 2
	}

	store, err := relay.OpenFileCredentialStore(*statePath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "open credential store: %v\n", err)
		return 1
	}
	defer func() { _ = store.Close() }()

	now := time.Now().UTC()
	switch action {
	case "enroll", "rotate":
		var token string
		if action == "enroll" {
			token, err = store.Enroll(strings.TrimSpace(*deviceID), now)
		} else {
			token, err = store.Rotate(strings.TrimSpace(*deviceID), now)
		}
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "%s Node credential: %v\n", action, err)
			return 1
		}
		infos, err := store.List()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "read credential metadata: %v\n", err)
			return 1
		}
		generation := uint64(0)
		for _, info := range infos {
			if info.DeviceID == strings.TrimSpace(*deviceID) {
				generation = info.Generation
				break
			}
		}
		response := struct {
			DeviceID   string `json:"deviceId"`
			Generation uint64 `json:"generation"`
			Credential string `json:"credential"`
			Notice     string `json:"notice"`
		}{
			DeviceID:   strings.TrimSpace(*deviceID),
			Generation: generation,
			Credential: token,
			Notice:     "shown once; store in a protected secret manager",
		}
		if err := json.NewEncoder(stdout).Encode(response); err != nil {
			_, _ = fmt.Fprintf(stderr, "write one-time credential response: %v; rotate the credential to issue a new token\n", err)
			return 1
		}
		return 0
	case "revoke":
		if err := store.Revoke(strings.TrimSpace(*deviceID), now); err != nil {
			_, _ = fmt.Fprintf(stderr, "revoke Node credential: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "revoked credential for device %s\n", strings.TrimSpace(*deviceID))
		return 0
	case "list":
		infos, err := store.List()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "list Node credentials: %v\n", err)
			return 1
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(infos); err != nil {
			_, _ = fmt.Fprintf(stderr, "write credential metadata: %v\n", err)
			return 1
		}
		return 0
	default:
		return 2
	}
}

func runPhoneBoxWatch(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("watch-phonebox", flag.ContinueOnError)
	flags.SetOutput(stderr)
	deviceID := flags.String("device-id", "", "opaque, locally assigned device identifier (required)")
	platform := flags.String("platform", currentPlatform(), "host platform (default: detected)")
	architecture := flags.String("architecture", runtime.GOARCH, "host architecture (default: detected)")
	port := flags.Int("port", phonebox.DefaultAgentPort, "local PhoneBox Agent port")
	interval := flags.Duration("interval", 30*time.Second, "poll interval; minimum 20s, maximum 1h")
	once := flags.Bool("once", false, "collect one frame and exit")
	relayURL := flags.String("relay-url", "", "optional HTTPS Relay origin; remote forwarding is disabled when empty")
	relayTokenFile := flags.String("relay-token-file", "", "private raw token or credential-enrollment JSON file")
	relayCABundle := flags.String("relay-ca-bundle", "", "optional PEM CA bundle for a private Relay certificate authority")
	relayOutboxFile := flags.String("relay-outbox-file", "", "optional private file for durable latest-snapshot delivery")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "watch-phonebox does not accept positional arguments")
		return 2
	}
	if strings.TrimSpace(*deviceID) == "" {
		_, _ = fmt.Fprintln(stderr, "watch-phonebox requires --device-id")
		return 2
	}
	if *interval < node.MinPollInterval || *interval > node.MaxPollInterval {
		_, _ = fmt.Fprintf(stderr, "interval must be between %s and %s\n", node.MinPollInterval, node.MaxPollInterval)
		return 2
	}

	if strings.TrimSpace(*relayURL) == "" {
		if strings.TrimSpace(*relayTokenFile) != "" || strings.TrimSpace(*relayCABundle) != "" || strings.TrimSpace(*relayOutboxFile) != "" {
			_, _ = fmt.Fprintln(stderr, "--relay-token-file, --relay-ca-bundle and --relay-outbox-file require --relay-url")
			return 2
		}
	} else if strings.TrimSpace(*relayTokenFile) == "" {
		_, _ = fmt.Fprintln(stderr, "--relay-url requires --relay-token-file")
		return 2
	}

	client, err := phonebox.NewClient(*port)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure PhoneBox adapter: %v\n", err)
		return 2
	}
	collector, err := node.NewPhoneBoxCollector(client, model.AssetRef{
		DeviceID:     strings.TrimSpace(*deviceID),
		Platform:     strings.ToLower(strings.TrimSpace(*platform)),
		Architecture: strings.ToLower(strings.TrimSpace(*architecture)),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure Signal Node: %v\n", err)
		return 2
	}

	var frameSender node.FrameSender
	var relayClient *relay.NodeRelayClient
	if strings.TrimSpace(*relayURL) != "" {
		token, err := loadNodeRelayTokenFile(*relayTokenFile, strings.TrimSpace(*deviceID))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "load Relay Node credential: %v\n", err)
			return 2
		}
		relayClient, err = relay.NewNodeRelayClient(relay.NodeRelayClientConfig{
			Endpoint:    strings.TrimSpace(*relayURL),
			DeviceID:    strings.TrimSpace(*deviceID),
			BearerToken: token,
			CABundle:    strings.TrimSpace(*relayCABundle),
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "configure Relay Node sender: %v\n", err)
			return 2
		}
		defer relayClient.CloseIdleConnections()
		frameSender = relayClient
		if strings.TrimSpace(*relayOutboxFile) != "" {
			relayOutbox, err := relay.OpenFileNodeOutbox(*relayOutboxFile, strings.TrimSpace(*deviceID))
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "open durable Node outbox: %v\n", err)
				return 2
			}
			defer func() { _ = relayOutbox.Close() }()
			frameSender = relay.NewDurableNodeRelaySender(relayClient, relayOutbox)
			_, _ = fmt.Fprintf(stderr, "durable latest-snapshot outbox enabled: %s\n", *relayOutboxFile)
		}
	}

	ctx, stop := signals.NotifyContext(context.Background(), relayShutdownSignals()...)
	defer stop()

	runner := node.Runner{
		Source:      collector,
		Store:       node.NewStore(),
		Sender:      frameSender,
		Interval:    *interval,
		Output:      stdout,
		ErrorOutput: stderr,
	}
	if err := runner.Run(ctx, *once); err != nil {
		_, _ = fmt.Fprintf(stderr, "Signal Node stopped: %v\n", err)
		return 1
	}
	return 0
}

func runPublishFleet(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("publish-fleet", flag.ContinueOnError)
	flags.SetOutput(stderr)
	deviceID := flags.String("device-id", "", "opaque, locally assigned device identifier (required)")
	reportPath := flags.String("pc-check-report", "", "explicit SOPTRAZ pc-check JSON report path, or - for stdin (required)")
	platform := flags.String("platform", currentPlatform(), "host platform (default: detected)")
	architecture := flags.String("architecture", runtime.GOARCH, "host architecture (default: detected)")
	port := flags.Int("port", phonebox.DefaultAgentPort, "local PhoneBox Agent port")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "publish-fleet does not accept positional arguments")
		return 2
	}
	if strings.TrimSpace(*deviceID) == "" {
		_, _ = fmt.Fprintln(stderr, "publish-fleet requires --device-id")
		return 2
	}
	if strings.TrimSpace(*reportPath) == "" {
		_, _ = fmt.Fprintln(stderr, "publish-fleet requires --pc-check-report")
		return 2
	}

	reportInput, closeReport, err := openInput(*reportPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "open SOPTRAZ pc-check report: %v\n", err)
		return 1
	}
	if closeReport != nil {
		defer func() { _ = closeReport() }()
	}
	diagnosticObservations, err := soptraz.ImportPCCheck(reportInput, strings.TrimSpace(*deviceID))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "import SOPTRAZ pc-check report: %v\n", err)
		return 1
	}

	client, err := phonebox.NewClient(*port)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure local PhoneBox adapter: %v\n", err)
		return 2
	}
	collector, err := node.NewPhoneBoxCollector(client, model.AssetRef{
		DeviceID:     strings.TrimSpace(*deviceID),
		Platform:     strings.ToLower(strings.TrimSpace(*platform)),
		Architecture: strings.ToLower(strings.TrimSpace(*architecture)),
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "configure Signal Node: %v\n", err)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	phoneBoxObservations, err := collector.Collect(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "collect local PhoneBox observations: %v\n", err)
		return 1
	}
	summary, err := node.BuildSingleHostFleetSummary(phoneBoxObservations, diagnosticObservations, time.Now().UTC())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "build single-host fleet summary: %v\n", err)
		return 1
	}
	if err := client.PushFleet(ctx, summary); err != nil {
		_, _ = fmt.Fprintf(stderr, "publish fleet summary to local PhoneBox: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "published single-host fleet summary: device=%s metrics=%d findings=%d ttl=%s\n",
		summary.Nodes[0].DeviceID,
		len(summary.Nodes[0].Metrics),
		len(summary.Nodes[0].Findings),
		phonebox.DefaultFleetPushTTL,
	)
	return 0
}

func loadNodeRelayTokenFile(path, expectedDeviceID string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("Relay token file path is required")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("inspect token file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("Relay token file must be a regular file, not a symlink")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("Relay token file must be private (mode 0600 on Unix)")
	}
	if info.Size() > 4096 {
		return "", errors.New("Relay token file exceeds 4096 bytes")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open token file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", fmt.Errorf("read token file: %w", err)
	}
	if len(data) > 4096 {
		return "", errors.New("Relay token file exceeds 4096 bytes")
	}
	contents := strings.TrimSpace(string(data))
	if relay.ValidateNodeCredentialToken(contents) == nil {
		return contents, nil
	}

	decoder := json.NewDecoder(strings.NewReader(contents))
	decoder.DisallowUnknownFields()
	var issued struct {
		DeviceID   string `json:"deviceId"`
		Generation uint64 `json:"generation"`
		Credential string `json:"credential"`
		Notice     string `json:"notice"`
	}
	if err := decoder.Decode(&issued); err != nil {
		return "", errors.New("token file must contain a raw Node token or credential-enrollment JSON")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return "", errors.New("token file contains trailing data")
	}
	if issued.DeviceID != expectedDeviceID || issued.Generation == 0 {
		return "", errors.New("credential file deviceId or generation does not match this Node")
	}
	if err := relay.ValidateNodeCredentialToken(issued.Credential); err != nil {
		return "", errors.New("credential file contains an invalid Node token")
	}
	return issued.Credential, nil
}

func currentPlatform() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

func openInput(path string) (io.Reader, func() error, error) {
	if path == "-" {
		return os.Stdin, nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, file.Close, nil
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "SOPTRAZ Signal")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  signal version")
	_, _ = fmt.Fprintln(w, "  signal validate-observation <file|->")
	_, _ = fmt.Fprintln(w, "  signal import-pc-check <file|-> <device-id>")
	_, _ = fmt.Fprintln(w, "  signal import-soptraz-telemetry [--ndjson] [--relay-url https://relay --relay-token-file <private-file> [--relay-ca-bundle <pem>]] <file|-> <device-id> <platform> <architecture>")
	_, _ = fmt.Fprintln(w, "  signal watch-soptraz-telemetry [--relay-url https://relay --relay-token-file <private-file> [--relay-ca-bundle <pem>] [--relay-outbox-file <private-file>]] <device-id> <platform> <architecture> (NDJSON stdin)")
	_, _ = fmt.Fprintln(w, "  signal watch-phonebox --device-id <id> [--interval 30s] [--once] [--relay-url https://relay --relay-token-file <private-file> [--relay-ca-bundle <pem>] [--relay-outbox-file <private-file>] ]")
	_, _ = fmt.Fprintln(w, "  signal publish-fleet --device-id <id> --pc-check-report <file|-> [--port 8765]")
	_, _ = fmt.Fprintln(w, "  signal relay admin tenant create --slug <slug> --display-name <name> [--retention-days 90]")
	_, _ = fmt.Fprintln(w, "  signal relay admin team create --tenant-id <uuid> --slug <slug> --display-name <name>")
	_, _ = fmt.Fprintln(w, "  signal relay admin device enroll --tenant-id <uuid> --team-id <uuid> --device-id <id> [--platform <name> --architecture <arch>]")
	_, _ = fmt.Fprintln(w, "  signal relay admin credential <rotate|revoke|list> --tenant-id <uuid> [--device-id <id>]")
	_, _ = fmt.Fprintln(w, "  signal relay credential <enroll|rotate|revoke|list> --state-file <path> [--device-id <id>]")
	_, _ = fmt.Fprintln(w, "  signal relay migrate-postgres (uses SIGNAL_MIGRATOR_DATABASE_URL; remote URLs require sslmode=verify-full)")
	_, _ = fmt.Fprintln(w, "  signal relay retention purge --tenant-id <uuid> [--batch-size 1000] [--max-batches 100] (uses SIGNAL_RETENTION_DATABASE_URL)")
	_, _ = fmt.Fprintln(w, "  signal relay serve --storage file|postgres --tls-cert <pem> --tls-key <pem> [--credential-file <path> --state-file <path>] [--allow-remote] [--phonebox-publish]")
	_, _ = fmt.Fprintln(w, "  signal help")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "watch-phonebox reads the supported local PhoneBox Agent over loopback and")
	_, _ = fmt.Fprintln(w, "writes one JSON-array frame per successful poll. It never executes SOPTRAZ.")
	_, _ = fmt.Fprintln(w, "optional --relay-url forwards each snapshot over verified HTTPS; no forwarding occurs by default.")
	_, _ = fmt.Fprintln(w, "import-pc-check reads an explicitly supplied diagnostic report and emits only")
	_, _ = fmt.Fprintln(w, "allow-listed, privacy-filtered observations.")
	_, _ = fmt.Fprintln(w, "import-soptraz-telemetry validates soptraz.telemetry.v1 snapshots or bounded NDJSON.")
	_, _ = fmt.Fprintln(w, "Device ID, platform and architecture are explicit arguments; input remains local.")
	_, _ = fmt.Fprintln(w, "Optional Relay forwarding uses the per-node credential and verified HTTPS; NDJSON sends only its latest complete snapshot.")
	_, _ = fmt.Fprintln(w, "watch-soptraz-telemetry reads a live NDJSON stream from stdin; it forwards every validated snapshot with an increasing per-process Relay sequence when explicitly configured.")
	_, _ = fmt.Fprintln(w, "optional --relay-outbox-file keeps only the latest unacknowledged snapshot on private local storage; it is not a history queue.")
	_, _ = fmt.Fprintln(w, "publish-fleet imports an explicit SOPTRAZ report, collects local PhoneBox state,")
	_, _ = fmt.Fprintln(w, "and publishes one bounded summary to the local PhoneBox Agent.")
	_, _ = fmt.Fprintln(w, "relay credential manages local per-node credentials; enroll/rotate prints the token once.")
	_, _ = fmt.Fprintln(w, "relay migrate-postgres applies the embedded Signal schema transactionally; it does not start a PostgreSQL-backed ingest server.")
	_, _ = fmt.Fprintln(w, "relay serve starts the TLS-only Node observation ingress; optional --phonebox-publish sends the derived fleet summary to a PhoneBox Agent on loopback.")
	_, _ = fmt.Fprintln(w, "PhoneBox publication is disabled by default and never uses a PhoneBox webhook key.")
}
