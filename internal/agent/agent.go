// Package agent implements the ACP sessions Coddy opens against the provider:
// initialize, session/new, session/load, session/prompt with streamed
// agent_message_chunk updates, cancellation, modes and session lifecycle.
// The browser is reached through a small Driver interface so the protocol can
// be tested without launching Chrome.
package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"gooddy-acp/internal/acp"
	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/compaction"
	"gooddy-acp/internal/dialogues"
	"gooddy-acp/internal/extract"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/ledger"
	"gooddy-acp/internal/modes"
	"gooddy-acp/internal/prompts"
	"gooddy-acp/internal/tools"
)

const (
	agentName         = "gooddy-acp"
	agentTitle        = "Google AI Mode through Chrome DevTools"
	modelID           = "google-ai-mode"
	modelName         = "Google AI Mode"
	defaultMode       = "agent"
	promptLimit       = 8192
	defaultIdle       = 5 * time.Minute
	defaultToolRounds = 30
	defaultHeartbeat  = 10 * time.Second
	permissionTimeout = 5 * time.Minute
	maximumToolOutput = 60000
	turnContext       = `(?is)<turn_context>.*?</turn_context>`
	attachmentOnlyPrompt = "Кратко опиши содержимое приложенных файлов и изображений."
	chunkMessage      = "session/update"
)

var turnContextPattern = regexp.MustCompile(turnContext)

// Driver is one attached browser tab driving AI Mode.
type Driver interface {
	Prompt(ctx context.Context, prompt string, attachments []aimode.Attachment, onChunk func(string)) (aimode.Result, error)
	Close() error
}

// DriverFactory opens a tab for a session on first use.
type DriverFactory interface {
	New(ctx context.Context) (Driver, error)
}

// DialogueOpener opens a thread address in a browser window the person can look
// at. Only the factory that owns the gooddy Chrome profile can do it: the
// thread tokens live in that profile, so another browser would start a new
// conversation.
type DialogueOpener interface {
	OpenDialogue(ctx context.Context, threadURL string) (needsSignIn bool, err error)
}

// ThreadResumer is a driver that can reopen a saved Google thread on a fresh
// tab instead of leaving it on the AI Mode home page.
type ThreadResumer interface {
	ResumeThread(threadURL, marker string) (bool, error)
}

// Config holds the ACP-layer settings.
type Config struct {
	Home           string
	Version        string
	MaxPromptChars int
	CompactEnabled bool
	IdleClose      time.Duration
	MaxToolRounds  int
	ToolHeartbeat  time.Duration
	PromptsPath    string
	ModesPath      string
	DialoguesPath  string
	Toolset        string
	HistoryMode    string
	// HandoffNewThread moves a compacted conversation into a new Google dialog.
	// Off by default: the compacted transcript travels as an attachment and the
	// existing thread continues, so the dialogue keeps its history on Google's
	// side instead of starting a bare thread.
	HandoffNewThread bool
	// SupersedeWindow bounds how old the binding a compaction replaces may be.
	SupersedeWindow time.Duration
	Log            func(string)
}

// DefaultConfig mirrors the relevant defaults of src/config.js.
func DefaultConfig() Config {
	home := homeDirectory()
	config := Config{
		Home:           home,
		Version:        "0.1.0",
		MaxPromptChars: promptLimit,
		CompactEnabled: true,
		IdleClose:      defaultIdle,
		MaxToolRounds:  defaultToolRounds,
		ToolHeartbeat:  defaultHeartbeat,
		PromptsPath:    filepath.Join(home, "gooddy", "prompts.json"),
		ModesPath:      filepath.Join(home, "gooddy", "modes.json"),
		Toolset:        "basic",
		HistoryMode:    "attach",
		SupersedeWindow: 30 * time.Minute,
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_SUPERSEDE_WINDOW_MIN"))); err == nil && value > 0 {
		config.SupersedeWindow = time.Duration(value) * time.Minute
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_GOOGLE_PROMPT_MAX_CHARS"))); err == nil && value > 0 {
		config.MaxPromptChars = value
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_IDLE_CLOSE_MS"))); err == nil && value > 0 {
		config.IdleClose = time.Duration(value) * time.Millisecond
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_MAX_TOOL_ROUNDS"))); err == nil && value > 0 {
		config.MaxToolRounds = value
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_TOOL_HEARTBEAT_MS"))); err == nil && value > 0 {
		config.ToolHeartbeat = time.Duration(value) * time.Millisecond
	}
	if value := strings.TrimSpace(os.Getenv("GOODDY_PROMPTS_CONFIG")); value != "" {
		config.PromptsPath = value
	}
	if value := strings.TrimSpace(os.Getenv("GOODDY_MODES_CONFIG")); value != "" {
		config.ModesPath = value
	}
	if strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_TOOLSET"))) == "full" {
		config.Toolset = "full"
	}
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_HISTORY"))); value == "0" || value == "2" || value == "drop" || value == "none" || value == "off" || value == "no" || value == "false" {
		config.HistoryMode = "drop"
	}
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_COMPACT_ENABLED"))); value != "" {
		config.CompactEnabled = !(value == "0" || value == "false" || value == "no" || value == "off")
	}
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_HANDOFF_NEW_THREAD"))); value != "" {
		config.HandoffNewThread = !(value == "0" || value == "false" || value == "no" || value == "off")
	}
	return config
}

func homeDirectory() string {
	if value := strings.TrimSpace(os.Getenv("CODDY_HOME")); value != "" {
		return value
	}
	if directory, err := os.UserHomeDir(); err == nil {
		// The Coddy home is <profile>/.coddy: the process Coddy spawns inherits
		// CODDY_HOME, and without it the provider resolves the default itself
		// instead of relying on an absolute path written into config.yaml.
		return filepath.Join(directory, ".coddy")
	}
	return "."
}

type session struct {
	id           string
	cwd          string
	title        string
	mode         string
	systemPrompt string

	mu             sync.Mutex
	active         bool
	cancel         context.CancelFunc
	driver         Driver
	idle           *time.Timer
	closed         bool
	history        []map[string]any
	grants         map[string]bool
	modeTools      []string
	modeMCP        modes.MCP
	appliedContext map[string]string
	threadURL      string
	// linkedURL is the thread address already shown in this chat: the link
	// carries every token of the dialogue and runs to two kilobytes, so it goes
	// out once per thread instead of after every message.
	linkedURL    string
	pendingResume string
	resumeMarker   string
	// chatStart is the first user message of the Coddy chat. It travels across
	// a compaction handoff, where the ACP session and the turn change while the
	// chat stays the same.
	chatStart string
	// handoffFirst is set when the turn arrived as a compacted transcript: its
	// first message names the thread that compaction replaces.
	handoffFirst string
}

// Agent is the ACP request handler.
type Agent struct {
	config  Config
	factory DriverFactory

	mu       sync.Mutex
	sessions map[string]*session
	peer     *acp.Peer
	client   any

	disposed bool
}

// New creates an agent. factory may be nil when the caller only exercises
// protocol methods that never reach the browser.
func New(config Config, factory DriverFactory) *Agent {
	if config.MaxPromptChars <= 0 {
		config.MaxPromptChars = promptLimit
	}
	if config.IdleClose <= 0 {
		config.IdleClose = defaultIdle
	}
	if config.Home == "" {
		config.Home = homeDirectory()
	}
	if config.DialoguesPath == "" {
		config.DialoguesPath = dialogues.Path(config.Home)
	}
	if config.MaxToolRounds <= 0 {
		config.MaxToolRounds = defaultToolRounds
	}
	if config.ToolHeartbeat <= 0 {
		config.ToolHeartbeat = defaultHeartbeat
	}
	if config.Toolset == "" {
		config.Toolset = "basic"
	}
	if config.HistoryMode == "" {
		config.HistoryMode = "attach"
	}
	if config.PromptsPath == "" {
		config.PromptsPath = filepath.Join(config.Home, "gooddy", "prompts.json")
	}
	if config.ModesPath == "" {
		config.ModesPath = filepath.Join(config.Home, "gooddy", "modes.json")
	}
	if config.Log == nil {
		config.Log = func(string) {}
	}
	return &Agent{config: config, factory: factory, sessions: make(map[string]*session)}
}

