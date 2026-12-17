package aimode

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/chrome"
)

// The serializer is a page-side function, so the only way to test it is to run
// it in a browser. This test needs Chrome and is therefore opt-in:
//
//	$env:GOODDY_CHROME_TEST=1; go test ./internal/aimode -run CodeBlockFixture -v
//
// It uses the real markup of an answer with a code block, saved by
// `gooddy inspect --save=test/fixtures/google-aimode-code.html`, and asserts
// that the code survives serialization with its language label.
func TestMarkdownSerializerKeepsCodeBlockFixture(t *testing.T) {
	if strings.TrimSpace(os.Getenv("GOODDY_CHROME_TEST")) == "" {
		t.Skip("set GOODDY_CHROME_TEST=1 to run the page-side serializer test in Chrome")
	}
	path := filepath.Join("..", "..", "test", "fixtures", "google-aimode-code.html")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	// The provider's own port and profile are used, so an already running Chrome
	// is reused instead of starting a second instance on the same profile.
	endpoint, _, err := chrome.Ensure(chrome.Port(), 30*time.Second)
	if err != nil {
		t.Skipf("Chrome is not available: %v", err)
	}
	client, err := cdp.Dial(endpoint, 30*time.Second)
	if err != nil {
		t.Fatalf("dial Chrome: %v", err)
	}
	defer client.Close()
	created, err := client.Call("Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	targetID, _ := created.(map[string]any)["targetId"].(string)
	if targetID == "" {
		t.Fatal("Chrome created no target")
	}
	attached, err := client.Call("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	sessionID, _ := attached.(map[string]any)["sessionId"].(string)
	if sessionID == "" {
		t.Fatal("Chrome attached no session")
	}
	evaluate := func(expression string) (string, error) {
		raw, err := client.CallSession(sessionID, "Runtime.evaluate", map[string]any{
			"expression":    expression,
			"returnByValue": true,
			"awaitPromise":  true,
		})
		if err != nil {
			return "", err
		}
		object, _ := raw.(map[string]any)
		if details := object["exceptionDetails"]; details != nil {
			t.Fatalf("page script failed: %v", details)
		}
		result, _ := object["result"].(map[string]any)
		value, _ := result["value"].(string)
		return value, nil
	}
	write := "(() => { document.open(); document.write(" + strconv.Quote(string(data)) + "); document.close(); return String(document.querySelectorAll('pre').length); })()"
	if count, err := evaluate(write); err != nil || count == "" {
		t.Fatalf("write fixture: %v (count=%q)", err, count)
	}
	markdown, err := evaluate("(() => {" + markdownSource + `
  const root = document.querySelector('[data-subtree="aimc"]');
  if (!root) return '';
  return gooddyMarkdownOf(root);
})()`)
	if err != nil {
		t.Fatalf("serialize: %v", err)
	}
	if !strings.Contains(markdown, "```bsl") {
		t.Fatalf("the fence with the language is missing:\n%s", firstLines(markdown, 20))
	}
	if !strings.Contains(markdown, "КонецФункции") {
		t.Fatalf("the code was cut:\n%s", firstLines(markdown, 40))
	}
	if strings.Contains(markdown, "\n\nbsl\n\n") {
		t.Fatalf("the language label leaked into the answer text:\n%s", firstLines(markdown, 20))
	}
}

func firstLines(text string, limit int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > limit {
		lines = lines[:limit]
	}
	return strings.Join(lines, "\n")
}
