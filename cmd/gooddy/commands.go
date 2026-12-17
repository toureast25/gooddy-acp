package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/chrome"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/ledger"
)

// runDoctor prints one line per check and exits non-zero when something the
// provider needs is missing.
func runDoctor(args []string) {
	failures := 0
	check := func(name string, passed bool, detail string) {
		status := "ok  "
		if !passed {
			status = "FAIL"
			failures++
		}
		fmt.Printf("%s  %-14s %s\n", status, name, detail)
	}

	executable, executableErr := os.Executable()
	check("binary", executableErr == nil, firstNonEmpty(executable, "unknown"))
	check("go", true, runtime.Version())

	chromePath := chrome.FindExecutable()
	check("chrome", chromePath != "", firstNonEmpty(chromePath, "not found; set GOODDY_CHROME_PATH"))

	profile := chrome.LaunchProfile()
	if _, profileErr := os.Stat(profile); profileErr == nil || os.IsNotExist(profileErr) {
		check("profile", true, profile)
	} else {
		check("profile", false, profileErr.Error())
	}

	port := chrome.Port()
	if endpoint, portErr := chrome.DebuggerURL(port, 2*time.Second); portErr != nil {
		fmt.Printf("info  %-14s port %d is free; Chrome starts on demand\n", "devtools", port)
	} else {
		check("devtools", true, fmt.Sprintf("port %d answers %s", port, endpoint))
	}

	configPath := filepath.Join(chrome.Home(), "config.yaml")
	configText, configErr := os.ReadFile(configPath)
	registered := configErr == nil &&
		strings.Contains(string(configText), "name: gooddy") &&
		strings.Contains(string(configText), "type: acp")
	check("coddy config", registered, firstNonEmpty(configPath, "cannot read the Coddy config"))

	name, handshakeErr := acpSelfTest(executable, 20*time.Second)
	if handshakeErr != nil {
		check("acp handshake", false, handshakeErr.Error())
	} else {
		check("acp handshake", name == "gooddy-acp", "agentInfo.name="+name)
	}

	if failures > 0 {
		os.Exit(1)
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// acpSelfTest starts this binary as a provider and asks it to initialize: the
// same handshake Coddy performs when it starts the agent.
func acpSelfTest(executable string, timeout time.Duration) (string, error) {
	if strings.TrimSpace(executable) == "" {
		return "", errors.New("the binary path is unknown")
	}
	command := exec.Command(executable, "acp")
	command.Env = append(os.Environ(), "CODDY_HOME="+chrome.Home())
	stdin, err := command.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return "", err
	}
	command.Stderr = io.Discard
	if err := command.Start(); err != nil {
		return "", err
	}
	defer func() {
		_ = stdin.Close()
		_ = command.Process.Kill()
		_ = command.Wait()
	}()
	request := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}` + "\n"
	if _, err := io.WriteString(stdin, request); err != nil {
		return "", err
	}
	answer := make(chan string, 1)
	go func() {
		reader := bufio.NewReader(stdout)
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				answer <- ""
				return
			}
			if strings.Contains(line, `"id":1`) {
				answer <- line
				return
			}
		}
	}()
	select {
	case line := <-answer:
		if strings.TrimSpace(line) == "" {
			return "", errors.New("the provider closed stdin without answering initialize")
		}
		decoded, parseErr := jsonx.Parse([]byte(line))
		if parseErr != nil {
			return "", parseErr
		}
		envelope, _ := jsonx.Object(decoded)
		result, _ := jsonx.Object(envelope["result"])
		info, _ := jsonx.Object(result["agentInfo"])
		return jsonx.String(info["name"]), nil
	case <-time.After(timeout):
		return "", fmt.Errorf("initialize timed out after %s", timeout)
	}
}

// runRecover prints the ledger entry of the last message and, when the answer
// never reached Coddy, reads it from the dialogue instead of sending again.
func runRecover(args []string) {
	path := ledger.Path(chrome.Home())
	entries, err := ledger.Read(path)
	if err != nil {
		fail(fmt.Errorf("read %s: %w", path, err))
	}
	entry, found := ledger.Last(entries)
	if !found {
		fmt.Println("the ledger is empty: " + path)
		return
	}
	for _, argument := range args {
		if strings.HasPrefix(argument, "--key=") {
			key := strings.TrimPrefix(argument, "--key=")
			selected, exists := ledger.FindByKey(entries, key)
			if !exists {
				fail(fmt.Errorf("no ledger entry with key %s", key))
			}
			entry = selected
		}
	}
	fmt.Printf("key:     %s\nsession: %s\nturn:    %d round: %d\nstatus:  %s\nsent:    %s\nurl:     %s\ntext:    %s\n",
		entry.Key, entry.SessionID, entry.TurnIndex, entry.Round, entry.Status, entry.SentAt, entry.DialogueURL, firstLine(entry.Text))
	if strings.TrimSpace(entry.Answer) != "" {
		fmt.Printf("answer:  %s\n", entry.Answer)
		return
	}
	if strings.TrimSpace(entry.DialogueURL) == "" {
		fmt.Println("answer:  not stored, and the dialogue URL is unknown")
		return
	}
	if !aimode.IsThreadURL(entry.DialogueURL) {
		fail(fmt.Errorf("the ledger URL carries no thread token, so opening it would start a new Google query instead of the dialogue: %s", entry.DialogueURL))
	}
	answer, err := fetchAnswer(entry.DialogueURL)
	if err != nil {
		fail(err)
	}
	fmt.Printf("answer:  %s\n", answer)
	if strings.TrimSpace(answer) == "" {
		return
	}
	entry.Status = "answered"
	entry.Answer = answer
	entry.AnsweredAt = time.Now().UTC().Format(time.RFC3339)
	if err := ledger.Append(path, entry); err != nil {
		fail(err)
	}
	fmt.Println("ledger:  the recovered answer is recorded")
}

func firstLine(value string) string {
	line := strings.TrimSpace(strings.SplitN(value, "\n", 2)[0])
	if len(line) > 120 {
		return line[:120] + "…"
	}
	return line
}

func fetchAnswer(dialogueURL string) (string, error) {
	if !aimode.IsThreadURL(dialogueURL) {
		return "", fmt.Errorf("not a dialogue address: %s", dialogueURL)
	}
	endpoint, _, err := chrome.Ensure(chrome.Port(), 25*time.Second)
	if err != nil {
		return "", err
	}
	client, err := cdp.Dial(endpoint, 10*time.Second)
	if err != nil {
		return "", err
	}
	defer client.Close()
	browser, err := aimode.Attach(client, aimode.DefaultConfig())
	if err != nil {
		return "", err
	}
	defer browser.Close()
	if err := browser.Navigate(dialogueURL); err != nil {
		return "", err
	}
	snapshot, err := browser.Snapshot()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(snapshot.Answer), nil
}

// runRuntime explains why the Go provider has no runtime to install.
func runRuntime(args []string) {
	executable, _ := os.Executable()
	fmt.Printf("binary:  %s\n", executable)
	fmt.Printf("go:      %s\n", runtime.Version())
	fmt.Println("runtime: none needed, this is a single static binary")
	fmt.Println("note:    the portable Node runtime belongs to the Node provider (npm run runtime, bin\\ensure-runtime.cmd)")
}
