package agent

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"gooddy-acp/internal/acp"
	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/compaction"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/prompts"
)

type fakeDriver struct {
	prompts     []string
	attachments [][]aimode.Attachment
	answers     []string
	answer      string
	onChunk     []string
	waitCtx     bool
	closed      bool
	closeMu     sync.Mutex
	blocked     chan struct{}
	finished    chan struct{}
	promptErr   error
	submitFails int
	resets      int
	url         string
}

func (d *fakeDriver) Prompt(ctx context.Context, prompt string, attachments []aimode.Attachment, onChunk func(string)) (aimode.Result, error) {
	d.prompts = append(d.prompts, prompt)
	d.attachments = append(d.attachments, attachments)
	if d.waitCtx {
		<-ctx.Done()
		return aimode.Result{}, ctx.Err()
	}
	if d.promptErr != nil {
		return aimode.Result{}, d.promptErr
	}
	if d.submitFails > 0 {
		d.submitFails--
		return aimode.Result{}, errors.New("Google did not accept the programmatic submission: " +
			"the composer kept the query and its Send button stayed disabled (send button present). " +
			"Inspect the shared tab before retrying")
	}
	for _, chunk := range d.onChunk {
		onChunk(chunk)
	}
	answer := d.answer
	if len(d.answers) > 0 {
		answer = d.answers[0]
		d.answers = d.answers[1:]
	}
	if d.finished != nil {
		close(d.finished)
	}
	return aimode.Result{Answer: answer, Strategy: "primary", Complete: true, URL: d.url}, nil
}

func (d *fakeDriver) Close() error {
	d.closeMu.Lock()
	defer d.closeMu.Unlock()
	d.closed = true
	return nil
}

func (d *fakeDriver) Reset() error {
	d.resets++
	return nil
}

type fakeFactory struct {
	mu      sync.Mutex
	drivers []*fakeDriver
	created int
	driver  *fakeDriver
	err     error
}

func (f *fakeFactory) New(ctx context.Context) (Driver, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	f.created++
	driver := f.driver
	if driver == nil {
		driver = &fakeDriver{answer: "OK"}
	}
	f.drivers = append(f.drivers, driver)
	return driver, nil
}

type capture struct {
	peer   *acp.Peer
	buffer *bytes.Buffer
}

func newCapture(t *testing.T) *capture {
	t.Helper()
	buffer := &bytes.Buffer{}
	peer := acp.NewPeer(strings.NewReader(""), buffer, acp.Handler{})
	return &capture{peer: peer, buffer: buffer}
}

func (c *capture) notifications(t *testing.T) []map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(c.buffer.String()), "\n")
	result := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		decoded, err := jsonx.Parse([]byte(line))
		if err != nil {
			t.Fatalf("notification is not JSON: %v", err)
		}
		object, err := jsonx.Object(decoded)
		if err != nil {
			t.Fatalf("notification is not an object: %v", err)
		}
		result = append(result, object)
	}
	return result
}

func newAgent(t *testing.T, factory DriverFactory) (*Agent, *capture) {
	t.Helper()
	agent := New(Config{Home: t.TempDir(), Version: "test", MaxPromptChars: 8192, CompactEnabled: true, IdleClose: time.Minute}, factory)
	capture := newCapture(t)
	agent.SetPeer(capture.peer)
	return agent, capture
}

func newSession(t *testing.T, agent *Agent) string {
	t.Helper()
	return newSessionAt(t, agent, t.TempDir())
}