// SetPeer connects the agent to the transport it should notify through.
func (a *Agent) SetPeer(peer *acp.Peer) { a.peer = peer }

// Handler exposes the protocol callbacks for acp.NewPeer.
func (a *Agent) Handler() acp.Handler {
	return acp.Handler{
		Request:      a.Request,
		Notification: a.Notification,
		Sent:         a.Sent,
	}
}

// Request handles one ACP client request.
func (a *Agent) Request(ctx context.Context, method string, params any) (any, error) {
	switch method {
	case "initialize":
		a.mu.Lock()
		a.client = jsonx.Field(params, "clientCapabilities")
		a.mu.Unlock()
		return map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession":         true,
				"sessionCapabilities": map[string]any{"close": map[string]any{}},
				"promptCapabilities":  map[string]any{"image": true, "audio": false, "embeddedContext": true},
				// No mcpCapabilities: the provider answers with its own toolset
				// (read, write, grep, run_command) and never calls an MCP tool.
				// Declaring MCP made Coddy put every MCP tool definition into the
				// context — 9 thousand tokens on a simple question, for tools the
				// provider then refused as unavailable.
			},
			"agentInfo": map[string]any{
				"name":    agentName,
				"title":   agentTitle,
				"version": a.config.Version,
			},
			"authMethods": []any{},
		}, nil

	case "authenticate":
		return map[string]any{}, nil

	case "session/new":
		s := a.newSession("", params)
		return a.sessionResponse(s), nil

	case "session/load":
		id := strings.TrimSpace(jsonx.String(jsonx.Field(params, "sessionId")))
		s := a.findSession(id)
		if s == nil {
			s = a.newSession(id, params)
		}
		return a.sessionResponse(s), nil

	case "session/prompt":
		s, err := a.requireSession(params)
		if err != nil {
			return nil, err
		}
		return a.runPrompt(ctx, s, jsonx.Field(params, "prompt"))

	case "session/cancel":
		a.cancelSession(jsonx.String(jsonx.Field(params, "sessionId")))
		return nil, nil

	case "session/close":
		id := jsonx.String(jsonx.Field(params, "sessionId"))
		a.closeSession(id)
		return map[string]any{}, nil

	case "session/set_mode":
		s, err := a.requireSession(params)
		if err != nil {
			return nil, err
		}
		mode := jsonx.String(jsonx.Field(params, "modeId"))
		if !validMode(mode) {
			return nil, acp.Errorf(-32602, "Unknown mode: %s", mode)
		}
		s.mu.Lock()
		s.mode = mode
		s.mu.Unlock()
		a.update(s.id, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": mode})
		a.update(s.id, map[string]any{"sessionUpdate": "config_option_update", "configOptions": a.configOptions(s)})
		return nil, nil

	case "session/set_model":
		if _, err := a.requireSession(params); err != nil {
			return nil, err
		}
		if id := jsonx.String(jsonx.Field(params, "modelId")); id != modelID {
			return nil, acp.Errorf(-32602, "Unknown model: %s", id)
		}
		return map[string]any{}, nil

	case "session/set_config_option":
		s, err := a.requireSession(params)
		if err != nil {
			return nil, err
		}
		return a.setConfigOption(s, params)

	default:
		return nil, acp.Errorf(-32601, "Method not found: %s", method)
	}
}

func (a *Agent) setConfigOption(s *session, params any) (any, error) {
	configID := jsonx.String(jsonx.Field(params, "configId"))
	value := jsonx.String(jsonx.Field(params, "value"))
	switch configID {
	case "mode":
		if !validMode(value) {
			return nil, acp.Errorf(-32602, "Unknown mode: %s", value)
		}
		s.mu.Lock()
		s.mode = value
		s.mu.Unlock()
	case "model":
		if value != modelID {
			return nil, acp.Errorf(-32602, "Unknown model: %s", value)
		}
	default:
		return nil, acp.Errorf(-32601, "Unsupported config option: %s", configID)
	}
	options := a.configOptions(s)
	a.update(s.id, map[string]any{"sessionUpdate": "config_option_update", "configOptions": options})
	return map[string]any{"configOptions": options}, nil
}

// Notification handles client notifications; cancellation may arrive either as
// a request or a notification.
func (a *Agent) Notification(ctx context.Context, method string, params any) {
	if method == "session/cancel" {
		a.cancelSession(jsonx.String(jsonx.Field(params, "sessionId")))
	}
}

// Sent announces commands once session/new has been answered, preserving the
// Node ordering (response first, notification second).
func (a *Agent) Sent(method string, params any, result any) {
	if method != "session/new" {
		return
	}
	id := jsonx.String(jsonx.Field(result, "sessionId"))
	if id == "" || a.findSession(id) == nil {
		return
	}
	a.update(id, map[string]any{
		"sessionUpdate":     "available_commands_update",
		"availableCommands": a.availableCommands(),
	})
}

func (a *Agent) availableCommands() []any {
	commands := []any{map[string]any{
		"name":        "sessions",
		"description": "List saved Coddy-to-Google dialogue bindings",
	}}
	if a.config.CompactEnabled {
		commands = append(commands, map[string]any{
			"name":        "compact",
			"description": "Summarize the current dialogue with Coddy's instruction and continue in a new Google AI Mode dialogue",
		})
	}
	commands = append(commands, map[string]any{
		"name":        "dialogue",
		"description": "Open the current Google AI Mode dialogue in a visible window of the gooddy Chrome profile",
	})
	return commands
}

func (a *Agent) configOptions(s *session) []any {
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()
	return []any{
		map[string]any{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": modelID,
			"options":      []any{map[string]any{"value": modelID, "name": modelName}},
		},
		map[string]any{
			"id": "mode", "name": "Session mode", "category": "mode", "type": "select",
			"currentValue": mode,
			"options": []any{
				map[string]any{"value": "agent", "name": "Agent"},
				map[string]any{"value": "plan", "name": "Plan"},
				map[string]any{"value": "ask", "name": "Ask"},
			},
		},
	}
}

func (a *Agent) modes(s *session) map[string]any {
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()
	return map[string]any{
		"currentModeId": mode,
		"availableModes": []any{
			map[string]any{"id": "agent", "name": "Agent", "description": "AI Mode with approved MCP tools"},
			map[string]any{"id": "plan", "name": "Plan", "description": "AI Mode without tool execution"},
			map[string]any{"id": "ask", "name": "Ask", "description": "AI Mode without tool execution"},
		},
	}
}

func (a *Agent) sessionResponse(s *session) map[string]any {
	return map[string]any{
		"sessionId": s.id,
		"models": map[string]any{
			"currentModelId":  modelID,
			"availableModels": []any{map[string]any{"modelId": modelID, "name": modelName}},
		},
		"configOptions": a.configOptions(s),
		"modes":         a.modes(s),
	}
}

func validMode(mode string) bool {
	return mode == "agent" || mode == "plan" || mode == "ask"
}

func newSessionID() string {
	buffer := make([]byte, 12)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("gooddy_%d", time.Now().UnixNano())
	}
	return "gooddy_" + hex.EncodeToString(buffer)
}

func (a *Agent) newSession(id string, params any) *session {
	if id == "" {
		id = newSessionID()
	}
	cwd := jsonx.String(jsonx.Field(params, "cwd"))
	if strings.TrimSpace(cwd) == "" {
		// stdout carries the ACP protocol, so the note goes to stderr: it says
		// whether the client sent a workspace at all, which is the first thing
		// to check when the model names the wrong folder.
		fmt.Fprintln(os.Stderr, "gooddy: session/new carried no cwd, falling back to", workspaceFolder(""))
	}
	s := &session{
		id:             id,
		cwd:            workspaceFolder(cwd),
		mode:           defaultMode,
		systemPrompt:   systemPromptOf(params),
		grants:         make(map[string]bool),
		appliedContext: make(map[string]string),
	}
	// A saved binding is the whole point of surviving a restart: the next prompt
	// reopens that Google thread instead of starting a new one.
	if entry, ok := dialogues.Load(a.config.DialoguesPath, id); ok {
		s.threadURL = entry.URL
		s.pendingResume = entry.URL
		s.resumeMarker = entry.Title
	}
	a.mu.Lock()
	a.sessions[id] = s
	a.mu.Unlock()
	return s
}

