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
	// attachmentChipTimeout is how long the composer chip may take to appear
	// after the input was filled. Google uploads a picture before it shows the
	// chip, and 4 seconds was too short for a screenshot.
	attachmentChipTimeout = 8 * time.Second
	// attachmentMenuAttempts is how many times the attachment menu is reopened
	// before the Windows file dialog is tried: a menu that opened a moment late
	// used to cost the whole attachment.
	attachmentMenuAttempts = 2
)

const (
	attachButtonScript = `(() => {
    const el = [...document.querySelectorAll('button,[role="button"]')].find((node) => {
        const name = String(node.getAttribute('aria-label') || node.innerText || '').trim();
        return /^(?:Добавьте файлы|Добавьте файлы, инструменты и выберите модель|Добавить файлы|Добавить изображения|Добавить файл|Add files|Add images)/i.test(name)
            && node.getBoundingClientRect().width > 0;
    });
    return el || null;
})()`

	lastFileInputScript = `(() => { const list = document.querySelectorAll('input[type=file]'); return list.length ? list[list.length - 1] : null; })()`

	// The menu carries one file input per kind: "Добавить изображения" accepts
	// image/* and "Добавить файлы" accepts everything else. Handing a picture to
	// the document input only shows the "added to the input context" toast, the
	// composer stays empty and its Send button never enables.
	fileInputScript = `(() => {
    const isImage = /\.(?:png|jpe?g|gif|webp|bmp|tiff?|heic|heif|avif)$/i.test(String(%s));
    const itemPattern = isImage ? /^(?:Добавить изображения|Add images)$/i : /^(?:Добавить файлы|Add files)$/i;
    const item = [...document.querySelectorAll('[role="menuitem"],button,[role="button"]')].find((node) =>
        itemPattern.test(String(node.innerText || node.getAttribute('aria-label') || '').trim())
        && node.getBoundingClientRect().width > 0);
    if (item) {
        const own = item.querySelector('input[type=file]');
        if (own) return own;
    }
    const inputs = [...document.querySelectorAll('input[type=file]')];
    const images = inputs.filter((el) => /image\//i.test(el.getAttribute('accept') || ''));
    const documents = inputs.filter((el) => !/image\//i.test(el.getAttribute('accept') || ''));
    return (isImage ? images[0] : documents[0]) || inputs[0] || null;
})()`

	fileItemScript = `(() => {
    const isImage = /\.(?:png|jpe?g|gif|webp|bmp|tiff?|heic|heif|avif)$/i.test(String(%s));
    const pattern = isImage ? /^(?:Добавить изображения|Add images)$/i : /^(?:Добавить файлы|Add files)$/i;
    const el = [...document.querySelectorAll('[role="menuitem"],button,[role="button"]')].find((node) =>
        pattern.test(String(node.innerText || node.getAttribute('aria-label') || '').trim())
        && node.getBoundingClientRect().width > 0);
    return el || null;
})()`

	menuOpenScript = `(() => Boolean([...document.querySelectorAll('[role="menuitem"]')].find((node) =>
    node.getBoundingClientRect().width > 0)))()`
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
	value, err := b.evaluate(menuOpenScript)
	if err != nil {
		return false
	}
	return jsonx.Bool(value)
}

// openAttachMenu presses the attachment control the way a person does. Google's
// menu opens on the pointer sequence and stays closed for a bare .click(),
// which sent every upload down the file-chooser path.
func (b *Browser) openAttachMenu() bool {
	objectID, err := b.evaluateObject(attachButtonScript)
	if err != nil || objectID == "" {
		return false
	}
	_, err = b.client.CallSession(b.sessionID, "Runtime.callFunctionOn", map[string]any{
		"objectId": objectID,
		"functionDeclaration": `function() {
    this.scrollIntoView({block: 'center', behavior: 'instant'});
    const box = this.getBoundingClientRect();
    const init = {bubbles: true, cancelable: true, composed: true,
        clientX: Math.round(box.left + box.width / 2), clientY: Math.round(box.top + box.height / 2),
        button: 0, pointerId: 1, pointerType: 'mouse', isPrimary: true};
    for (const kind of ['pointerover', 'pointerenter', 'pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click']) {
        this.dispatchEvent(kind.startsWith('pointer') ? new PointerEvent(kind, init) : new MouseEvent(kind, init));
    }
    return true;
}`,
		"returnByValue": true,
	})
	return err == nil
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
	// The composer needs a moment after the last chip before it accepts a
	// prompt: while Google still processes the file its Send button stays
	// disabled and typing into the field leads nowhere.
	b.waitForComposerReady(ctx, sendableTimeout)
	return nil
}