func newSessionAt(t *testing.T, agent *Agent, cwd string) string {
	t.Helper()
	response, err := agent.Request(context.Background(), "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	sessionID := jsonx.String(jsonx.Field(response, "sessionId"))
	if !strings.HasPrefix(sessionID, "gooddy_") {
		t.Fatalf("session id = %q", sessionID)
	}
	return sessionID
}

func TestInitializeAdvertisesTheProvider(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	response, err := agent.Request(context.Background(), "initialize", map[string]any{"protocolVersion": 1})
	if err != nil {
		t.Fatal(err)
	}
	info, _ := jsonx.Object(jsonx.Field(response, "agentInfo"))
	if jsonx.String(info["name"]) != "gooddy-acp" {
		t.Fatalf("agentInfo = %v", info)
	}
	capabilities, _ := jsonx.Object(jsonx.Field(response, "agentCapabilities"))
	prompt, _ := jsonx.Object(capabilities["promptCapabilities"])
	if !jsonx.Bool(prompt["image"]) || jsonx.Bool(prompt["audio"]) {
		t.Fatalf("promptCapabilities = %v", capabilities["promptCapabilities"])
	}
	if capabilities["loadSession"] != true {
		t.Fatalf("loadSession = %v", capabilities["loadSession"])
	}
}

func TestSessionNewMatchesTheNodeShape(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	response, err := agent.Request(context.Background(), "session/new", map[string]any{"cwd": "C:/work"})
	if err != nil {
		t.Fatal(err)
	}
	modes, _ := jsonx.Object(jsonx.Field(response, "modes"))
	if jsonx.String(modes["currentModeId"]) != "agent" {
		t.Fatalf("currentModeId = %v", modes["currentModeId"])
	}
	available, err := jsonx.Object(modes["availableModes"].([]any)[0])
	if err != nil || jsonx.String(available["id"]) != "agent" {
		t.Fatalf("availableModes = %v", modes["availableModes"])
	}
	options, ok := jsonx.Field(response, "configOptions").([]any)
	if !ok || len(options) != 2 {
		t.Fatalf("configOptions = %v", response)
	}
}

func TestAvailableCommandsNotificationFollowsSessionNew(t *testing.T) {
	agent, capture := newAgent(t, &fakeFactory{})
	sessionID := newSession(t, agent)
	response, _ := agent.Request(context.Background(), "session/load", map[string]any{"sessionId": sessionID})
	agent.Sent("session/new", map[string]any{}, response)
	notifications := capture.notifications(t)
	if len(notifications) != 1 {
		t.Fatalf("notifications = %v", notifications)
	}
	update, _ := jsonx.Object(jsonx.Field(notifications[0], "params"))
	body, _ := jsonx.Object(update["update"])
	commands := body["availableCommands"].([]any)
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		commandObject, _ := jsonx.Object(command)
		names = append(names, jsonx.String(commandObject["name"]))
	}
	if strings.Join(names, ",") != "sessions,compact,dialogue" {
		t.Fatalf("commands = %v", names)
	}
}

func TestPromptStreamsChunksAndReturnsEndTurn(t *testing.T) {
	driver := &fakeDriver{answer: "OK", onChunk: []string{"O", "K"}}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "Reply with OK"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 1 || !strings.Contains(driver.prompts[0], "Reply with OK") {
		t.Fatalf("prompts = %v", driver.prompts)
	}
	var streamed strings.Builder
	for _, notification := range capture.notifications(t) {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		if jsonx.String(update["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(update["content"])
		streamed.WriteString(jsonx.String(content["text"]))
	}
	if streamed.String() != "OK" {
		t.Fatalf("streamed = %q", streamed.String())
	}
}

func TestTurnContextIsStrippedBeforeSending(t *testing.T) {
	driver := &fakeDriver{answer: "fine"}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	text := "Hello\n<turn_context>secret context</turn_context>\nWorld"
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": text,
	}); err != nil {
		t.Fatal(err)
	}
	prompt := driver.prompts[0]
	if !strings.Contains(prompt, "Hello") || !strings.Contains(prompt, "World") {
		t.Fatalf("prompt = %q", prompt)
	}
	if strings.Contains(prompt, "secret context") {
		t.Fatalf("the turn context leaked into the prompt: %q", prompt)
	}
}

func TestEmptyPromptIsRejected(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	sessionID := newSession(t, agent)
	_, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": sessionID, "prompt": []any{}})
	rpcError, ok := err.(*acp.Error)
	if !ok || rpcError.Code != -32602 {
		t.Fatalf("err = %v", err)
	}
}

