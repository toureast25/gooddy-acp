// The summarizer runs next to the ACP server: Coddy's "Сжать сейчас" asks it for
// a summary with Coddy's own compaction instruction, and Google AI Mode writes
// it. The same endpoint can be started alone for a Coddy window whose agent
// process is not running yet.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gooddy-acp/internal/agent"
	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/chrome"
	"gooddy-acp/internal/summarizer"
)

// startSummarizer brings the endpoint up. A port held by another gooddy process
// is not an error: that process answers Coddy, so this one only records it.
func startSummarizer(factory agent.DriverFactory) (*summarizer.Server, *summarizer.Summarizer) {
	config := summarizer.DefaultConfig()
	config.Home = chrome.Home()
	instance := summarizer.New(config, factory)
	endpoint := summarizer.NewServer(instance)
	home := chrome.Home()
	if err := endpoint.Start(); err != nil {
		if healthy, _ := summarizer.Probe(config.Port, 2*time.Second); healthy {
			fmt.Fprintln(os.Stderr, "gooddy: summarizer is already served on port", config.Port)
			recordSummarizerState(home, summarizer.State{
				OK: true, Port: config.Port, PID: os.Getpid(),
				StartedAt: time.Now().UTC().Format(time.RFC3339),
				Reason:    "served by another gooddy process",
			})
			_ = instance.Close()
			return nil, nil
		}
		fmt.Fprintln(os.Stderr, "gooddy: summarizer is not listening:", err)
		recordSummarizerState(home, summarizer.State{
			OK: false, Port: config.Port, PID: os.Getpid(),
			StartedAt: time.Now().UTC().Format(time.RFC3339),
			Reason:    err.Error(),
		})
		_ = instance.Close()
		return nil, nil
	}
	fmt.Fprintf(os.Stderr, "gooddy: summarizer listens on http://127.0.0.1:%d/v1\n", endpoint.Port())
	recordSummarizerState(home, summarizer.State{
		OK: true, Port: endpoint.Port(), PID: os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	return endpoint, instance
}

func recordSummarizerState(home string, state summarizer.State) {
	if err := summarizer.WriteState(home, state); err != nil {
		fmt.Fprintln(os.Stderr, "gooddy: summarizer state was not saved:", err)
	}
}

// runSummarizer is the standalone endpoint: `gooddy summarizer [--port=N]`.
func runSummarizer(args []string) {
	config := summarizer.DefaultConfig()
	for _, argument := range args {
		value, ok := strings.CutPrefix(argument, "--port=")
		if !ok {
			continue
		}
		port, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || port <= 0 || port > 65535 {
			fmt.Fprintln(os.Stderr, "gooddy: --port must be a number from 1 to 65535")
			os.Exit(2)
		}
		config.Port = port
	}
	config.Log = func(message string) { fmt.Fprintln(os.Stderr, message) }
	config.Home = chrome.Home()
	factory := agent.NewLiveFactory(chrome.Port(), aimode.DefaultConfig())
	instance := summarizer.New(config, factory)
	endpoint := summarizer.NewServer(instance)
	if err := endpoint.Start(); err != nil {
		if healthy, _ := summarizer.Probe(config.Port, 2*time.Second); healthy {
			fmt.Printf("summarizer is already served on http://127.0.0.1:%d/v1\n", config.Port)
			return
		}
		fmt.Fprintln(os.Stderr, "gooddy: summarizer is not listening:", err)
		os.Exit(1)
	}
	recordSummarizerState(chrome.Home(), summarizer.State{
		OK: true, Port: endpoint.Port(), PID: os.Getpid(),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	})
	fmt.Printf("summarizer listens on http://127.0.0.1:%d/v1 (model %s)\n", endpoint.Port(), summarizer.ModelID)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	_ = endpoint.Close()
	_ = instance.Close()
	_ = factory.Close()
}