// waitForComposerReady blocks until the composer is free of uploads again. It
// is best-effort: the submit ladder still waits for an enabled Send, so a
// composer that stays busy only costs time, not the turn.
func (b *Browser) waitForComposerReady(ctx context.Context, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if snapshot, err := b.Snapshot(); err == nil && snapshot.InputFound && !snapshot.Uploading {
			return
		}
		if !sleepContext(ctx, 150*time.Millisecond) {
			return
		}
	}
}

// attachmentChipScript counts the composer chips naming one file. The composer
// is the closest ancestor of the input that holds its Send button: the sidebar
// of earlier threads sits outside it, and those buttons carry the same file
// names, so counting anywhere wider reported a finished upload that never
// happened.
const attachmentChipScript = `(() => {
    const shown = (el) => {
        if (!el) return false;
        const s = getComputedStyle(el);
        return s.display !== 'none' && s.visibility !== 'hidden' && s.opacity !== '0';
    };
    const visible = (el) => {
        if (!shown(el)) return false;
        const r = el.getBoundingClientRect();
        return r.width > 0 && r.height > 0;
    };
    const area = (el) => {
        const r = el.getBoundingClientRect();
        return Math.max(0, r.width) * Math.max(0, r.height);
    };
    const nameOf = (el) => String(el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.innerText || '').trim();
    const input = [...document.querySelectorAll('textarea, input, [contenteditable="true"], [role="textbox"], [role="searchbox"]')].find(visible);
    if (!input) return 0;
    const send = [...document.querySelectorAll('button, [role="button"]')]
        .filter((el) => visible(el) && !el.disabled && /^(?:отправить|спросить|send|submit|ask)$/i.test(nameOf(el)))
        .sort((left, right) => area(right) - area(left))[0] || null;
    let composer = input;
    if (send) {
        while (composer && !composer.contains(send)) composer = composer.parentElement;
    }
    if (!composer) return 0;
    const name = String(%s).toLocaleLowerCase();
    // The chip tooltip/label can be zero-sized (shown on hover) while the file
    // is already attached; counting it still proves the composer owns this file.
    const chips = [...composer.querySelectorAll('*')].filter((el) =>
        shown(el) && String(el.innerText || '').trim().toLocaleLowerCase().includes(name));
    // A chip is a small tree of wrappers with the same text. Counting only the
    // innermost node keeps one file from being reported twice.
    const unique = chips.filter((el) => !chips.some((other) => other !== el && el.contains(other)));
    if (unique.length > 0) return unique.length;
    // Fallback: Google sometimes reports the attachment as "added to input
    // context" via a live region outside the composer.
    const toast = [...document.querySelectorAll('[aria-live], [role="status"], [role="alert"]')]
        .some((el) => String(el.innerText || '').toLowerCase().includes(name));
    return toast ? 1 : 0;
})()`

// attachmentChips counts the chips of one file inside the composer.
func (b *Browser) attachmentChips(name string) int {
	value, err := b.evaluate(fmt.Sprintf(attachmentChipScript, jsonLiteral(strings.ToLower(name))))
	if err != nil {
		return 0
	}
	return int(jsonx.Int(value))
}

