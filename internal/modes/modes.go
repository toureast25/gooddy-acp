// Package modes reads the per-mode tool allowlists that Coddy's settings UI
// edits. The file is re-read on every turn, so a change applies without a
// restart, exactly like src/mode-tools.js.
package modes

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gooddy-acp/internal/jsonx"
)

// MCP is the MCP half of one mode's allowlist.
type MCP struct {
	Allowed  bool
	Patterns []string
}

// Mode is one entry of modes.json.
type Mode struct {
	Tools []string
	MCP   MCP
}

// Names lists the supported modes in display order.
var Names = []string{"agent", "plan", "ask"}

var defaultTools = map[string][]string{
	"agent": {"*"},
	"plan":  {"read", "glob", "grep", "print_tree", "plan", "question"},
	"ask":   {"read", "glob", "grep", "print_tree", "question"},
}

var defaultMCP = map[string]MCP{
	"agent": {Allowed: true, Patterns: []string{"*"}},
	"plan":  {Allowed: false},
	"ask":   {Allowed: false},
}

// Defaults returns a fresh copy of the built-in allowlists.
func Defaults() map[string]Mode {
	result := make(map[string]Mode, len(Names))
	for _, name := range Names {
		result[name] = Mode{Tools: append([]string(nil), defaultTools[name]...), MCP: copyMCP(defaultMCP[name])}
	}
	return result
}

func copyMCP(value MCP) MCP {
	return MCP{Allowed: value.Allowed, Patterns: append([]string(nil), value.Patterns...)}
}

// Read loads path over the defaults. Any read, parse or shape error keeps the
// defaults for every mode.
func Read(path string) map[string]Mode {
	result := Defaults()
	if strings.TrimSpace(path) == "" {
		return result
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return result
	}
	parsed, err := jsonx.Parse(data)
	if err != nil {
		return result
	}
	root, err := jsonx.Object(parsed)
	if err != nil {
		return result
	}
	source := root
	if nested, ok := root["modes"].(map[string]any); ok {
		source = nested
	}
	for _, name := range Names {
		value, present := source[name]
		if !present {
			continue
		}
		result[name] = normalizeMode(value, defaultTools[name])
	}
	return result
}

func normalizeMode(value any, fallback []string) Mode {
	if list, ok := value.([]any); ok {
		tools, _ := normalizePatterns(list)
		if tools == nil {
			tools = append([]string(nil), fallback...)
		}
		return Mode{Tools: tools, MCP: inferMCP(tools)}
	}
	if object, ok := value.(map[string]any); ok {
		tools, _ := normalizePatterns(asList(object["tools"]))
		if tools == nil {
			tools = append([]string(nil), fallback...)
		}
		return Mode{Tools: tools, MCP: normalizeMCP(object["mcp"], tools)}
	}
	return Mode{Tools: append([]string(nil), fallback...)}
}

func asList(value any) []any {
	list, _ := value.([]any)
	return list
}

func normalizePatterns(items []any) ([]string, bool) {
	if items == nil {
		return nil, false
	}
	patterns := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			continue
		}
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}
	return patterns, true
}

func isMCPPattern(pattern string) bool {
	return strings.HasPrefix(pattern, "mcp__") || strings.Contains(pattern, "__")
}

func inferMCP(patterns []string) MCP {
	if contains(patterns, "*") {
		return MCP{Allowed: true, Patterns: []string{"*"}}
	}
	mcpPatterns := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		if isMCPPattern(pattern) {
			mcpPatterns = append(mcpPatterns, pattern)
		}
	}
	if len(mcpPatterns) == 0 {
		return MCP{}
	}
	return MCP{Allowed: true, Patterns: mcpPatterns}
}

func normalizeMCP(value any, tools []string) MCP {
	switch typed := value.(type) {
	case bool:
		if typed {
			return MCP{Allowed: true, Patterns: []string{"*"}}
		}
		return MCP{}
	case string:
		if typed == "*" {
			return MCP{Allowed: true, Patterns: []string{"*"}}
		}
		return inferMCP(tools)
	case []any:
		patterns, _ := normalizePatterns(typed)
		if len(patterns) > 0 {
			return MCP{Allowed: true, Patterns: patterns}
		}
		return MCP{}
	default:
		return inferMCP(tools)
	}
}

// Ensure writes the default modes file when it does not exist yet.
func Ensure(path string) (bool, error) {
	if strings.TrimSpace(path) == "" {
		return false, nil
	}
	if _, err := os.Stat(path); err == nil {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	payload := map[string]any{
		"modes": map[string]any{
			"agent": map[string]any{"tools": []any{"*"}, "mcp": true},
			"plan":  map[string]any{"tools": []any{"read", "glob", "grep", "print_tree", "plan", "question"}, "mcp": false},
			"ask":   map[string]any{"tools": []any{"read", "glob", "grep", "print_tree", "question"}, "mcp": false},
		},
	}
	encoded, err := jsonx.EncodeIndent(payload, "  ")
	if err != nil {
		return false, err
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(path, encoded, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// MatchesTool reports whether id is selected by an exact name, a prefix ending
// with '*' or '*'.
func MatchesTool(id string, patterns []string) bool {
	for _, pattern := range patterns {
		if pattern == "*" {
			return true
		}
		if strings.HasSuffix(pattern, "*") {
			if strings.HasPrefix(id, strings.TrimSuffix(pattern, "*")) {
				return true
			}
		} else if id == pattern {
			return true
		}
	}
	return false
}

// MatchesMCPTool accepts both the transport id (mcp__server__tool) and the
// shorter form Coddy shows (server__tool).
func MatchesMCPTool(id string, patterns []string) bool {
	for _, pattern := range patterns {
		if pattern == "*" {
			return true
		}
		if MatchesTool(id, []string{pattern}) {
			return true
		}
		if !strings.HasPrefix(pattern, "mcp__") && MatchesTool(id, []string{"mcp__" + pattern}) {
			return true
		}
	}
	return false
}

// MatchModeTools filters a tool list down to the ids one mode allows.
func MatchModeTools(ids []string, patterns []string) []string {
	matched := make([]string, 0, len(ids))
	for _, id := range ids {
		if MatchesTool(id, patterns) {
			matched = append(matched, id)
		}
	}
	sort.Strings(matched)
	return matched
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
