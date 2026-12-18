package agent

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/chrome"
	"gooddy-acp/internal/jsonx"
)

// LiveFactory owns one Chrome connection and opens a fresh AI Mode tab for
// every ACP session. Chrome is launched on the first prompt, so simply
// initializing a session costs nothing.
type LiveFactory struct {
	Port   int
	Config aimode.Config

	mu     sync.Mutex
	client *cdp.Client
}

// NewLiveFactory builds the Chrome-backed driver factory.
func NewLiveFactory(port int, config aimode.Config) *LiveFactory {
	return &LiveFactory{Port: port, Config: config}
}

func (f *LiveFactory) browser() (*cdp.Client, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client != nil {
		return f.client, nil
	}
	endpoint, _, err := chrome.Ensure(f.Port, 25*time.Second)
	if err != nil {
		return nil, err
	}
	client, err := cdp.Dial(endpoint, 10*time.Second)
	if err != nil {
		return nil, err
	}
	f.client = client
	return client, nil
}

// New attaches a blank target and navigates it to AI Mode.
func (f *LiveFactory) New(ctx context.Context) (Driver, error) {
	client, err := f.browser()
	if err != nil {
		return nil, err
	}
	browser, err := aimode.Attach(client, f.Config)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = browser.Close()
		return nil, err
	}
	if err := browser.Navigate(f.Config.URL); err != nil {
		_ = browser.Close()
		return nil, err
	}
	return &liveDriver{browser: browser}, nil
}

// Close ends the shared DevTools connection. Chrome itself stays running for
// the next session, exactly like the Node provider.
func (f *LiveFactory) Close() error {
	f.mu.Lock()
	client := f.client
	f.client = nil
	f.mu.Unlock()
	if client != nil {
		return client.Close()
	}
	return nil
}

type liveDriver struct {
	browser *aimode.Browser
}

var _ DialogueOpener = (*LiveFactory)(nil)

var _ ThreadResumer = (*liveDriver)(nil)

// ResumeThread opens the saved thread in this tab, so the next question
// continues the conversation Google already has.
func (d *liveDriver) ResumeThread(threadURL, marker string) (bool, error) {
	return d.browser.ResumeThread(threadURL, marker)
}

// ReadThread reopens the saved thread in this tab and returns every turn of it.
func (d *liveDriver) ReadThread(threadURL string) ([]aimode.ThreadTurn, error) {
	restored, err := d.browser.ResumeThread(threadURL, "")
	if err != nil {
		return nil, err
	}
	if !restored {
		return nil, fmt.Errorf("Google no longer has this dialogue: %s", threadURL)
	}
	return d.browser.ReadThread()
}

// OpenDialogue opens a thread address in a visible window of the gooddy Chrome
// profile: the thread tokens belong to that profile, so any other browser would
// start a new conversation instead of reopening this one. The returned bool
// reports that Google asks the person to sign in.
func (f *LiveFactory) OpenDialogue(ctx context.Context, threadURL string) (bool, error) {
	if !aimode.IsThreadURL(threadURL) {
		return false, fmt.Errorf("not a dialogue address: %s", threadURL)
	}
	// A headless browser cannot show a window, so the profile is reopened
	// visibly. The Google sign-in lives in the profile directory and survives
	// that restart. The setting is restored at the end: left behind, it turned
	// every later launch of this process into a visible window.
	previousHeadless, hadHeadless := os.LookupEnv("GOODDY_HEADLESS")
	if err := os.Setenv("GOODDY_HEADLESS", "false"); err != nil {
		return false, err
	}
	defer func() {
		if hadHeadless {
			_ = os.Setenv("GOODDY_HEADLESS", previousHeadless)
			return
		}
		_ = os.Unsetenv("GOODDY_HEADLESS")
	}()
	client, err := f.browser()
	if err != nil {
		return false, err
	}
	headless, err := browserIsHeadless(client)
	if err != nil {
		return false, err
	}
	if headless {
		if _, err := client.Call("Browser.close", map[string]any{}); err != nil {
			return false, err
		}
		f.dropClient()
		waitForPortFree(f.Port, 5*time.Second)
		client, err = f.browser()
		if err != nil {
			return false, err
		}
	}
	browser, err := aimode.Attach(client, f.Config)
	if err != nil {
		return false, err
	}
	// The tab is deliberately left open: the person is looking at it.
	if err := browser.Navigate(threadURL); err != nil {
		return false, err
	}
	snapshot, err := browser.Snapshot()
	if err != nil {
		return false, err
	}
	if !snapshot.SignIn {
		return false, nil
	}
	login := "https://accounts.google.com/ServiceLogin?continue=" + url.QueryEscape(threadURL)
	if err := browser.Navigate(login); err != nil {
		return true, err
	}
	return true, nil
}

// browserIsHeadless tells whether the attached Chrome runs without a window.
func browserIsHeadless(client *cdp.Client) (bool, error) {
	value, err := client.Call("Browser.getVersion", map[string]any{})
	if err != nil {
		return false, err
	}
	identity := jsonx.String(jsonx.Field(value, "product")) + " " + jsonx.String(jsonx.Field(value, "userAgent"))
	return strings.Contains(identity, "HeadlessChrome"), nil
}

// waitForPortFree waits until a closed browser stops answering on its DevTools
// port, so the next launch does not attach to a dying process.
func waitForPortFree(port int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := chrome.DebuggerURL(port, 500*time.Millisecond); err != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// dropClient forgets the shared connection, closing it when it is still open.
func (f *LiveFactory) dropClient() {
	f.mu.Lock()
	client := f.client
	f.client = nil
	f.mu.Unlock()
	if client != nil {
		_ = client.Close()
	}
}

func (d *liveDriver) Prompt(ctx context.Context, prompt string, attachments []aimode.Attachment, onChunk func(string)) (aimode.Result, error) {
	return d.browser.AskAttachments(ctx, prompt, attachments, onChunk)
}

// Reset opens a fresh AI Mode page in this tab, which starts a new Google
// thread: the follow-up rounds and the summarizer rely on it.
func (d *liveDriver) Reset() error {
	return d.browser.Reset()
}

func (d *liveDriver) Close() error {
	return d.browser.Close()
}
