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
	// SettleWindow is how long the answer text must stay unchanged while Google
	// is not generating before it is taken as finished. Google pauses for many
	// seconds before it streams a long code block, and a short window ended the
	// answer on its first paragraph.
	SettleWindow time.Duration
	// AttachmentUpload picks the channel files go through: "browser" (the
	// default) fills Google's own input through DevTools, "native" raises the
	// Windows file dialog Google opens for its attachment control. The dialog
	// needs the Chrome window on screen, so it is never used unless asked for.
	AttachmentUpload string
	Selectors        extract.Selectors
	// Log receives the diagnostics of one answer wait, when set.
	Log func(string)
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
		MaxPromptChars:   8192,
		SettleWindow:     30 * time.Second,
		AttachmentUpload: "browser",
		Selectors:        extract.DefaultSelectors(),
	}
	if value := strings.TrimSpace(os.Getenv("GOODDY_GOOGLE_URL")); value != "" {
		config.URL = value
	}
	config.Timeout = envMilliseconds("GOODDY_TIMEOUT_MS", config.Timeout)
	config.PollInterval = envMilliseconds("GOODDY_POLL_INTERVAL_MS", config.PollInterval)
	config.TabLoadTimeout = envMilliseconds("GOODDY_TAB_LOAD_TIMEOUT_MS", config.TabLoadTimeout)
	config.SettleWindow = envMilliseconds("GOODDY_ANSWER_SETTLE_MS", config.SettleWindow)
	if value := strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_ATTACHMENT_UPLOAD"))); value == "native" || value == "browser" {
		config.AttachmentUpload = value
	}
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
	if c.SettleWindow <= 0 {
		c.SettleWindow = defaults.SettleWindow
	}
	if c.AttachmentUpload == "" {
		c.AttachmentUpload = defaults.AttachmentUpload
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
	Chips        int
	Uploading    bool
	// Settled marks a finished answer: Google shows its action bar and the
	// "Попробовать без персонализации" footer in the answer block only once the
	// text is whole. data-complete is no longer set by the page.
	Settled      bool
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
	// uploads are the temporary directories of the files handed to Google in
	// this turn. They live until the turn is over: Chrome reads a file's bytes
	// while the prompt is sent, so removing it on the first chip shows Google an
	// attachment that is already unavailable.
	uploads []string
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
	b.releaseUploads()
	_, err := b.client.Call("Target.closeTarget", map[string]any{"targetId": b.targetID})
	return err
}

// releaseUploads removes the temporary attachment files of the finished turn.
func (b *Browser) releaseUploads() {
	for _, directory := range b.uploads {
		_ = os.RemoveAll(directory)
	}
	b.uploads = nil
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
		Settled:      jsonx.Bool(object["settled"]),
		Chips:        int(jsonx.Int(object["chips"])),
		Uploading:    jsonx.Bool(object["uploading"]),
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
	var lastErr error
	// Two loads: after an idle a thread page sometimes lands half-loaded or on an
	// empty AI Mode screen, and the second load opens it. Giving up on the first
	// miss silently moves the chat into a new dialogue, which loses the whole
	// conversation, so the retry is cheaper than that.
	for attempt := 0; attempt < threadOpenAttempts; attempt++ {
		if err := b.Navigate(threadURL); err != nil {
			lastErr = err
			continue
		}
		restored, err := b.threadLoaded(marker)
		if err != nil || restored {
			return restored, err
		}
	}
	return false, lastErr
}

// threadOpenAttempts is how many loads a saved thread gets before the provider
// admits that Google no longer shows it.
const threadOpenAttempts = 2