func (a *Agent) findSession(id string) *session {
	if id == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

func (a *Agent) requireSession(params any) (*session, error) {
	id := jsonx.String(jsonx.Field(params, "sessionId"))
	if s := a.findSession(id); s != nil {
		return s, nil
	}
	return nil, &acp.Error{Code: -32002, Message: "Unknown session", Data: map[string]any{"sessionId": id}}
}

// runPrompt is one Coddy turn: it builds the tool manifest, runs the AI Mode
// rounds, executes requested tools and reports their progress over ACP.
// turnFailureText is what the person sees when the browser or Google fails in
// the middle of a turn. It is streamed like an answer, so it stays in the
// session history and the dialogue is not rolled back.
func turnFailureText(err error) string {
	return "Google AI Mode did not answer this turn: " + err.Error()
}

// SubmissionFailed reports that Google never took the prompt: the composer kept
// the query instead of starting a turn. Only a fresh page clears that state, so
// this is the one failure the caller retries in a new tab.
func SubmissionFailed(err error) bool {
	return err != nil && strings.Contains(err.Error(), "did not accept the programmatic submission")
}

// promptWithFreshPage sends one prompt and, when Google did not accept it,
// repeats it once on a fresh AI Mode page. The files go with the repeat: the
// composer state that swallowed the first attempt is cleared by the reload,
// while the attachments are the payload this prompt cannot work without.
func promptWithFreshPage(ctx context.Context, driver Driver, prompt string, attachments []aimode.Attachment) (aimode.Result, error) {
	answer, err := driver.Prompt(ctx, prompt, attachments, nil)
	if err == nil || !SubmissionFailed(err) || ctx.Err() != nil {
		return answer, err
	}
	if resetter, ok := driver.(interface{ Reset() error }); ok {
		_ = resetter.Reset()
	}
	return driver.Prompt(ctx, prompt, attachments, nil)
}

// refusalText explains a refusal instead of leaving an empty answer. When part
// of the answer was already streamed, it says so: the flow really was cut.
func refusalText(phrase string, interrupted bool) string {
	head := "Google AI Mode отказался отвечать на этот вопрос."
	if interrupted {
		head = "Google AI Mode начал отвечать и прервал ответ, отказавшись продолжать этот вопрос."
	}
	return head + "\n\nОтвет Google: «" + phrase + "»\n\n" +
		"Что помогает: задать вопрос целиком, с предметом разговора и форматом ответа " +
		"(контекст → роль и цель → ограничения → формат). Например, вместо «про что он?» — " +
		"«О чём этот файл инструкции? Перечисли три главных пункта списком».\n" +
		"Автоматический контекст к каждому вопросу включается GOODDY_ASK_CONTEXT=1 (по умолчанию включён)."
}

// workspaceFolder is where the session's tools run. The ACP client sends it in
// session/new; the process directory is only a fallback for a client that does
// not send one. The path stays as the person would type it: absolute and clean,
// with the native separators of this machine.
func workspaceFolder(cwd string) string {
	value := strings.TrimSpace(cwd)
	if value == "" {
		current, err := os.Getwd()
		if err != nil {
			return "unknown"
		}
		value = current
	}
	if absolute, err := filepath.Abs(value); err == nil {
		value = absolute
	}
	return filepath.Clean(value)
}

// askContextValues describes where the session works: Google answers a
// self-contained question better than a bare pronoun, and the person can see
// what was actually sent when an answer looks off.
func askContextValues(folder, prompt string) map[string]any {
	folder = workspaceFolder(folder)
	harness := "Coddy"
	if strings.TrimSpace(os.Getenv("CODDY_HOME")) == "" {
		harness = "unknown ACP client"
	}
	return map[string]any{
		"folder":   folder,
		"project":  filepath.Base(folder),
		"runtime":  runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH,
		"harness":  harness,
		"question": prompt,
	}
}

// buildTurnPrompt renders the first round the way the OpenAI Responses API
// describes it: instructions (system), input (the user message) and the tools
// array of function definitions. Templates come from the prompts config, so
// every block is editable like any other prompt. GOODDY_ASK_CONTEXT=0 turns the
// envelope off and sends the question as it is.
// buildRequestDocument is the single file a turn travels in: instructions,
// context, the tools array and the input. On a tool round the input is the
// function_call_output list — the second step of the Responses API — so the
// provider sends one document instead of several attachments.
func buildRequestDocument(promptSet prompts.Set, toolList []*tools.Tool, prompt string, cwd string, hasAttachments bool, results []tools.CallResult, compacted compaction.Result) map[string]any {
	document := map[string]any{
		"instructions": strings.Join([]string{
			promptSet.Text("askContextRole"),
			promptSet.Text("askContextInstructions"),
			promptSet.Text("askContextConstraints"),
		}, "\n\n"),
		"context": askSystemText(promptSet, askContextValues(cwd, prompt), hasAttachments),
		"tools":   tools.Functions(toolList),
	}
	// Compaction keeps the document small: the older turns become a summary, the
	// recent ones stay as messages, and the input is always the current step.
	if strings.TrimSpace(compacted.Summary) != "" {
		document["summary"] = compacted.Summary
	}
	if len(compacted.History) > 0 {
		// The codec encodes []any, not []map[string]any, so the turns are
		// converted here; without this the whole document failed to encode.
		history := make([]any, 0, len(compacted.History))
		for _, turn := range compacted.History {
			history = append(history, turn)
		}
		document["history"] = history
	}
	if len(results) > 0 {
		document["input"] = toolOutputs(results)
		return document
	}
	document["input"] = []any{map[string]any{"role": "user", "content": prompt}}
	return document
}

// compactionSettings reads the thresholds from the environment. The defaults
// match the Node provider: compaction on, 60k tokens, keep the last two turns.
func compactionSettings() compaction.Settings {
	settings := compaction.Settings{Enabled: true, ThresholdTokens: 60000, KeepRecent: 2}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_COMPACT_ENABLED"))) {
	case "0", "false", "off", "no":
		settings.Enabled = false
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_COMPACT_THRESHOLD_TOKENS"))); err == nil && value > 0 {
		settings.ThresholdTokens = value
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_COMPACT_KEEP_RECENT"))); err == nil && value >= 0 {
		settings.KeepRecent = value
	}
	return settings
}

// toolOutputs renders tool results the way the Responses API returns them:
// function_call_output entries tied to their call_id.
func toolOutputs(results []tools.CallResult) []any {
	outputs := make([]any, 0, len(results))
	for _, result := range results {
		text := result.Text
		if result.IsError {
			text = "Error: " + text
		}
		outputs = append(outputs, map[string]any{
			"type":    "function_call_output",
			"call_id": result.Call.ID,
			"output":  text,
		})
	}
	return outputs
}

// buildToolOutputPrompt renders the follow-up round as function_call_output
// entries, each tied to its call_id, exactly like the Responses API asks for.
func encodeJSON(value any) string {
	data, err := jsonx.Encode(value)
	if err != nil {
		return ""
	}
	return string(data)
}

// windows for the follow-up prompt. The round after a tool call starts in a
// fresh Google thread, so what reaches the model of a result is only what the
// prompt carries: a document read cut to 600 characters leaves the model with
// nothing to rewrite, and it reads the same file again instead.
const (
	defaultResultRunes = 600
	listingResultRunes = 1500
	// lines of a read: Google sees numbered lines of about this width, so the
	// window follows the range the model asked for.
	readLineRunes = 120
	readMinRunes  = 2000
	readMaxRunes  = 40000
)

// resultRunes is the window of one tool result. It follows the call and its
// arguments: a read of a document is the text the next step has to work with,
// and the wider the range it asked for, the more of it has to reach it. A
// listing is a list of hits, everything else stays a status line.
func resultRunes(call tools.Call) int {
	switch call.ID {
	case "read":
		window := tools.IntArg(call.Arguments, "limit", 300) * readLineRunes
		switch {
		case window < readMinRunes:
			return readMinRunes
		case window > readMaxRunes:
			return readMaxRunes
		}
		return window
	case "grep", "glob", "print_tree":
		return listingResultRunes
	}
	return defaultResultRunes
}

