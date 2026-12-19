package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
)

const telemetryRelayMinimumSendInterval = time.Second

// runWatchSOPTRAZTelemetry consumes the live NDJSON stream supplied on stdin.
// Signal does not launch SOPTRAZ: callers may pipe the Field watch command into
// this process. Each validated snapshot is emitted locally and, when explicitly
// configured, sent as its own Relay batch using one persistent client/session.
func runWatchSOPTRAZTelemetry(args []string, input io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("watch-soptraz-telemetry", flag.ContinueOnError)
	flags.SetOutput(stderr)
	relayURL := flags.String("relay-url", "", "optional verified HTTPS Relay origin; forwarding is disabled when empty")
	relayTokenFile := flags.String("relay-token-file", "", "private raw Node token or credential-enrollment JSON file")
	relayCABundle := flags.String("relay-ca-bundle", "", "optional PEM CA bundle for a private Relay certificate authority")
	relayOutboxFile := flags.String("relay-outbox-file", "", "optional private file for durable latest-snapshot delivery")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 3 {
		_, _ = fmt.Fprintln(stderr, "usage: signal watch-soptraz-telemetry [--relay-url https://relay --relay-token-file <private-file> [--relay-ca-bundle <pem>] [--relay-outbox-file <private-file>]] <device-id> <platform> <architecture> (reads NDJSON from stdin)")
		return 2
	}
	if input == nil {
		_, _ = fmt.Fprintln(stderr, "SOPTRAZ telemetry NDJSON input is required on stdin")
		return 2
	}

	deviceID := strings.TrimSpace(flags.Arg(0))
	platform := strings.TrimSpace(flags.Arg(1))
	architecture := strings.TrimSpace(flags.Arg(2))
	forward := strings.TrimSpace(*relayURL) != ""
	if !forward && (strings.TrimSpace(*relayTokenFile) != "" || strings.TrimSpace(*relayCABundle) != "" || strings.TrimSpace(*relayOutboxFile) != "") {
		_, _ = fmt.Fprintln(stderr, "--relay-token-file, --relay-ca-bundle and --relay-outbox-file require --relay-url")
		return 2
	}
	if forward && strings.TrimSpace(*relayTokenFile) == "" {
		_, _ = fmt.Fprintln(stderr, "--relay-url requires --relay-token-file")
		return 2
	}

	var relayClient *relay.NodeRelayClient
	var relaySender relay.NodeBatchSender
	var relayOutbox *relay.FileNodeOutbox
	if forward {
		token, err := loadNodeRelayTokenFile(*relayTokenFile, deviceID)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "load Relay Node credential: %v\n", err)
			return 2
		}
		relayClient, err = relay.NewNodeRelayClient(relay.NodeRelayClientConfig{
			Endpoint:    strings.TrimSpace(*relayURL),
			DeviceID:    deviceID,
			BearerToken: token,
			CABundle:    strings.TrimSpace(*relayCABundle),
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "configure Relay Node sender: %v\n", err)
			return 2
		}
		defer relayClient.CloseIdleConnections()
		relaySender = relayClient
		if strings.TrimSpace(*relayOutboxFile) != "" {
			relayOutbox, err = relay.OpenFileNodeOutbox(*relayOutboxFile, deviceID)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "open durable Node outbox: %v\n", err)
				return 2
			}
			defer func() { _ = relayOutbox.Close() }()
			relaySender = relay.NewDurableNodeRelaySender(relayClient, relayOutbox)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), relayShutdownSignals()...)
	defer stop()

	encoder := json.NewEncoder(stdout)
	var forwarded uint64
	var lastSuccessfulSend time.Time
	err := soptraz.ForEachTelemetryNDJSONSnapshot(input, deviceID, platform, architecture, func(batch []model.Observation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Write each complete, validated local sample before attempting network
		// forwarding. A Relay outage therefore never erases the local stream.
		if err := encoder.Encode(batch); err != nil {
			return fmt.Errorf("write local observation batch: %w", err)
		}
		if relaySender == nil {
			return nil
		}

		if err := validateTelemetryRelayFreshness(batch, time.Now().UTC()); err != nil {
			return fmt.Errorf("local snapshot emitted; Relay forwarding skipped: %w", err)
		}
		if !lastSuccessfulSend.IsZero() {
			delay := telemetryRelayMinimumSendInterval - time.Since(lastSuccessfulSend)
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		}
		// Recheck freshness after pacing so queued stdin data cannot be sent
		// after it has crossed the Relay's measurement freshness window.
		if err := validateTelemetryRelayFreshness(batch, time.Now().UTC()); err != nil {
			return fmt.Errorf("local snapshot emitted; Relay forwarding skipped after pacing: %w", err)
		}
		sendContext, cancel := context.WithTimeout(ctx, telemetryRelaySendTimeout)
		defer cancel()
		if err := relaySender.Send(sendContext, batch); err != nil {
			if relayOutbox != nil && errors.Is(err, relay.ErrNodeRelayDeliveryPending) {
				_, _ = fmt.Fprintf(stderr, "Relay unavailable; latest snapshot is durable in %s and will be retried/replaced by the next sample: %v\n", *relayOutboxFile, err)
				return nil
			}
			return fmt.Errorf("local snapshot emitted; Relay forwarding failed: %w", err)
		}
		lastSuccessfulSend = time.Now()
		forwarded++
		_, _ = fmt.Fprintf(stderr, "forwarded SOPTRAZ telemetry snapshot: device=%s metrics=%d total_forwarded=%d\n", deviceID, len(batch), forwarded)
		return nil
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "SOPTRAZ telemetry stream stopped: %v\n", err)
		return 1
	}
	if relayOutbox != nil {
		pending, exists, pendingErr := relayOutbox.Pending()
		if pendingErr != nil {
			_, _ = fmt.Fprintf(stderr, "read durable Node outbox state: %v\n", pendingErr)
			return 1
		}
		if exists {
			_, _ = fmt.Fprintf(stderr, "SOPTRAZ telemetry stream ended with %d metrics still pending in %s; the latest snapshot is durable and will be retried on the next run\n", len(pending), *relayOutboxFile)
			return 1
		}
	}
	_, _ = fmt.Fprintf(stderr, "SOPTRAZ telemetry stream ended: device=%s snapshots_forwarded=%d\n", deviceID, forwarded)
	return 0
}
