package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
)

func runImportSOPTRAZTelemetry(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("import-soptraz-telemetry", flag.ContinueOnError)
	flags.SetOutput(stderr)
	ndjson := flags.Bool("ndjson", false, "read a bounded stream of newline-delimited telemetry snapshots")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 4 {
		_, _ = fmt.Fprintln(stderr, "usage: signal import-soptraz-telemetry [--ndjson] <file|-> <device-id> <platform> <architecture>")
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

	var observations []model.Observation
	if *ndjson {
		observations, err = soptraz.ImportTelemetryNDJSON(input, flags.Arg(1), flags.Arg(2), flags.Arg(3))
	} else {
		observations, err = soptraz.ImportTelemetrySnapshot(input, flags.Arg(1), flags.Arg(2), flags.Arg(3))
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "import SOPTRAZ telemetry: %v\n", err)
		return 1
	}

	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(observations); err != nil {
		_, _ = fmt.Fprintf(stderr, "write SOPTRAZ telemetry observations: %v\n", err)
		return 1
	}
	return 0
}
