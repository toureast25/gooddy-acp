package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	defaultReadLines  = 300
	maxReadLines      = 2000
	maxReadBytes      = 400 * 1024
	defaultGrepLines  = 100
	maxGrepLines      = 500
	maxGrepFileBytes  = 2 * 1024 * 1024
	maxGrepDepth      = 20
	maxGrepFiles      = 20000
	defaultGlobLines  = 200
	maxGlobLines      = 2000
	defaultTreeDepth  = 2
	maxTreeDepth      = 6
	defaultTreeRows   = 400
	maxTreeRows       = 2000
	maxCommandOutput  = 200 * 1024
	defaultCommandMs  = 120000
	maxCommandMs      = 600000
	shellCommandLabel = "run_command"
)

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true,
	"coverage": true, ".venv": true, "__pycache__": true, ".idea": true, ".vscode": true,
}

// Basic returns the local toolset for a session workspace.
func Basic(cwd string) []*Tool {
	root := resolvedRoot(cwd)
	return []*Tool{
		readTool(root),
		globTool(root),
		grepTool(root),
		treeTool(root),
		writeTool(root),
		runCommandTool(root),
	}
}

func readTool(cwd string) *Tool {
	return &Tool{
		ID:          "read",
		Description: "Read a text file from the workspace as numbered lines, paging with offset and limit. Use when the path is already known and you need the content or a specific range. To find a file, a symbol or every occurrence of text, use grep instead.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":   map[string]any{"type": "string", "description": "File path, relative to the workspace root or absolute."},
				"offset": map[string]any{"type": "integer", "minimum": 1, "description": "First line to return, 1-based. Default 1."},
				"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": maxReadLines, "description": "Maximum number of lines. Default 300."},
			},
			"required":             []any{"path"},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any) (Result, error) {
			file := resolvePath(cwd, StringArg(args, "path"), "")
			info, err := os.Stat(file)
			if err != nil {
				return Result{}, fmt.Errorf("cannot open %s: %v", relativeTo(cwd, file), err)
			}
			if info.IsDir() {
				return Result{}, fmt.Errorf("%s is a directory. Use grep to search inside it or run_command to list it.", relativeTo(cwd, file))
			}
			if !info.Mode().IsRegular() {
				return Result{}, fmt.Errorf("%s is not a regular file", relativeTo(cwd, file))
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return Result{}, fmt.Errorf("cannot open %s: %v", relativeTo(cwd, file), err)
			}
			if looksBinary(data) {
				return Result{}, fmt.Errorf("%s looks binary (%d bytes)", relativeTo(cwd, file), info.Size())
			}
			lines := splitLines(decodeText(data))
			if len(lines) > 1 && lines[len(lines)-1] == "" && strings.HasSuffix(decodeText(data), "\n") {
				lines = lines[:len(lines)-1]
			}
			total := len(lines)
			offset := max(IntArg(args, "offset", 1), 1)
			if offset > total {
				return Text(fmt.Sprintf("File %s has %d line(s); nothing at offset %d.", relativeTo(cwd, file), total, offset)), nil
			}
			limit := min(max(IntArg(args, "limit", defaultReadLines), 1), maxReadLines)
			output := make([]string, 0, limit)
			bytesUsed := 0
			for index := offset - 1; index < len(lines) && len(output) < limit; index++ {
				numbered := strconv.Itoa(index+1) + ": " + lines[index]
				bytesUsed += len(numbered) + 1
				if bytesUsed > maxReadBytes {
					break
				}
				output = append(output, numbered)
			}
			if len(output) == 0 {
				return Text(fmt.Sprintf("File %s has %d line(s); nothing at offset %d.", relativeTo(cwd, file), total, offset)), nil
			}
			text := strings.Join(output, "\n")
			last := offset + len(output) - 1
			if last < total {
				text += fmt.Sprintf("\n... [%s: lines %d-%d of %d; continue with offset=%d]", relativeTo(cwd, file), offset, last, total, last+1)
			}
			return Text(text), nil
		},
	}
}

