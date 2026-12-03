// Command gooddy is the Go port of the gooddy-acp provider. It starts with the
// layer that changes most often — reading an answer out of a Google AI Mode
// page — so the port can be checked against the same fixture the Node provider
// uses before any transport is written.
package main

import (
	"fmt"
	"os"
	"runtime"

	"gooddy-acp/internal/extract"
)

const version = "0.1.0-go"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Printf("gooddy %s (%s)\n", version, runtime.Version())
	case "extract":
		if len(os.Args) < 3 {
			usage()
			os.Exit(2)
		}
		data, err := os.ReadFile(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gooddy:", err)
			os.Exit(1)
		}
		result := extract.Answer(extract.Parse(string(data)), extract.DefaultSelectors())
		fmt.Printf("strategy: %s\ncomplete: %t\nheading: %s\nanswer: %s\n",
			result.Strategy, result.Complete, result.Heading, result.Answer)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gooddy <version|extract <file.html>>")
}