func (b *Browser) uploadOne(ctx context.Context, attachment Attachment) error {
	directory, err := os.MkdirTemp("", "gooddy-acp-")
	if err != nil {
		return err
	}
	// The directory outlives this call: the file is removed by releaseUploads
	// once the turn is over, because Chrome reads its bytes when the prompt is
	// sent. Removing it on the first chip left Google with an attachment that is
	// already unavailable.
	b.uploads = append(b.uploads, directory)
	name := safeAttachmentName(attachment.Name)
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, attachment.Data, 0o600); err != nil {
		return err
	}
	base := b.attachmentChips(name)
	literal := jsonLiteral(name)
	b.uploadLog("start %s (%d bytes, chips before: %d)", name, len(attachment.Data), base)

	// The order mirrors the Node provider, the only one that ever got files into
	// the composer: an input already on the page, then the input the attachment
	// menu creates, and finally the Windows file dialog Google raises for its own
	// control. A filled input on its own leaves the composer empty — Google only
	// turns a file into an attachment when its own upload flow ran.
	if objectID, err := b.evaluateObject(lastFileInputScript); err == nil && objectID != "" {
		if err := b.setFiles(path, objectID, 0); err == nil {
			if err := b.waitForAttachmentWithin(ctx, name, base, attachmentChipTimeout); err == nil {
				b.uploadLog("attached %s through an input already on the page", name)
				return nil
			}
		}
	}
	// The menu path is the one that works on a good day, and on a bad day it
	// fails on timing: the menu opens a moment late, the chooser event is not
	// intercepted. One retry on a fresh menu is much cheaper than the fallback.
	for attempt := 1; attempt <= attachmentMenuAttempts; attempt++ {
		err := b.fillMenuFileInput(ctx, path, literal)
		if err == nil {
			if waitErr := b.waitForAttachmentWithin(ctx, name, base, attachmentChipTimeout); waitErr == nil {
				b.uploadLog("attached %s through the attachment menu (attempt %d)", name, attempt)
				return nil
			} else {
				b.uploadLog("menu input filled, chip missing (attempt %d): %v", attempt, waitErr)
			}
		} else {
			b.uploadLog("attachment menu failed (attempt %d): %v", attempt, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	// The Windows file dialog is the last channel Google accepts for a file its
	// own input refused — an image in particular. It needs the Chrome window in
	// front of everything, so it goes last, and the helper closes the dialog on
	// its way out.
	b.uploadLog("falling back to the Windows file dialog for %s", name)
	if err := fillFileDialog(ctx, path, 40*time.Second, func() error {
		return b.pressAttachmentItem(ctx, literal)
	}); err != nil {
		return fmt.Errorf("%w: %s", ErrAttachUnavailable, err.Error())
	}
	if err := b.waitForAttachment(ctx, name, base); err != nil {
		return err
	}
	b.uploadLog("attached %s through the file dialog", name)
	return nil
}

// uploadLog writes one upload stage into the provider log, when there is one:
// a missing chip is invisible otherwise, and the fallback that followed it has
// nothing to show except an apology in the chat.
func (b *Browser) uploadLog(format string, args ...any) {
	if b.config.Log == nil {
		return
	}
	b.config.Log("upload: " + fmt.Sprintf(format, args...))
}

// fileItemPointScript is the centre of the menu item that raises the dialog,
// plus the browser window metrics needed to turn a viewport point into a
// physical desktop point for a trusted mouse click.
const fileItemPointScript = `(() => {
    const isImage = /\.(?:png|jpe?g|gif|webp|bmp|tiff?|heic|heif|avif)$/i.test(String(%s));
    const pattern = isImage ? /^(?:Добавить изображения|Add images)$/i : /^(?:Добавить файлы|Add files)$/i;
    const el = [...document.querySelectorAll('[role="menuitem"],button,[role="button"]')].find((node) =>
        pattern.test(String(node.innerText || node.getAttribute('aria-label') || '').trim())
        && node.getBoundingClientRect().width > 0 && node.getBoundingClientRect().height > 0);
    if (!el) return null;
    const box = el.getBoundingClientRect();
    return {
        x: Math.round(box.left + box.width / 2),
        y: Math.round(box.top + box.height / 2),
        screenX: window.screenX,
        screenY: window.screenY,
        outerWidth: window.outerWidth,
        outerHeight: window.outerHeight,
        innerWidth: window.innerWidth,
        innerHeight: window.innerHeight,
        dpr: window.devicePixelRatio || 1
    };
})()`

// pressAttachmentItem presses the menu item that raises the file dialog for
// this kind of file. Chrome raises its native chooser only for trusted desktop
// input, so the click is sent through Win32, not through DevTools. A DevTools
// mouse event still opens the page menu, but does not count as a user gesture
// for the file chooser.
func (b *Browser) pressAttachmentItem(ctx context.Context, literal string) error {
	// The dialog belongs to the Chrome window. Bring it to front before opening
	// the menu: restoring a minimized window or changing focus can dismiss an
	// already open menu.
	_, _ = b.client.CallSession(b.sessionID, "Page.bringToFront", map[string]any{})
	focusChromeWindow()
	if !sleepContext(ctx, 300*time.Millisecond) {
		return ctx.Err()
	}

	if !b.menuOpen() {
		b.openAttachMenu()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && !b.menuOpen() {
			if !sleepContext(ctx, 50*time.Millisecond) {
				return ctx.Err()
			}
		}
	}
	if !b.menuOpen() {
		return fmt.Errorf("the attachment menu did not open")
	}

	point, err := b.evaluate(fmt.Sprintf(fileItemPointScript, literal))
	if err != nil {
		return err
	}
	box, ok := point.(map[string]any)
	if !ok {
		return fmt.Errorf("the attachment menu item is not visible")
	}
	// window.screenX/Y point at the browser window on this Chrome build, not at
	// the viewport: the tab strip and address bar sit between them. outer minus
	// inner size gives that offset; the border is centred horizontally. CDP
	// coordinates are CSS pixels, SetCursorPos wants physical pixels.
	scale := jsonx.Number(box["dpr"])
	if scale <= 0 {
		scale = 1
	}
	cssX := jsonx.Number(box["x"]) + jsonx.Number(box["screenX"]) +
		float64(jsonx.Int(box["outerWidth"])-jsonx.Int(box["innerWidth"]))/2
	cssY := jsonx.Number(box["y"]) + jsonx.Number(box["screenY"]) +
		float64(jsonx.Int(box["outerHeight"])-jsonx.Int(box["innerHeight"]))
	return clickAt(int(cssX*scale), int(cssY*scale))
}

// fillMenuFileInput fills the hidden input the attachment menu creates, the way
// the Node provider does.
func (b *Browser) fillMenuFileInput(ctx context.Context, path, literal string) error {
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
	for attempt := 0; attempt < 2; attempt++ {
		if !b.menuOpen() {
			b.openAttachMenu()
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) && !b.menuOpen() {
				if !sleepContext(ctx, 50*time.Millisecond) {
					return ctx.Err()
				}
			}
		}
		b.clickObject(fmt.Sprintf(fileItemScript, literal))
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case event := <-events:
				if event.Method == "Page.fileChooserOpened" {
					nodeID := jsonx.Int(jsonx.Field(event.Params, "backendNodeId"))
					if nodeID != 0 && b.setFiles(path, "", nodeID) == nil {
						return nil
					}
				}
			default:
			}
			if objectID, err := b.evaluateObject(lastFileInputScript); err == nil && objectID != "" {
				if err := b.setFiles(path, objectID, 0); err == nil {
					return nil
				}
			}
			if !sleepContext(ctx, 50*time.Millisecond) {
				return ctx.Err()
			}
		}
		_, _ = b.evaluate("(() => { try { document.activeElement && document.activeElement.blur(); document.body.click(); } catch (error) {} return true; })()")
	}
	return fmt.Errorf("the attachment menu produced no file input")
}

// waitForAttachment waits until the composer shows one more chip for this file.
// The chip has to be inside the composer: the same file name also appears in
// the transcript of the turn that sent it, and matching there reported an
// upload as finished while the composer still had nothing.
func (b *Browser) waitForAttachment(ctx context.Context, name string, base int) error {
	// Half a minute is enough for a local file, including a screenshot Google
	// uploads before it shows the chip. When the chip has not appeared by then
	// Google never took the file, and waiting longer only delays the answer the
	// person is waiting for.
	return b.waitForAttachmentWithin(ctx, name, base, 30*time.Second)
}

// waitForAttachmentWithin waits a bounded time for the chip of this file.
func (b *Browser) waitForAttachmentWithin(ctx context.Context, name string, base int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b.attachmentChips(name) > base {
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
