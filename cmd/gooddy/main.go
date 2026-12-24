// Command gooddy is the Go port of the gooddy-acp provider. It grows layer by
// layer, each one checked against the same fixture the Node provider uses.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"gooddy-acp/internal/acp"
	"gooddy-acp/internal/agent"
	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/chrome"
	"gooddy-acp/internal/coddysetup"
	"gooddy-acp/internal/extract"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/summarizer"
)

const version = "0.1.0-go"

func main() {
	if len(os.Args) < 2 {
		runACP()
		return
	}
	switch os.Args[1] {
	case "version":
		fmt.Printf("gooddy %s (%s)\n", version, runtime.Version())
	case "acp":
		runACP()
	case "extract":
		runExtract(os.Args[2:])
	case "cdp":
		runCDP(os.Args[2:])
	case "ask":
		runAsk(os.Args[2:])
	case "inspect":
		runInspect(os.Args[2:])
	case "setup":
		runSetup(os.Args[2:])
	case "doctor":
		runDoctor(os.Args[2:])
	case "recover":
		runRecover(os.Args[2:])
	case "summarizer":
		runSummarizer(os.Args[2:])
	case "runtime":
		runRuntime(os.Args[2:])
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

// runACP serves the provider over stdin/stdout, the way Coddy starts it. JSON
// and only JSON goes to stdout; diagnostics stay on stderr.
func runACP() {
	browserConfig := aimode.DefaultConfig()
	agentConfig := agent.DefaultConfig()
	// GOODDY_DEBUG sends the wait and upload diagnostics to stderr, the one
	// channel the protocol never reads, and to <coddy-home>/gooddy/debug.log:
	// "answer ready: settled=… unchanged=… chars=…" tells an early finish from a
	// real one, and "upload: …" tells which attachment channel failed.
	if debugLogEnabled() {
		var mu sync.Mutex
		file := debugLogFile()
		if file != nil {
			defer file.Close()
		}
		logf := func(line string) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintln(os.Stderr, "gooddy:", line)
			if file != nil {
				fmt.Fprintf(file, "%s gooddy: %s\n", time.Now().UTC().Format(time.RFC3339), line)
			}
		}
		browserConfig.Log = logf
		agentConfig.Log = logf
	}
	factory := agent.NewLiveFactory(chrome.Port(), browserConfig)
	instance := agent.New(agentConfig, factory)
	endpoint, summaries := startSummarizer(factory)
	peer := acp.NewPeer(os.Stdin, os.Stdout, instance.Handler())
	instance.SetPeer(peer)

	runErr := peer.Run(context.Background())

	// The client is gone; a browser tab must not keep the process alive. Node
	// gives cleanup three seconds for the same reason.
	done := make(chan struct{})
	go func() {
		peer.Close()
		instance.Dispose()
		if endpoint != nil {
			_ = endpoint.Close()
		}
		if summaries != nil {
			_ = summaries.Close()
		}
		_ = factory.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "gooddy:", runErr)
	}
}

