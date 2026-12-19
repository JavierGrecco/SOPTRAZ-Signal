package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

const (
	MinPollInterval = 20 * time.Second
	MaxPollInterval = 1 * time.Hour
)

var ErrFrameWrite = errors.New("write node observation frame")

type Collector interface {
	Collect(context.Context) ([]model.Observation, error)
}

type FrameSender interface {
	Send(context.Context, []model.Observation) error
}

type Runner struct {
	Source      Collector
	Store       *Store
	Sender      FrameSender
	Interval    time.Duration
	Output      io.Writer
	ErrorOutput io.Writer
}

// Run polls once immediately and then at a fixed interval. Polls are
// sequential, so a slow source can never create overlapping requests. Each
// successful poll writes one JSON array containing the current in-memory
// snapshot; each line is therefore one self-contained NDJSON frame.
func (r Runner) Run(ctx context.Context, once bool) error {
	if r.Source == nil {
		return errors.New("Node collector is required")
	}
	if r.Store == nil {
		return errors.New("Node store is required")
	}
	if r.Output == nil {
		return errors.New("Node output writer is required")
	}
	if r.Interval < MinPollInterval || r.Interval > MaxPollInterval {
		return fmt.Errorf("poll interval must be between %s and %s", MinPollInterval, MaxPollInterval)
	}
	errorOutput := r.ErrorOutput
	if errorOutput == nil {
		errorOutput = io.Discard
	}

	ticker := time.NewTicker(r.Interval)
	defer ticker.Stop()

	for {
		err := r.poll(ctx)
		if err != nil {
			if once || errors.Is(err, ErrFrameWrite) {
				return err
			}
			_, _ = fmt.Fprintf(errorOutput, "Signal Node poll failed: %v\n", err)
		} else if once {
			return nil
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (r Runner) poll(ctx context.Context) error {
	observations, err := r.Source.Collect(ctx)
	if err != nil {
		return fmt.Errorf("collect observations: %w", err)
	}
	if err := r.Store.Apply(observations); err != nil {
		return fmt.Errorf("update local state: %w", err)
	}
	snapshot := r.Store.Snapshot()
	if err := json.NewEncoder(r.Output).Encode(snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrFrameWrite, err)
	}
	if r.Sender != nil {
		if err := r.Sender.Send(ctx, snapshot); err != nil {
			return fmt.Errorf("send observations to Relay: %w", err)
		}
	}
	return nil
}
