package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/modes"
	"gooddy-acp/internal/prompts"
	"gooddy-acp/internal/tools"
)

const maximumAttachmentBytes = 32 * 1024 * 1024

// parsePrompt turns the ACP prompt blocks into text and files. Ported from
// parsePrompt in src/attachments.js; local files must stay inside the
// workspace.
func parsePrompt(raw any, cwd string) (string, []aimode.Attachment, error) {
	blocks, ok := raw.([]any)
	if !ok {
		switch value := raw.(type) {
		case string:
			return value, nil, nil
		case map[string]any:
			return jsonx.String(value["text"]), nil, nil
		case nil:
			return "", nil, nil
		default:
			return "", nil, nil
		}
	}
	texts := make([]string, 0, len(blocks))
	attachments := make([]aimode.Attachment, 0, len(blocks))
	for _, item := range blocks {
		block, err := jsonx.Object(item)
		if err != nil {
			continue
		}
		switch jsonx.String(block["type"]) {
		case "text":
			if text := jsonx.String(block["text"]); text != "" {
				texts = append(texts, text)
			}
		case "image":
			attachment, err := decodeImage(block, len(attachments))
			if err != nil {
				return "", nil, err
			}
			attachments = append(attachments, attachment)
		case "resource":
			resource, _ := jsonx.Object(block["resource"])
			name := jsonx.String(resource["name"])
			if name == "" && jsonx.String(resource["uri"]) != "" {
				name = filepath.Base(strings.SplitN(strings.SplitN(jsonx.String(resource["uri"]), "?", 2)[0], "#", 2)[0])
			}
			if name == "" {
				name = "attachment"
			}
			if text, present := resource["text"].(string); present {
				if len(text) > maximumAttachmentBytes {
					return "", nil, errors.New("Text attachment exceeds the 32 MiB browser transfer limit")
				}
				if filepath.Ext(name) == "" {
					name += ".txt"
				}
				attachments = append(attachments, aimode.Attachment{Name: name, Data: []byte(text)})
				continue
			}
			if uri := jsonx.String(resource["uri"]); uri != "" {
				file, err := localAttachmentPath(uri, cwd)
				if err != nil {
					return "", nil, err
				}
				data, err := os.ReadFile(file)
				if err != nil {
					return "", nil, err
				}
				attachments = append(attachments, aimode.Attachment{Name: filepath.Base(file), Data: data})
			}
		case "resource_link":
			uri := jsonx.String(block["uri"])
			if uri == "" {
				continue
			}
			if isLocalURI(uri) {
				file, err := localAttachmentPath(uri, cwd)
				if err != nil {
					return "", nil, err
				}
				data, err := os.ReadFile(file)
				if err != nil {
					return "", nil, err
				}
				name := jsonx.String(block["name"])
				if name == "" {
					name = filepath.Base(file)
				}
				attachments = append(attachments, aimode.Attachment{Name: name, Data: data})
			} else {
				name := jsonx.String(block["name"])
				if name == "" {
					name = uri
				}
				texts = append(texts, "Link: "+name+" ("+uri+")")
			}
		}
	}
	return strings.Join(texts, "\n\n"), attachments, nil
}

func decodeImage(block map[string]any, index int) (aimode.Attachment, error) {
	data := jsonx.String(block["data"])
	if data == "" || len(data)%4 == 1 {
		return aimode.Attachment{}, errors.New("Image attachment has invalid base64 data")
	}
	decoded, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return aimode.Attachment{}, errors.New("Image attachment has invalid base64 data")
	}
	if len(decoded) == 0 {
		return aimode.Attachment{}, errors.New("Image attachment is empty")
	}
	if len(decoded) > maximumAttachmentBytes {
		return aimode.Attachment{}, errors.New("Image attachment exceeds the 32 MiB browser transfer limit")
	}
	mimeType := jsonx.String(block["mimeType"])
	extension := ""
	switch mimeType {
	case "image/png":
		extension = ".png"
	case "image/jpeg":
		extension = ".jpg"
	case "image/gif":
		extension = ".gif"
	case "image/webp":
		extension = ".webp"
	}
	name := jsonx.String(block["name"])
	if name == "" {
		name = fmt.Sprintf("image-%d%s", index+1, extension)
	}
	return aimode.Attachment{Name: name, Data: decoded}, nil
}