// threadLoaded waits for the thread on the page to show its content: the saved
// marker, or any answer at all. The markdown counts as an answer too, because
// the plain fragment of a long answer can be empty while the answer is there.
func (b *Browser) threadLoaded(marker string) (bool, error) {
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
				if strings.TrimSpace(snapshot.Answer) != "" || strings.TrimSpace(snapshot.Markdown) != "" {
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

// ThreadTurn is one question-and-answer pair of a Google AI Mode thread as the
// page holds it: the question Google recorded and the answer body.
type ThreadTurn struct {
	Question string
	Answer   string
}

// ReadThread reads every turn of the thread the tab is showing. A Coddy chat
// that is reopened from history is restored from this list: the answers Google
// kept are whole, even when Coddy's copy came back cut.
func (b *Browser) ReadThread() ([]ThreadTurn, error) {
	value, err := b.evaluate(threadScript)
	if err != nil {
		return nil, err
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("thread script returned no list")
	}
	turns := make([]ThreadTurn, 0, len(items))
	for _, item := range items {
		object, objectErr := jsonx.Object(item)
		if objectErr != nil {
			continue
		}
		heading := jsonx.String(object["heading"])
		markdown := strings.TrimSpace(jsonx.String(object["markdown"]))
		answer := strings.TrimSpace(extract.CleanAnswerText(threadAnswerBody(markdown, b.config.Selectors)))
		turns = append(turns, ThreadTurn{Question: questionOf(heading), Answer: answer})
	}
	return turns, nil
}

// threadAnswerBody drops the response heading of one block and keeps its text.
func threadAnswerBody(markdown string, selectors extract.Selectors) string {
	if body := extract.LatestResponse(markdown, selectors); strings.TrimSpace(body) != "" {
		return body
	}
	lines := strings.Split(markdown, "\n")
	if len(lines) > 1 && strings.HasPrefix(strings.TrimSpace(lines[0]), "#") {
		return strings.Join(lines[1:], "\n")
	}
	return markdown
}

// questionOf reads the question out of a response heading, which Google writes
// as «Ответ в режиме ИИ, ..., исходный запрос: "..."». A heading without a
// question yields an empty string: the turn then matches by order only.
func questionOf(heading string) string {
	for _, marker := range []string{"исходный запрос:", "original query:", "original prompt:"} {
		index := strings.Index(strings.ToLower(heading), marker)
		if index < 0 {
			continue
		}
		rest := strings.TrimSpace(heading[index+len(marker):])
		for _, quote := range []string{`"`, `«`, `“`} {
			if !strings.HasPrefix(rest, quote) {
				continue
			}
			closing := map[string]string{`"`: `"`, `«`: `»`, `“`: `”`}[quote]
			rest = rest[len(quote):]
			if end := strings.Index(rest, closing); end >= 0 {
				return strings.TrimSpace(rest[:end])
			}
		}
		return strings.TrimSpace(strings.Trim(rest, `"'`))
	}
	return ""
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

// answerDone decides whether this poll ends the wait. Google marks a whole
// answer on the block itself (Complete) and prints its action bar only for a
// finished one (Settled); the stop button is not visible in this layout at all,
// so silence is the last resort and counts only when the text looks whole.
func answerDone(footer bool, snapshot Snapshot, answer string, stable int, unchanged, window time.Duration) bool {
	if footer || ((snapshot.Complete || snapshot.Settled) && stable >= 1) {
		return true
	}
	if snapshot.Generating || stable < 2 || unchanged < window {
		return false
	}
	// Google goes quiet for many seconds while the model writes a long code
	// block. Taking that quiet for the end of the answer cut it before the code.
	return wholeAnswer(answer)
}

// wholeAnswer reports whether the text could be a whole answer: no code block
// left open, no line that plainly continues.
func wholeAnswer(answer string) bool {
	trimmed := strings.TrimSpace(answer)
	if trimmed == "" {
		return false
	}
	if strings.Count(trimmed, "```")%2 != 0 {
		return false
	}
	last := trimmed
	if index := strings.LastIndex(trimmed, "\n"); index >= 0 {
		last = strings.TrimSpace(trimmed[index+1:])
	}
	unfinished := []string{":", ",", "(", "—", "-", "*", "«"}
	if strings.HasPrefix(last, "#") {
		return false
	}
	for _, tail := range unfinished {
		if strings.HasSuffix(last, tail) {
			return false
		}
	}
	return true
}

// logAnswerWait records why the wait loop took the answer as finished: the
// numbers tell an early finish from a real one in the debug log.
func (b *Browser) logAnswerWait(snapshot Snapshot, answer string, stable int, unchanged time.Duration, footer bool) {
	if b.config.Log == nil {
		return
	}
	b.config.Log(fmt.Sprintf("answer ready: settled=%t footer=%t generating=%t stable=%d unchanged=%s chars=%d",
		snapshot.Settled, footer, snapshot.Generating, stable, unchanged.Round(time.Millisecond), len(answer)))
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
		// The block may still cover the whole dialogue: Google keeps every
		// answer under one parent in some layouts. The part after the last
		// response heading is the answer to this turn, whatever the block holds.
		if body := extract.LatestResponse(markdown, b.config.Selectors); body != "" {
			return extract.CleanAnswerText(body)
		}
		if headings == 0 {
			return extract.CleanAnswerText(markdown)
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
		// The uploaded files stay on disk until the turn is over: Chrome reads
		// them while the prompt is sent.
		defer b.releaseUploads()
	}
	return b.submit(ctx, prompt, onChunk)
}

const (
	// submitWindow is how long a prompt may take to leave the composer. Google
	// enables Send late after an upload, so this is far longer than one click.
	submitWindow = 25 * time.Second
	// retypeAfter is when the composer is cleared and refilled: a stale field
	// keeps the text without ever starting a turn.
	retypeAfter = 6 * time.Second
	// clickInterval spaces the repeated Send clicks inside the window.
	clickInterval = 1500 * time.Millisecond
	// pollStep is the snapshot cadence while waiting for the turn to start.
	pollStep = 200 * time.Millisecond
	// sendableTimeout is how long a fresh composer may need before it accepts a
	// prompt at all, used after an upload finished.
	sendableTimeout = 10 * time.Second
)

// typePrompt clears the composer, types the prompt and makes sure the field
// really holds it. The first attempt and the retype fallback share it, so a
// stale field is handled in one place.
func (b *Browser) typePrompt(ctx context.Context, prompt string) error {
	if err := b.focusInput(); err != nil {
		return err
	}
	if _, err := b.evaluate(clearScript); err != nil {
		return err
	}
	if _, err := b.client.CallSession(b.sessionID, "Input.insertText", map[string]any{"text": prompt}); err != nil {
		return err
	}
	if !sleepContext(ctx, 150*time.Millisecond) {
		return ctx.Err()
	}
	typed, err := b.Snapshot()
	if err == nil && promptInInput(typed, prompt) {
		return nil
	}
	literal, encodeErr := jsonx.Encode(prompt)
	if encodeErr != nil {
		return encodeErr
	}
	_, err = b.evaluate(setValueScript(string(literal)))
	return err
}

// promptInInput reports that the composer still holds this prompt, which is
// what makes another click or a retype worthwhile.
func promptInInput(snapshot Snapshot, prompt string) bool {
	value := normalizeSpace(snapshot.InputValue)
	wanted := normalizeSpace(prompt)
	if value == "" || wanted == "" {
		return false
	}
	return value == wanted || strings.Contains(value, wanted)
}

// submissionError says what the composer did instead of sending, so the person
// knows whether the query stayed in the field with a disabled button before
// opening the shared tab.
func submissionError(last Snapshot, prompt string) error {
	reason := "the query did not leave the input and no AI Mode turn started"
	switch {
	case last.SendFound && last.SendDisabled:
		reason = "the composer kept the query and its Send button stayed disabled"
	case last.SendFound && promptInInput(last, prompt):
		reason = "the composer kept the query and accepted no click"
	case !promptInInput(last, prompt):
		reason = "the query left the input, but no AI Mode turn started"
	}
	details := make([]string, 0, 3)
	if last.SendFound {
		details = append(details, "send button present")
	} else {
		details = append(details, "no send button")
	}
	if last.Chips > 0 {
		details = append(details, fmt.Sprintf("attachments: %d", last.Chips))
	}
	if last.Uploading {
		details = append(details, "an upload is still running")
	}
	return fmt.Errorf("Google did not accept the programmatic submission: %s (%s). Inspect the shared tab before retrying",
		reason, strings.Join(details, ", "))
}

// submit runs one turn on a composer that is already focused and populated
// with the files for this prompt.
func (b *Browser) submit(ctx context.Context, prompt string, onChunk func(string)) (Result, error) {
	before, err := b.Snapshot()
	if err != nil {
		return Result{}, err
	}
	baseline := b.answerOf(before)
	if err := b.typePrompt(ctx, prompt); err != nil {
		return Result{}, err
	}

	// Send is the only way into a turn: this composer does not submit on a plain
	// Enter, so Enter stays an extra gesture beside the click. The ladder is
	// time-driven instead of counted, because Google enables the button many
	// seconds after an upload and a retry counter ran out long before that.
	accepted := false
	var last Snapshot
	started := time.Now()
	deadline := started.Add(submitWindow)
	retyped := false
	nextAttempt := time.Time{}
	for time.Now().Before(deadline) {
		if !sleepContext(ctx, pollStep) {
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
		if b.accepted(snapshot, before, baseline, prompt) {
			accepted = true
			break
		}
		if !promptInInput(snapshot, prompt) {
			continue
		}
		// A stale composer keeps the text without ever starting a turn: clear
		// and refill it once per attempt, then click again.
		if !retyped && time.Since(started) > retypeAfter {
			retyped = true
			if err := b.typePrompt(ctx, prompt); err != nil {
				return Result{}, err
			}
			nextAttempt = time.Now().Add(clickInterval)
			continue
		}
		if time.Now().Before(nextAttempt) {
			continue
		}
		nextAttempt = time.Now().Add(clickInterval)
		if snapshot.SendFound && !snapshot.SendDisabled && b.clickSend() {
			continue
		}
		// No enabled Send: Enter is the only gesture left, and it never submits
		// this composer on its own, so the loop keeps looking for the button.
		_ = b.pressEnter()
	}
	if !accepted {
		return Result{}, submissionError(last, prompt)
	}

	answerDeadline := time.Now().Add(b.config.Timeout)
	previous := baseline
	stable := 0
	stableSince := time.Now()
	streamed := ""
	for time.Now().Before(answerDeadline) {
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
		if answer == previous {
			stable++
		} else {
			previous = answer
			stable = 0
			stableSince = time.Now()
		}
		// Three ways to know the answer is whole. The block Google marks complete
		// and its action bar (Settled) are the real ones: both flip only with the
		// last piece of the answer, while the stop button is not visible in this
		// layout at all. Silence is the last resort and needs the text to look
		// whole, because Google goes quiet for many seconds before a long code
		// block, and that quiet once ended the answer on its first paragraph.
		finished := extract.Complete(snapshot.Text, b.config.Selectors)
		done := answerDone(finished, snapshot, answer, stable, time.Since(stableSince), b.config.SettleWindow)
		if onChunk != nil && strings.HasPrefix(answer, streamed) && len(answer) > len(streamed) {
			onChunk(answer[len(streamed):])
			streamed = answer
		}
		if done {
			b.logAnswerWait(snapshot, answer, stable, time.Since(stableSince), finished)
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
