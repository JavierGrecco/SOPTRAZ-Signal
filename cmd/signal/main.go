package main

import (
	"context"
	"encoding/json"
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
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/node"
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
	interval := flags.Duration("interval", 30*time.Second, "poll interval; minimum 20s, maximum 1h")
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
	_, _ = fmt.Fprintln(w, "  signal watch-phonebox --device-id <id> [--interval 30s] [--once]")
	_, _ = fmt.Fprintln(w, "  signal publish-fleet --device-id <id> --pc-check-report <file|-> [--port 8765]")
	_, _ = fmt.Fprintln(w, "  signal help")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "watch-phonebox reads the supported local PhoneBox Agent over loopback and")
	_, _ = fmt.Fprintln(w, "writes one JSON-array frame per successful poll. It never executes SOPTRAZ.")
	_, _ = fmt.Fprintln(w, "import-pc-check reads an explicitly supplied diagnostic report and emits only")
	_, _ = fmt.Fprintln(w, "allow-listed, privacy-filtered observations.")
	_, _ = fmt.Fprintln(w, "publish-fleet imports an explicit SOPTRAZ report, collects local PhoneBox state,")
	_, _ = fmt.Fprintln(w, "and publishes one bounded summary to the local PhoneBox Agent.")
}