func globTool(cwd string) *Tool {
	return &Tool{
		ID:          "glob",
		Description: "Find files by a glob pattern such as **/*.bsl, src/**/*.js or *.md and return their paths. Use when you know part of a name or an extension but not the folder; use grep when you need file contents, and print_tree when you need the shape of one folder.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern":     map[string]any{"type": "string", "description": "Glob to match, for example **/*.bsl. ** crosses folders, * stays inside one name."},
				"path":        map[string]any{"type": "string", "description": "Folder to search. Defaults to the workspace root."},
				"max_results": map[string]any{"type": "integer", "minimum": 1, "maximum": maxGlobLines, "description": "Maximum paths to return. Default 200."},
			},
			"required":             []any{"pattern"},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any) (Result, error) {
			pattern := StringArg(args, "pattern")
			if pattern == "" {
				return Result{}, errors.New("pattern is empty")
			}
			root := resolvePath(cwd, StringArg(args, "path"), "")
			info, err := os.Stat(root)
			if err != nil {
				return Result{}, fmt.Errorf("cannot open %s: %v", relativeTo(cwd, root), err)
			}
			if !info.IsDir() {
				return Result{}, fmt.Errorf("%s is not a directory. glob searches inside a folder.", relativeTo(cwd, root))
			}
			limit := min(max(IntArg(args, "max_results", defaultGlobLines), 1), maxGlobLines)
			files, err := collectFiles(ctx, root, pattern)
			if err != nil {
				return Result{}, err
			}
			if len(files) == 0 {
				return Text(fmt.Sprintf("No files match %q in %s.", pattern, relativeTo(cwd, root))), nil
			}
			sort.Strings(files)
			shown := files
			if len(shown) > limit {
				shown = shown[:limit]
			}
			lines := []string{fmt.Sprintf("Found %d file(s) matching %q in %s%s:",
				len(files), pattern, relativeTo(cwd, root), ternary(len(files) > len(shown), fmt.Sprintf(" (showing %d)", len(shown)), ""))}
			for _, file := range shown {
				lines = append(lines, relativeTo(cwd, file))
			}
			return Text(strings.Join(lines, "\n")), nil
		},
	}
}

func treeTool(cwd string) *Tool {
	return &Tool{
		ID:          "print_tree",
		Description: "Print the directory tree of one folder down to a chosen depth. Use to learn a project layout in one call; use glob to find paths by pattern and grep to search file contents. Skips .git, node_modules, vendor and other build folders.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":        map[string]any{"type": "string", "description": "Folder to print. Defaults to the workspace root."},
				"depth":       map[string]any{"type": "integer", "minimum": 1, "maximum": maxTreeDepth, "description": "How many folder levels to show. Default 2."},
				"max_entries": map[string]any{"type": "integer", "minimum": 1, "maximum": maxTreeRows, "description": "Maximum rows to print. Default 400."},
			},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any) (Result, error) {
			root := resolvePath(cwd, StringArg(args, "path"), "")
			info, err := os.Stat(root)
			if err != nil {
				return Result{}, fmt.Errorf("cannot open %s: %v", relativeTo(cwd, root), err)
			}
			if !info.IsDir() {
				return Text(relativeTo(cwd, root)), nil
			}
			depth := min(max(IntArg(args, "depth", defaultTreeDepth), 1), maxTreeDepth)
			maxEntries := min(max(IntArg(args, "max_entries", defaultTreeRows), 1), maxTreeRows)
			lines := []string{relativeTo(cwd, root) + "/"}
			printed := 0
			truncated := false

			var walk func(dir, prefix string, level int)
			walk = func(dir, prefix string, level int) {
				if truncated || level > depth {
					return
				}
				if ctx.Err() != nil {
					return
				}
				entries, err := os.ReadDir(dir)
				if err != nil {
					return
				}
				visible := make([]os.DirEntry, 0, len(entries))
				for _, entry := range entries {
					if entry.Type()&fs.ModeSymlink != 0 {
						continue
					}
					if entry.IsDir() && skipDirs[entry.Name()] {
						continue
					}
					visible = append(visible, entry)
				}
				sort.SliceStable(visible, func(left, right int) bool {
					if visible[left].IsDir() != visible[right].IsDir() {
						return visible[left].IsDir()
					}
					return visible[left].Name() < visible[right].Name()
				})
				for index, entry := range visible {
					if printed >= maxEntries {
						truncated = true
						return
					}
					last := index == len(visible)-1
					branch := "├─ "
					childPrefix := prefix + "│  "
					if last {
						branch = "└─ "
						childPrefix = prefix + "   "
					}
					suffix := ""
					if entry.IsDir() {
						suffix = "/"
					}
					lines = append(lines, prefix+branch+entry.Name()+suffix)
					printed++
					if entry.IsDir() {
						walk(filepath.Join(dir, entry.Name()), childPrefix, level+1)
					}
				}
			}
			walk(root, "", 1)
			if truncated {
				lines = append(lines, fmt.Sprintf("... (truncated at %d entries)", maxEntries))
			}
			return Text(strings.Join(lines, "\n")), nil
		},
	}
}

