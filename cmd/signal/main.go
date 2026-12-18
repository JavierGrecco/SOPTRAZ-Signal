package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	signals "os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/phonebox"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/correlation"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/node"
)

const (
	version = "0.1.0-dev"
	maxCorrelationInputBytes = 1024 * 1024
	maxCorrelationObservations = 256
	maxCorrelationInputFiles = 16
)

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
	case "correlate":
		return runCorrelate(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command: %s\n", args[0])
		printUsage(stderr)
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
	interval := flags.Duration("interval", 10*time.Second, "poll interval; minimum 5s, maximum 1h")
	once := flags.Bool("once", false, "collect one frame and exit")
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

	ctx, stop := signals.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	runner := node.Runner{
		Source:      collector,
		Store:       node.NewStore(),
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

func runCorrelate(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("correlate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	nowText := flags.String("now", "", "evaluation timestamp in RFC3339 (optional; defaults to current time)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() < 1 || flags.NArg() > maxCorrelationInputFiles {
		_, _ = fmt.Fprintf(stderr, "usage: signal correlate [--now RFC3339] <observations.json|-> [additional-observations.json ...] (1-%d files)\n", maxCorrelationInputFiles)
		return 2
	}

	var now time.Time
	if strings.TrimSpace(*nowText) != "" {
		parsed, err := time.Parse(time.RFC3339Nano, *nowText)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "invalid --now timestamp: %v\n", err)
			return 2
		}
		now = parsed
	}

	observations := make([]model.Observation, 0)
	seenIDs := make(map[string]struct{})
	seenStdin := false
	for _, path := range flags.Args() {
		if path == "-" {
			if seenStdin {
				_, _ = fmt.Fprintln(stderr, "stdin may be specified only once")
				return 2
			}
			seenStdin = true
		}
		input, closeInput, err := openInput(path)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "open observation batch %q: %v\n", path, err)
			return 1
		}
		batch, decodeErr := decodeObservationBatch(input)
		if closeInput != nil {
			if closeErr := closeInput(); decodeErr == nil && closeErr != nil {
				decodeErr = closeErr
			}
		}
		if decodeErr != nil {
			_, _ = fmt.Fprintf(stderr, "invalid observation batch %q: %v\n", path, decodeErr)
			return 1
		}
		if len(observations)+len(batch) > maxCorrelationObservations {
			_, _ = fmt.Fprintf(stderr, "combined observation batches exceed %d observations\n", maxCorrelationObservations)
			return 1
		}
		for _, observation := range batch {
			if _, exists := seenIDs[observation.ID]; exists {
				_, _ = fmt.Fprintf(stderr, "duplicate observation ID across inputs: %q\n", observation.ID)
				return 1
			}
			seenIDs[observation.ID] = struct{}{}
			observations = append(observations, observation)
		}
	}

	config := correlation.Config{}
	if !now.IsZero() {
		config.Now = func() time.Time { return now }
	}
	findings, err := correlation.NewEngine(config).Evaluate(observations)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "correlate observations: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(findings); err != nil {
		_, _ = fmt.Fprintf(stderr, "write findings: %v\n", err)
		return 1
	}
	return 0
}

func decodeObservationBatch(r io.Reader) ([]model.Observation, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxCorrelationInputBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read observations: %w", err)
	}
	if len(data) > maxCorrelationInputBytes {
		return nil, fmt.Errorf("input exceeds %d bytes", maxCorrelationInputBytes)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var observations []model.Observation
	if err := decoder.Decode(&observations); err != nil {
		return nil, fmt.Errorf("decode JSON array: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("multiple JSON values are not allowed")
		}
		return nil, fmt.Errorf("trailing data: %w", err)
	}
	if len(observations) == 0 || len(observations) > maxCorrelationObservations {
		return nil, fmt.Errorf("observation array must contain between 1 and %d items", maxCorrelationObservations)
	}
	seen := make(map[string]struct{}, len(observations))
	for index, observation := range observations {
		if err := observation.Validate(); err != nil {
			return nil, fmt.Errorf("observation %d is invalid: %w", index, err)
		}
		if _, exists := seen[observation.ID]; exists {
			return nil, fmt.Errorf("duplicate observation ID %q", observation.ID)
		}
		seen[observation.ID] = struct{}{}
	}
	return observations, nil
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
	_, _ = fmt.Fprintln(w, "  signal watch-phonebox --device-id <id> [--interval 10s] [--once]")
	_, _ = fmt.Fprintln(w, "  signal correlate [--now RFC3339] <observations.json|-> [additional-observations.json ...]")
	_, _ = fmt.Fprintln(w, "  signal help")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "watch-phonebox reads the supported local PhoneBox Agent over loopback and")
	_, _ = fmt.Fprintln(w, "writes one JSON-array frame per successful poll. It never executes SOPTRAZ.")
	_, _ = fmt.Fprintln(w, "correlate applies conservative, deterministic rules to validated observations.")
	_, _ = fmt.Fprintln(w, "import-pc-check reads an explicitly supplied diagnostic report and emits only")
	_, _ = fmt.Fprintln(w, "allow-listed, privacy-filtered observations.")
}
