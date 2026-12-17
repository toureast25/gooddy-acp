package summarizer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"gooddy-acp/internal/agent"
	"gooddy-acp/internal/aimode"
)

type fakeDriver struct {
	prompts     []string
	attachments [][]aimode.Attachment
	answer      string
	promptErr   error
	resets      int
	closed      bool
}

func (d *fakeDriver) Prompt(ctx context.Context, prompt string, attachments []aimode.Attachment, onChunk func(string)) (aimode.Result, error) {
	d.prompts = append(d.prompts, prompt)
	d.attachments = append(d.attachments, attachments)
	if d.promptErr != nil {
		return aimode.Result{}, d.promptErr
	}
	return aimode.Result{Answer: d.answer, Complete: true}, nil
}

func (d *fakeDriver) Reset() error {
	d.resets++
	return nil
}

func (d *fakeDriver) Close() error {
	d.closed = true
	return nil
}

type fakeFactory struct {
	driver  *fakeDriver
	created int
}

func (f *fakeFactory) New(ctx context.Context) (agent.Driver, error) {
	f.created++
	return f.driver, nil
}

func startEndpoint(t *testing.T, driver *fakeDriver, maxPromptChars int) (*Summarizer, string) {
	t.Helper()
	port := freePort(t)
	server := NewServer(New(Config{Port: port, MaxPromptChars: maxPromptChars, Timeout: 5 * time.Second}, &fakeFactory{driver: driver}))
	if err := server.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server.summarizer, fmt.Sprintf("http://127.0.0.1:%d", server.Port())
}

// freePort keeps the test endpoint off the port the real summarizer listens on:
// a running provider would otherwise collide with the test.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	return port
}

func post(t *testing.T, url string, token string, body string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(payload)
}

func completionBody(stream bool, includeUsage bool, transcript string) string {
	return fmt.Sprintf(`{
		"model": %q,
		"stream": %t,
		"stream_options": {"include_usage": %t},
		"messages": [
			{"role": "system", "content": "You are compacting the conversation history."},
			{"role": "user", "content": %q}
		]
	}`, ModelID, stream, includeUsage, transcript)
}

