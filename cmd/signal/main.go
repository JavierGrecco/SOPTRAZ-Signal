package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/adapters/soptraz"
	"github.com/JavierGrecco/SOPTRAZ-Signal/internal/model"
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
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command: %s\n", args[0])
		printUsage(stderr)
		return 2
	}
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
	_, _ = fmt.Fprintln(w, `SOPTRAZ Signal

Usage:
  signal version
  signal validate-observation <file|->
  signal import-pc-check <file|-> <device-id>
  signal help

Import reads an explicitly supplied SOPTRAZ pc-check JSON report and emits
allow-listed, privacy-filtered Signal observations. It never executes SOPTRAZ.`)
}