func TestLongPromptGoesAsAFile(t *testing.T) {
	driver := &fakeDriver{answer: "Готово."}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	text := strings.TrimSpace(strings.Repeat("строка длинного запроса\n", 600))
	if utf8.RuneCountInString(text) <= 8192 {
		t.Fatalf("the test prompt is only %d characters", utf8.RuneCountInString(text))
	}

	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": text,
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	// The input field carries only the pointer; the whole text travels as a file.
	if driver.prompts[0] != pointerPrompt {
		t.Fatalf("prompt = %q", driver.prompts[0])
	}
	for _, name := range attachmentNames(driver.attachments[0]) {
		if name == "coddy-request.md" {
			break
		}
		if name == "gooddy-request.json" {
			t.Fatalf("the readable request file must come before the technical one: %v", attachmentNames(driver.attachments[0]))
		}
	}
	file := findAttachment(driver.attachments[0], "coddy-request.md")
	if file == nil || string(file.Data) != text {
		t.Fatalf("coddy-request.md does not hold the whole prompt: %v", attachmentNames(driver.attachments[0]))
	}
	// The full text still reaches the session title, the history and the
	// technical request document.
	if !strings.Contains(agent.findSession(sessionID).title, "строка длинного запроса") {
		t.Fatalf("session title = %q", agent.findSession(sessionID).title)
	}
	request := findAttachment(driver.attachments[0], "gooddy-request.json")
	if request == nil || !strings.Contains(string(request.Data), "строка длинного запроса") {
		t.Fatalf("the request document lost the prompt: %v", attachmentNames(driver.attachments[0]))
	}
}

func TestCancelStopsTheRunningPrompt(t *testing.T) {
	driver := &fakeDriver{waitCtx: true}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)

	done := make(chan any, 1)
	go func() {
		result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
			"sessionId": sessionID, "prompt": "wait forever",
		})
		if err != nil {
			done <- err
			return
		}
		done <- result
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		agent.mu.Lock()
		active := agent.sessions[sessionID].active
		agent.mu.Unlock()
		if active {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	agent.Notification(context.Background(), "session/cancel", map[string]any{"sessionId": sessionID})

	select {
	case answer := <-done:
		if jsonx.String(jsonx.Field(answer, "stopReason")) != "cancelled" {
			t.Fatalf("result = %v", answer)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt did not stop after session/cancel")
	}
}

func TestSecondPromptWhileActiveIsRejected(t *testing.T) {
	driver := &fakeDriver{waitCtx: true}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)

	go func() {
		_, _ = agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": sessionID, "prompt": "one"})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		agent.mu.Lock()
		active := agent.sessions[sessionID].active
		agent.mu.Unlock()
		if active {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": sessionID, "prompt": "two"})
	rpcError, ok := err.(*acp.Error)
	if !ok || rpcError.Code != -32603 {
		t.Fatalf("err = %v", err)
	}
	agent.Notification(context.Background(), "session/cancel", map[string]any{"sessionId": sessionID})
}

func TestUnknownSessionUsesTheDocumentedCode(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	_, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": "gooddy_missing", "prompt": "hi"})
	rpcError, ok := err.(*acp.Error)
	if !ok || rpcError.Code != -32002 {
		t.Fatalf("err = %v", err)
	}
	data, _ := jsonx.Object(rpcError.Data)
	if jsonx.String(data["sessionId"]) != "gooddy_missing" {
		t.Fatalf("data = %v", rpcError.Data)
	}
}

func TestSetModeNotifiesAndReturnsNull(t *testing.T) {
	agent, capture := newAgent(t, &fakeFactory{})
	sessionID := newSession(t, agent)
	result, err := agent.Request(context.Background(), "session/set_mode", map[string]any{"sessionId": sessionID, "modeId": "plan"})
	if err != nil {
		t.Fatal(err)
	}
	if result != nil {
		t.Fatalf("set_mode result = %v, want null", result)
	}
	notifications := capture.notifications(t)
	if len(notifications) != 2 {
		t.Fatalf("notifications = %v", notifications)
	}
	kinds := make([]string, 0, 2)
	for _, notification := range notifications {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		kinds = append(kinds, jsonx.String(update["sessionUpdate"]))
	}
	if kinds[0] != "current_mode_update" || kinds[1] != "config_option_update" {
		t.Fatalf("updates = %v", kinds)
	}
}

func TestSetConfigOptionUpdatesTheMode(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	sessionID := newSession(t, agent)
	response, err := agent.Request(context.Background(), "session/set_config_option", map[string]any{
		"sessionId": sessionID, "configId": "mode", "value": "ask",
	})
	if err != nil {
		t.Fatal(err)
	}
	options := jsonx.Field(response, "configOptions").([]any)
	modeOption, _ := jsonx.Object(options[1])
	if jsonx.String(modeOption["currentValue"]) != "ask" {
		t.Fatalf("configOptions = %v", response)
	}
}

func TestUnknownMethodsAndModesFail(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	sessionID := newSession(t, agent)
	if _, err := agent.Request(context.Background(), "session/set_mode", map[string]any{"sessionId": sessionID, "modeId": "other"}); err == nil {
		t.Fatal("unknown mode was accepted")
	}
	_, err := agent.Request(context.Background(), "session/unknown", map[string]any{})
	rpcError, ok := err.(*acp.Error)
	if !ok || rpcError.Code != -32601 {
		t.Fatalf("err = %v", err)
	}
}

func TestCloseSessionClosesTheDriverAndForgetsIt(t *testing.T) {
	driver := &fakeDriver{answer: "OK"}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": sessionID, "prompt": "hi"}); err != nil {
		t.Fatal(err)
	}
	result, err := agent.Request(context.Background(), "session/close", map[string]any{"sessionId": sessionID})
	if err != nil || result == nil {
		t.Fatalf("close = %v, %v", result, err)
	}
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": sessionID, "prompt": "hi"}); err == nil {
		t.Fatal("closed session was still accepted")
	}
	driver.closeMu.Lock()
	defer driver.closeMu.Unlock()
	if !driver.closed {
		t.Fatal("driver was not closed")
	}
}

