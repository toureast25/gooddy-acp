// Command gooddy is the Go port of the gooddy-acp provider. It grows layer by
// layer, each one checked against the same fixture the Node provider uses.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"

	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/chrome"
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
		runExtract(os.Args[2:])
	case "cdp":
		runCDP(os.Args[2:])
	case "chrome":
		if path := chrome.FindExecutable(); path != "" {
			fmt.Println(path)
			return
		}
		fail(fmt.Errorf("no Chrome or Edge found; set GOODDY_CHROME_PATH"))
	default:
		usage()
		os.Exit(2)
	}
}

func runExtract(args []string) {
	if len(args) < 1 {
		usage()
		os.Exit(2)
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fail(err)
	}
	result := extract.Answer(extract.Parse(string(data)), extract.DefaultSelectors())
	fmt.Printf("strategy: %s\ncomplete: %t\nheading: %s\nanswer: %s\n",
		result.Strategy, result.Complete, result.Heading, result.Answer)
}

// runCDP is the end-to-end check of the browser layer: it connects to a running
// Chrome over the hand-written WebSocket client, creates a target, attaches to
// it and evaluates an expression in the page.
func runCDP(args []string) {
	port := 9222
	if len(args) > 0 {
		parsed, err := strconv.Atoi(args[0])
		if err != nil {
			fail(fmt.Errorf("port %q is not a number", args[0]))
		}
		port = parsed
	}
	endpoint, err := chrome.DebuggerURL(port, 5*time.Second)
	if err != nil {
		fail(err)
	}
	client, err := cdp.Dial(endpoint, 10*time.Second)
	if err != nil {
		fail(err)
	}
	defer client.Close()

	var browser struct {
		Product         string `json:"product"`
		ProtocolVersion string `json:"protocolVersion"`
		UserAgent       string `json:"userAgent"`
	}
	if err := client.CallInto("Browser.getVersion", nil, &browser); err != nil {
		fail(err)
	}
	fmt.Printf("browser: %s (protocol %s)\n", browser.Product, browser.ProtocolVersion)

	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := client.CallInto("Target.createTarget", map[string]any{"url": "about:blank"}, &created); err != nil {
		fail(err)
	}
	defer func() {
		_, _ = client.Call("Target.closeTarget", map[string]any{"targetId": created.TargetID})
	}()

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := client.CallInto("Target.attachToTarget", map[string]any{"targetId": created.TargetID, "flatten": true}, &attached); err != nil {
		fail(err)
	}
	fmt.Printf("target: %s (session %s)\n", created.TargetID, attached.SessionID)

	result, err := client.CallSession(attached.SessionID, "Runtime.evaluate", map[string]any{
		"expression":    "6*7",
		"returnByValue": true,
	})
	if err != nil {
		fail(err)
	}
	var evaluation struct {
		Result struct {
			Type  string  `json:"type"`
			Value float64 `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(result, &evaluation); err != nil {
		fail(err)
	}
	fmt.Printf("runtime: 6*7 = %v (%s)\n", evaluation.Result.Value, evaluation.Result.Type)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gooddy:", err)
	os.Exit(1)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gooddy <version|chrome|extract <file.html>|cdp [port]>")
}
