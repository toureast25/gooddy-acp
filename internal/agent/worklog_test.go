package agent

import (
	"strings"
	"testing"

	"gooddy-acp/internal/tools"
)

// The digest is the one channel a model of another provider gets: Coddy keeps
// the provider's tool calls in the session but passes them to no model, so the
// next model reads what the turn did only here.
func TestWorkLogNamesWritesCommandsAndReads(t *testing.T) {
	results := []tools.CallResult{
		{
			Call: tools.Call{ID: "read", Arguments: map[string]any{"path": "Маппинг.bsl"}},
			Text: "1: #Область\n2: ...",
		},
		{
			Call: tools.Call{ID: "write", Arguments: map[string]any{"path": "Маппинг.bsl", "content": strings.Repeat("x", 120)}},
			Text: "Wrote 120 bytes to Маппинг.bsl",
		},
		{
			Call: tools.Call{ID: "run_command", Arguments: map[string]any{"command": "powershell -File check.ps1"}},
			Text: "cwd: C:/work\nexit_code: 0\nstdout:\nok",
		},
		{
			Call:  tools.Call{ID: "grep", Arguments: map[string]any{"pattern": "Функция"}},
			Text:  "a.bsl:12: Функция",
			IsError: false,
		},
		{
			Call:    tools.Call{ID: "read", Arguments: map[string]any{"path": "нет.bsl"}},
			Text:    "Error: file not found: нет.bsl",
			IsError: true,
		},
	}
	digest := workLogText(results)
	for _, want := range []string{
		"gooddy-acp",
		"`write` `Маппинг.bsl` — 120 байт",
		"`run_command` exit 0: `powershell -File check.ps1`",
		"`read` ×1",
		"`grep` ×1",
		"`read` — Error: file not found",
	} {
		if !strings.Contains(digest, want) {
			t.Fatalf("digest lacks %q:\n%s", want, digest)
		}
	}
}

func TestWorkLogIsEmptyWithoutTools(t *testing.T) {
	if got := workLogText(nil); got != "" {
		t.Fatalf("workLogText(nil) = %q, want empty", got)
	}
}

// A turn may run dozens of calls: the block stays readable and says how many
// entries it dropped.
func TestWorkLogCapsLongTurns(t *testing.T) {
	results := make([]tools.CallResult, 0, 20)
	for index := 0; index < 20; index++ {
		results = append(results, tools.CallResult{
			Call: tools.Call{ID: "write", Arguments: map[string]any{"path": "f.bsl", "content": "x"}},
			Text: "Wrote 1 bytes to f.bsl",
		})
	}
	digest := workLogText(results)
	if got := strings.Count(digest, "`write`"); got != workLogWrites {
		t.Fatalf("digest lists %d writes, want the cap of %d:\n%s", got, workLogWrites, digest)
	}
	if !strings.Contains(digest, "… ещё 8") {
		t.Fatalf("digest hides the dropped entries:\n%s", digest)
	}
}

func TestCommandDigestKeepsExitCodeAndClipsTheCommand(t *testing.T) {
	result := tools.CallResult{
		Call: tools.Call{ID: "run_command", Arguments: map[string]any{
			"command": "foreach ($p in 'a.bsl','b.bsl') { " + strings.Repeat("Get-Content $p; ", 20) + "}",
		}},
		Text: "cwd: C:/work\nexit_code: 1\nstderr:\nboom",
	}
	got := commandDigest(result)
	if !strings.HasPrefix(got, "`run_command` exit 1: `") {
		t.Fatalf("commandDigest = %q", got)
	}
	if !strings.HasSuffix(got, "…`") {
		t.Fatalf("long command was not clipped: %q", got)
	}
}