func TestEndpointReportsItselfAndItsModel(t *testing.T) {
	_, base := startEndpoint(t, &fakeDriver{answer: "сводка"}, 8192)

	response, err := http.Get(base + "/health")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(payload), serviceName) {
		t.Fatalf("/health = %s", payload)
	}

	request, _ := http.NewRequest(http.MethodGet, base+"/v1/models", nil)
	request.Header.Set("Authorization", "Bearer "+DefaultToken)
	models, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ = io.ReadAll(models.Body)
	models.Body.Close()
	var decoded struct {
		Data []struct {
			ID            string `json:"id"`
			ContextLength int    `json:"context_length"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("model list is not JSON: %v (%s)", err, payload)
	}
	if len(decoded.Data) != 1 || decoded.Data[0].ID != ModelID || decoded.Data[0].ContextLength != ContextWindow {
		t.Fatalf("model list = %s", payload)
	}
}

// The summary Coddy gets comes back as a chat completion, and Google saw the
// instruction and the transcript as one document.
func TestCompletionAnswersWithTheSummary(t *testing.T) {
	driver := &fakeDriver{answer: "## Compacted context\nработа идёт"}
	_, base := startEndpoint(t, driver, 8192)

	response, body := post(t, base+"/v1/chat/completions", DefaultToken, completionBody(false, false, "## User\nпривет"))
	if response.StatusCode != 200 {
		t.Fatalf("status %d: %s", response.StatusCode, body)
	}
	var decoded struct {
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("answer is not JSON: %v (%s)", err, body)
	}
	if decoded.Object != "chat.completion" || decoded.Model != ModelID {
		t.Fatalf("answer = %s", body)
	}
	if len(decoded.Choices) != 1 || decoded.Choices[0].Message.Content != "## Compacted context\nработа идёт" {
		t.Fatalf("choices = %+v", decoded.Choices)
	}
	if decoded.Choices[0].Message.Role != "assistant" || decoded.Choices[0].FinishReason != "stop" {
		t.Fatalf("choices = %+v", decoded.Choices)
	}
	if decoded.Usage.TotalTokens == 0 {
		t.Fatalf("usage = %+v", decoded.Usage)
	}
	if len(driver.prompts) != 1 {
		t.Fatalf("Google saw %d prompts", len(driver.prompts))
	}
	document := driver.prompts[0]
	for _, want := range []string{"You are compacting the conversation history.", "## user", "привет"} {
		if !strings.Contains(document, want) {
			t.Fatalf("document is missing %q: %q", want, document)
		}
	}
	if driver.resets != 1 {
		t.Fatalf("resets = %d, want a fresh page before the request", driver.resets)
	}
}

// Coddy may ask for a stream; the deltas carry the same summary.
func TestCompletionStreamsTheSummary(t *testing.T) {
	driver := &fakeDriver{answer: "сводка целиком"}
	_, base := startEndpoint(t, driver, 8192)

	response, body := post(t, base+"/v1/chat/completions", DefaultToken, completionBody(true, true, "## User\nпривет"))
	if response.StatusCode != 200 {
		t.Fatalf("status %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content type = %q", response.Header.Get("Content-Type"))
	}
	for _, want := range []string{
		`"object":"chat.completion.chunk"`,
		`"content":"сводка целиком"`,
		`"finish_reason":"stop"`,
		`"usage"`,
		"data: [DONE]",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("stream is missing %q: %s", want, body)
		}
	}
}

// The endpoint is loopback-only, and a wrong key must not reach Google.
func TestCompletionRequiresTheToken(t *testing.T) {
	driver := &fakeDriver{answer: "сводка"}
	_, base := startEndpoint(t, driver, 8192)

	response, body := post(t, base+"/v1/chat/completions", "wrong", completionBody(false, false, "привет"))
	if response.StatusCode != 401 {
		t.Fatalf("status %d: %s", response.StatusCode, body)
	}
	if len(driver.prompts) != 0 {
		t.Fatalf("Google was asked without a valid key: %v", driver.prompts)
	}
}

// A transcript longer than the AI Mode input limit travels as a file, and the
// field keeps a short pointer.
func TestLongRequestTravelsAsAnAttachment(t *testing.T) {
	driver := &fakeDriver{answer: "сводка"}
	_, base := startEndpoint(t, driver, 200)
	transcript := "## User\n" + strings.Repeat("длинный текст ", 60)

	response, body := post(t, base+"/v1/chat/completions", DefaultToken, completionBody(false, false, transcript))
	if response.StatusCode != 200 {
		t.Fatalf("status %d: %s", response.StatusCode, body)
	}
	if len(driver.prompts) != 1 || !strings.Contains(driver.prompts[0], requestFileName) {
		t.Fatalf("prompt = %v", driver.prompts)
	}
	if len(driver.attachments) != 1 || len(driver.attachments[0]) != 1 {
		t.Fatalf("attachments = %v", driver.attachments)
	}
	attachment := driver.attachments[0][0]
	if attachment.Name != requestFileName || !strings.Contains(string(attachment.Data), "длинный текст") {
		t.Fatalf("attachment = %q (%d bytes)", attachment.Name, len(attachment.Data))
	}
}

// A browser that cannot answer must not fail the compaction: Coddy cancels the
// whole thing after fifteen seconds, so the endpoint answers with the local
// digest of the transcript instead of an error.
func TestBrowserFailureFallsBackToTheLocalDigest(t *testing.T) {
	driver := &fakeDriver{promptErr: fmt.Errorf("Google is not signed in")}
	_, base := startEndpoint(t, driver, 8192)

	response, body := post(t, base+"/v1/chat/completions", DefaultToken, completionBody(false, false, "Goal: ship the build\nОсталось: прогнать тесты"))
	if response.StatusCode != 200 {
		t.Fatalf("status %d: %s", response.StatusCode, body)
	}
	for _, want := range []string{"Сжатая переписка", "Осталось: прогнать тесты"} {
		if !strings.Contains(body, want) {
			t.Fatalf("digest is missing %q: %s", want, body)
		}
	}
}

// An unknown path and a request without messages are refused, not guessed at.
func TestEndpointRefusesMalformedRequests(t *testing.T) {
	_, base := startEndpoint(t, &fakeDriver{answer: "сводка"}, 8192)

	response, body := post(t, base+"/v1/unknown", DefaultToken, "{}")
	if response.StatusCode != 404 {
		t.Fatalf("unknown path: status %d: %s", response.StatusCode, body)
	}
	response, body = post(t, base+"/v1/chat/completions", DefaultToken, `{"model":"x","messages":[]}`)
	if response.StatusCode != 400 {
		t.Fatalf("empty messages: status %d: %s", response.StatusCode, body)
	}
}