// debugLogEnabled reports GOODDY_DEBUG: true unless it is unset or plainly off.
func debugLogEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_DEBUG"))) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// debugLogFile opens the persistent debug log beside the other provider data.
// Coddy does not keep the spawned provider's stderr, so without this file the
// upload stages are lost as soon as the process exits.
func debugLogFile() *os.File {
	path := strings.TrimSpace(os.Getenv("GOODDY_DEBUG_LOG"))
	if path == "" {
		path = filepath.Join(chrome.Home(), "gooddy", "debug.log")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}
	return file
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
	port := chrome.Port()
	if len(args) > 0 {
		parsed, err := strconv.Atoi(args[0])
		if err != nil {
			fail(fmt.Errorf("port %q is not a number", args[0]))
		}
		port = parsed
	}
	endpoint, launched, err := chrome.Ensure(port, 25*time.Second)
	if err != nil {
		fail(err)
	}
	if launched {
		fmt.Fprintf(os.Stderr, "launched Chrome on port %d\n", port)
	}
	client, err := cdp.Dial(endpoint, 10*time.Second)
	if err != nil {
		fail(err)
	}
	defer client.Close()

	version, err := client.Call("Browser.getVersion", nil)
	if err != nil {
		fail(err)
	}
	fmt.Printf("browser: %s (protocol %s)\n",
		jsonx.String(jsonx.Field(version, "product")),
		jsonx.String(jsonx.Field(version, "protocolVersion")))

	created, err := client.Call("Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		fail(err)
	}
	targetID := jsonx.String(jsonx.Field(created, "targetId"))
	defer func() {
		_, _ = client.Call("Target.closeTarget", map[string]any{"targetId": targetID})
	}()

	attached, err := client.Call("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true})
	if err != nil {
		fail(err)
	}
	sessionID := jsonx.String(jsonx.Field(attached, "sessionId"))
	fmt.Printf("target: %s (session %s)\n", targetID, sessionID)

	result, err := client.CallSession(sessionID, "Runtime.evaluate", map[string]any{
		"expression":    "6*7",
		"returnByValue": true,
	})
	if err != nil {
		fail(err)
	}
	evaluation := jsonx.Field(result, "result")
	fmt.Printf("runtime: 6*7 = %v (%s)\n",
		jsonx.Field(evaluation, "value"),
		jsonx.String(jsonx.Field(evaluation, "type")))
}

// runAsk is the end-to-end check of the AI Mode layer: it opens the configured
// page, types the prompt, submits it and prints the answer.
func runAsk(args []string) {
	port := chrome.Port()
	config := aimode.DefaultConfig()
	verbose := false
	prompt := ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-v" || arg == "--verbose":
			verbose = true
		case strings.HasPrefix(arg, "--port="):
			port = parsePort(strings.TrimPrefix(arg, "--port="))
		case arg == "--port":
			index++
			if index >= len(args) {
				fail(fmt.Errorf("--port needs a value"))
			}
			port = parsePort(args[index])
		case strings.HasPrefix(arg, "--url="):
			config.URL = strings.TrimPrefix(arg, "--url=")
		case arg == "--url":
			index++
			if index >= len(args) {
				fail(fmt.Errorf("--url needs a value"))
			}
			config.URL = args[index]
		case strings.HasPrefix(arg, "--timeout="):
			config.Timeout = parseDuration("--timeout", strings.TrimPrefix(arg, "--timeout="))
		case arg == "--timeout":
			index++
			if index >= len(args) {
				fail(fmt.Errorf("--timeout needs a value"))
			}
			config.Timeout = parseDuration("--timeout", args[index])
		case strings.HasPrefix(arg, "--poll="):
			config.PollInterval = parseDuration("--poll", strings.TrimPrefix(arg, "--poll="))
		case arg == "--":
			prompt = strings.Join(args[index+1:], " ")
			index = len(args)
		default:
			prompt = strings.Join(args[index:], " ")
			index = len(args)
		}
	}
	if strings.TrimSpace(prompt) == "" {
		usage()
		os.Exit(2)
	}

	endpoint, launched, err := chrome.Ensure(port, 25*time.Second)
	if err != nil {
		fail(err)
	}
	client, err := cdp.Dial(endpoint, 10*time.Second)
	if err != nil {
		fail(err)
	}
	defer client.Close()

	browser, err := aimode.Attach(client, config)
	if err != nil {
		fail(err)
	}
	defer browser.Close()
	if verbose {
		if launched {
			fmt.Fprintf(os.Stderr, "launched Chrome on port %d\n", port)
		}
		fmt.Fprintf(os.Stderr, "target: %s (session %s)\n", browser.TargetID(), browser.SessionID())
	}
	if err := browser.Navigate(config.URL); err != nil {
		fail(err)
	}
	if verbose {
		fmt.Fprintf(os.Stderr, "navigated: %s\n", config.URL)
	}

	printed := 0
	result, err := browser.Ask(prompt, func(delta string) {
		fmt.Print(delta)
		printed += len(delta)
	})
	if err != nil {
		fail(err)
	}
	if printed == 0 {
		fmt.Println(result.Answer)
	} else if printed < len(result.Answer) {
		fmt.Println(result.Answer[printed:])
	} else {
		fmt.Println()
	}
	fmt.Fprintf(os.Stderr, "strategy: %s\ncomplete: %t\nurl: %s\n", result.Strategy, result.Complete, result.URL)
}

// runInspect asks one question and reports how the answer is marked up. With
// --save it refreshes the HTML fixture the extraction tests use, which is how a
// Google layout change is met with a selector instead of a guess.
// printLinkCandidates shows what the page offers as an address for this
// dialogue: the address bar first, then every anchor with a thread token, so it
// is visible which one would reopen the conversation.
func printLinkCandidates(browser *aimode.Browser) {
	candidates, err := browser.LinkCandidates()
	if err != nil {
		fmt.Fprintf(os.Stderr, "link candidates: %v\n", err)
		return
	}
	fmt.Printf("candidates: %d\n", len(candidates))
	for index, candidate := range candidates {
		marker := " "
		if candidate.Current {
			marker = "*"
		}
		fmt.Printf("%s%2d %s\n    href: %s\n    text: %s\n    role: %q parent: %q\n",
			marker, index, candidate.Role, candidate.Href, candidate.Text, candidate.Role, candidate.Parent)
	}
	fmt.Printf("link: %s\n", browser.ConversationLink())
}