func isLocalURI(value string) bool {
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "file:") {
		return true
	}
	if len(value) >= 3 && isDriveLetter(value[0]) && (value[1] == ':' && (value[2] == '\\' || value[2] == '/')) {
		return true
	}
	if regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`).MatchString(value) {
		return false
	}
	return true
}

func isDriveLetter(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z')
}

func localAttachmentPath(uri, cwd string) (string, error) {
	value := uri
	if strings.HasPrefix(strings.ToLower(value), "file:") {
		parsed, err := url.Parse(value)
		if err != nil {
			return "", fmt.Errorf("Attachment path is invalid: %s", uri)
		}
		value = parsed.Path
		if parsed.Host != "" && parsed.Host != "localhost" {
			value = "//" + parsed.Host + parsed.Path
		}
		if windowsPath := strings.TrimPrefix(value, "/"); len(windowsPath) >= 2 && isDriveLetter(windowsPath[0]) && windowsPath[1] == ':' {
			value = windowsPath
		}
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		root, _ = filepath.Abs(cwd)
	}
	target := value
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target = filepath.Clean(target)
	if !inside(root, target) {
		return "", errors.New("Attachment path is outside the session workspace: " + uri)
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if !inside(root, real) {
		return "", errors.New("Attachment resolves outside the session workspace: " + uri)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("Attachment is not a regular file: " + uri)
	}
	if info.Size() > maximumAttachmentBytes {
		return "", errors.New("Attachment exceeds the 32 MiB browser transfer limit: " + uri)
	}
	return real, nil
}

func inside(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if relative == "" {
		return false
	}
	separator := string(filepath.Separator)
	return relative != ".." && !strings.HasPrefix(relative, ".."+separator) && !filepath.IsAbs(relative)
}

// contextPack is the attachment set sent with the first round.
type contextPack struct {
	attachments  []aimode.Attachment
	fingerprints map[string]string
}

func (p *contextPack) add(name string, data []byte) {
	p.attachments = append(p.attachments, aimode.Attachment{Name: name, Data: data})
	sum := sha256.Sum256(append([]byte(name), data...))
	p.fingerprints[name] = hex.EncodeToString(sum[:])
}

func (a *Agent) buildContextPack(s *session, available []*tools.Tool, promptSet prompts.Set) contextPack {
	pack := contextPack{fingerprints: make(map[string]string)}
	if len(available) > 0 {
		if payload, err := jsonx.EncodeIndent(tools.Manifest(available, promptSet), "  "); err == nil {
			pack.add("gooddy-tools.json", payload)
		}
	}
	s.mu.Lock()
	systemPrompt := s.systemPrompt
	s.mu.Unlock()
	if strings.TrimSpace(systemPrompt) != "" {
		pack.add("coddy-system-prompt.md", []byte(systemPrompt+"\n"))
	}
	return pack
}

func resultsAttachment(results []tools.CallResult, round int, promptSet prompts.Set) aimode.Attachment {
	payload, err := jsonx.EncodeIndent(tools.ResultsManifest(results, promptSet), "  ")
	if err != nil {
		payload = []byte("{}")
	}
	return aimode.Attachment{Name: fmt.Sprintf("gooddy-tool-results-%d.json", round), Data: payload}
}

// executeCall validates, asks permission and runs one tool, streaming the same
// tool_call updates Coddy renders in its UI.
func (a *Agent) executeCall(ctx context.Context, s *session, available []*tools.Tool, call tools.Call) tools.CallResult {
	toolCallID := "gooddy_" + randomHex(8)
	content := toolContent(call)
	a.update(s.id, map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    toolCallID,
		"title":         call.ID,
		"kind":          toolKind(call.ID),
		"status":        "pending",
		"rawInput":      call.Arguments,
		"content":       content,
	})
	fail := func(output string) tools.CallResult {
		a.update(s.id, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    toolCallID,
			"status":        "failed",
			"content":       textContent(output),
		})
		return tools.CallResult{Call: call, Text: output, IsError: true}
	}

	s.mu.Lock()
	patterns := append([]string(nil), s.modeTools...)
	mode := s.mode
	s.mu.Unlock()
	if !modes.MatchesTool(call.ID, patterns) {
		return fail("Error: tool is not available in " + mode + " mode: " + call.ID + ". Available tools are listed in gooddy-tools.json.")
	}
	tool := findTool(available, call.ID)
	if tool == nil {
		return fail("Error: tool is not available: " + call.ID)
	}
	if invalid := tools.ValidateArguments(tool, call.Arguments); invalid != "" {
		return fail("Error: invalid arguments for " + call.ID + ": " + invalid)
	}
	allowed, err := a.askPermission(ctx, s, call, toolCallID)
	if err != nil {
		if ctx.Err() != nil {
			return tools.CallResult{Call: call, Text: "Tool call was cancelled.", IsError: true}
		}
		return fail("Error: permission request failed: " + err.Error())
	}
	if !allowed {
		return fail("Tool call was rejected by the user.")
	}

	a.update(s.id, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    toolCallID,
		"status":        "in_progress",
		"content":       content,
	})
	started := time.Now()
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(a.config.ToolHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				seconds := int(time.Since(started).Round(time.Second) / time.Second)
				heartbeat := append(append([]any(nil), content...), map[string]any{
					"type":    "content",
					"content": map[string]any{"type": "text", "text": fmt.Sprintf("⏳ выполняется %d с", seconds)},
				})
				a.update(s.id, map[string]any{
					"sessionUpdate": "tool_call_update",
					"toolCallId":    toolCallID,
					"status":        "in_progress",
					"content":       heartbeat,
				})
			}
		}
	}()

	result, handlerErr := tool.Handler(ctx, call.Arguments)
	close(done)
	if handlerErr != nil {
		return fail("Error: " + handlerErr.Error())
	}
	output := result.Text
	if len(output) > maximumToolOutput {
		output = output[:maximumToolOutput]
	}
	status := "completed"
	if result.IsError {
		status = "failed"
	}
	a.update(s.id, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    toolCallID,
		"status":        status,
		"content":       textContent(output),
	})
	return tools.CallResult{Call: call, Text: output, IsError: result.IsError}
}

func (a *Agent) askPermission(ctx context.Context, s *session, call tools.Call, toolCallID string) (bool, error) {
	key := grantKey(call)
	s.mu.Lock()
	granted := s.grants[key]
	s.mu.Unlock()
	if granted {
		return true, nil
	}
	if a.peer == nil {
		return false, errors.New("cannot ask the user: no ACP client is connected")
	}
	arguments, err := jsonx.EncodeIndent(call.Arguments, "  ")
	if err != nil {
		arguments = []byte("{}")
	}
	response, err := a.peer.Request(ctx, "session/request_permission", map[string]any{
		"sessionId": s.id,
		"toolCall": map[string]any{
			"toolCallId": toolCallID,
			"title":      call.ID,
			"kind":       toolKind(call.ID),
			"status":     "pending",
			"rawInput":   call.Arguments,
			"content":    []any{map[string]any{"type": "text", "text": call.ID + "\n" + string(arguments)}},
		},
		"options": []any{
			map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
		},
	}, permissionTimeout)
	if err != nil {
		return false, err
	}
	selected := permissionOutcome(response)
	if selected == "allow_always" {
		s.mu.Lock()
		s.grants[key] = true
		s.mu.Unlock()
	}
	return selected == "allow" || selected == "allow_always", nil
}

func permissionOutcome(response any) string {
	outcome := jsonx.Field(response, "outcome")
	if jsonx.String(jsonx.Field(outcome, "outcome")) != "selected" {
		return ""
	}
	return jsonx.String(jsonx.Field(outcome, "optionId"))
}

func grantKey(call tools.Call) string {
	arguments, err := jsonx.Encode(call.Arguments)
	if err != nil {
		arguments = []byte("{}")
	}
	sum := sha256.Sum256(arguments)
	return call.ID + "\n" + hex.EncodeToString(sum[:])
}

func toolContent(call tools.Call) []any {
	arguments, err := jsonx.EncodeIndent(call.Arguments, "  ")
	if err != nil {
		arguments = []byte("{}")
	}
	return []any{map[string]any{
		"type":    "content",
		"content": map[string]any{"type": "text", "text": call.ID + "\n" + string(arguments)},
	}}
}

func textContent(text string) []any {
	return []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}
}

var (
	executeToolPattern = regexp.MustCompile(`(?i)run|exec|command|shell|terminal`)
	editToolPattern    = regexp.MustCompile(`(?i)write|edit|patch|apply|delete|remove`)
	readToolPattern    = regexp.MustCompile(`(?i)read|list|get|search|grep|find|fetch`)
)

func toolKind(id string) string {
	switch {
	case executeToolPattern.MatchString(id):
		return "execute"
	case editToolPattern.MatchString(id):
		return "edit"
	case readToolPattern.MatchString(id):
		return "read"
	default:
		return "other"
	}
}

func randomHex(size int) string {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buffer)
}

func systemPromptOf(params any) string {
	for _, key := range []string{"systemPrompt", "system_prompt", "instructions"} {
		if value := strings.TrimSpace(jsonx.String(jsonx.Field(params, key))); value != "" {
			return value
		}
	}
	return strings.TrimSpace(jsonx.String(jsonx.Field(jsonx.Field(params, "_meta"), "systemPrompt")))
}
