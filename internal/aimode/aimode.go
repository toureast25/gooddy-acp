// Package aimode drives Google AI Mode through the DevTools protocol: it opens
// a target, waits for the composer, types the prompt, submits it and reads the
// answer until Google marks it complete. The page-side selectors mirror
// src/google-ai-mode.js and internal/extract, so the same page is read the same
// way by both implementations.
package aimode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/extract"
	"gooddy-acp/internal/jsonx"
)

var (
	ErrSignIn      = errors.New("Google is not signed in in the browser gooddy-acp uses; sign in there and try again")
	ErrBlocked     = errors.New("Google asked for a CAPTCHA or unusual-traffic check; solve it manually in the shared browser tab")
	ErrNoInput     = errors.New("Google AI Mode input was not found")
	ErrNotAiMode   = errors.New("Google opened a regular search page instead of an AI Mode chat; sign in to Google and open the AI Mode page manually")
	ErrUnavailable = errors.New("Google AI Mode is not available for this browser profile or account; open AI Mode in a signed-in Chrome profile and retry")
)

// Config holds the parts of the Node provider configuration this layer needs.
type Config struct {
	URL            string
	Timeout        time.Duration
	PollInterval   time.Duration
	TabLoadTimeout time.Duration
	InputTimeout   time.Duration
	MaxPromptChars int
	Selectors      extract.Selectors
}

// DefaultConfig mirrors the defaults of src/config.js and reads the same
// environment overrides.
func DefaultConfig() Config {
	config := Config{
		URL:            "https://www.google.com/aimode?udm=50&nfpr=1",
		Timeout:        240 * time.Second,
		PollInterval:   500 * time.Millisecond,
		TabLoadTimeout: 20 * time.Second,
		InputTimeout:   30 * time.Second,
		MaxPromptChars: 8192,
		Selectors:      extract.DefaultSelectors(),
	}
	if value := strings.TrimSpace(os.Getenv("GOODDY_GOOGLE_URL")); value != "" {
		config.URL = value
	}
	config.Timeout = envMilliseconds("GOODDY_TIMEOUT_MS", config.Timeout)
	config.PollInterval = envMilliseconds("GOODDY_POLL_INTERVAL_MS", config.PollInterval)
	config.TabLoadTimeout = envMilliseconds("GOODDY_TAB_LOAD_TIMEOUT_MS", config.TabLoadTimeout)
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_GOOGLE_PROMPT_MAX_CHARS"))); err == nil && value > 0 {
		config.MaxPromptChars = value
	}
	return config
}

func envMilliseconds(name string, fallback time.Duration) time.Duration {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return fallback
	}
	return time.Duration(value) * time.Millisecond
}

func (c Config) withDefaults() Config {
	defaults := DefaultConfig()
	if c.URL == "" {
		c.URL = defaults.URL
	}
	if c.Timeout <= 0 {
		c.Timeout = defaults.Timeout
	}
	if c.PollInterval <= 0 {
		c.PollInterval = defaults.PollInterval
	}
	if c.TabLoadTimeout <= 0 {
		c.TabLoadTimeout = defaults.TabLoadTimeout
	}
	if c.InputTimeout <= 0 {
		c.InputTimeout = defaults.InputTimeout
	}
	if c.MaxPromptChars <= 0 {
		c.MaxPromptChars = defaults.MaxPromptChars
	}
	if c.Selectors.HeadingPattern == nil {
		c.Selectors = defaults.Selectors
	}
	return c
}

// Snapshot is one read of the AI Mode page.
type Snapshot struct {
	URL          string
	Title        string
	ReadyState   string
	Text         string
	Heading      string
	Answer       string
	Markdown     string
	Complete     bool
	InputFound   bool
	InputTag     string
	InputValue   string
	SendFound    bool
	SendDisabled bool
	Generating   bool
	SignIn       bool
}

// Result is a finished answer.
type Result struct {
	Answer   string
	Strategy string
	Complete bool
	URL      string
}

// Browser is one attached AI Mode tab.
type Browser struct {
	client    *cdp.Client
	targetID  string
	sessionID string
	config    Config
}

