// Package tools implements the explicit tool protocol gooddy-acp teaches
// Google AI Mode: a fenced gooddy-tools JSON block, validated arguments, and
// the small local toolset (read, glob, grep, print_tree, write, run_command).
package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/prompts"
)

// Call is one parsed tool invocation.
type Call struct {
	ID        string
	Arguments map[string]any
}

// Result is what a tool returns to the model. IsError mirrors the Node
// `{ text, isError }` payload.
type Result struct {
	Text    string
	IsError bool
}

// Text builds a successful result.
func Text(value string) Result { return Result{Text: value} }

// Failure builds a failed result.
func Failure(value string) Result { return Result{Text: value, IsError: true} }

// Tool is one entry of the manifest plus its local handler.
type Tool struct {
	ID          string
	Description string
	Schema      map[string]any
	Handler     func(ctx context.Context, args map[string]any) (Result, error)
}

// Functions renders the tool list the way the OpenAI Responses API expects it:
// a `tools` array of function definitions with name, description and JSON
// schema. Google receives it as text, but the shape is the one a model knows.
func Functions(list []*Tool) []any {
	functions := make([]any, 0, len(list))
	for _, tool := range list {
		schema := tool.Schema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		functions = append(functions, map[string]any{
			"type":        "function",
			"name":        tool.ID,
			"description": tool.Description,
			"parameters":  schema,
			"strict":      true,
		})
	}
	return functions
}

var (
	fencedCall     = regexp.MustCompile("(?is)```gooddy-tools\\s*\\r?\\n(.*?)```")
	renderedHeader = regexp.MustCompile(`(?im)^[ \t]*gooddy-tools[ \t]*\r?\n`)
	renderedFooter = regexp.MustCompile(`(?i)(?:^|\r?\n)[ \t]*(?:Используйте код с осторожностью|Use code with caution)\.?[ \t]*(?:\r?\n|$)`)
)

// renderedSource returns the JSON that follows a bare `gooddy-tools` line and
// ends at Google's "Use code with caution" note. Go's regexp has no
// lookahead, so the two delimiters are found separately.
func renderedSource(text string) string {
	header := renderedHeader.FindStringIndex(text)
	if header == nil {
		return ""
	}
	body := text[header[1]:]
	if footer := renderedFooter.FindStringIndex(body); footer != nil {
		body = body[:footer[0]]
	}
	return body
}

// ParseCalls finds every gooddy-tools block in an answer. Google sometimes
// renders the fence as plain text, so a bare `gooddy-tools` line followed by
// JSON is accepted as well.
func ParseCalls(text string) ([]Call, error) {
	sources := make([]string, 0, 1)
	for _, match := range fencedCall.FindAllStringSubmatch(text, -1) {
		sources = append(sources, match[1])
	}
	if len(sources) == 0 {
		if source := renderedSource(text); source != "" {
			sources = append(sources, source)
		}
	}
	calls := make([]Call, 0, len(sources))
	for _, source := range sources {
		payload, err := jsonx.Parse([]byte(source))
		if err != nil {
			return nil, errors.New("Google AI Mode returned an invalid gooddy-tools JSON block")
		}
		items, ok := payload.([]any)
		if !ok {
			items = []any{payload}
		}
		for _, item := range items {
			object, err := jsonx.Object(item)
			if err != nil {
				continue
			}
			id := jsonx.String(object["tool"])
			if id == "" {
				id = jsonx.String(object["name"])
			}
			if strings.TrimSpace(id) == "" {
				return nil, errors.New("A gooddy-tools call has no tool name")
			}
			arguments := map[string]any{}
			if raw, present := object["arguments"]; present && raw != nil {
				parsed, err := jsonx.Object(raw)
				if err != nil {
					return nil, fmt.Errorf("Tool arguments must be a JSON object: %s", id)
				}
				arguments = parsed
			}
			calls = append(calls, Call{ID: strings.TrimSpace(id), Arguments: arguments})
		}
	}
	return calls, nil
}

// guidanceOrder keeps the default manifest order stable: prompts are stored in
// a map, but the instruction list must read the same on every turn.
var guidanceOrder = []string{"read", "glob", "grep", "print_tree", "write", "run_command", "memory", "plan", "question"}

