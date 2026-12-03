package aimode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gooddy-acp/internal/jsonx"
)

// Attachment is one file the model should see with the prompt.
type Attachment struct {
	Name string
	Data []byte
}

// ErrAttachUnavailable means the page exposed no attachment channel, so the
// caller may inline small text payloads instead.
var ErrAttachUnavailable = errors.New("Google AI Mode exposes no file attachment channel")

const (
	attachButtonScript = `(() => {
    const el = [...document.querySelectorAll('button,[role="button"]')].find((node) => {
        const name = String(node.getAttribute('aria-label') || node.innerText || '').trim();
        return /^(?:Добавьте файлы|Добавить файлы|Добавить изображения|Добавить файл|Add files|Add images)/i.test(name)
            && node.getBoundingClientRect().width > 0;
    });
    return el || null;
})()`

	addFilesItemScript = `(() => {
    const el = [...document.querySelectorAll('[role="menuitem"],button,[role="button"]')].find((node) => {
        const name = String(node.innerText || node.getAttribute('aria-label') || '').trim();
        return /^(?:Добавить файлы|Add files)$/i.test(name) && node.getBoundingClientRect().width > 0;
    });
    return el || null;
})()`

	lastFileInputScript = `(() => { const list = document.querySelectorAll('input[type=file]'); return list.length ? list[list.length - 1] : null; })()`
)

// evaluateObject runs a page expression and returns its RemoteObject id, which
// DOM.setFileInputFiles needs for an element that is not part of the snapshot.
func (b *Browser) evaluateObject(script string) (string, error) {
	raw, err := b.client.CallSession(b.sessionID, "Runtime.evaluate", map[string]any{
		"expression":   script,
		"awaitPromise": true,
		"userGesture":  true,
	})
	if err != nil {
		return "", err
	}
	if jsonx.Field(raw, "exceptionDetails") != nil {
		return "", fmt.Errorf("page script failed: %s", jsonx.String(jsonx.Field(jsonx.Field(raw, "exceptionDetails"), "text")))
	}
	return jsonx.String(jsonx.Field(jsonx.Field(raw, "result"), "objectId")), nil
}

func (b *Browser) clickObject(script string) bool {
	objectID, err := b.evaluateObject(script)
	if err != nil || objectID == "" {
		return false
	}
	if _, err := b.client.CallSession(b.sessionID, "Runtime.callFunctionOn", map[string]any{
		"objectId":            objectID,
		"functionDeclaration": "function() { this.scrollIntoView({block: 'center', behavior: 'instant'}); this.click(); return true; }",
		"returnByValue":       true,
	}); err != nil {
		return false
	}
	return true
}

func (b *Browser) menuOpen() bool {
	value, err := b.evaluate("Boolean(" + addFilesItemScript + ")")
	if err != nil {
		return false
	}
	return jsonx.Bool(value)
}

func (b *Browser) setFiles(path, objectID string, backendNodeID int64) error {
	params := map[string]any{"files": []any{path}}
	if objectID != "" {
		params["objectId"] = objectID
	} else {
		params["backendNodeId"] = backendNodeID
	}
	_, err := b.client.CallSession(b.sessionID, "DOM.setFileInputFiles", params)
	return err
}