// printHistory shows what the AI Mode history panel of this profile lists: the
// account keeps the threads, so an entry here is the thread another browser
// signed into the same account can open.
func printHistory(browser *aimode.Browser) {
	opened, triggers, entries, err := browser.HistoryThreads()
	if err != nil {
		fmt.Fprintf(os.Stderr, "history: %v\n", err)
		return
	}
	fmt.Printf("history opened: %t\n", opened)
	for _, trigger := range triggers {
		fmt.Printf("trigger: %s\n", trigger)
	}
	fmt.Printf("history threads: %d\n", len(entries))
	for index, entry := range entries {
		// Only a thread address reopens a dialogue; the history entries
		// themselves are buttons without a URL, so the labels above are the
		// only trace they leave.
		if !entry.Current {
			continue
		}
		fmt.Printf("%2d %s\n    href: %s\n", index, entry.Text, entry.Href)
	}
}

func runInspect(args []string) {
	port := chrome.Port()
	config := aimode.DefaultConfig()
	question := "Reply with exactly one word: OK"
	save := false
	links := false
	history := false
	savePath := filepath.Join("test", "fixtures", "google-aimode.html")
	words := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--save":
			save = true
		case arg == "--links":
			links = true
		case arg == "--history":
			history = true
		case strings.HasPrefix(arg, "--save="):
			save = true
			savePath = strings.TrimPrefix(arg, "--save=")
		case arg == "--question" && index+1 < len(args):
			index++
			question = args[index]
		case strings.HasPrefix(arg, "--question="):
			question = strings.TrimPrefix(arg, "--question=")
		case strings.HasPrefix(arg, "--port="):
			port = parsePort(strings.TrimPrefix(arg, "--port="))
		case strings.HasPrefix(arg, "--url="):
			config.URL = strings.TrimPrefix(arg, "--url=")
		case strings.HasPrefix(arg, "--timeout="):
			config.Timeout = parseDuration("--timeout", strings.TrimPrefix(arg, "--timeout="))
		case strings.HasPrefix(arg, "--poll="):
			config.PollInterval = parseDuration("--poll", strings.TrimPrefix(arg, "--poll="))
		default:
			// A flag may follow the question, so positional words are collected
			// instead of swallowing everything from here on.
			words = append(words, arg)
		}
	}
	if len(words) > 0 {
		question = strings.Join(words, " ")
	}

	endpoint, launched, err := chrome.Ensure(port, 25*time.Second)
	if err != nil {
		fail(err)
	}
	client, err := cdp.Dial(endpoint, 10*time.Second)
	if err != nil {
		fail(err)
	}
	defer client.Close()
	browser, err := aimode.Attach(client, config)
	if err != nil {
		fail(err)
	}
	defer browser.Close()
	if launched {
		fmt.Fprintf(os.Stderr, "launched Chrome on port %d\n", port)
	}
	if err := browser.Navigate(config.URL); err != nil {
		fail(err)
	}

	result, err := browser.Ask(question, nil)
	if err != nil {
		fail(err)
	}
	markup, err := browser.AnswerHTML()
	if err != nil {
		fail(err)
	}
	fmt.Printf("strategy: %s\ncomplete: %t\nurl: %s\nanswer: %s\nmarkup: %d bytes\n",
		result.Strategy, result.Complete, result.URL, strings.TrimSpace(result.Answer), len(markup))
	if links {
		printLinkCandidates(browser)
	}
	if history {
		printHistory(browser)
	}
	printCodeReport(browser)
	printAnswerMarkdown(browser)

	if !save {
		return
	}
	if strings.TrimSpace(markup) == "" {
		fail(fmt.Errorf("the page has no [data-subtree=\"aimc\"] block to save"))
	}
	header := "<!-- Real Google AI Mode markup, captured " + time.Now().UTC().Format(time.RFC3339) +
		" from " + strings.ReplaceAll(result.URL, "-->", "") +
		"\n     Regenerate with: gooddy inspect --save -->\n"
	if err := os.MkdirAll(filepath.Dir(savePath), 0o755); err != nil {
		fail(err)
	}
	if err := os.WriteFile(savePath, []byte(header+markup+"\n"), 0o644); err != nil {
		fail(err)
	}
	fmt.Printf("fixture: %s\n", savePath)
}

