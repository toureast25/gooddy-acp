// Package summarizer turns gooddy into the summarizer Coddy needs for a
// session that runs on an ACP model. Coddy skips an ACP model in its compaction
// chain and asks compaction.model instead, so the provider serves a small
// OpenAI-compatible endpoint on loopback: Coddy sends its own compaction
// instruction and the transcript, and Google AI Mode writes the summary.
//
// Every request is a self-contained question in a fresh AI Mode page, so a
// summary never mixes with the dialogue of a Coddy session.
package summarizer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gooddy-acp/internal/agent"
	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/extract"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/tools"
)

const (
	// ModelID is the model id the endpoint advertises and Coddy is configured
	// with: gooddy-local/<ModelID>.
	ModelID = "gooddy-ai-mode"
	// DefaultPort is the fixed port the endpoint listens on. It has to stay
	// stable: Coddy keeps the address in config.yaml.
	DefaultPort = 47654
	// DefaultToken is the API key written next to that address. The endpoint is
	// loopback-only, so the token keeps a stray local process from using it.
	DefaultToken = "gooddy-local"
	// ContextWindow is what /v1/models reports and what the model entry carries.
	ContextWindow = 128000
	// defaultTimeout bounds one summarization: a long transcript takes a while.
	defaultTimeout = 5 * time.Minute
	// requestFileName is the attachment a request too long for the AI Mode input
	// field travels in.
	requestFileName = "coddy-request.md"
	// pointerPrompt stands in for that request in the input field.
	pointerPrompt = "Запрос целиком — в приложении " + requestFileName + ". " +
		"Прочитай его полностью и ответь на него. Если файл недоступен, скажи об этом прямо."
)

// Config holds the endpoint settings.
type Config struct {
	Port    int
	Token   string
	Timeout time.Duration
	// MaxPromptChars is the AI Mode input limit: a longer request travels as a
	// file instead of the prompt text.
	MaxPromptChars int
	Log            func(string)
}

// DefaultConfig reads the environment overrides.
func DefaultConfig() Config {
	config := Config{
		Port:           DefaultPort,
		Token:          DefaultToken,
		Timeout:        defaultTimeout,
		MaxPromptChars: 8192,
		Log:            func(string) {},
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_SUMMARIZER_PORT"))); err == nil && value > 0 && value < 65536 {
		config.Port = value
	}
	if value := strings.TrimSpace(os.Getenv("GOODDY_SUMMARIZER_TOKEN")); value != "" {
		config.Token = value
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_SUMMARIZER_TIMEOUT_MS"))); err == nil && value > 0 {
		config.Timeout = time.Duration(value) * time.Millisecond
	}
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_GOOGLE_PROMPT_MAX_CHARS"))); err == nil && value > 0 {
		config.MaxPromptChars = value
	}
	return config
}

// Summarizer owns the AI Mode tab used for summaries. It never shares that tab
// with the session drivers of the ACP agent.
type Summarizer struct {
	config  Config
	factory agent.DriverFactory

	// request serializes summaries: one AI Mode tab answers one question.
	request sync.Mutex

	driverMu sync.Mutex
	driver   agent.Driver
	closed   bool
}

// New builds a summarizer on top of the browser factory of the provider.
func New(config Config, factory agent.DriverFactory) *Summarizer {
	defaults := DefaultConfig()
	if config.Port <= 0 {
		config.Port = defaults.Port
	}
	if config.Token == "" {
		config.Token = defaults.Token
	}
	if config.Timeout <= 0 {
		config.Timeout = defaults.Timeout
	}
	if config.MaxPromptChars <= 0 {
		config.MaxPromptChars = defaults.MaxPromptChars
	}
	if config.Log == nil {
		config.Log = func(string) {}
	}
	return &Summarizer{config: config, factory: factory}
}

// Message is one chat message of a completion request.
type Message struct {
	Role    string
	Content string
}

// Document renders the messages into the single request document Google reads.
// Coddy sends the compaction instruction as a system message and the transcript
// as user messages, and Google answers one document better than a chat replay.
func Document(messages []Message) string {
	parts := make([]string, 0, len(messages))
	for _, message := range messages {
		content := strings.TrimSpace(message.Content)
		if content == "" {
			continue
		}
		role := strings.TrimSpace(message.Role)
		if role == "" {
			role = "user"
		}
		parts = append(parts, "## "+role+"\n\n"+content)
	}
	return strings.Join(parts, "\n\n")
}

