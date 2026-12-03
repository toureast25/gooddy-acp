// Package prompts holds every instruction sent to Google. The JSON file is
// re-read on each turn; a missing or broken file falls back to the defaults,
// which mirror src/prompts.js.
package prompts

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gooddy-acp/internal/jsonx"
)

// Set is the prompts tree. Values are strings, arrays of strings or nested
// objects, exactly like the JSON file the user can edit.
type Set map[string]any

// Default returns a fresh copy of the built-in prompts.
func Default() Set { return defaultTree() }

// Read loads path over the defaults. Any read or parse error yields the
// defaults untouched, matching readPrompts in src/prompts.js.
func Read(path string) Set {
	result := Default()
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
	if nested, ok := root["prompts"].(map[string]any); ok {
		source = nested
	}
	merge(result, source)
	return result
}

func merge(base, extra map[string]any) {
	for key, value := range extra {
		if object, ok := value.(map[string]any); ok {
			if current, ok := base[key].(map[string]any); ok {
				merge(current, object)
				continue
			}
		}
		base[key] = value
	}
}

// Ensure writes the default prompts when path does not exist yet.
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
	payload, err := jsonx.EncodeIndent(map[string]any(Default()), "  ")
	if err != nil {
		return false, err
	}
	payload = append(payload, '\n')
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

var placeholder = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

// Render fills {placeholders} that exist in values and leaves unknown ones
// untouched, exactly like renderPrompt in src/prompts.js.
func Render(template string, values map[string]any) string {
	return placeholder.ReplaceAllStringFunc(template, func(match string) string {
		name := match[1 : len(match)-1]
		value, present := values[name]
		if !present {
			return match
		}
		return Stringify(value)
	})
}

// Stringify formats a placeholder value the way String(value) does in JS.
func Stringify(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case int:
		return strconv.FormatInt(int64(typed), 10)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		encoded, err := jsonx.Encode(value)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
}

// Text returns a nested string, or "" when the path is absent or not a string.
func (s Set) Text(key string) string {
	return jsonx.String(s[key])
}

// List returns a string array; non-string items are skipped.
func (s Set) List(key string) []string {
	items, ok := s[key].([]any)
	if !ok {
		return nil
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			values = append(values, text)
		}
	}
	return values
}

// Child returns a nested object, or an empty one when the key is absent.
func (s Set) Child(key string) Set {
	if object, ok := s[key].(map[string]any); ok {
		return object
	}
	return Set{}
}
