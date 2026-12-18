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
	// defaultGoogleBudget leaves room for two summaries inside the fifteen
	// seconds Coddy waits for the whole compaction.
	defaultGoogleBudget = 7 * time.Second
	// largeDocumentChars is where Google stops having a chance to answer inside
	// the budget: it reads such a transcript longer than the whole wait.
	largeDocumentChars = 30000
	// requestFileName is the attachment a request too long for the AI Mode input
	// field travels in.
	requestFileName = "coddy-request.md"
	// pointerPrompt stands in for that request in the input field.
	pointerPrompt = "Запрос целиком — в приложении " + requestFileName + ". " +
		"Прочитай его полностью и ответь на него. Если файл недоступен, скажи об этом прямо."
	// directive is how the summary is asked for. It must read as a plain request
	// from a person: a prompt that looks like an instruction to the model
	// ("ты суммаризатор, выполни инструкцию") makes Google AI Mode answer
	// «не удаётся дать ответ» instead of a summary.
	// The length cap is not cosmetic: Coddy cancels a summarizer call after
	// about fifteen seconds, and Google spends most of that time writing the
	// answer, so a long summary never arrives in time while a short one does.
	directive = "Сделай сжатое резюме переписки ниже, чтобы работу над задачей можно было продолжить в новом контексте.\n" +
		"Сохрани в резюме цель и ограничения, принятые решения, важные факты и договорённости, пути к файлам, команды и результаты, а также то, что ещё осталось сделать.\n" +
		"Резюме должно быть кратким: не больше 300 слов. Ответь только текстом резюме."
	// attempts is how many times a refusal or an empty answer is retried in a
	// fresh page: Google AI Mode declines such a request now and then.
	attempts = 3
)

// Config holds the endpoint settings.
type Config struct {
	Port    int
	Token   string
	Timeout time.Duration
	// GoogleBudget bounds how long the endpoint waits for Google AI Mode before
	// it answers with the local digest.
	GoogleBudget time.Duration
	// MaxPromptChars is the AI Mode input limit: a longer request travels as a
	// file instead of the prompt text.
	MaxPromptChars int
	// Home is the Coddy home the request log is written under. An empty home
	// keeps the log off.
	Home string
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
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_SUMMARIZER_GOOGLE_BUDGET_MS"))); err == nil && value > 0 {
		config.GoogleBudget = time.Duration(value) * time.Millisecond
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

	// logMu keeps the lines of one request together in the log file.
	logMu sync.Mutex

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
		title := "## " + role
		if role == "system" {
			// Coddy's compaction rules are material for the reader of the
			// document, not an instruction addressed to Google: as a system
			// prompt they would be read as one and refused.
			title = "## Правила сжатия от Coddy"
		}
		parts = append(parts, title+"\n\n"+content)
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

	prompt := directive
	var attachments []aimode.Attachment
	if s.config.MaxPromptChars > 0 && len([]rune(directive+document)) > s.config.MaxPromptChars {
		prompt = directive + "\n\n" + pointerPrompt
		attachments = []aimode.Attachment{{Name: requestFileName, Data: []byte(document)}}
	} else {
		prompt = directive + "\n\n" + document
	}
	runCtx, cancel := context.WithTimeout(ctx, s.config.Timeout)
	defer cancel()
	// Coddy cancels the whole compaction after about fifteen seconds and may ask
	// for two summaries in a row, so Google gets a short budget: a slow answer
	// turns into the local digest instead of a timeout in Coddy.
	budget := s.googleBudget(len([]rune(document)))
	deadline := time.Now().Add(budget)

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		remaining := time.Until(deadline)
		if remaining < 2*time.Second {
			break
		}
		attemptCtx, attemptCancel := context.WithTimeout(runCtx, remaining)
		answer, err := s.attempt(attemptCtx, prompt, attachments)
		attemptCancel()
		if err == nil {
			return answer, nil
		}
		lastErr = err
		if runCtx.Err() != nil {
			break
		}
		s.logf("summarizer attempt %d of %d failed: %v", attempt, attempts, err)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no time left for a Google summary")
	}
	s.logf("summarizer falls back to the local digest: %v", lastErr)
	return Digest(messages), nil
}

// googleBudget is how long one request may spend waiting for Google AI Mode. A
// large transcript gets less: Coddy waits about fifteen seconds for the whole
// compaction, which may be two summaries in a row.
func (s *Summarizer) googleBudget(documentChars int) time.Duration {
	if s.config.GoogleBudget > 0 {
		return s.config.GoogleBudget
	}
	if documentChars > largeDocumentChars {
		return 4 * time.Second
	}
	return 5 * time.Second
}

// attempt asks Google once in a fresh page and cleans up its answer.
func (s *Summarizer) attempt(ctx context.Context, prompt string, attachments []aimode.Attachment) (string, error) {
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
	result, err := driver.Prompt(ctx, prompt, attachments, nil)
	if err != nil {
		// A composer that kept the query is cleared by a fresh page: retry once
		// there with the same attachments, since the document is the payload the
		// summary cannot be written without.
		if agent.SubmissionFailed(err) && ctx.Err() == nil {
			if resetter, ok := driver.(interface{ Reset() error }); ok {
				if resetErr := resetter.Reset(); resetErr == nil {
					if retry, retryErr := driver.Prompt(ctx, prompt, attachments, nil); retryErr == nil {
						result, err = retry, nil
					}
				}
			}
		}
		if err != nil {
			s.dropDriver()
			return "", err
		}
	}
	if phrase, refused := extract.Refusal(result.Answer, extract.DefaultSelectors()); refused {
		return "", fmt.Errorf("Google declined the summarization: %s", phrase)
	}
	filter := &tools.ToolBlockFilter{}
	answer := strings.TrimSpace(filter.Push(result.Answer) + filter.Finish())
	if answer == "" {
		return "", fmt.Errorf("Google AI Mode returned an empty summary")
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

// logf reports one line both to the configured logger and to the log file.
// Coddy's compaction runs outside any terminal, so the file is the only place
// where a failed summary can be read afterwards.
func (s *Summarizer) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if s.config.Log != nil {
		s.config.Log(line)
	}
	if strings.TrimSpace(s.config.Home) == "" {
		return
	}
	path := LogFile(s.config.Home)
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = fmt.Fprintf(file, "%s %s\n", time.Now().UTC().Format(time.RFC3339), line)
}

// LogFile is where the endpoint appends its request log.
func LogFile(home string) string {
	return filepath.Join(filepath.Dir(StatePath(home)), "summarizer.log")
}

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