func grepTool(cwd string) *Tool {
	return &Tool{
		ID:          "grep",
		Description: "Search file contents with a JavaScript regular expression and return matching path:line: text rows. Use to locate files, definitions, symbols or usages, or any text whose location you do not know; one call covers many files, so start here for \"where is X\". Narrow with include (for example *.bsl) and path. Skips binary files, .git, node_modules and vendor.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pattern":        map[string]any{"type": "string", "description": "JavaScript regular expression to search for."},
				"path":           map[string]any{"type": "string", "description": "File or directory to search. Defaults to the workspace root."},
				"include":        map[string]any{"type": "string", "description": "Only search paths matching this glob or substring, for example *.bsl or **/*.js."},
				"case_sensitive": map[string]any{"type": "boolean", "description": "Match case-sensitively. Default false."},
				"max_results":    map[string]any{"type": "integer", "minimum": 1, "maximum": maxGrepLines, "description": "Maximum matching lines. Default 100."},
			},
			"required":             []any{"pattern"},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any) (Result, error) {
			expression := StringArg(args, "pattern")
			if !BoolArg(args, "case_sensitive") {
				expression = "(?i)" + expression
			}
			regex, err := regexp.Compile(expression)
			if err != nil {
				return Result{}, fmt.Errorf("invalid regular expression: %v", err)
			}
			target := resolvePath(cwd, StringArg(args, "path"), "")
			root := resolvedRoot(cwd)
			limit := min(max(IntArg(args, "max_results", defaultGrepLines), 1), maxGrepLines)
			info, err := os.Stat(target)
			if err != nil {
				return Result{}, fmt.Errorf("cannot open %s: %v", relativeTo(root, target), err)
			}
			files := []string{target}
			if info.IsDir() {
				files, err = collectFiles(ctx, target, StringArg(args, "include"))
				if err != nil {
					return Result{}, err
				}
			}
			matches := make([]string, 0, limit)
			filesWithMatches := 0
			scanned := 0
			for _, file := range files {
				if ctx.Err() != nil {
					return Result{}, ctx.Err()
				}
				if len(matches) >= limit {
					break
				}
				fileInfo, err := os.Stat(file)
				if err != nil || !fileInfo.Mode().IsRegular() || fileInfo.Size() > maxGrepFileBytes {
					continue
				}
				data, err := os.ReadFile(file)
				if err != nil || looksBinary(data) {
					continue
				}
				scanned++
				relative := relativeTo(root, file)
				found := false
				for index, line := range splitLines(decodeText(data)) {
					if len(matches) >= limit {
						break
					}
					if !regex.MatchString(line) {
						continue
					}
					if !found {
						filesWithMatches++
						found = true
					}
					trimmed := strings.TrimRight(line, " \t\r\n")
					runes := []rune(trimmed)
					if len(runes) > 300 {
						trimmed = string(runes[:300]) + "…"
					}
					matches = append(matches, fmt.Sprintf("%s:%d: %s", relative, index+1, trimmed))
				}
			}
			if len(matches) == 0 {
				return Text(fmt.Sprintf("No matches for /%s/ in %s (%d file(s) searched).", StringArg(args, "pattern"), relativeTo(root, target), scanned)), nil
			}
			header := fmt.Sprintf("Found %d match(es) in %d file(s) of %d searched%s:",
				len(matches), filesWithMatches, scanned, ternary(len(matches) >= limit, " (limit reached)", ""))
			return Text(strings.Join(append([]string{header}, matches...), "\n")), nil
		},
	}
}

func writeTool(cwd string) *Tool {
	return &Tool{
		ID:          "write",
		Description: "Create or fully overwrite a text file, creating parent directories when needed. Use when you know the complete new content. To change part of an existing file, read it, then write the whole updated content; use run_command for moves, copies and deletions.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "File path, relative to the workspace root or absolute."},
				"content": map[string]any{"type": "string", "description": "Full new file content."},
			},
			"required":             []any{"path", "content"},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any) (Result, error) {
			file := resolvePath(cwd, StringArg(args, "path"), "")
			content := RawStringArg(args, "content")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				return Result{}, err
			}
			if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
				return Result{}, err
			}
			return Text(fmt.Sprintf("Wrote %d bytes to %s", len(content), relativeTo(cwd, file))), nil
		},
	}
}