// Manifest builds the JSON payload the model receives as gooddy-tools.json.
// promptSet may be nil, in which case the built-in prompts are used.
func Manifest(tools []*Tool, promptSet prompts.Set) map[string]any {
	if promptSet == nil {
		promptSet = prompts.Default()
	}
	manifest := promptSet.Child("toolManifest")
	if len(manifest) == 0 {
		manifest = prompts.Default().Child("toolManifest")
	}
	hasScheduler := false
	for _, tool := range tools {
		if strings.Contains(tool.ID, "/scheduler/jobs") {
			hasScheduler = true
			break
		}
	}
	instructions := make([]any, 0, 8+len(tools))
	appendIf := func(text string) {
		if text != "" {
			instructions = append(instructions, text)
		}
	}
	appendIf(manifest.Text("header"))
	appendIf(manifest.Text("howToChoose"))
	guidance := manifest.Child("guidance")
	present := make(map[string]bool, len(guidance))
	for _, tool := range tools {
		present[tool.ID] = true
	}
	for _, id := range guidanceOrder {
		if present[id] {
			appendIf(guidance.Text(id))
		}
	}
	// A user file may add guidance for a custom tool; keep those entries too.
	extra := make([]string, 0, len(guidance))
	for id := range guidance {
		known := false
		for _, candidate := range guidanceOrder {
			if candidate == id {
				known = true
				break
			}
		}
		if !known && present[id] {
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	for _, id := range extra {
		appendIf(guidance.Text(id))
	}
	appendIf(manifest.Text("shortestPath"))
	appendIf(manifest.Text("rulesTitle"))
	for _, rule := range manifest.List("rules") {
		if rule == "{schedulerRule}" {
			if hasScheduler {
				continue
			}
			rule = manifest.Text("schedulerRule")
		}
		appendIf(rule)
	}
	entries := make([]any, 0, len(tools))
	for _, tool := range tools {
		schema := tool.Schema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		entries = append(entries, map[string]any{
			"tool":        tool.ID,
			"description": tool.Description,
			"inputSchema": schema,
		})
	}
	return map[string]any{
		"schemaVersion": 1,
		"kind":          "gooddy-tool-protocol",
		"instructions":  instructions,
		"tools":         entries,
	}
}

// ManifestText renders the manifest the way buildToolInstructions does:
// two-space JSON, ready to attach as gooddy-tools.json.
func ManifestText(tools []*Tool, promptSet prompts.Set) string {
	payload, err := jsonx.EncodeIndent(Manifest(tools, promptSet), "  ")
	if err != nil {
		return ""
	}
	return string(payload)
}

// ResultsManifest builds gooddy-tool-results-<round>.json.
func ResultsManifest(results []CallResult, promptSet prompts.Set) map[string]any {
	if promptSet == nil {
		promptSet = prompts.Default()
	}
	items := make([]any, 0, len(results))
	for _, result := range results {
		items = append(items, map[string]any{
			"tool":      result.Call.ID,
			"arguments": result.Call.Arguments,
			"ok":        !result.IsError,
			"result":    result.Text,
		})
	}
	return map[string]any{
		"schemaVersion": 1,
		"kind":          "gooddy-tool-results",
		"instructions": []any{
			promptSet.Text("toolResultsRead"),
			promptSet.Text("toolResultsFileInstructions"),
			promptSet.Text("toolResultsContinue"),
		},
		"results": items,
	}
}

// CallResult is one executed call, kept for the results file.
type CallResult struct {
	Call    Call
	Text    string
	IsError bool
}

// ValidateArguments checks arguments against a tool manifest entry. The empty
// string means valid, matching validateToolArguments in src/tools.js.
func ValidateArguments(tool *Tool, arguments map[string]any) string {
	root := tool.Schema
	if root == nil {
		root = map[string]any{"type": "object"}
	}
	return checkValue(arguments, root, root, "arguments", map[string]bool{})
}

func checkValue(value any, source, root map[string]any, path string, seen map[string]bool) string {
	schema := dereference(source, root, seen)
	if schema == nil {
		return ""
	}
	if list, ok := schema["anyOf"].([]any); ok && len(list) > 0 {
		matched := false
		for _, item := range list {
			candidate, ok := item.(map[string]any)
			if ok && checkValue(value, candidate, root, path, seen) == "" {
				matched = true
				break
			}
		}
		if !matched {
			return path + " does not match any allowed schema"
		}
	}
	if list, ok := schema["oneOf"].([]any); ok && len(list) > 0 {
		matches := 0
		for _, item := range list {
			candidate, ok := item.(map[string]any)
			if ok && checkValue(value, candidate, root, path, seen) == "" {
				matches++
			}
		}
		if matches != 1 {
			return path + " must match exactly one allowed schema"
		}
	}
	if list, ok := schema["allOf"].([]any); ok {
		for _, item := range list {
			candidate, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if message := checkValue(value, candidate, root, path, seen); message != "" {
				return message
			}
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		matched := false
		for _, item := range enum {
			if sameJSON(item, value) {
				matched = true
				break
			}
		}
		if !matched {
			return path + " must be one of the enum values"
		}
	}
	if constant, present := schema["const"]; present && !sameJSON(constant, value) {
		return path + " does not match const"
	}

	types := schemaTypes(schema)
	if len(types) > 0 && !matchesAnyType(value, types) {
		return path + " must be " + strings.Join(types, " or ")
	}
	if object, ok := value.(map[string]any); ok {
		if required, ok := schema["required"].([]any); ok {
			for _, item := range required {
				key := jsonx.String(item)
				if _, present := object[key]; !present {
					return path + "." + key + " is required"
				}
			}
		}
		properties, _ := schema["properties"].(map[string]any)
		for key, item := range object {
			if property, present := properties[key]; present {
				candidate, ok := property.(map[string]any)
				if ok {
					if message := checkValue(item, candidate, root, path+"."+key, seen); message != "" {
						return message
					}
				}
				continue
			}
			switch additional := schema["additionalProperties"].(type) {
			case bool:
				if !additional {
					return path + "." + key + " is not allowed"
				}
			case map[string]any:
				if message := checkValue(item, additional, root, path+"."+key, seen); message != "" {
					return message
				}
			}
		}
	}
	if list, ok := value.([]any); ok {
		if minimum, ok := numberField(schema["minItems"]); ok && float64(len(list)) < minimum {
			return fmt.Sprintf("%s needs at least %d item(s)", path, int(minimum))
		}
		if maximum, ok := numberField(schema["maxItems"]); ok && float64(len(list)) > maximum {
			return fmt.Sprintf("%s allows at most %d item(s)", path, int(maximum))
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for index, item := range list {
				if message := checkValue(item, items, root, fmt.Sprintf("%s[%d]", path, index), seen); message != "" {
					return message
				}
			}
		}
	}
	if text, ok := value.(string); ok {
		length := float64(len([]rune(text)))
		if minimum, ok := numberField(schema["minLength"]); ok && length < minimum {
			return path + " is too short"
		}
		if maximum, ok := numberField(schema["maxLength"]); ok && length > maximum {
			return path + " is too long"
		}
		if pattern := jsonx.String(schema["pattern"]); pattern != "" {
			if regex, err := regexp.Compile(pattern); err == nil && !regex.MatchString(text) {
				return path + " does not match the required pattern"
			}
		}
	}
	if number, ok := numericValue(value); ok {
		if minimum, ok := numberField(schema["minimum"]); ok && number < minimum {
			return path + " is below the minimum"
		}
		if maximum, ok := numberField(schema["maximum"]); ok && number > maximum {
			return path + " is above the maximum"
		}
	}
	return ""
}

func dereference(schema, root map[string]any, seen map[string]bool) map[string]any {
	reference := jsonx.String(schema["$ref"])
	if !strings.HasPrefix(reference, "#/") {
		return schema
	}
	if seen[reference] {
		return map[string]any{}
	}
	seen[reference] = true
	var target any = root
	for _, part := range strings.Split(reference[2:], "/") {
		key := strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		object, ok := target.(map[string]any)
		if !ok {
			return map[string]any{}
		}
		target = object[key]
	}
	next, ok := target.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return dereference(next, root, seen)
}

func schemaTypes(schema map[string]any) []string {
	switch value := schema["type"].(type) {
	case string:
		return []string{value}
	case []any:
		types := make([]string, 0, len(value))
		for _, item := range value {
			if name := jsonx.String(item); name != "" {
				types = append(types, name)
			}
		}
		return types
	default:
		return nil
	}
}

func matchesAnyType(value any, types []string) bool {
	for _, name := range types {
		switch name {
		case "object":
			if _, ok := value.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := value.([]any); ok {
				return true
			}
		case "string":
			if _, ok := value.(string); ok {
				return true
			}
		case "number":
			if _, ok := numericValue(value); ok {
				return true
			}
		case "integer":
			if number, ok := numericValue(value); ok && number == float64(int64(number)) {
				return true
			}
		case "boolean":
			if _, ok := value.(bool); ok {
				return true
			}
		case "null":
			if value == nil {
				return true
			}
		}
	}
	return false
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case float64:
		return typed, true
	default:
		return 0, false
	}
}

func numberField(value any) (float64, bool) { return numericValue(value) }

func sameJSON(left, right any) bool {
	leftJSON, err := jsonx.Encode(left)
	if err != nil {
		return false
	}
	rightJSON, err := jsonx.Encode(right)
	if err != nil {
		return false
	}
	return string(leftJSON) == string(rightJSON)
}

// StringArg reads a trimmed string argument.
func StringArg(args map[string]any, name string) string {
	return strings.TrimSpace(jsonx.String(args[name]))
}

// RawStringArg reads a string argument without trimming (file contents).
func RawStringArg(args map[string]any, name string) string {
	return jsonx.String(args[name])
}

// IntArg reads an integer argument, returning fallback when absent.
func IntArg(args map[string]any, name string, fallback int) int {
	if value, ok := numericValue(args[name]); ok {
		return int(value)
	}
	return fallback
}

// BoolArg reads a boolean argument.
func BoolArg(args map[string]any, name string) bool {
	return jsonx.Bool(args[name])
}

// ToolBlockFilter hides streaming gooddy-tools blocks from the user, including
// blocks split across chunks. Ported from src/tools.js.
type ToolBlockFilter struct {
	buffer string
	mode   string
}

var (
	fencedEnd   = regexp.MustCompile("(?m)(?:^|\\r?\\n)```")
	renderedEnd = regexp.MustCompile(`(?is)(?:^|\r?\n)[ \t]*(?:Используйте код с осторожностью|Use code with caution)\.?[ \t]*(?:\r?\n|$)`)
	fenceTail   = regexp.MustCompile("(?:\r\n|\n|\r|^)`{0,2}$")
	renderedPre = regexp.MustCompile(`(?im)^[ \t]*gooddy-tools[ \t]*\r?\n`)
)

// Push consumes the next chunk and returns the text safe to show.
func (f *ToolBlockFilter) Push(chunk string) string {
	f.buffer += chunk
	var output strings.Builder
	for f.buffer != "" {
		switch f.mode {
		case "fenced":
			location := fencedEnd.FindStringIndex(f.buffer)
			if location == nil {
				f.buffer = keepFenceTail(f.buffer)
				return output.String()
			}
			f.buffer = f.buffer[location[1]:]
			f.buffer = strings.TrimPrefix(f.buffer, "\r\n")
			f.buffer = strings.TrimPrefix(f.buffer, "\n")
			f.mode = ""
			continue
		case "rendered":
			location := renderedEnd.FindStringIndex(f.buffer)
			if location == nil {
				f.buffer = tail(f.buffer, 64)
				return output.String()
			}
			f.buffer = f.buffer[location[1]:]
			f.mode = ""
			continue
		}
		fencedStart := strings.Index(strings.ToLower(f.buffer), "```gooddy-tools")
		renderedStart := -1
		if match := renderedPre.FindStringIndex(f.buffer); match != nil {
			renderedStart = match[0]
		}
		start := -1
		if fencedStart >= 0 && (renderedStart < 0 || fencedStart < renderedStart) {
			start = fencedStart
		} else {
			start = renderedStart
		}
		if start < 0 {
			safe := len(f.buffer) - 64
			if safe <= 0 {
				return output.String()
			}
			output.WriteString(f.buffer[:safe])
			f.buffer = f.buffer[safe:]
			return output.String()
		}
		output.WriteString(f.buffer[:start])
		if start == fencedStart {
			f.buffer = f.buffer[start+len("```gooddy-tools"):]
			f.mode = "fenced"
			continue
		}
		f.buffer = f.buffer[renderedStart:]
		if match := renderedPre.FindStringIndex(f.buffer); match != nil {
			f.buffer = f.buffer[match[1]:]
		}
		f.mode = "rendered"
	}
	return output.String()
}

// Finish flushes text that is not part of a tool block.
func (f *ToolBlockFilter) Finish() string {
	if f.mode != "" {
		f.buffer = ""
		f.mode = ""
		return ""
	}
	output := f.buffer
	f.buffer = ""
	return output
}

func keepFenceTail(value string) string {
	if match := fenceTail.FindString(value); match != "" {
		return match
	}
	return ""
}

func tail(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[len(value)-limit:]
}