// Summarize sends the document to Google AI Mode and returns its answer.
func (s *Summarizer) Summarize(ctx context.Context, messages []Message) (string, error) {
	document := Document(messages)
	if strings.TrimSpace(document) == "" {
		return "", fmt.Errorf("the request carries no text to summarize")
	}
	s.request.Lock()
	defer s.request.Unlock()

	driver, err := s.browser(ctx)
	if err != nil {
		return "", err
	}
	// A fresh page is a fresh Google thread: the summary of one chat can never
	// be answered from the transcript of another.
	if resetter, ok := driver.(interface{ Reset() error }); ok {
		if err := resetter.Reset(); err != nil {
			s.dropDriver()
			return "", fmt.Errorf("open a fresh AI Mode page: %w", err)
		}
	}
	prompt := document
	var attachments []aimode.Attachment
	if s.config.MaxPromptChars > 0 && len([]rune(document)) > s.config.MaxPromptChars {
		prompt = pointerPrompt
		attachments = []aimode.Attachment{{Name: requestFileName, Data: []byte(document)}}
	}
	runCtx, cancel := context.WithTimeout(ctx, s.config.Timeout)
	defer cancel()
	result, err := driver.Prompt(runCtx, prompt, attachments, nil)
	if err != nil {
		s.dropDriver()
		return "", err
	}
	filter := &tools.ToolBlockFilter{}
	answer := strings.TrimSpace(filter.Push(result.Answer) + filter.Finish())
	if answer == "" {
		return "", fmt.Errorf("Google AI Mode returned an empty summary")
	}
	if phrase, refused := extract.Refusal(result.Answer, extract.DefaultSelectors()); refused {
		return "", fmt.Errorf("Google declined the summarization: %s", phrase)
	}
	return answer, nil
}

// browser returns the summary tab, opening it on first use.
func (s *Summarizer) browser(ctx context.Context) (agent.Driver, error) {
	s.driverMu.Lock()
	defer s.driverMu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("the summarizer is closed")
	}
	if s.driver != nil {
		return s.driver, nil
	}
	if s.factory == nil {
		return nil, fmt.Errorf("no browser is configured for the summarizer")
	}
	driver, err := s.factory.New(ctx)
	if err != nil {
		return nil, err
	}
	s.driver = driver
	return driver, nil
}

// dropDriver forgets the tab: the next request attaches a new one, which is how
// a wedged page is left behind instead of failing every summary after it.
func (s *Summarizer) dropDriver() {
	s.driverMu.Lock()
	driver := s.driver
	s.driver = nil
	s.driverMu.Unlock()
	if driver != nil {
		_ = driver.Close()
	}
}

// Close closes the summary tab. It is safe to call twice.
func (s *Summarizer) Close() error {
	s.driverMu.Lock()
	s.closed = true
	driver := s.driver
	s.driver = nil
	s.driverMu.Unlock()
	if driver != nil {
		return driver.Close()
	}
	return nil
}

// Port is the port the endpoint listens on.
func (s *Summarizer) Port() int { return s.config.Port }

// State is the small file doctor and the person read to see whether the
// endpoint is up.
type State struct {
	OK        bool   `json:"ok"`
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	StartedAt string `json:"startedAt"`
	Reason    string `json:"reason"`
}

// StatePath is where the endpoint state lives.
func StatePath(home string) string {
	if strings.TrimSpace(home) == "" {
		home = "."
	}
	return filepath.Join(home, "gooddy", "summarizer.json")
}

// WriteState records the endpoint state; a failure to write it is not fatal.
func WriteState(home string, state State) error {
	path := StatePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	payload, err := jsonx.EncodeIndent(map[string]any{
		"ok":        state.OK,
		"port":      state.Port,
		"pid":       state.PID,
		"startedAt": state.StartedAt,
		"reason":    state.Reason,
	}, "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(payload, '\n'), 0o644)
}

// ReadState reads the recorded endpoint state.
func ReadState(home string) (State, bool) {
	data, err := os.ReadFile(StatePath(home))
	if err != nil {
		return State{}, false
	}
	parsed, err := jsonx.Parse(data)
	if err != nil {
		return State{}, false
	}
	object, err := jsonx.Object(parsed)
	if err != nil {
		return State{}, false
	}
	return State{
		OK:        jsonx.Bool(object["ok"]),
		Port:      int(jsonx.Int(object["port"])),
		PID:       int(jsonx.Int(object["pid"])),
		StartedAt: jsonx.String(object["startedAt"]),
		Reason:    jsonx.String(object["reason"]),
	}, true
}