func safeAttachmentName(value string) string {
	name := filepath.Base(strings.ReplaceAll(value, `\`, "/"))
	var builder strings.Builder
	for _, character := range name {
		switch {
		case character < 0x20, character == '<', character == '>', character == ':', character == '"',
			character == '|', character == '?', character == '*':
			builder.WriteRune('_')
		default:
			builder.WriteRune(character)
		}
	}
	name = strings.TrimRight(builder.String(), ". ")
	if len(name) > 180 {
		name = name[:180]
	}
	if name == "" {
		return "attachment"
	}
	return name
}

// uploadAttachments fills Google's hidden file input for every attachment and
// waits until the composer shows its chip. The flow mirrors
// src/cdp-browser.js uploadFile: click the attach menu by script, then fill the
// input through DOM.setFileInputFiles, so no native dialog is involved.
func (b *Browser) uploadAttachments(ctx context.Context, attachments []Attachment) error {
	if len(attachments) == 0 {
		return nil
	}
	for _, attachment := range attachments {
		if len(attachment.Data) == 0 {
			return errors.New("attachment is empty")
		}
		if len(attachment.Data) > 32*1024*1024 {
			return errors.New("attachment exceeds the 32 MiB browser transfer limit")
		}
	}
	for _, attachment := range attachments {
		if err := b.uploadOne(ctx, attachment); err != nil {
			return err
		}
	}
	return nil
}

func (b *Browser) uploadOne(ctx context.Context, attachment Attachment) error {
	directory, err := os.MkdirTemp("", "gooddy-acp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	name := safeAttachmentName(attachment.Name)
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, attachment.Data, 0o600); err != nil {
		return err
	}

	if objectID, err := b.evaluateObject(lastFileInputScript); err == nil && objectID != "" {
		if err := b.setFiles(path, objectID, 0); err == nil {
			return b.waitForAttachment(ctx, name)
		}
	}

	events := b.client.EventsFor(b.sessionID)
	for {
		select {
		case <-events:
			continue
		default:
		}
		break
	}
	if _, err := b.client.CallSession(b.sessionID, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}); err != nil {
		return err
	}
	defer func() {
		_, _ = b.client.CallSession(b.sessionID, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": false})
	}()

	reason := "no file input and no file chooser"
	for attempt := 0; attempt < 3; attempt++ {
		if !b.menuOpen() {
			b.clickObject(attachButtonScript)
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) && !b.menuOpen() {
				if !sleepContext(ctx, 50*time.Millisecond) {
					return ctx.Err()
				}
			}
		}
		b.clickObject(addFilesItemScript)

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case event := <-events:
				if event.Method == "Page.fileChooserOpened" {
					nodeID := jsonx.Int(jsonx.Field(event.Params, "backendNodeId"))
					if nodeID != 0 && b.setFiles(path, "", nodeID) == nil {
						return b.waitForAttachment(ctx, name)
					}
				}
			default:
			}
			if objectID, err := b.evaluateObject(lastFileInputScript); err == nil && objectID != "" {
				if err := b.setFiles(path, objectID, 0); err == nil {
					return b.waitForAttachment(ctx, name)
				}
			}
			if !sleepContext(ctx, 50*time.Millisecond) {
				return ctx.Err()
			}
		}
		reason = "the attachment menu produced no file input"
		_, _ = b.evaluate("(() => { try { document.activeElement && document.activeElement.blur(); document.body.click(); } catch (error) {} return true; })()")
		if !sleepContext(ctx, 100*time.Millisecond) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("%w: %s", ErrAttachUnavailable, reason)
}

func (b *Browser) waitForAttachment(ctx context.Context, name string) error {
	deadline := time.Now().Add(time.Minute)
	expected := strings.ToLower(name)
	for time.Now().Before(deadline) {
		value, err := b.evaluate("(document.body.innerText || '').toLocaleLowerCase().includes(" + jsonLiteral(expected) + ")")
		if err == nil && jsonx.Bool(value) {
			return nil
		}
		if !sleepContext(ctx, 100*time.Millisecond) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("the file picker completed, but Google did not show the attachment %s", name)
}

func jsonLiteral(value string) string {
	encoded, err := jsonx.Encode(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

// inlineBudget caps the text inlined into the prompt when upload is
// unavailable, matching the default budget in src/google-ai-mode.js.
const inlineBudget = 7000

// inlineAttachments renders small text payloads as prompt blocks. Binary files
// and oversized payloads are left behind: they only work through the upload
// channel.
func inlineAttachments(attachments []Attachment, budget int) string {
	var builder strings.Builder
	total := 0
	for _, attachment := range attachments {
		name := safeAttachmentName(attachment.Name)
		lower := strings.ToLower(name)
		if !(strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt")) {
			continue
		}
		if len(attachment.Data) == 0 || len(attachment.Data) > 200000 {
			continue
		}
		block := "\n[gooddy attachment " + name + "]\n" + string(attachment.Data) + "\n[/gooddy attachment]\n"
		if total+len(block) > budget {
			continue
		}
		builder.WriteString(block)
		total += len(block)
	}
	return builder.String()
}
