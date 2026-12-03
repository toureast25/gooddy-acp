package agent

import (
	"context"
	"sync"
	"time"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/cdp"
	"gooddy-acp/internal/chrome"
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

func (d *liveDriver) Prompt(ctx context.Context, prompt string, attachments []aimode.Attachment, onChunk func(string)) (aimode.Result, error) {
	return d.browser.AskAttachments(ctx, prompt, attachments, onChunk)
}

func (d *liveDriver) Close() error {
	return d.browser.Close()
}
