// Package coddysetup registers the provider in Coddy's config.yaml without a
// YAML dependency: the file is edited as text, the way the Node setup does it,
// so comments and the order of other providers survive.
package coddysetup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Options describes the provider block to write.
type Options struct {
	Command   string
	Args      []string
	CoddyHome string
	// SummarizerPort is the loopback port of the provider's summary endpoint.
	// Coddy skips an ACP model in its compaction chain, so the summary has to
	// come from a model behind another provider: this one. Zero means the
	// default port of the summarizer.
	SummarizerPort int
}

// Result reports what Apply changed.
type Result struct {
	Source          string
	ProviderSet     bool
	ModelSet        bool
	CompactionSet   bool
	CompactionModel string
}

const (
	// summarizerProvider is the provider row Coddy asks for a summary. It is not
	// a real upstream: api_base points at the loopback endpoint of this binary.
	summarizerProvider = "gooddy-local"
	// summarizerModel is the model id that endpoint advertises.
	summarizerModel = "gooddy-ai-mode"
	// defaultSummarizerPort matches summarizer.DefaultPort.
	defaultSummarizerPort = 47654
	// summarizerContextWindow matches summarizer.ContextWindow.
	summarizerContextWindow = 128000
	// summarizerTimeoutMs bounds one blocking completion Coddy sends to the
	// summarizer. A summary of a long transcript takes Google AI Mode up to
	// half a minute, so the default timeout is too short.
	summarizerTimeoutMs = 600000
)

// Apply rewrites the gooddy provider block and the model entry, keeping every
// other provider, model and comment untouched. It is idempotent.
func Apply(source string, options Options) (Result, error) {
	lines := splitLines(source)
	providerBlock := renderProvider(options)
	var changed bool

	lines, changed = replaceEntry(lines, "providers", "  - name: gooddy", providerBlock)
	providerSet := changed

	modelBlock := renderModel()
	lines, changed = replaceEntry(lines, "models", "  - model: gooddy/google-ai-mode", modelBlock)
	modelSet := changed

	port := options.SummarizerPort
	if port <= 0 {
		port = defaultSummarizerPort
	}
	lines, changed = replaceEntry(lines, "providers", "  - name: "+summarizerProvider, renderSummarizerProvider(port))
	providerSet = providerSet || changed

	compactionModel := summarizerProvider + "/" + summarizerModel
	lines, changed = replaceEntry(lines, "models", "  - model: "+compactionModel, renderSummarizerModel())
	modelSet = modelSet || changed

	lines, changed = setSectionKey(lines, "compaction", "model", compactionModel, []string{"  enable: true"})
	compactionSet := changed

	// Exactly one trailing newline, so replacing the last entry of a section and
	// appending a new one produce the same bytes: the second apply must not
	// change the file.
	text := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	return Result{
		Source:          text,
		ProviderSet:     providerSet,
		ModelSet:        modelSet,
		CompactionSet:   compactionSet,
		CompactionModel: compactionModel,
	}, nil
}

// Write applies Apply to a config file, keeps a .bak copy and replaces the file
// atomically.
func Write(configPath string, options Options) (Result, error) {
	original, err := os.ReadFile(configPath)
	existed := err == nil
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	source := string(original)
	if !existed {
		source = "providers:\n\nmodels:\n"
	}
	result, err := Apply(source, options)
	if err != nil {
		return Result{}, err
	}
	if existed {
		if err := os.WriteFile(configPath+".bak", original, 0o600); err != nil {
			return Result{}, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return Result{}, err
	}
	temporary := configPath + ".tmp"
	if err := os.WriteFile(temporary, []byte(result.Source), 0o600); err != nil {
		return Result{}, err
	}
	if err := os.Rename(temporary, configPath); err != nil {
		return Result{}, err
	}
	return result, nil
}

func splitLines(source string) []string {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// replaceEntry puts block in place of the entry that starts with marker inside
// the top-level section, or appends it when the entry is absent.
func replaceEntry(lines []string, section, marker, block string) ([]string, bool) {
	start, end := sectionBounds(lines, section)
	if start < 0 {
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, section+":")
		lines = append(lines, strings.Split(block, "\n")...)
		lines = append(lines, "")
		return lines, true
	}
	entryStart := -1
	for index := start + 1; index < end; index++ {
		if strings.HasPrefix(lines[index], marker) {
			entryStart = index
			break
		}
	}
	if entryStart < 0 {
		insert := end
		for insert > start+1 && strings.TrimSpace(lines[insert-1]) == "" {
			insert--
		}
		merged := make([]string, 0, len(lines)+8)
		merged = append(merged, lines[:insert]...)
		merged = append(merged, strings.Split(block, "\n")...)
		merged = append(merged, lines[insert:]...)
		return merged, true
	}
	entryEnd := entryStart + 1
	for entryEnd < end && !strings.HasPrefix(lines[entryEnd], "  - ") {
		entryEnd++
	}
	// Keep the blank lines that separate this entry from the next section: an
	// insert keeps them, so a replace must keep them too or the file would
	// change on every run.
	for entryEnd > entryStart+1 && strings.TrimSpace(lines[entryEnd-1]) == "" {
		entryEnd--
	}
	merged := make([]string, 0, len(lines))
	merged = append(merged, lines[:entryStart]...)
	merged = append(merged, strings.Split(block, "\n")...)
	merged = append(merged, lines[entryEnd:]...)
	return merged, true
}

// sectionBounds returns the line range of a top-level section: its header and
// everything below it until the next top-level key.
func sectionBounds(lines []string, section string) (int, int) {
	start := -1
	for index, line := range lines {
		if strings.TrimSpace(line) == section+":" && !strings.HasPrefix(line, " ") {
			start = index
			break
		}
	}
	if start < 0 {
		return -1, -1
	}
	for index := start + 1; index < len(lines); index++ {
		line := lines[index]
		if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "#") {
			continue
		}
		return start, index
	}
	return start, len(lines)
}

