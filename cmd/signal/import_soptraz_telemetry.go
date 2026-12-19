package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
)

const telemetryRelaySendTimeout = 45 * time.Second

func validateTelemetryRelayFreshness(observations []model.Observation, now time.Time) error {
	if len(observations) == 0 {
		return fmt.Errorf("Relay forwarding requires a non-empty telemetry snapshot")
	}
	if now.IsZero() {
		return fmt.Errorf("Relay forwarding clock is required")
	}
	now = now.UTC()
	for _, observation := range observations {
		if observation.ObservedAt.After(now.Add(relay.NodeBatchMaxFutureSkew)) {
			return fmt.Errorf("metric %q observed_at is too far in the future for Relay forwarding", observation.Metric.Name)
		}
		if now.Sub(observation.ObservedAt) > relay.NodeBatchMaxAge {
			return fmt.Errorf("metric %q is older than the Relay forwarding freshness limit of %s", observation.Metric.Name, relay.NodeBatchMaxAge)
		}
	}
	return nil
}

func runImportSOPTRAZTelemetry(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("import-soptraz-telemetry", flag.ContinueOnError)
	flags.SetOutput(stderr)
	ndjson := flags.Bool("ndjson", false, "read a bounded stream of newline-delimited telemetry snapshots")
	relayURL := flags.String("relay-url", "", "optional verified HTTPS Relay origin; forwarding is disabled when empty")
	relayTokenFile := flags.String("relay-token-file", "", "private raw Node token or credential-enrollment JSON file")
	relayCABundle := flags.String("relay-ca-bundle", "", "optional PEM CA bundle for a private Relay certificate authority")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 4 {
		_, _ = fmt.Fprintln(stderr, "usage: signal import-soptraz-telemetry [--ndjson] [--relay-url https://relay --relay-token-file <private-file> [--relay-ca-bundle <pem>]] <file|-> <device-id> <platform> <architecture>")
		return 2
	}

	forward := strings.TrimSpace(*relayURL) != ""
	if !forward && (strings.TrimSpace(*relayTokenFile) != "" || strings.TrimSpace(*relayCABundle) != "") {
		_, _ = fmt.Fprintln(stderr, "--relay-token-file and --relay-ca-bundle require --relay-url")
		return 2
	}
	if forward && strings.TrimSpace(*relayTokenFile) == "" {
		_, _ = fmt.Fprintln(stderr, "--relay-url requires --relay-token-file")
		return 2
	}

	input, closeInput, err := openInput(flags.Arg(0))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "open SOPTRAZ telemetry input: %v\n", err)
		return 1
	}
	if closeInput != nil {
		defer func() { _ = closeInput() }()
	}

	var batches [][]model.Observation
	if *ndjson {
		batches, err = soptraz.ImportTelemetryNDJSONBatches(input, flags.Arg(1), flags.Arg(2), flags.Arg(3))
	} else {
		var snapshot []model.Observation
		snapshot, err = soptraz.ImportTelemetrySnapshot(input, flags.Arg(1), flags.Arg(2), flags.Arg(3))
		if err == nil {
			batches = [][]model.Observation{snapshot}
		}
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "import SOPTRAZ telemetry: %v\n", err)
		return 1
	}

	var relayClient *relay.NodeRelayClient
	if forward {
		token, err := loadNodeRelayTokenFile(*relayTokenFile, strings.TrimSpace(flags.Arg(1)))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "load Relay Node credential: %v\n", err)
			return 2
		}
		relayClient, err = relay.NewNodeRelayClient(relay.NodeRelayClientConfig{
			Endpoint:    strings.TrimSpace(*relayURL),
			DeviceID:    strings.TrimSpace(flags.Arg(1)),
			BearerToken: token,
			CABundle:    strings.TrimSpace(*relayCABundle),
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "configure Relay Node sender: %v\n", err)
			return 2
		}
		defer relayClient.CloseIdleConnections()
	}

	observations := make([]model.Observation, 0, len(batches)*soptraz.TelemetryV1MetricCount)
	for _, batch := range batches {
		observations = append(observations, batch...)
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(observations); err != nil {
		_, _ = fmt.Fprintf(stderr, "write SOPTRAZ telemetry observations: %v\n", err)
		return 1
	}

	if relayClient != nil {
		// Relay persists latest state per metric, not a time series. For NDJSON,
		// validate and emit every local observation but forward only the newest
		// complete snapshot as one deduplicated metric batch.
		latest := batches[len(batches)-1]
		if err := validateTelemetryRelayFreshness(latest, time.Now().UTC()); err != nil {
			_, _ = fmt.Fprintf(stderr, "local import emitted; Relay forwarding skipped: %v\n", err)
			return 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), telemetryRelaySendTimeout)
		defer cancel()
		if err := relayClient.Send(ctx, latest); err != nil {
			_, _ = fmt.Fprintf(stderr, "local import emitted; Relay forwarding failed: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stderr, "forwarded latest SOPTRAZ telemetry snapshot to Relay: device=%s metrics=%d snapshots_validated=%d\n",
			flags.Arg(1), len(latest), len(batches))
	}
	return 0
}
