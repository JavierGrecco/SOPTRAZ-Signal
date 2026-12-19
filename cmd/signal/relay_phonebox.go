package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/relay"
)

const (
	DefaultRelayPhoneBoxPublishInterval = 30 * time.Second
	MinRelayPhoneBoxPublishInterval     = 10 * time.Second
	MaxRelayPhoneBoxPublishInterval     = time.Minute
	RelayPhoneBoxPublishTimeout         = 5 * time.Second
)

type relayFleetSummarySource interface {
	FleetSummary(time.Time, relay.FleetFreshnessPolicy) (model.FleetSummary, error)
}

type relayFleetSummaryPublisher interface {
	PushFleet(context.Context, model.FleetSummary) error
}

// publishRelayFleetSnapshot builds and sends the latest in-memory Relay view.
// The receiver is a local PhoneBox publisher; no remote status endpoint exists.
func publishRelayFleetSnapshot(
	ctx context.Context,
	source relayFleetSummarySource,
	publisher relayFleetSummaryPublisher,
	generatedAt time.Time,
) error {
	if ctx == nil {
		return errors.New("PhoneBox fleet publish context is required")
	}
	if source == nil {
		return errors.New("Relay fleet summary source is required")
	}
	if publisher == nil {
		return errors.New("PhoneBox fleet publisher is required")
	}
	summary, err := source.FleetSummary(generatedAt.UTC(), relay.DefaultFleetFreshnessPolicy())
	if err != nil {
		return fmt.Errorf("derive Relay fleet summary: %w", err)
	}
	if err := publisher.PushFleet(ctx, summary); err != nil {
		return fmt.Errorf("publish Relay fleet summary to local PhoneBox: %w", err)
	}
	return nil
}

// runRelayPhoneBoxPublisher publishes immediately, then refreshes on a bounded
// interval so online/stale/offline transitions reach PhoneBox even when no
// Node sends another batch. Pushes use the adapter's fixed key and 90s TTL.
func runRelayPhoneBoxPublisher(
	ctx context.Context,
	source relayFleetSummarySource,
	publisher relayFleetSummaryPublisher,
	interval time.Duration,
	stderr io.Writer,
) error {
	if ctx == nil {
		return errors.New("PhoneBox fleet publisher context is required")
	}
	if source == nil || publisher == nil {
		return errors.New("Relay state and PhoneBox publisher are required")
	}
	if interval < MinRelayPhoneBoxPublishInterval || interval > MaxRelayPhoneBoxPublishInterval {
		return fmt.Errorf(
			"PhoneBox fleet publish interval must be between %s and %s",
			MinRelayPhoneBoxPublishInterval,
			MaxRelayPhoneBoxPublishInterval,
		)
	}

	publish := func() {
		if ctx.Err() != nil {
			return
		}
		publishContext, cancel := context.WithTimeout(ctx, RelayPhoneBoxPublishTimeout)
		defer cancel()
		err := publishRelayFleetSnapshot(publishContext, source, publisher, time.Now().UTC())
		if err != nil && ctx.Err() == nil && stderr != nil {
			_, _ = fmt.Fprintf(stderr, "PhoneBox fleet publication failed: %v\n", err)
		}
	}

	publish()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			publish()
		}
	}
}
