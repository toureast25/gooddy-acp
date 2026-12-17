//go:build !windows

// The autostart entry is a Windows Run key; elsewhere the endpoint is started by
// hand with `gooddy summarizer`, and the agent process serves it as well.
package main

import "fmt"

func startSummarizerDetached(executable string) error {
	return fmt.Errorf("detached start is implemented for Windows only; run `gooddy summarizer` in the background")
}

func installSummarizerAutostart(executable string) (string, error) {
	return "", fmt.Errorf("autostart is implemented for Windows only; run `gooddy summarizer` at boot yourself")
}

func removeSummarizerAutostart() error { return nil }