func runCommandTool(cwd string) *Tool {
	return &Tool{
		ID:          "run_command",
		Description: runCommandDescription(),
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":    map[string]any{"type": "string", "description": "Command line to execute. One command; use ; to chain statements."},
				"cwd":        map[string]any{"type": "string", "description": "Working directory, relative to the workspace root or absolute. Defaults to the workspace root."},
				"timeout_ms": map[string]any{"type": "integer", "minimum": 1000, "maximum": maxCommandMs, "description": "Kill the command after this many milliseconds. Default 120000."},
			},
			"required":             []any{"command"},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any) (Result, error) {
			command := StringArg(args, "command")
			if command == "" {
				return Result{}, errors.New("command is empty")
			}
			workdir := resolvePath(cwd, StringArg(args, "cwd"), "")
			info, err := os.Stat(workdir)
			if err != nil || !info.IsDir() {
				return Result{}, fmt.Errorf("working directory does not exist: %s", relativeTo(cwd, workdir))
			}
			timeout := min(max(IntArg(args, "timeout_ms", defaultCommandMs), 1000), maxCommandMs)
			return runCommand(ctx, workdir, command, time.Duration(timeout)*time.Millisecond)
		},
	}
}

func runCommandDescription() string {
	if runtime.GOOS == "windows" {
		return "Run one shell command in the workspace and return its exit code, stdout and stderr. On Windows the command runs in Windows PowerShell 5.1. Use for everything that is not viewing, searching or writing a single text file: list directories, run tests, builds, git or npm, install packages, move, copy or delete files, inspect the environment or drive a multi-step script. Prefer read, grep and write when they do the job in fewer steps."
	}
	return "Run one shell command in the workspace and return its exit code, stdout and stderr. Use for everything that is not viewing, searching or writing a single text file: list directories, run tests, builds, git or npm, install packages, move, copy or delete files, inspect the environment or drive a multi-step script. Prefer read, grep and write when they do the job in fewer steps."
}

type captured struct {
	bytes.Buffer
}

func (c *captured) Write(data []byte) (int, error) {
	if c.Len() >= maxCommandOutput {
		return len(data), nil
	}
	room := maxCommandOutput - c.Len()
	if len(data) > room {
		c.Buffer.Write(data[:room])
		return len(data), nil
	}
	return c.Buffer.Write(data)
}

