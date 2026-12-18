package main

import (
	"fmt"
	"io"
	"os"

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
		var input io.Reader
		var file *os.File
		if args[1] == "-" {
			input = os.Stdin
		} else {
			opened, err := os.Open(args[1])
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "open observation: %v\n", err)
				return 1
			}
			file = opened
			defer func() { _ = file.Close() }()
			input = file
		}

		observation, err := model.DecodeObservation(input)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "invalid observation: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "valid observation: %s (%s)\n", observation.ID, observation.Metric.Name)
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

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `SOPTRAZ Signal

Usage:
  signal version
  signal validate-observation <file|->
  signal help

The validator checks one versioned observation envelope. It does not collect telemetry.`)
}