// Attach creates a blank target and attaches to it with flat sessions.
func Attach(client *cdp.Client, config Config) (*Browser, error) {
	config = config.withDefaults()
	created, err := client.Call("Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		return nil, err
	}
	targetID := jsonx.String(jsonx.Field(created, "targetId"))
	if targetID == "" {
		return nil, errors.New("Chrome created a target but returned no target id")
	}
	attached, err := client.Call("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true})
	if err != nil {
		return nil, err
	}
	sessionID := jsonx.String(jsonx.Field(attached, "sessionId"))
	if sessionID == "" {
		return nil, errors.New("Chrome attached to the target but returned no session id")
	}
	return &Browser{client: client, targetID: targetID, sessionID: sessionID, config: config}, nil
}

// TargetID and SessionID expose the attached identifiers for diagnostics.
func (b *Browser) TargetID() string  { return b.targetID }
func (b *Browser) SessionID() string { return b.sessionID }

// Close closes the tab this browser opened.
func (b *Browser) Close() error {
	_, err := b.client.Call("Target.closeTarget", map[string]any{"targetId": b.targetID})
	return err
}

func (b *Browser) evaluate(script string) (any, error) {
	raw, err := b.client.CallSession(b.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	})
	if err != nil {
		return nil, err
	}
	if details := jsonx.Field(raw, "exceptionDetails"); details != nil {
		description := jsonx.String(jsonx.Field(details, "text"))
		if description == "" {
			description = fmt.Sprint(details)
		}
		return nil, fmt.Errorf("page script failed: %s", description)
	}
	return jsonx.Field(jsonx.Field(raw, "result"), "value"), nil
}

// Snapshot reads the current page state.
func (b *Browser) Snapshot() (Snapshot, error) {
	value, err := b.evaluate(snapshotScript)
	if err != nil {
		return Snapshot{}, err
	}
	object, err := jsonx.Object(value)
	if err != nil {
		return Snapshot{}, fmt.Errorf("page snapshot is not an object: %w", err)
	}
	return Snapshot{
		URL:          jsonx.String(object["url"]),
		Title:        jsonx.String(object["title"]),
		ReadyState:   jsonx.String(object["readyState"]),
		Text:         jsonx.String(object["text"]),
		Heading:      jsonx.String(object["heading"]),
		Answer:       jsonx.String(object["answer"]),
		Markdown:     jsonx.String(object["markdown"]),
		Complete:     jsonx.Bool(object["complete"]),
		InputFound:   jsonx.Bool(object["inputFound"]),
		InputTag:     jsonx.String(object["inputTag"]),
		InputValue:   jsonx.String(object["inputValue"]),
		SendFound:    jsonx.Bool(object["sendFound"]),
		SendDisabled: jsonx.Bool(object["sendDisabled"]),
		Generating:   jsonx.Bool(object["generating"]),
		SignIn:       jsonx.Bool(object["signIn"]),
	}, nil
}

// ResumeThread opens a saved thread address and reports whether the
// conversation really came back. Google answers a live thread with its previous
// turns; an expired or unknown one leaves an empty AI Mode page, which must not
// be mistaken for a restored dialogue — the next prompt would otherwise answer
// with no idea of what was said before.
func (b *Browser) ResumeThread(threadURL, marker string) (bool, error) {
	if !IsThreadURL(threadURL) {
		return false, fmt.Errorf("not a dialogue address: %s", threadURL)
	}
	if err := b.Navigate(threadURL); err != nil {
		return false, err
	}
	deadline := time.Now().Add(b.config.TabLoadTimeout)
	for time.Now().Before(deadline) {
		snapshot, err := b.Snapshot()
		if err == nil {
			if snapshot.SignIn {
				return false, ErrSignIn
			}
			if snapshot.ReadyState != "loading" {
				if strings.TrimSpace(marker) != "" && strings.Contains(snapshot.Text, marker) {
					return true, nil
				}
				if strings.TrimSpace(snapshot.Answer) != "" {
					return true, nil
				}
			}
		}
		if !sleepContext(context.Background(), b.config.PollInterval) {
			break
		}
	}
	return false, nil
}

func isBlankURL(value string) bool {
	trimmed := strings.TrimSpace(value)
	return trimmed == "" || strings.EqualFold(trimmed, "about:blank")
}