func runCommand(ctx context.Context, workdir, command string, timeout time.Duration) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	var script string
	if runtime.GOOS == "windows" {
		directory, err := os.MkdirTemp("", "gooddy-command-")
		if err != nil {
			return Result{}, err
		}
		defer os.RemoveAll(directory)
		script = filepath.Join(directory, "command.ps1")
		body := "[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\r\n" +
			"$OutputEncoding = [System.Text.Encoding]::UTF8\r\n" + command + "\r\n"
		// PowerShell 5.1 reads a BOM-less file as ANSI; the BOM keeps Cyrillic
		// command text intact.
		if err := os.WriteFile(script, append([]byte{0xef, 0xbb, 0xbf}, []byte(body)...), 0o600); err != nil {
			return Result{}, err
		}
		cmd = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		cmd = exec.Command(shell, "-lc", command)
	}
	cmd.Dir = workdir
	stdout := &captured{}
	stderr := &captured{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("cannot start the shell: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var runErr error
	timedOut := false
	select {
	case runErr = <-done:
	case <-ctx.Done():
		timedOut = ctx.Err() == context.DeadlineExceeded
		killTree(cmd)
		select {
		case runErr = <-done:
		case <-time.After(5 * time.Second):
			runErr = errors.New("the process did not stop after being killed")
		}
	}

	lines := []string{
		"cwd: " + filepath.ToSlash(filepath.Clean(workdir)),
		"exit_code: " + exitCode(cmd, runErr),
	}
	if timedOut {
		lines = append(lines, fmt.Sprintf("timed_out: true (killed after %d ms)", timeout.Milliseconds()))
	}
	if runErr != nil && !timedOut {
		lines = append(lines, "error: "+runErr.Error())
	}
	lines = append(lines, "stdout:")
	if stdout.Len() == 0 {
		lines = append(lines, "(empty)")
	} else {
		lines = append(lines, strings.TrimRight(stdout.String(), "\r\n \t"))
	}
	if stdout.Len() >= maxCommandOutput {
		lines = append(lines, fmt.Sprintf("(stdout truncated to %d bytes)", maxCommandOutput))
	}
	lines = append(lines, "stderr:")
	if stderr.Len() == 0 {
		lines = append(lines, "(empty)")
	} else {
		lines = append(lines, strings.TrimRight(stderr.String(), "\r\n \t"))
	}
	if stderr.Len() >= maxCommandOutput {
		lines = append(lines, fmt.Sprintf("(stderr truncated to %d bytes)", maxCommandOutput))
	}
	result := Result{Text: strings.Join(lines, "\n")}
	if timedOut || (runErr != nil && !isExitError(runErr)) {
		result.IsError = true
	}
	return result, nil
}

func exitCode(cmd *exec.Cmd, err error) string {
	if cmd.ProcessState != nil {
		return strconv.Itoa(cmd.ProcessState.ExitCode())
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return strconv.Itoa(exitError.ExitCode())
	}
	return "unknown"
}

func isExitError(err error) bool {
	var exitError *exec.ExitError
	return errors.As(err, &exitError)
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		_ = exec.Command("taskkill", "/pid", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run()
		return
	}
	_ = cmd.Process.Kill()
}

func collectFiles(ctx context.Context, root, include string) ([]string, error) {
	matcher := includeMatcher(include)
	files := make([]string, 0, 256)
	type item struct {
		dir   string
		depth int
	}
	stack := []item{{dir: root}}
	for len(stack) > 0 && len(files) < maxGrepFiles {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(current.dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(current.dir, entry.Name())
			if entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			if entry.IsDir() {
				if current.depth < maxGrepDepth && !skipDirs[entry.Name()] {
					stack = append(stack, item{dir: full, depth: current.depth + 1})
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			if matcher(relativeTo(root, full)) {
				files = append(files, full)
			}
			if len(files) >= maxGrepFiles {
				break
			}
		}
	}
	return files, nil
}

func includeMatcher(include string) func(string) bool {
	raw := strings.TrimSpace(strings.ReplaceAll(include, "\\", "/"))
	if raw == "" {
		return func(string) bool { return true }
	}
	source := strings.TrimPrefix(raw, "./")
	if strings.ContainsAny(source, "*?") {
		regex := globRegexp(source)
		return func(relative string) bool {
			return regex.MatchString(relative) || regex.MatchString(filepath.Base(relative))
		}
	}
	return func(relative string) bool {
		return strings.Contains(relative, source) || strings.Contains(filepath.Base(relative), source)
	}
}

func globRegexp(pattern string) *regexp.Regexp {
	var builder strings.Builder
	builder.WriteString("^")
	for index := 0; index < len(pattern); index++ {
		character := pattern[index]
		switch character {
		case '*':
			if index+1 < len(pattern) && pattern[index+1] == '*' {
				index++
				if index+1 < len(pattern) && pattern[index+1] == '/' {
					index++
					builder.WriteString("(?:.*/)?")
				} else {
					builder.WriteString(".*")
				}
			} else {
				builder.WriteString("[^/]*")
			}
		case '?':
			builder.WriteString("[^/]")
		default:
			builder.WriteString(regexp.QuoteMeta(string(character)))
		}
	}
	builder.WriteString("$")
	return regexp.MustCompile(builder.String())
}

func resolvedRoot(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		cwd, _ = os.Getwd()
	}
	absolute, err := filepath.Abs(cwd)
	if err != nil {
		return cwd
	}
	return absolute
}

// resolvePath resolves a model-supplied path against the workspace root. `~`
// expands to the user's home; absolute paths stay absolute.
func resolvePath(cwd, value, fallback string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		raw = fallback
	}
	if raw == "" {
		return cwd
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, raw[1:])
		}
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return filepath.Join(cwd, raw)
}

func relativeTo(root, target string) string {
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return filepath.ToSlash(target)
	}
	if relative == "" {
		return "."
	}
	return filepath.ToSlash(relative)
}

func decodeText(data []byte) string {
	if len(data) >= 3 && data[0] == 0xef && data[1] == 0xbb && data[2] == 0xbf {
		return string(data[3:])
	}
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xfe {
		return decodeUTF16(data[2:])
	}
	if len(data) >= 2 && data[0] == 0xfe && data[1] == 0xff {
		swapped := make([]byte, len(data)-2)
		for index := 2; index+1 < len(data); index += 2 {
			swapped[index-2] = data[index+1]
			swapped[index-1] = data[index]
		}
		return decodeUTF16(swapped)
	}
	return string(data)
}

func decodeUTF16(data []byte) string {
	units := make([]uint16, 0, len(data)/2)
	for index := 0; index+1 < len(data); index += 2 {
		units = append(units, uint16(data[index])|uint16(data[index+1])<<8)
	}
	return string(utf16.Decode(units))
}

func looksBinary(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	return bytes.IndexByte(sample, 0) >= 0
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

func ternary(condition bool, yes, no string) string {
	if condition {
		return yes
	}
	return no
}