func renderProvider(options Options) string {
	var builder strings.Builder
	builder.WriteString("  - name: gooddy\n")
	builder.WriteString("    type: acp\n")
	builder.WriteString("    acp:\n")
	builder.WriteString("      command: " + quote(options.Command) + "\n")
	builder.WriteString("      args:\n")
	for _, argument := range options.Args {
		builder.WriteString("        - " + quote(argument) + "\n")
	}
	// CODDY_HOME is not written here: Coddy passes its environment to the agent
	// it spawns, and without the variable the agent resolves <profile>/.coddy
	// itself. An absolute path in config.yaml only broke on another machine and
	// on a renamed profile. Own knobs go into env when the person needs them.
	builder.WriteString("      modes:\n")
	builder.WriteString("        plan: plan\n")
	builder.WriteString("        ask: ask\n")
	builder.WriteString("      permissions: ask\n")
	builder.WriteString("      process: shared\n")
	builder.WriteString("      idle_timeout_ms: 0")
	return builder.String()
}

func renderModel() string {
	return "  - model: gooddy/google-ai-mode\n" +
		"    max_context_tokens: 128000\n" +
		"    multimodal: true\n" +
		// Coddy's native image generation needs an OpenAI or codex provider; on
		// ACP it answers 400, so the entry must not ask for it.
		"    image_generation: false"
}

// renderSummarizerProvider is the row that points Coddy's compaction at the
// loopback endpoint of this binary. It is an ordinary OpenAI-compatible
// provider, which is exactly why Coddy accepts it as a summarizer.
func renderSummarizerProvider(port int) string {
	return "  - name: " + summarizerProvider + "\n" +
		"    type: openai\n" +
		"    api_base: " + fmt.Sprintf("http://127.0.0.1:%d/v1", port) + "\n" +
		"    api_key: " + summarizerProvider + "\n" +
		// A summary of a long transcript takes Google AI Mode half a minute, and
		// Coddy cancels a blocking completion at this timeout: the default of
		// about fifteen seconds is what turns a working summary into
		// "openai complete: context canceled".
		"    timeout_ms: " + fmt.Sprint(summarizerTimeoutMs)
}

func renderSummarizerModel() string {
	return "  - model: " + summarizerProvider + "/" + summarizerModel + "\n" +
		fmt.Sprintf("    max_context_tokens: %d\n", summarizerContextWindow) +
		"    image_generation: false"
}

// setSectionKey writes one key inside a top-level section, creating the section
// with the given defaults when it is absent. Every other key of the section
// keeps its value: the person's auto_enable, threshold_percent and the rest
// must survive setup.
func setSectionKey(lines []string, section, key, value string, defaults []string) ([]string, bool) {
	rendered := "  " + key + ": " + value
	start, end := sectionBounds(lines, section)
	if start < 0 {
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, section+":")
		lines = append(lines, defaults...)
		lines = append(lines, rendered)
		lines = append(lines, "")
		return lines, true
	}
	for index := start + 1; index < end; index++ {
		if strings.HasPrefix(strings.TrimSpace(lines[index]), key+":") {
			set := append([]string{}, lines[:index]...)
			set = append(set, rendered)
			set = append(set, lines[index+1:]...)
			return set, true
		}
	}
	merged := make([]string, 0, len(lines)+1)
	merged = append(merged, lines[:start+1]...)
	merged = append(merged, rendered)
	merged = append(merged, lines[start+1:]...)
	return merged, true
}

func quote(value string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `/`), `"`, `\"`) + `"`
}

// DefaultOptions describes this binary and the Coddy home it registers into.
func DefaultOptions() (Options, error) {
	executable, err := os.Executable()
	if err != nil {
		return Options{}, fmt.Errorf("locate the executable: %w", err)
	}
	home := strings.TrimSpace(os.Getenv("CODDY_HOME"))
	if home == "" {
		profile := os.Getenv("USERPROFILE")
		if profile == "" {
			return Options{}, fmt.Errorf("CODDY_HOME is empty and USERPROFILE is unknown")
		}
		home = filepath.Join(profile, ".coddy")
	}
	return Options{
		Command:   strings.ReplaceAll(executable, `\`, `/`),
		Args:      []string{"acp"},
		CoddyHome: strings.ReplaceAll(home, `\`, `/`),
	}, nil
}
