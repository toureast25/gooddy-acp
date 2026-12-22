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
	"strconv"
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

// toolFence is the fence label the provider teaches the model.
const toolFence = "gooddy-tools"

// fencedBlock is one fenced block of an answer: the label after the fence and
// the lines inside it.
type fencedBlock struct {
	label string
	body  string
}

// splitFences reads the fenced blocks of an answer by lines. A closing fence is
// a line of markers on its own: a ``` inside a string value (a code listing in
// a tool call) used to cut the block there and leave half an object.
func splitFences(text string) []fencedBlock {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	blocks := make([]fencedBlock, 0, 1)
	marker := ""
	label := ""
	var body strings.Builder
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if marker == "" {
			if open := fenceMarkerOf(line); open != "" {
				marker = open
				label = strings.TrimSpace(strings.TrimPrefix(trimmed, open))
				body.Reset()
			}
			continue
		}
		if trimmed == marker || (strings.HasPrefix(trimmed, marker) && strings.TrimSpace(strings.TrimPrefix(trimmed, marker)) == "") {
			blocks = append(blocks, fencedBlock{label: label, body: body.String()})
			marker = ""
			continue
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	return blocks
}

// fenceMarkerOf returns the marker of a fence line, or "" for ordinary prose.
func fenceMarkerOf(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return ""
	}
	for _, char := range []byte{'`', '~'} {
		count := 0
		for count < len(trimmed) && trimmed[count] == char {
			count++
		}
		if count < 3 {
			continue
		}
		if char == '`' && strings.ContainsRune(trimmed[count:], '`') {
			return ""
		}
		return strings.Repeat(string(char), count)
	}
	return ""
}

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

// looksLikeCall reports whether a block of text is a tool call written in the
// shape a model knows: an object with a tool name and arguments, or any block
// the model labelled as the provider's own tool fence.
func looksLikeCall(text string) bool {
	trimmed := strings.TrimSpace(text)
	if open := fenceMarkerOf(firstLine(trimmed)); open != "" {
		label := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(firstLine(trimmed), open)))
		if strings.HasPrefix(label, toolFence) {
			return true
		}
		trimmed = strings.TrimSpace(withoutFenceLines(trimmed, open))
	}
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return false
	}
	hasName := strings.Contains(trimmed, `"tool"`) || strings.Contains(trimmed, `"name"`)
	return hasName && strings.Contains(trimmed, `"arguments"`)
}

// withoutFenceLines drops the opening line and the closing fence of a block.
func withoutFenceLines(text, marker string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	if len(lines) > 0 {
		lines = lines[1:]
	}
	for index := len(lines) - 1; index >= 0; index-- {
		trimmed := strings.TrimSpace(lines[index])
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, marker) && strings.TrimSpace(strings.TrimPrefix(trimmed, marker)) == "" {
			lines = lines[:index]
		}
		break
	}
	return strings.Join(lines, "\n")
}

// WholeCallJSON reports whether a tool call payload parses, with the same repair
// ParseCalls applies. The wait loop asks this before taking an answer as whole,
// and the two must not disagree: a payload the parser would repair kept the wait
// alive until the timeout, and the tool call Google had already written was
// never executed.
func WholeCallJSON(text string) bool {
	if _, err := jsonx.Parse([]byte(text)); err == nil {
		return true
	}
	_, err := jsonx.Parse([]byte(repairCallJSON(text)))
	return err == nil
}

// callSources collects the payloads that may hold a tool call. Google renders
// the call as a ```gooddy-tools block on a good day and as a plain ```json
// block on a bad one; both are read, and the label only decides whether the
// content has to look like a call to be taken as one.
func callSources(text string) []string {
	sources := make([]string, 0, 1)
	for _, block := range splitFences(text) {
		label := strings.ToLower(strings.TrimSpace(block.label))
		switch {
		case label == toolFence || strings.HasPrefix(label, toolFence):
			sources = append(sources, block.body)
		case label == "" || label == "json" || label == "jsonc":
			if looksLikeCall(block.body) {
				sources = append(sources, block.body)
			}
		}
	}
	if len(sources) == 0 {
		if source := renderedSource(text); source != "" && looksLikeCall(source) {
			sources = append(sources, source)
		}
	}
	return sources
}