// printCodeReport shows every code candidate of the answer with the properties
// that make the serializer skip it, which is how a missing code block in the
// chat is traced to a rule instead of a guess.
func printCodeReport(browser *aimode.Browser) {
	report, err := browser.CodeBlocks()
	if err != nil {
		fmt.Fprintf(os.Stderr, "code blocks: %v\n", err)
		return
	}
	fmt.Printf("code: found=%d parent=%t aimc=%t\n", report.Found, report.Parent, report.Aimc)
	for index, element := range report.Elements {
		fmt.Printf("%2d chain: %s\n    tag=%s role=%q aria-hidden=%q hidden=%q display=%q white-space=%q shadow=%q inParent=%t inAimc=%t inAimfl=%t text=%d\n    sample: %s\n",
			index, element.Chain, element.Tag, element.Role, element.AriaHidden, element.Hidden,
			element.Display, element.WhiteSpace, element.Shadow, element.InParent, element.InAimc,
			element.InAimfl, element.TextLength, element.Sample)
	}
}

// printAnswerMarkdown prints the serialized answer, the exact text the provider
// turns into the chat message.
func printAnswerMarkdown(browser *aimode.Browser) {
	markdown, scriptError, err := browser.AnswerMarkdown()
	if err != nil {
		fmt.Fprintf(os.Stderr, "markdown: %v\n", err)
		return
	}
	if scriptError != "" {
		fmt.Fprintf(os.Stderr, "markdown script error: %s\n", scriptError)
	}
	fmt.Printf("markdown: %d bytes\n---\n%s\n---\n", len(markdown), markdown)
}

func parsePort(value string) int {
	port, err := strconv.Atoi(value)
	if err != nil || port <= 0 || port > 65535 {
		fail(fmt.Errorf("port %q is not valid", value))
	}
	return port
}

func parseDuration(name, value string) time.Duration {
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		fail(fmt.Errorf("%s %q is not a positive duration", name, value))
	}
	return parsed
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gooddy:", err)
	os.Exit(1)
}

// runSetup registers this binary as an ACP provider in Coddy's config.yaml, so
// installing the Go provider needs no Node script.
func runSetup(args []string) {
	options, err := coddysetup.DefaultOptions()
	if err != nil {
		fail(err)
	}
	options.SummarizerPort = summarizer.DefaultConfig().Port
	dryRun := false
	configPath := ""
	for _, argument := range args {
		switch {
		case argument == "--dry-run":
			dryRun = true
		case strings.HasPrefix(argument, "--config="):
			configPath = strings.TrimPrefix(argument, "--config=")
		default:
			fail(fmt.Errorf("unknown setup option %q", argument))
		}
	}
	if configPath == "" {
		configPath = filepath.Join(filepath.FromSlash(options.CoddyHome), "config.yaml")
	}
	if dryRun {
		source, readErr := os.ReadFile(configPath)
		if readErr != nil {
			source = []byte("providers:\n\nmodels:\n")
		}
		result, applyErr := coddysetup.Apply(string(source), options)
		if applyErr != nil {
			fail(applyErr)
		}
		fmt.Println(result.Source)
		return
	}
	result, err := coddysetup.Write(configPath, options)
	if err != nil {
		fail(err)
	}
	fmt.Printf("provider: gooddy (acp) -> %s\n", options.Command)
	fmt.Printf("config:   %s\n", configPath)
	fmt.Printf("changed:  provider=%t model=%t compaction=%t\n", result.ProviderSet, result.ModelSet, result.CompactionSet)
	fmt.Printf("compact:  %s (кнопка «Сжать сейчас» идёт в gooddy summarizer на 127.0.0.1)\n", result.CompactionModel)
	reportSummarizer(options.SummarizerPort)
	fmt.Println("Coddy reloads config.yaml on its own; restart it if the provider does not appear.")
}

// reportSummarizer says whether the endpoint answers right now and how to
// start it. No autostart entry is written: an autorun key or a script launcher
// is what endpoint protection blocks, and the endpoint only has to live while a
// chat is open anyway.
func reportSummarizer(port int) {
	if healthy, _ := summarizer.Probe(port, 2*time.Second); healthy {
		fmt.Printf("summarizer: уже отвечает на 127.0.0.1:%d\n", port)
		return
	}
	fmt.Printf("summarizer: сейчас не запущен. Он поднимается вместе с процессом агента (первое сообщение в чате) или командой `gooddy summarizer` в отдельном окне\n")
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gooddy [acp] | version | chrome | extract <file.html> | cdp [port] | ask [--port=N] [--url=URL] [--timeout=2m] [--poll=500ms] <prompt> | inspect [--save[=path]] [--question=...] | setup [--dry-run] [--config=path] | summarizer [--port=N] | doctor | recover [--key=...] | runtime")
}