// inlineResults repeats the tool results in the prompt in a short form. A
// follow-up that only points at a file sometimes stalls Google, so a
// self-contained prompt keeps the next round independent of attachments. The
// window of each result comes from the call that produced it (resultRunes), and
// a positive budget caps the whole block.
func inlineResults(results []tools.CallResult, budget int) string {
	lines := make([]string, 0, len(results))
	remaining := budget
	for _, result := range results {
		text := result.Text
		if result.IsError && !strings.HasPrefix(text, "Error:") {
			text = "Error: " + text
		}
		text = strings.Join(strings.Fields(text), " ")
		window := resultRunes(result.Call)
		if budget > 0 {
			if remaining <= 0 {
				lines = append(lines, "- "+result.Call.ID+": …")
				continue
			}
			if window > remaining {
				window = remaining
			}
		}
		if runes := []rune(text); len(runes) > window {
			text = string(runes[:window]) + "…"
		}
		line := "- " + result.Call.ID + ": " + text
		if budget > 0 {
			remaining -= runeLen(line) + 1
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// followUpPrompt renders the tool-results round. Prompts saved by an older
// setup have no {results} placeholder, so the results are appended instead of
// silently lost.
func followUpPrompt(promptSet prompts.Set, question string, results []tools.CallResult) string {
	return followUpPromptWithResults(promptSet, question, inlineResults(results, 0))
}

// followUpPromptWithResults renders the tool-results round with the results text
// already prepared: the round sends them inline while they fit and points at an
// attached file when they do not.
func followUpPromptWithResults(promptSet prompts.Set, question, resultsText string) string {
	template := promptSet.Text("toolResults")
	text := prompts.Render(template, map[string]any{
		"question": question,
		"results":  resultsText,
	})
	if !strings.Contains(template, "{question}") {
		text = "Исходная задача пользователя:\n" + question + "\n\n" + text
	}
	if !strings.Contains(template, "{results}") && strings.TrimSpace(resultsText) != "" {
		text += "\n\n" + resultsText
	}
	return text
}

// roundPromptBudget is the longest follow-up prompt this provider sends into the
// AI Mode input field. Google answered a six-kilobyte one with «Что-то пошло не
// так. Повторите попытку.» and never wrote an answer, so the results of a round
// travel as an attached file well before the full prompt limit is reached.
const roundPromptBudget = 2500

// resultsNeedFile reports whether the results of this round go as an attachment:
// the prompt would be longer than a follow-up Google answers, or the prompt
// template points at that file instead of carrying the results itself.
func resultsNeedFile(promptSet prompts.Set, prompt string, limit int) bool {
	if !strings.Contains(promptSet.Text("toolResults"), "{results}") {
		return true
	}
	budget := roundPromptBudget
	if limit > 0 && limit < budget {
		budget = limit
	}
	return runeLen(prompt) > budget
}

// resultsPromptText replaces the inline results when they go as a file. A
// template that already points at that file needs no extra words.
func resultsPromptText(promptSet prompts.Set) string {
	if !strings.Contains(promptSet.Text("toolResults"), "{results}") {
		return ""
	}
	return resultsPointer
}

// askSystemText builds the [system] part. Everything the provider knows about
// itself lives here — the environment, the tool manifest and the attachments —
// so the question itself stays the user's own words.
func askSystemText(promptSet prompts.Set, values map[string]any, hasAttachments bool) string {
	parts := make([]string, 0, 3)
	if system := promptSet.Text("askContextSystem"); strings.TrimSpace(system) != "" {
		parts = append(parts, prompts.Render(system, values))
	}
	if manifest := promptSet.Text("askContextTools"); strings.TrimSpace(manifest) != "" {
		parts = append(parts, prompts.Render(manifest, values))
	}
	if hasAttachments {
		if note := promptSet.Text("systemAttachments"); strings.TrimSpace(note) != "" {
			parts = append(parts, prompts.Render(note, values))
		}
	}
	return strings.Join(parts, "\n")
}

// dialogueLinkText is the trailing link to the Google dialogue. The provider
// builds it itself, so the person can open the original conversation in a
// browser; nothing is asked from Google for it.
func dialogueLinkText(promptSet prompts.Set, url string) string {
	if strings.TrimSpace(url) == "" {
		return ""
	}
	template := promptSet.Text("dialogueLink")
	if strings.TrimSpace(template) == "" {
		return ""
	}
	return prompts.Render(template, map[string]any{"url": url})
}

// deliverAnswerImages saves the pictures Google drew for the answer next to the
// provider data and appends a Markdown link to them. Coddy drops image content
// blocks and refuses data: images, so a file link is the only way the picture
// reaches the chat; the Node provider served them over loopback, which the Go
// side has no server for.
func (a *Agent) deliverAnswerImages(images []aimode.AnswerImage, emit func(string)) {
	if len(images) == 0 || strings.TrimSpace(a.config.Home) == "" {
		return
	}
	directory := filepath.Join(a.config.Home, "gooddy", "images")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return
	}
	for _, image := range images {
		data, err := base64.StdEncoding.DecodeString(image.Data)
		if err != nil || len(data) == 0 {
			continue
		}
		sum := sha256.Sum256(data)
		name := hex.EncodeToString(sum[:]) + imageExtension(image.MimeType)
		path := filepath.Join(directory, name)
		if _, statErr := os.Stat(path); statErr != nil {
			if writeErr := os.WriteFile(path, data, 0o600); writeErr != nil {
				continue
			}
		}
		alt := strings.TrimSpace(image.Alt)
		if alt == "" {
			alt = "Изображение от Google AI Mode"
		}
		emit("\n\n![" + alt + "](" + path + ")")
	}
}

func imageExtension(mimeType string) string {
	switch strings.ToLower(mimeType) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	return ".png"
}

// recordLedger keeps the sent message and its answer in the message ledger, so
// an answer that never reached Coddy can be recovered instead of asked again.
// The Go provider skipped the ledger entirely, which left the file untouched
// since the last Node run.
func (a *Agent) recordLedger(s *session, text string, answer aimode.Result, round int) {
	path := ledger.Path(a.config.Home)
	if strings.TrimSpace(path) == "" || a.config.Home == "" {
		return
	}
	s.mu.Lock()
	turnIndex := len(s.history)
	s.mu.Unlock()
	entry := ledger.Entry{
		Key:         ledger.Key(text, turnIndex, round),
		SessionID:   s.id,
		TurnIndex:   turnIndex,
		Round:       round,
		Text:        text,
		Status:      "answered",
		Answer:      answer.Answer,
		DialogueURL: answer.URL,
		SentAt:      time.Now().UTC().Format(time.RFC3339),
		AnsweredAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if err := ledger.Append(path, entry); err != nil && a.config.Log != nil {
		a.config.Log("ledger append failed: " + err.Error())
	}
}

// dialogueLinkFor emits the link to the Google dialogue once per thread: the
// address carries every token of the conversation and runs to two kilobytes, so
// repeating it after every message filled the chat context with nothing but
// URLs. A new thread gets its own link.
func (a *Agent) dialogueLinkFor(s *session, promptSet prompts.Set, url string) string {
	trimmed := strings.TrimSpace(url)
	if trimmed == "" {
		return ""
	}
	s.mu.Lock()
	already := s.linkedURL == trimmed
	if !already {
		s.linkedURL = trimmed
	}
	s.mu.Unlock()
	if already {
		return ""
	}
	return dialogueLinkText(promptSet, trimmed)
}

func (a *Agent) runPrompt(ctx context.Context, s *session, raw any) (any, error) {
	if s == nil {
		return nil, acp.Errorf(-32002, "Unknown session")
	}
	text, attachments, err := parsePrompt(raw, s.cwd, a.config.Home)
	if err != nil {
		return nil, err
	}
	text = strings.TrimSpace(turnContextPattern.ReplaceAllString(text, ""))
	// Coddy compacts a long conversation and resends the transcript as a plain
	// user message. It travels as a file, as in the Node provider, so the real
	// question stays the prompt and the transcript never eats the input limit.
	handoff := ""
	if history, message, ok := splitHistoryPrompt(text); ok {
		if a.config.HistoryMode != "drop" {
			attachments = append([]aimode.Attachment{conversationAttachment(history)}, attachments...)
		}
		handoff = history
		text = message
	}
	// An image-only message has no text once the <coddy_session_assets> path
	// list is turned into attachments. Google still needs a short instruction
	// in the input field next to the files.
	if text == "" && len(attachments) > 0 {
		text = attachmentOnlyPrompt
	}
	if text == "" {
		return nil, acp.Errorf(-32602, "Prompt has no text")
	}
	// A request longer than the input limit is not refused: the whole text goes
	// as coddy-request.md and the field carries only a short pointer.
	limit := a.config.MaxPromptChars
	over := overPromptLimit(text, limit)

	s.mu.Lock()
	if s.active {
		s.mu.Unlock()
		return nil, acp.Errorf(-32603, "A prompt is already running in this session")
	}
	if s.closed {
		s.mu.Unlock()
		return nil, acp.Errorf(-32002, "Unknown session")
	}
	s.active = true
	if s.title == "" {
		s.title = firstLine(text)
		if s.chatStart == "" {
			s.chatStart = s.title
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	mode := s.mode
	s.mu.Unlock()
	// The compacted transcript of a Coddy compaction arrives as a plain user
	// message. A new Google thread is opened only when GOODDY_HANDOFF_NEW_THREAD
	// asks for it: by default the transcript goes as an attachment and the
	// existing thread continues, so the dialogue is not left behind.
	if handoff != "" && a.config.HandoffNewThread {
		a.beginHandoff(s, handoff)
		a.update(s.id, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": handoffNotice},
		})
	}

	defer func() {
		s.mu.Lock()
		s.active = false
		s.cancel = nil
		s.mu.Unlock()
		cancel()
		a.scheduleIdleClose(s)
	}()

	switch commandName(text) {
	case "dialogue":
		return a.runDialogueCommand(runCtx, s)
	case "sessions":
		return a.runSessionsCommand(s)
	case "compact":
		if !a.compactEnabled() {
			a.update(s.id, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": "Сжатие контекста выключено (GOODDY_COMPACT_ENABLED=0).\n"},
			})
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		return a.runCompactCommand(runCtx, s)
	}

	driver, err := a.driverFor(runCtx, s)
	if err != nil {
		// The user message is already in Coddy, so a browser that cannot start
		// must not fail the request: the reason is streamed as the answer and
		// the turn ends normally, which keeps the dialogue instead of rolling it
		// back to the original message.
		a.update(s.id, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": turnFailureText(err)},
		})
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	threadOpen := a.resumeThread(s, driver)
	if !threadOpen {
		// The saved thread did not open, so this turn runs in a new one. The
		// previous turns travel with the question as a file: a dialogue that
		// cannot be reopened must still keep its context.
		if carried, ok := a.carryHistoryAttachment(s); ok {
			attachments = append(attachments, carried)
			a.update(s.id, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content": map[string]any{"type": "text",
					"text": "Прошлые ходы этого чата приложены файлом coddy-conversation.md.\n\n"},
			})
		} else {
			a.update(s.id, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content": map[string]any{"type": "text",
					"text": "Контекста прошлых ходов в нём нет.\n\n"},
			})
		}
	} else if a.restoreFromDialog(s, driver) {
		// A chat reopened from history arrives as a fresh ACP session with no
		// thread of its own: the Google dialogue it was talking to still holds
		// every message, so the transcript is rebuilt from it and the turn goes
		// on in the same dialogue instead of starting a new one.
		a.resumeThread(s, driver)
	}

	modeConfig, ok := modes.Read(a.config.ModesPath)[mode]
	if !ok {
		modeConfig = modes.Defaults()[defaultMode]
	}
	s.mu.Lock()
	s.modeTools = modeConfig.Tools
	s.modeMCP = modeConfig.MCP
	s.mu.Unlock()
	toolList := filterTools(tools.Basic(s.cwd), modeConfig.Tools)
	promptSet := prompts.Read(a.config.PromptsPath)
	pack := a.buildContextPack(s, toolList, promptSet)
	applied := make(map[string]string, len(pack.fingerprints))
	s.mu.Lock()
	for name, fingerprint := range s.appliedContext {
		applied[name] = fingerprint
	}
	s.mu.Unlock()

	var pending []tools.CallResult
	// roundAnswers holds what the model wrote in the earlier rounds of this turn.
	// Every round starts on a clean page, so without them the model does not see
	// the code it produced a moment ago and answers "the code from my previous
	// message lost its closing tags".
	roundAnswers := make([]string, 0, 2)
	// resultsAsFile switches the round prompts to an attached results file. It is
	// set when Google failed on a round prompt that carried the results inline:
	// the page said «Что-то пошло не так» and never wrote an answer.
	resultsAsFile := false
	googleRetries := 0
	emit := func(value string) {
		if value == "" {
			return
		}
		a.update(s.id, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": value},
		})
	}
	for round := 0; round < a.config.MaxToolRounds; round++ {
		filter := &tools.ToolBlockFilter{}
		roundAttachments := make([]aimode.Attachment, 0, len(attachments)+len(pack.attachments)+1)
		// Each tool round starts in a fresh Google thread (Reset), so the
		// user's images and files must travel again — otherwise the follow-up
		// round has no picture at all and Google asks to attach it.
		roundAttachments = append(roundAttachments, attachments...)
		var updates []aimode.Attachment
		for _, item := range pack.attachments {
			if pack.fingerprints[item.Name] != applied[item.Name] {
				updates = append(updates, item)
			}
		}
		roundAttachments = append(roundAttachments, updates...)
		var turnPrompt string
		// question is what the follow-up prompt calls the user's task: the
		// retry that drops the attachments rebuilds the prompt around it.
		question := text
		s.mu.Lock()
		history := append([]map[string]any{}, s.history...)
		s.mu.Unlock()
		compacted := compaction.Apply(history, compactionSettings(), promptSet)
		if round == 0 {
			if over {
				roundAttachments = append(roundAttachments, requestFile(text))
			}
			roundAttachments = append(roundAttachments, requestAttachment(
				buildRequestDocument(promptSet, toolList, text, s.cwd, len(roundAttachments) > 0, nil, compacted)))
			turnPrompt = text
			if over {
				turnPrompt = pointerPrompt
			}
		} else {
			// A follow-up in a dialogue that has just answered is unreliable —
			// the input sometimes never accepts the text — so the round starts
			// from a clean page with everything it needs in the prompt itself.
			if resetter, ok := driver.(interface{ Reset() error }); ok {
				_ = resetter.Reset()
			}
			// The full results stay in the request document, while the short
			// form in the prompt keeps the round self-contained even when the
			// attachment upload is the part Google stalls on.
			if over {
				roundAttachments = append(roundAttachments, requestFile(text))
			}
			document := buildRequestDocument(promptSet, toolList, text, s.cwd, len(roundAttachments) > 0, pending, compacted)
			if len(roundAnswers) > 0 {
				document["earlier_rounds"] = roundDigest(roundAnswers)
			}
			roundAttachments = append(roundAttachments, requestAttachment(document))
			// The whole task travels in the request document on every round, so
			// a long request is referenced by the same pointer instead of being
			// pasted into the input field again.
			if over {
				question = pointerPrompt
			}
			// Results stay in the prompt while they fit there and travel as a
			// file when they do not — the same way a long request does. A read of
			// a document gets a window of its own: the round starts in a fresh
			// Google thread, so a result cut to a few hundred characters leaves
			// the model with nothing to rewrite, and it reads the file again.
			turnPrompt = followUpPromptWithResults(promptSet, question, inlineResults(pending, 0))
			if resultsAsFile || resultsNeedFile(promptSet, turnPrompt, limit) {
				roundAttachments = append(roundAttachments, resultsFile(pending))
				turnPrompt = followUpPromptWithResults(promptSet, question, resultsPromptText(promptSet))
			}
		}

		streamedAny := false
		var buffered strings.Builder
		var answer aimode.Result
		var promptErr error
		// A refusal on a tool round is Google rejecting the protocol message,
		// not the user's task. It happens often enough on long file results to
		// be worth a retry: the follow-up prompt already carries the results
		// inline, so the retry drops the attachment that usually triggers it.
		// A submission failure is different: the composer kept the query with a
		// disabled Send button, and only a fresh page clears that state, so the
		// round is repeated there. The first repeat keeps the files: the payload
		// was never the problem, and dropping an image the person attached makes
		// Google answer about a picture it cannot see. Only the last repeat drops
		// them, so a stuck chip still cannot kill the whole turn.
		const maxRefusalRetries = 2
		const maxSubmissionRetries = 2
		refusalRetries, submissionRetries := 0, 0
		attachmentsDropped := false
		for attempt := 0; ; attempt++ {
			if attempt > 0 {
				if resetter, ok := driver.(interface{ Reset() error }); ok {
					_ = resetter.Reset()
				}
				buffered.Reset()
				streamedAny = false
			}
			attemptAttachments := roundAttachments
			attemptPrompt := turnPrompt
			if refusalRetries > 0 || submissionRetries > 1 {
				// Dropping the files is the last resort, and it must not pass
				// silently: Google answers about a picture it cannot see, and the
				// person has to know the attachment never arrived.
				if len(attemptAttachments) > 0 && !attachmentsDropped {
					attachmentsDropped = true
					emit("\n\n⚠️ Вложения не прикрепились к запросу — Google отвечает без них.\n\n")
				}
				attemptAttachments = nil
				if over {
					// Without the file the pointer would promise an attachment
					// that is not there: send the request text instead, cut to
					// the limit and marked as cut. On a tool round this also
					// puts the results inline instead of in the lost file.
					attemptPrompt = inlineFallbackPrompt(promptSet, text, limit, round, pending)
				} else if round > 0 && len(pending) > 0 {
					// The results travelled as a file and that file is gone: a
					// prompt still promising «результаты во вложенном файле» left
					// Google with nothing, and it answered «файл не прикрепился».
					// The retry carries the results inline instead.
					attemptPrompt = followUpResultsInlinePrompt(promptSet, question, pending, limit)
				}
			}
			answer, promptErr = driver.Prompt(runCtx, attemptPrompt, attemptAttachments, func(delta string) {
				if strings.TrimSpace(delta) != "" {
					streamedAny = true
				}
				if round == 0 {
					emit(filter.Push(delta))
				} else {
					buffered.WriteString(delta)
				}
			})
			if promptErr != nil {
				if SubmissionFailed(promptErr) && submissionRetries < maxSubmissionRetries && runCtx.Err() == nil {
					submissionRetries++
					if round == 0 {
						emit("\n\nПереспрашиваю в новой вкладке Google AI Mode.\n\n")
					}
					continue
				}
				break
			}
			_, refused := extract.Refusal(answer.Answer, extract.DefaultSelectors())
			if !refused || round == 0 || refusalRetries >= maxRefusalRetries {
				break
			}
			refusalRetries++
		}
		if promptErr != nil {
			if runCtx.Err() != nil {
				return map[string]any{"stopReason": "cancelled"}, nil
			}
			// AI Mode's own failure notice: the prompt was taken and Google
			// could not answer it. The page then sits on «Режим ИИ обрабатывает
			// ваш запрос…» and no answer ever comes, so the round is repeated
			// once — with the results as an attached file, because a long inline
			// dump is what broke it.
			if errors.Is(promptErr, aimode.ErrGoogleError) && googleRetries < 1 && round+1 < a.config.MaxToolRounds {
				googleRetries++
				if len(pending) > 0 {
					resultsAsFile = true
				}
				if round == 0 {
					emit(filter.Finish())
				}
				continue
			}
			// Same rule as above: a failure in the middle of a turn is part of
			// the answer, not a failed request. A JSON-RPC error would make
			// Coddy drop the whole turn and lose what was already said.
			if round == 0 {
				emit(filter.Finish())
			}
			emit("\n\n" + turnFailureText(promptErr))
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		if phrase, refused := extract.Refusal(answer.Answer, extract.DefaultSelectors()); refused {
			// Google declined this particular question. The turn still ends
			// normally so the dialogue stays in Coddy, and the person sees why
			// the answer is missing instead of an empty message. A refused tool
			// round never streamed its text, so only the explanation is shown.
			if round == 0 {
				emit(filter.Finish())
			}
			emit("\n\n" + refusalText(phrase, streamedAny))
			a.rememberThread(s, answer.URL)
			a.deliverAnswerImages(answer.Images, emit)
			emit(a.dialogueLinkFor(s, promptSet, answer.URL))
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		if round > 0 {
			if buffered.Len() > 0 {
				emit(filter.Push(buffered.String()))
			} else if strings.TrimSpace(answer.Answer) != "" {
				// A driver that does not stream deltas still has the answer in
				// the result, and the buffered round must not lose it.
				emit(filter.Push(answer.Answer))
			}
		}
		emit(filter.Finish())
		if len(updates) > 0 && len(roundAttachments) > 0 {
			for name, fingerprint := range pack.fingerprints {
				applied[name] = fingerprint
			}
			s.mu.Lock()
			s.appliedContext = applied
			s.mu.Unlock()
		}

		calls, parseErr := tools.ParseCalls(answer.Answer)
		if parseErr != nil {
			pending = []tools.CallResult{{
				Call:    tools.Call{ID: "gooddy-tools"},
				Text:    "Error: invalid tool protocol: " + parseErr.Error(),
				IsError: true,
			}}
			continue
		}
		if len(calls) == 0 {
			// A call written in a shape the protocol does not read is a
			// protocol failure: returning it would show the person a raw JSON
			// object as the answer.
			if tools.LooksLikeCall(answer.Answer) {
				pending = []tools.CallResult{{
					Call:    tools.Call{ID: "gooddy-tools"},
					Text:    "Error: invalid tool protocol: a tool call must be one JSON object inside a ```gooddy-tools block. Repeat the same call in that block.",
					IsError: true,
				}}
				continue
			}
			if strings.TrimSpace(answer.Answer) != "" {
				s.mu.Lock()
				s.history = append(s.history, map[string]any{"user": text, "assistant": answer.Answer})
				s.mu.Unlock()
				a.recordLedger(s, text, answer, round)
			} else {
				// An empty answer used to end the turn in silence: the chat got
				// only the link and the person had no idea what happened.
				emit("\n\nGoogle AI Mode вернул пустой ответ. Повторите запрос: провайдер откроет свежую вкладку.")
			}
			a.rememberThread(s, answer.URL)
			emit(a.dialogueLinkFor(s, promptSet, answer.URL))
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		if !a.anyCallAllowed(s, toolList, calls) {
			emit("\n\nИнструмент недоступен в текущем режиме gooddy (" + s.mode + "): " +
				strings.Join(callNames(calls), ", ") + ". Переключите режим или попросите без этого инструмента.")
			return map[string]any{"stopReason": "agent_refused"}, nil
		}
		results := make([]tools.CallResult, 0, len(calls))
		roundAnswers = append(roundAnswers, answer.Answer)
		for _, call := range calls {
			results = append(results, a.executeCall(runCtx, s, toolList, call))
		}
		if runCtx.Err() != nil {
			return map[string]any{"stopReason": "cancelled"}, nil
		}
		pending = results
	}
	emit("\n\nНе удалось завершить задачу за " + strconv.Itoa(a.config.MaxToolRounds) +
		" раунда: модель так и не дала финальный ответ. Уточните запрос или повторите его.")
	return map[string]any{"stopReason": "max_turns"}, nil
}

// callNames lists the tools a refused round asked for, so the message says what
// the mode did not allow instead of ending the turn in silence.
func callNames(calls []tools.Call) []string {
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		names = append(names, call.ID)
	}
	return names
}

func filterTools(available []*tools.Tool, patterns []string) []*tools.Tool {
	filtered := make([]*tools.Tool, 0, len(available))
	for _, tool := range available {
		if modes.MatchesTool(tool.ID, patterns) {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

func (a *Agent) anyCallAllowed(s *session, available []*tools.Tool, calls []tools.Call) bool {
	s.mu.Lock()
	patterns := append([]string(nil), s.modeTools...)
	s.mu.Unlock()
	for _, call := range calls {
		if modes.MatchesTool(call.ID, patterns) && findTool(available, call.ID) != nil {
			return true
		}
	}
	return false
}

func findTool(available []*tools.Tool, id string) *tools.Tool {
	for _, tool := range available {
		if tool.ID == id {
			return tool
		}
	}
	return nil
}

func firstLine(text string) string {
	if index := strings.IndexAny(text, "\r\n"); index >= 0 {
		text = text[:index]
	}
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > 100 {
		runes = runes[:100]
	}
	return string(runes)
}

// rememberThread keeps the address of the current dialogue in memory and on
// disk: the binding is what reopens the conversation after an idle tab close or
// a restart of Coddy.
func (a *Agent) rememberThread(s *session, value string) {
	if !aimode.IsThreadURL(value) {
		return
	}
	s.mu.Lock()
	s.threadURL = value
	title := s.title
	cwd := s.cwd
	chatStart := s.chatStart
	handoffFirst := s.handoffFirst
	s.mu.Unlock()
	saved, conflict, err := dialogues.SaveBinding(a.config.DialoguesPath, dialogues.Entry{
		SessionID: s.id,
		URL:       value,
		Title:     title,
		Cwd:       cwd,
		ChatStart: chatStart,
	})
	if err != nil {
		a.config.Log("Dialogue binding was not saved: " + err.Error())
		return
	}
	if !saved && conflict != "" {
		a.config.Log("Dialogue binding of this session is already held by " + conflict)
	}
	if handoffFirst == "" {
		return
	}
	// The turn arrived as a compacted transcript, so this chat's previous Google
	// thread is replaced: its binding must not be reopened by anything later.
	removed, ambiguous, supersedeErr := dialogues.Supersede(
		a.config.DialoguesPath, s.id, cwd, handoffFirst, a.config.SupersedeWindow, time.Now())
	s.mu.Lock()
	s.handoffFirst = ""
	s.mu.Unlock()
	switch {
	case supersedeErr != nil:
		a.config.Log("Old dialogue binding was not removed: " + supersedeErr.Error())
	case removed != "":
		a.config.Log("Old dialogue binding removed after compaction: " + removed)
	case len(ambiguous) > 0:
		a.config.Log("Old dialogue binding could not be chosen among " + strings.Join(ambiguous, ", "))
	}
}

// handoffNotice tells the person that the compacted dialogue continues in a new
// Google thread, so a missing history in the old one is not a surprise.
const handoffNotice = "Контекст сжат; продолжение перенесено в новый диалог Google AI Mode.\n\n"

// handoffNoticeSameThread is the same message with GOODDY_HANDOFF_NEW_THREAD off:
// the compaction happened inside the dialogue that is already open.
const handoffNoticeSameThread = "Контекст сжат; продолжение — в текущем диалоге Google AI Mode.\n\n"

// beginHandoff starts the compacted dialogue in a new Google thread. Coddy sends
// the compacted transcript as the first prompt of a fresh ACP session, so the old
// thread is not continued; when the same transcript arrives in a session that
// still holds a thread (a reload, a reused session), that thread is dropped here
// instead of being answered from.
func (a *Agent) beginHandoff(s *session, transcript string) {
	s.mu.Lock()
	previous := s.threadURL
	if previous == "" {
		previous = s.pendingResume
	}
	s.threadURL = ""
	s.pendingResume = ""
	s.resumeMarker = ""
	if start := firstTranscriptMessage(transcript); start != "" {
		s.chatStart = start
		s.handoffFirst = start
	}
	driver := s.driver
	s.driver = nil
	s.mu.Unlock()
	if driver != nil {
		_ = driver.Close()
	}
	if previous != "" {
		a.config.Log("Compaction handoff: the Google thread of this session is replaced")
	}
}

// compactEnabled reports whether this provider offers compaction at all.
func (a *Agent) compactEnabled() bool { return compactionSettings().Enabled }

// runCompactCommand summarizes the current dialogue with Coddy's compaction
// instruction and continues in a new Google AI Mode thread: the compacted
// context travels there as a file, and the old thread is left behind.
func (a *Agent) runCompactCommand(ctx context.Context, s *session) (any, error) {
	announce := func(text string) {
		a.update(s.id, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": text},
		})
	}
	s.mu.Lock()
	turns := append([]map[string]any(nil), s.history...)
	started := aimode.IsThreadURL(s.threadURL) || aimode.IsThreadURL(s.pendingResume)
	s.mu.Unlock()
	if !started || len(turns) == 0 {
		announce("Нечего сжимать: диалог Google AI Mode ещё не начат.\n")
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	driver, err := a.driverFor(ctx, s)
	if err != nil {
		announce(turnFailureText(err))
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	a.resumeThread(s, driver)
	promptSet := prompts.Read(a.config.PromptsPath)
	instruction := aimode.Attachment{Name: "coddy-compaction-instruction.md", Data: []byte(compaction.Prompt(promptSet))}
	raw, err := promptWithFreshPage(ctx, driver, "/compact", []aimode.Attachment{instruction})
	if err != nil {
		announce(turnFailureText(err))
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	if phrase, refused := extract.Refusal(raw.Answer, extract.DefaultSelectors()); refused {
		announce(refusalText(phrase, false))
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	filter := &tools.ToolBlockFilter{}
	summary := strings.TrimSpace(filter.Push(raw.Answer) + filter.Finish())
	if summary == "" {
		announce("Google AI Mode вернул пустую сводку: контекст не сжат.\n")
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	settings := compactionSettings()
	handoff := aimode.Attachment{
		Name: "coddy-compacted-context.md",
		Data: []byte(compaction.Handoff(summary, turns, settings.KeepRecent, promptSet)),
	}
	seed := strings.TrimSpace(promptSet.Text("compactionSeed"))
	if seed == "" {
		seed = "Продолжи работу над исходным запросом."
	}
	// A new Google thread only when GOODDY_HANDOFF_NEW_THREAD asks for it: by
	// default the compacted context continues the dialogue that is already open.
	next := driver
	if a.config.HandoffNewThread {
		a.beginHandoff(s, "")
		created, err := a.driverFor(ctx, s)
		if err != nil {
			announce(turnFailureText(err))
			return map[string]any{"stopReason": "end_turn"}, nil
		}
		next = created
	}
	answer, err := promptWithFreshPage(ctx, next, seed, []aimode.Attachment{handoff})
	if err != nil {
		announce(turnFailureText(err))
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	s.mu.Lock()
	s.history = nil
	s.mu.Unlock()
	a.rememberThread(s, answer.URL)
	if a.config.HandoffNewThread {
		announce(handoffNotice)
	} else {
		announce(handoffNoticeSameThread)
	}
	if link := a.dialogueLinkFor(s, promptSet, answer.URL); link != "" {
		announce(link)
	}
	return map[string]any{"stopReason": "end_turn"}, nil
}

// resumeThread reopens the saved Google thread on a freshly attached tab. When
// Google no longer has that conversation the turn continues in a new one: the
// caller is told so and carries the previous turns into the new thread as a
// file, because a dialog that cannot be reopened must still keep its context.
// ok is false only when a saved thread was there and did not open.
func (a *Agent) resumeThread(s *session, driver Driver) bool {
	s.mu.Lock()
	target := s.pendingResume
	marker := s.resumeMarker
	s.pendingResume = ""
	s.mu.Unlock()
	if !aimode.IsThreadURL(target) {
		return true
	}
	resumer, ok := driver.(ThreadResumer)
	if !ok {
		return true
	}
	restored, err := resumer.ResumeThread(target, marker)
	if err != nil {
		a.config.Log("Dialogue resume failed: " + err.Error())
	}
	if restored {
		return true
	}
	// A second try on a clean AI Mode page: a tab that spent an idle period on a
	// stale page sometimes opens the thread only after it is reset.
	if resetter, ok := driver.(interface{ Reset() error }); ok {
		if resetErr := resetter.Reset(); resetErr != nil {
			a.config.Log("Page reset before the second resume failed: " + resetErr.Error())
		} else if restored, retryErr := resumer.ResumeThread(target, marker); retryErr != nil {
			a.config.Log("Dialogue resume failed on the retry: " + retryErr.Error())
		} else if restored {
			return true
		}
	}
	a.update(s.id, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content": map[string]any{"type": "text",
			"text": "⚠️ Прежний диалог в Google AI Mode не открылся, продолжаю в новом. "},
	})
	return false
}

// carryHistoryAttachment hands the previous turns of the chat to a new Google
// thread: a dialog that cannot be reopened would otherwise start from nothing,
// and the person would have to repeat what was already said.
func (a *Agent) carryHistoryAttachment(s *session) (aimode.Attachment, bool) {
	s.mu.Lock()
	turns := append([]map[string]any(nil), s.history...)
	s.mu.Unlock()
	if len(turns) == 0 {
		return aimode.Attachment{}, false
	}
	var builder strings.Builder
	builder.WriteString("# Прошлые ходы этого чата\n\n")
	builder.WriteString("Прежний диалог в Google AI Mode открыть не удалось, поэтому беседа продолжается в новом. ")
	builder.WriteString("Ниже — то, что уже было сказано в этом чате: короткие ходы, на которые нужно опираться, как на уже обсуждённое.\n")
	const budget = 60_000
	for index := len(turns) - 1; index >= 0; index-- {
		turn := turns[index]
		question := strings.TrimSpace(jsonx.String(turn["user"]))
		answer := strings.TrimSpace(jsonx.String(turn["assistant"]))
		if question == "" {
			continue
		}
		block := "\n## Пользователь\n" + cutRunes(question, 4000) + "\n\n## Ответ\n" + cutRunes(answer, 8000) + "\n"
		if builder.Len()+len(block) > budget {
			break
		}
		builder.WriteString(block)
	}
	if builder.Len() == 0 {
		return aimode.Attachment{}, false
	}
	return aimode.Attachment{Name: "coddy-conversation.md", Data: []byte(builder.String())}, true
}

// commandName is the name of a slash command the person sent instead of a
// question, or "" for an ordinary message.
func commandName(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return ""
	}
	name := strings.TrimPrefix(trimmed, "/")
	if index := strings.IndexAny(name, " \t\r\n"); index >= 0 {
		name = name[:index]
	}
	return strings.ToLower(name)
}

// runDialogueCommand opens the current dialogue in a visible window of the
// gooddy Chrome profile. The chat link carries the thread tokens of that
// profile, so a browser using another profile would start a new conversation.
func (a *Agent) runDialogueCommand(ctx context.Context, s *session) (any, error) {
	emit := func(text string) {
		a.update(s.id, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": text},
		})
	}
	s.mu.Lock()
	threadURL := s.threadURL
	s.mu.Unlock()
	if !aimode.IsThreadURL(threadURL) {
		emit("В этой сессии ещё нет адреса диалога с токенами треда — задайте вопрос, и после ответа команда сможет открыть его. " +
			"Историю прошлых диалогов видно в вашем браузере: google.com/ai → «История режима ИИ».")
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	opener, ok := a.factory.(DialogueOpener)
	if !ok {
		emit("Этот провайдер не умеет открывать окно браузера сам: откройте диалог в профиле Chrome gooddy по адресу " + threadURL)
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	// Opening the thread may restart a headless Chrome as a visible one, which
	// kills the tab every session was driving: drop those drivers first.
	a.resetDrivers()
	needsSignIn, err := opener.OpenDialogue(ctx, threadURL)
	if err != nil {
		emit("Не удалось открыть диалог: " + err.Error())
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	if needsSignIn {
		emit("Открыл окно Chrome профиля gooddy, но Google просит войти. Войдите под нужным аккаунтом и повторите /dialogue.")
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	emit("Диалог открыт в окне Chrome профиля gooddy: " + threadURL)
	return map[string]any{"stopReason": "end_turn"}, nil
}

// runSessionsCommand lists the saved Coddy-to-Google bindings, so the person can
// see what will be reopened after a restart.
func (a *Agent) runSessionsCommand(s *session) (any, error) {
	emit := func(text string) {
		a.update(s.id, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": text},
		})
	}
	entries := dialogues.List(a.config.DialoguesPath)
	if len(entries) == 0 {
		emit("Сохранённых привязок нет: " + a.config.DialoguesPath +
			" пуст. Привязка появится после первого ответа Google.")
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		title := strings.TrimSpace(entry.Title)
		if title == "" {
			title = "(без названия)"
		}
		marker := ""
		if entry.SessionID == s.id {
			marker = " ← эта сессия"
		}
		lines = append(lines, fmt.Sprintf("- %s · %s%s\n  %s", title, entry.UpdatedAt, marker, entry.URL))
	}
	emit("Сохранённые привязки Coddy ↔ Google AI Mode (" + a.config.DialoguesPath + "):\n" +
		strings.Join(lines, "\n"))
	return map[string]any{"stopReason": "end_turn"}, nil
}

// resetDrivers drops the tabs every session was driving, so the next prompt
// attaches a fresh one after the browser has been restarted.
func (a *Agent) resetDrivers() {
	a.mu.Lock()
	sessions := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		driver := s.driver
		s.driver = nil
		s.mu.Unlock()
		if driver != nil {
			_ = driver.Close()
		}
	}
}

func (a *Agent) driverFor(ctx context.Context, s *session) (Driver, error) {
	s.mu.Lock()
	if s.driver != nil {
		driver := s.driver
		s.mu.Unlock()
		return driver, nil
	}
	s.mu.Unlock()

	if a.factory == nil {
		return nil, fmt.Errorf("no browser is configured")
	}
	driver, err := a.factory.New(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = driver.Close()
		return nil, fmt.Errorf("session was closed")
	}
	s.driver = driver
	// A fresh tab starts on the AI Mode home page, so the saved thread has to be
	// reopened before the next question goes out.
	if aimode.IsThreadURL(s.threadURL) {
		s.pendingResume = s.threadURL
	}
	s.mu.Unlock()
	return driver, nil
}

func (a *Agent) update(sessionID string, update any) {
	if a.peer != nil {
		a.peer.Notify(chunkMessage, map[string]any{"sessionId": sessionID, "update": update})
	}
}

func (a *Agent) cancelSession(id string) {
	s := a.findSession(id)
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *Agent) closeSession(id string) {
	a.mu.Lock()
	s := a.sessions[id]
	if s != nil {
		delete(a.sessions, id)
	}
	a.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	cancel := s.cancel
	driver := s.driver
	s.driver = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if driver != nil {
		if err := driver.Close(); err != nil {
			a.config.Log("Browser close failed: " + err.Error())
		}
	}
}

func (a *Agent) scheduleIdleClose(s *session) {
	s.mu.Lock()
	if a.disposed || s.active || s.driver == nil {
		s.mu.Unlock()
		return
	}
	if s.idle != nil {
		s.idle.Stop()
	}
	s.idle = time.AfterFunc(a.config.IdleClose, func() {
		s.mu.Lock()
		if s.active || s.driver == nil {
			s.mu.Unlock()
			return
		}
		driver := s.driver
		s.driver = nil
		s.idle = nil
		s.mu.Unlock()
		if err := driver.Close(); err != nil {
			a.config.Log("Idle browser close failed: " + err.Error())
		}
	})
	s.mu.Unlock()
}

// Dispose closes every session and its browser tab. It is safe to call twice.
func (a *Agent) Dispose() {
	a.mu.Lock()
	if a.disposed {
		a.mu.Unlock()
		return
	}
	a.disposed = true
	sessions := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		sessions = append(sessions, s)
	}
	a.sessions = make(map[string]*session)
	a.mu.Unlock()

	for _, s := range sessions {
		s.mu.Lock()
		s.closed = true
		if s.idle != nil {
			s.idle.Stop()
			s.idle = nil
		}
		cancel := s.cancel
		driver := s.driver
		s.driver = nil
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if driver != nil {
			_ = driver.Close()
		}
	}
}