// A browser that cannot start used to become a JSON-RPC error, which makes
// Coddy drop the whole turn and roll the dialogue back to the user message. The
// reason is streamed as the answer instead and the turn ends normally.
func TestBrowserStartFailureIsStreamedNotFailed(t *testing.T) {
	agent, capture := newAgent(t, &fakeFactory{err: errors.New("Chrome did not open the DevTools port")})
	sessionID := newSession(t, agent)
	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": sessionID, "prompt": "hi"})
	if err != nil {
		t.Fatalf("a browser failure must not fail the request: %v", err)
	}
	if got := jsonx.String(jsonx.Field(result, "stopReason")); got != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn", got)
	}
	var streamed strings.Builder
	for _, notification := range capture.notifications(t) {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		if jsonx.String(update["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(update["content"])
		streamed.WriteString(jsonx.String(content["text"]))
	}
	if !strings.Contains(streamed.String(), "DevTools port") {
		t.Fatalf("the reason was not streamed: %q", streamed.String())
	}
}

func TestLoadReusesAnExistingSession(t *testing.T) {
	agent, _ := newAgent(t, &fakeFactory{})
	sessionID := newSession(t, agent)
	response, err := agent.Request(context.Background(), "session/load", map[string]any{"sessionId": sessionID})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(response, "sessionId")) != sessionID {
		t.Fatalf("loaded id = %v", response)
	}
	agent.mu.Lock()
	count := len(agent.sessions)
	agent.mu.Unlock()
	if count != 1 {
		t.Fatalf("sessions = %d", count)
	}
}

