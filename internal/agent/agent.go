// Package agent implements the ACP sessions Coddy opens against the provider:
// initialize, session/new, session/load, session/prompt with streamed
// agent_message_chunk updates, cancellation, modes and session lifecycle.
// The browser is reached through a small Driver interface so the protocol can
// be tested without launching Chrome.
package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gooddy-acp/internal/acp"
	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/jsonx"
)

const (
	agentName    = "gooddy-acp"
	agentTitle   = "Google AI Mode through Chrome DevTools"
	modelID      = "google-ai-mode"
	modelName    = "Google AI Mode"
	defaultMode  = "agent"
	promptLimit  = 8192
	defaultIdle  = 5 * time.Minute
	turnContext  = `(?is)<turn_context>.*?</turn_context>`
	chunkMessage = "session/update"
)

var turnContextPattern = regexp.MustCompile(turnContext)

// Driver is one attached browser tab driving AI Mode.
type Driver interface {
	Prompt(ctx context.Context, prompt string, onChunk func(string)) (aimode.Result, error)
	Close() error
}

// DriverFactory opens a tab for a session on first use.
type DriverFactory interface {
	New(ctx context.Context) (Driver, error)
}

// Config holds the ACP-layer settings.
type Config struct {
	Home           string
	Version        string
	MaxPromptChars int
	CompactEnabled bool
	IdleClose      time.Duration
	Log            func(string)
}

// DefaultConfig mirrors the relevant defaults of src/config.js.
func DefaultConfig() Config {
	config := Config{
		Home:           homeDirectory(),
		Version:        "0.1.0",
		MaxPromptChars: promptLimit,
		CompactEnabled: true,
		IdleClose:      defaultIdle,
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_GOOGLE_PROMPT_MAX_CHARS"))); err == nil && value > 0 {
		config.MaxPromptChars = value
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_IDLE_CLOSE_MS"))); err == nil && value > 0 {
		config.IdleClose = time.Duration(value) * time.Millisecond
	}
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_COMPACT_ENABLED"))); value != "" {
		config.CompactEnabled = !(value == "0" || value == "false" || value == "no" || value == "off")
	}
	return config
}

func homeDirectory() string {
	if value := strings.TrimSpace(os.Getenv("CODDY_HOME")); value != "" {
		return value
	}
	if directory, err := os.UserHomeDir(); err == nil {
		return directory
	}
	return "."
}

type session struct {
	id    string
	cwd   string
	title string
	mode  string

	mu      sync.Mutex
	active  bool
	cancel  context.CancelFunc
	driver  Driver
	idle    *time.Timer
	closed  bool
	history []map[string]any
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
				"mcpCapabilities":     map[string]any{"http": true, "sse": false},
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
		return a.runPrompt(ctx, s, promptText(jsonx.Field(params, "prompt")))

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
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	s := &session{id: id, cwd: cwd, mode: defaultMode}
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

// promptText extracts the text blocks Coddy sends. Images and resources are
// attached later by the tool layer.
func promptText(raw any) string {
	switch value := raw.(type) {
	case string:
		return value
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			block, err := jsonx.Object(item)
			if err != nil {
				continue
			}
			switch jsonx.String(block["type"]) {
			case "text", "":
				parts = append(parts, jsonx.String(block["text"]))
			case "resource":
				resource, _ := jsonx.Object(block["resource"])
				parts = append(parts, jsonx.String(resource["text"]))
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		return jsonx.String(value["text"])
	default:
		return ""
	}
}

func (a *Agent) runPrompt(ctx context.Context, s *session, text string) (any, error) {
	if s == nil {
		return nil, acp.Errorf(-32002, "Unknown session")
	}
	text = strings.TrimSpace(turnContextPattern.ReplaceAllString(text, ""))
	if text == "" {
		return nil, acp.Errorf(-32602, "Prompt has no text")
	}
	if a.config.MaxPromptChars > 0 && utf8.RuneCountInString(text) > a.config.MaxPromptChars {
		return nil, acp.Errorf(-32602,
			"Google AI Mode text exceeds the %d-character limit. Shorten the request or provide the details as attachments.",
			a.config.MaxPromptChars)
	}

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
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.active = false
		s.cancel = nil
		s.mu.Unlock()
		cancel()
		a.scheduleIdleClose(s)
	}()

	driver, err := a.driverFor(runCtx, s)
	if err != nil {
		return nil, acp.Errorf(-32603, "%s", err.Error())
	}

	result, err := driver.Prompt(runCtx, text, func(delta string) {
		if delta != "" {
			a.update(s.id, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": delta},
			})
		}
	})
	if err != nil {
		if runCtx.Err() != nil {
			return map[string]any{"stopReason": "cancelled"}, nil
		}
		return nil, acp.Errorf(-32603, "%s", err.Error())
	}
	if strings.TrimSpace(result.Answer) != "" {
		s.mu.Lock()
		s.history = append(s.history, map[string]any{"user": text, "assistant": result.Answer})
		s.mu.Unlock()
	}
	return map[string]any{"stopReason": "end_turn"}, nil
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