// LooksLikeCall reports whether an answer carries a tool call in a fence shape
// ParseCalls did not accept. Such a text is a protocol failure, not the answer:
// shown to the person it looks like the model answered with a raw JSON object.
func LooksLikeCall(text string) bool {
	for _, block := range splitFences(text) {
		label := strings.ToLower(strings.TrimSpace(block.label))
		if label == toolFence || strings.HasPrefix(label, toolFence) {
			return true
		}
		if looksLikeCall(block.body) {
			return true
		}
	}
	return looksLikeCall(text)
}

// ParseCalls finds every tool call block in an answer. Google sometimes renders
// the fence as plain text and sometimes as a ```json block, so both are
// accepted. A payload that does not parse is repaired once before the call is
// refused: Google writes a long HTML string without escaping its quotes, and a
// second round trip usually produces the same block again.
func ParseCalls(text string) ([]Call, error) {
	sources := callSources(text)
	calls := make([]Call, 0, len(sources))
	for _, source := range sources {
		payload, err := jsonx.Parse([]byte(source))
		if err != nil {
			repaired, repairErr := jsonx.Parse([]byte(repairCallJSON(source)))
			if repairErr != nil {
				return nil, fmt.Errorf("Google AI Mode returned an invalid %s JSON block (%s): %w",
					toolFence, snippet(source, err), err)
			}
			payload = repaired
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

// snippet quotes the text around a parse position, so the log says which key
// the model got wrong.
func snippet(text string, err error) string {
	position := len(text) / 2
	if index := strings.LastIndex(err.Error(), "at byte "); index >= 0 {
		if value, convErr := strconv.Atoi(strings.TrimSpace(err.Error()[index+len("at byte "):])); convErr == nil {
			position = value
		}
	}
	start := position - 40
	if start < 0 {
		start = 0
	}
	end := position + 40
	if end > len(text) {
		end = len(text)
	}
	return fmt.Sprintf("near %q", strings.TrimSpace(text[start:end]))
}

// repairCallJSON escapes the quotes Google leaves raw inside a string value,
// turns raw line breaks into \n and doubles a backslash that starts no valid
// escape. A code block with HTML inside a JSON string arrives without those
// backslashes, and a Windows path arrives with them raw: both stop parsing at
// the first character the strict reader rejects.
func repairCallJSON(text string) string {
	var out strings.Builder
	out.Grow(len(text) + 16)
	inString := false
	for index := 0; index < len(text); index++ {
		char := text[index]
		switch {
		case char == '\\' && inString:
			next := byte(0)
			if index+1 < len(text) {
				next = text[index+1]
			}
			switch {
			case next == 'u' && index+5 < len(text) && isHexDigits(text[index+2:index+6]):
				out.WriteString(text[index : index+6])
				index += 5
			case strings.IndexByte("\"\\/bfnrt", next) >= 0:
				out.WriteString(text[index : index+2])
				index++
			default:
				// A raw Windows path: the backslash is a separator here, not an
				// escape, so it has to be doubled for the reader.
				out.WriteString(`\\`)
			}
		case char == '"':
			if !inString {
				inString = true
				out.WriteByte(char)
				continue
			}
			if closesJSONString(text, index) {
				inString = false
				out.WriteByte(char)
				continue
			}
			out.WriteString(`\"`)
		case inString && char == '\n':
			out.WriteString(`\n`)
		case inString && char == '\t':
			out.WriteString(`\t`)
		case inString && char == '\r':
			continue
		default:
			out.WriteByte(char)
		}
	}
	return out.String()
}

// isHexDigits reports whether the text is a run of the four hex digits a \u
// escape needs.
func isHexDigits(text string) bool {
	if len(text) != 4 {
		return false
	}
	for index := 0; index < len(text); index++ {
		char := text[index]
		hex := (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')
		if !hex {
			return false
		}
	}
	return true
}

// closesJSONString reports whether the quote at index ends the string value:
// after it only whitespace may stand before a structural character.
func closesJSONString(text string, index int) bool {
	for position := index + 1; position < len(text); position++ {
		switch text[position] {
		case ' ', '\t', '\r', '\n':
			continue
		case ',', '}', ']', ':', '"':
			return true
		}
		return false
	}
	return true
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

// ToolBlockFilter hides streaming tool call blocks from the user, including
// blocks split across chunks. Ported from src/tools.js, and widened: Google also
// renders a call as a plain ```json block, and that text used to reach the chat
// and stay there as the answer.
type ToolBlockFilter struct {
	buffer      string
	mode        string
	block       string
	blockMarker string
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
		case "block":
			// A plain fence is held until its closing line: the block is a tool
			// call or a listing, and only the finished block says which.
			end := blockEnd(f.blockMarker, f.buffer)
			if end < 0 {
				f.block += f.buffer
				f.buffer = ""
				return output.String()
			}
			length := lineLength(f.buffer, end)
			f.block += f.buffer[:end+length]
			f.buffer = f.buffer[end+length:]
			if !looksLikeCall(f.block) {
				output.WriteString(f.block)
			}
			f.block = ""
			f.mode = ""
			continue
		}
		fencedStart := strings.Index(strings.ToLower(f.buffer), "```gooddy-tools")
		renderedStart := -1
		if match := renderedPre.FindStringIndex(f.buffer); match != nil {
			renderedStart = match[0]
		}
		blockStart, marker := fenceStartOf(f.buffer)
		start := -1
		kind := ""
		for _, candidate := range []struct {
			index int
			kind  string
		}{{fencedStart, "fenced"}, {renderedStart, "rendered"}, {blockStart, "block"}} {
			if candidate.index < 0 {
				continue
			}
			if start < 0 || candidate.index < start {
				start = candidate.index
				kind = candidate.kind
			}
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
		switch kind {
		case "fenced":
			f.buffer = f.buffer[start+len("```gooddy-tools"):]
			f.mode = "fenced"
			continue
		case "block":
			f.block = ""
			f.blockMarker = marker
			f.buffer = f.buffer[start:]
			f.mode = "block"
			continue
		}
		// The bare gooddy-tools header: the JSON that follows it is not shown.
		f.buffer = f.buffer[renderedStart:]
		if match := renderedPre.FindStringIndex(f.buffer); match != nil {
			f.buffer = f.buffer[match[1]:]
		}
		f.mode = "rendered"
	}
	return output.String()
}

// fenceStartOf returns the index of the first fence opening line in text and the
// marker it opens with, or -1 when there is none.
func fenceStartOf(text string) (int, string) {
	lines := strings.SplitAfter(text, "\n")
	offset := 0
	for _, line := range lines {
		if marker := fenceMarkerOf(strings.TrimRight(line, "\r\n")); marker != "" {
			return offset, marker
		}
		offset += len(line)
	}
	return -1, ""
}

// blockEnd returns the index of the line that closes the held block in buffer,
// or -1 when the closing fence has not arrived yet.
func blockEnd(marker, buffer string) int {
	if marker == "" {
		return -1
	}
	offset := 0
	for _, line := range strings.SplitAfter(buffer, "\n") {
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r\n"))
		if strings.HasPrefix(trimmed, marker) && strings.TrimSpace(strings.TrimPrefix(trimmed, marker)) == "" {
			return offset
		}
		offset += len(line)
	}
	return -1
}

func firstLine(text string) string {
	if index := strings.Index(text, "\n"); index >= 0 {
		return text[:index]
	}
	return text
}

// lineLength returns the length of the line starting at index, newline included.
func lineLength(buffer string, index int) int {
	if end := strings.Index(buffer[index:], "\n"); end >= 0 {
		return end + 1
	}
	return len(buffer) - index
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