// Navigate opens the given URL and waits for the document to leave about:blank.
func (b *Browser) Navigate(url string) error {
	if _, err := b.client.CallSession(b.sessionID, "Page.navigate", map[string]any{"url": url}); err != nil {
		return err
	}
	deadline := time.Now().Add(b.config.TabLoadTimeout)
	lastURL := ""
	for time.Now().Before(deadline) {
		snapshot, err := b.Snapshot()
		if err == nil {
			lastURL = snapshot.URL
			if !isBlankURL(snapshot.URL) && snapshot.ReadyState != "loading" {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("tab stayed on %s for %s; Google AI Mode did not load", valueOr(lastURL, "about:blank"), b.config.TabLoadTimeout)
}

func valueOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func (b *Browser) waitForInput(ctx context.Context) (Snapshot, error) {
	deadline := time.Now().Add(b.config.InputTimeout)
	var last Snapshot
	for time.Now().Before(deadline) {
		snapshot, err := b.Snapshot()
		if err == nil {
			last = snapshot
			if snapshot.SignIn {
				return snapshot, ErrSignIn
			}
			if extract.Blocked(snapshot.Text, b.config.Selectors) {
				return snapshot, ErrBlocked
			}
			if looksLikeRegularSearch(snapshot.Text) {
				return snapshot, ErrNotAiMode
			}
			if aiModeUnavailable(snapshot.Text) {
				return snapshot, ErrUnavailable
			}
			if snapshot.InputFound {
				return snapshot, nil
			}
		}
		if !sleepContext(ctx, 150*time.Millisecond) {
			return last, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return last, err
	}
	return last, fmt.Errorf("%w: url=%s title=%q signIn=%t text=%q", ErrNoInput,
		valueOr(last.URL, b.config.URL), last.Title, last.SignIn, preview(last.Text, 300))
}

// sleepContext waits for the duration unless the context ends first. It
// reports whether the sleep completed.
func sleepContext(ctx context.Context, duration time.Duration) bool {
	if ctx == nil {
		time.Sleep(duration)
		return true
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func looksLikeRegularSearch(text string) bool {
	lower := strings.ToLower(text)
	overview := strings.Contains(lower, "обзор от ии") || strings.Contains(lower, "ai overview")
	chat := strings.Contains(lower, "чат в режиме ии") || strings.Contains(lower, "ai mode chat") ||
		strings.Contains(lower, "ai mode conversation")
	return overview && !chat
}

func aiModeUnavailable(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "режим ии пока недоступен") ||
		strings.Contains(lower, "ai mode is not available for your device or account") ||
		strings.Contains(lower, "ai mode isn't available for your device or account")
}

func preview(value string, limit int) string {
	text := normalizeSpace(value)
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

func (b *Browser) focusInput() error {
	value, err := b.evaluate(focusScript)
	if err != nil {
		return err
	}
	if !jsonx.Bool(jsonx.Field(value, "found")) {
		return ErrNoInput
	}
	return nil
}

func (b *Browser) clickSend() bool {
	value, err := b.evaluate(clickSendScript)
	if err != nil {
		return false
	}
	return jsonx.Bool(jsonx.Field(value, "found"))
}

func (b *Browser) pressEnter() error {
	params := map[string]any{
		"key":                   "Enter",
		"code":                  "Enter",
		"windowsVirtualKeyCode": 13,
		"nativeVirtualKeyCode":  13,
		"text":                  "\r",
		"unmodifiedText":        "\r",
	}
	params["type"] = "keyDown"
	if _, err := b.client.CallSession(b.sessionID, "Input.dispatchKeyEvent", params); err != nil {
		return err
	}
	params["type"] = "keyUp"
	delete(params, "text")
	delete(params, "unmodifiedText")
	_, err := b.client.CallSession(b.sessionID, "Input.dispatchKeyEvent", params)
	return err
}

func (b *Browser) answerOf(snapshot Snapshot) string {
	// The serialized answer block is the primary source: it keeps paragraphs,
	// lists and links, while the inline [data-subtree="aimfl"] spans only carry
	// the first fragment of a multi-paragraph answer.
	if markdown := strings.TrimSpace(snapshot.Markdown); markdown != "" {
		headings := countAnswerHeadings(markdown, b.config.Selectors.HeadingPattern)
		if headings <= 1 {
			if body := extract.LatestResponse(markdown, b.config.Selectors); body != "" {
				return extract.CleanAnswerText(body)
			}
			if headings == 0 {
				return extract.CleanAnswerText(markdown)
			}
		}
	}
	if answer := strings.TrimSpace(snapshot.Answer); answer != "" {
		return extract.CleanAnswerText(answer)
	}
	return extract.CleanAnswerText(extract.LatestResponse(snapshot.Text, b.config.Selectors))
}

func (b *Browser) strategyOf(snapshot Snapshot) string {
	if strings.TrimSpace(snapshot.Markdown) != "" || strings.TrimSpace(snapshot.Answer) != "" {
		return "primary"
	}
	if extract.LatestResponse(snapshot.Text, b.config.Selectors) != "" {
		return "text"
	}
	return "none"
}

// countAnswerHeadings counts response headings in a serialized answer, the way
// countAnswerHeadings does on the Node side. Several headings mean the block
// spans a whole conversation, so the page text decides which answer is latest.
func countAnswerHeadings(text string, pattern interface{ MatchString(string) bool }) int {
	count := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		trimmed := strings.TrimSpace(line)
		hashes := 0
		for hashes < len(trimmed) && hashes < 6 && trimmed[hashes] == '#' {
			hashes++
		}
		if hashes > 0 && hashes < len(trimmed) && (trimmed[hashes] == ' ' || trimmed[hashes] == '\t') {
			trimmed = strings.TrimSpace(trimmed[hashes:])
		}
		if pattern.MatchString(trimmed) {
			count++
		}
	}
	return count
}

func normalizeSpace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func (b *Browser) accepted(snapshot, before Snapshot, baseline, prompt string) bool {
	if !isBlankURL(snapshot.URL) && snapshot.URL != before.URL {
		return true
	}
	if snapshot.Generating {
		return true
	}
	if answer := b.answerOf(snapshot); answer != "" && answer != baseline {
		return true
	}
	return strings.TrimSpace(snapshot.InputValue) == "" && strings.TrimSpace(prompt) != ""
}

// Ask types one prompt, submits it and waits for the answer. onChunk, when set,
// receives growing answer prefixes.
func (b *Browser) Ask(prompt string, onChunk func(string)) (Result, error) {
	return b.AskContext(context.Background(), prompt, onChunk)
}

// AskContext is Ask with cancellation: when ctx ends the polling stops and the
// context error is returned.
func (b *Browser) AskContext(ctx context.Context, prompt string, onChunk func(string)) (Result, error) {
	return b.AskAttachments(ctx, prompt, nil, onChunk)
}

// AskAttachments uploads files to the composer before typing the prompt. When
// the page has no attachment channel, small text payloads are inlined into the
// prompt itself, mirroring prompt() in src/google-ai-mode.js.
func (b *Browser) AskAttachments(ctx context.Context, prompt string, attachments []Attachment, onChunk func(string)) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if b.config.MaxPromptChars > 0 && utf8.RuneCountInString(prompt) > b.config.MaxPromptChars {
		return Result{}, fmt.Errorf(
			"Google AI Mode: текст запроса %d символов при лимите %d (GOODDY_GOOGLE_PROMPT_MAX_CHARS). Приложите запрос файлом или сократите его",
			utf8.RuneCountInString(prompt), b.config.MaxPromptChars)
	}
	if strings.TrimSpace(prompt) == "" {
		return Result{}, errors.New("prompt is empty")
	}
	if _, err := b.waitForInput(ctx); err != nil {
		return Result{}, err
	}
	if len(attachments) > 0 {
		if err := b.uploadAttachments(ctx, attachments); err != nil {
			inline := inlineAttachments(attachments, inlineBudget)
			if inline == "" || (b.config.MaxPromptChars > 0 && utf8.RuneCountInString(prompt)+utf8.RuneCountInString(inline) > b.config.MaxPromptChars) {
				return Result{}, err
			}
			prompt = inline + prompt
		}
	}
	return b.submit(ctx, prompt, onChunk)
}

// submit runs one turn on a composer that is already focused and populated
// with the files for this prompt.
func (b *Browser) submit(ctx context.Context, prompt string, onChunk func(string)) (Result, error) {
	before, err := b.Snapshot()
	if err != nil {
		return Result{}, err
	}
	baseline := b.answerOf(before)
	if err := b.focusInput(); err != nil {
		return Result{}, err
	}
	if _, err := b.evaluate(clearScript); err != nil {
		return Result{}, err
	}
	if _, err := b.client.CallSession(b.sessionID, "Input.insertText", map[string]any{"text": prompt}); err != nil {
		return Result{}, err
	}
	if !sleepContext(ctx, 150*time.Millisecond) {
		return Result{}, ctx.Err()
	}
	typed, snapshotErr := b.Snapshot()
	if snapshotErr != nil || !strings.Contains(normalizeSpace(typed.InputValue), normalizeSpace(prompt)) {
		literal, encodeErr := jsonx.Encode(prompt)
		if encodeErr != nil {
			return Result{}, encodeErr
		}
		if _, err := b.evaluate(setValueScript(string(literal))); err != nil {
			return Result{}, err
		}
	}

	sent := false
	for attempt := 0; attempt < 20; attempt++ {
		snapshot, err := b.Snapshot()
		if err == nil && snapshot.SendFound && !snapshot.SendDisabled && b.clickSend() {
			sent = true
			break
		}
		if !sleepContext(ctx, 50*time.Millisecond) {
			return Result{}, ctx.Err()
		}
	}
	if !sent {
		if err := b.pressEnter(); err != nil {
			return Result{}, err
		}
	}

	accepted := false
	submitted := time.Now()
	retries := 0
	submitDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(submitDeadline) {
		if !sleepContext(ctx, 200*time.Millisecond) {
			return Result{}, ctx.Err()
		}
		snapshot, err := b.Snapshot()
		if err != nil {
			continue
		}
		if snapshot.SignIn {
			return Result{}, ErrSignIn
		}
		if extract.Blocked(snapshot.Text, b.config.Selectors) {
			return Result{}, ErrBlocked
		}
		if looksLikeRegularSearch(snapshot.Text) {
			return Result{}, ErrNotAiMode
		}
		if aiModeUnavailable(snapshot.Text) {
			return Result{}, ErrUnavailable
		}
		if b.accepted(snapshot, before, baseline, prompt) {
			accepted = true
			break
		}
		if retries < 2 && time.Since(submitted) > 3*time.Second && strings.TrimSpace(snapshot.InputValue) == strings.TrimSpace(prompt) {
			retries++
			submitted = time.Now()
			if !b.clickSend() {
				if err := b.pressEnter(); err != nil {
					return Result{}, err
				}
			}
		}
	}
	if !accepted {
		return Result{}, errors.New("Google did not accept the programmatic submission: the query did not leave the input and no AI Mode turn started")
	}

	deadline := time.Now().Add(b.config.Timeout)
	previous := baseline
	stable := 0
	streamed := ""
	var last Snapshot
	for time.Now().Before(deadline) {
		if !sleepContext(ctx, b.config.PollInterval) {
			return Result{}, ctx.Err()
		}
		snapshot, err := b.Snapshot()
		if err != nil {
			continue
		}
		last = snapshot
		if snapshot.SignIn {
			return Result{}, ErrSignIn
		}
		if extract.Blocked(snapshot.Text, b.config.Selectors) {
			return Result{}, ErrBlocked
		}
		if looksLikeRegularSearch(snapshot.Text) {
			return Result{}, ErrNotAiMode
		}
		if aiModeUnavailable(snapshot.Text) {
			return Result{}, ErrUnavailable
		}
		answer := b.answerOf(snapshot)
		if answer == "" || answer == baseline {
			continue
		}
		// Google marks the block complete even while text is still arriving, so a
		// single stable poll is not enough: an early finish cuts the answer in the
		// middle of a sentence. The footer is trusted after one stable poll, the
		// "not generating" guess only after four.
		// Only the footer counts as a real finish: Google sets data-complete on
		// the container while the text is still growing, and trusting it cut
		// answers after the first word.
		finished := extract.Complete(snapshot.Text, b.config.Selectors)
		done := finished || (!snapshot.Generating && stable >= 4)
		if onChunk != nil && strings.HasPrefix(answer, streamed) && len(answer) > len(streamed) {
			onChunk(answer[len(streamed):])
			streamed = answer
		}
		if answer == previous {
			stable++
		} else {
			stable = 0
		}
		previous = answer
		if done {
			if onChunk != nil && len(answer) > len(streamed) {
				onChunk(answer[len(streamed):])
			}
			// Only an address carrying a thread token reopens this dialogue:
			// the address bar first, because it is the live one, then a sidebar
			// entry. A plain search URL would start a new conversation, so an
			// empty URL is better than a misleading link.
			url := ""
			if IsThreadURL(snapshot.URL) {
				url = snapshot.URL
			} else if link := b.ConversationLink(); IsThreadURL(link) {
				url = link
			}
			return Result{Answer: answer, Strategy: b.strategyOf(snapshot), Complete: true, URL: url}, nil
		}
	}
	return Result{}, fmt.Errorf("Google AI Mode did not finish within %s (url=%s, input=%t, generating=%t, strategy=%s)",
		b.config.Timeout, valueOr(last.URL, "unknown"), last.InputFound, last.Generating, b.strategyOf(last))
}