// A failure in the middle of a turn must reach the person as part of the
// answer: a JSON-RPC error would make Coddy drop the turn and roll the dialogue
// back to the user message.
func TestTurnFailureKeepsTheDialogueInsteadOfFailingTheRequest(t *testing.T) {
	driver := &fakeDriver{promptErr: errors.New("chrome did not open the DevTools port 9222")}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "Hello"}},
	})
	if err != nil {
		t.Fatalf("a mid-turn failure must not fail the request: %v", err)
	}
	if got := jsonx.String(jsonx.Field(result, "stopReason")); got != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn", got)
	}
	var streamed strings.Builder
	for _, notification := range capture.notifications(t) {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		if jsonx.String(update["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(update["content"])
		streamed.WriteString(jsonx.String(content["text"]))
	}
	if !strings.Contains(streamed.String(), "did not answer this turn") {
		t.Fatalf("the failure was not streamed: %q", streamed.String())
	}
	if !strings.Contains(streamed.String(), "DevTools port") {
		t.Fatalf("the reason is missing: %q", streamed.String())
	}
}

// Google refusing a question is not a failure: the turn ends normally and the
// chat says why the answer is missing, so the dialogue stays in Coddy.
func TestRefusalIsExplainedInsteadOfFailing(t *testing.T) {
	driver := &fakeDriver{answer: "Не удается дать ответ на этот поисковый запрос. Попробуйте спросить что-нибудь другое."}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "про что он?"}},
	})
	if err != nil {
		t.Fatalf("a refusal must not fail the request: %v", err)
	}
	if got := jsonx.String(jsonx.Field(result, "stopReason")); got != "end_turn" {
		t.Fatalf("stopReason = %q, want end_turn", got)
	}
	var streamed strings.Builder
	for _, notification := range capture.notifications(t) {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		if jsonx.String(update["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(update["content"])
		streamed.WriteString(jsonx.String(content["text"]))
	}
	if !strings.Contains(streamed.String(), "отказался") {
		t.Fatalf("the refusal was not explained: %q", streamed.String())
	}
	if !strings.Contains(streamed.String(), "GOODDY_ASK_CONTEXT") {
		t.Fatalf("the advice is missing: %q", streamed.String())
	}
}

// The prompt, the tool manifest and the session state travel as attachments.
// They must be marked as provider material, or a question about a project file
// is answered from gooddy-tools.json instead of the file itself.
func TestSystemAttachmentsAreMarkedAsProviderMaterial(t *testing.T) {
	driver := &fakeDriver{answer: "OK"}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "Что в файле проекта?"}},
	}); err != nil {
		t.Fatal(err)
	}
	prompt := driver.prompts[0]
	if prompt != "Что в файле проекта?" {
		t.Fatalf("the prompt must carry only the question now: %q", prompt)
	}
	request := findAttachment(driver.attachments[0], "gooddy-request.json")
	if request == nil {
		t.Fatalf("no request document: %v", attachmentNames(driver.attachments[0]))
	}
	document := string(request.Data)
	if !strings.Contains(document, "Массив tools") {
		t.Fatalf("the manifest note is missing from the request: %q", document)
	}
	if !strings.Contains(document, "gooddy-request.json") {
		t.Fatalf("the note does not name the tool manifest: %q", document)
	}
	for _, field := range []string{`"instructions"`, `"context"`, `"tools"`, `"input"`} {
		if !strings.Contains(document, field) {
			t.Fatalf("the request is missing the %s field: %q", field, document)
		}
	}
	if !strings.Contains(document, `"user"`) || !strings.Contains(document, "Что в файле проекта?") {
		t.Fatalf("the question is not the user input: %q", document)
	}
	if !strings.Contains(document, "function") || !strings.Contains(document, `"read"`) {
		t.Fatalf("the tools array does not describe the functions: %q", document)
	}
}

// Compaction keeps the document small: the older turns become a summary, the
// recent ones stay as messages, and the input is always the current question.
func TestRequestDocumentCarriesSummaryAndHistory(t *testing.T) {
	compacted := compaction.Result{
		Summary: "сжатая история прошлых ходов",
		History: []map[string]any{{"user": "раньше", "assistant": "ответ"}},
	}
	document := buildRequestDocument(prompts.Default(), nil, "текущий вопрос", t.TempDir(), false, nil, compacted)
	encoded, err := jsonx.Encode(document)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	text := string(encoded)
	for _, want := range []string{`"summary"`, `"history"`, "сжатая история прошлых ходов", "текущий вопрос"} {
		if !strings.Contains(text, want) {
			t.Fatalf("document = %s", text)
		}
	}
}

// The dialogue link is built by the provider, not asked from Google: the person
// can open the original conversation in a browser.
func TestDialogueLinkIsAppendedToTheAnswer(t *testing.T) {
	driver := &fakeDriver{answer: "OK", url: "https://www.google.com/aimode?q=test"}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "привет"}},
	}); err != nil {
		t.Fatal(err)
	}
	var streamed strings.Builder
	for _, notification := range capture.notifications(t) {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		if jsonx.String(update["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(update["content"])
		streamed.WriteString(jsonx.String(content["text"]))
	}
	if !strings.Contains(streamed.String(), "https://www.google.com/aimode?q=test") {
		t.Fatalf("the dialogue link is missing: %q", streamed.String())
	}
}
