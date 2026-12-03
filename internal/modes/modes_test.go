package modes

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultsMatchNode(t *testing.T) {
	config := Defaults()
	if !reflect.DeepEqual(config["agent"].Tools, []string{"*"}) {
		t.Fatalf("agent tools = %v", config["agent"].Tools)
	}
	if !config["agent"].MCP.Allowed || !reflect.DeepEqual(config["agent"].MCP.Patterns, []string{"*"}) {
		t.Fatalf("agent mcp = %+v", config["agent"].MCP)
	}
	if config["plan"].MCP.Allowed || config["ask"].MCP.Allowed {
		t.Fatal("plan and ask must keep MCP off by default")
	}
}

func TestReadAcceptsPlainArrayAndInferMCP(t *testing.T) {
	file := filepath.Join(t.TempDir(), "modes.json")
	payload := `{"plan":["read","server__tool","*"]}`
	if err := os.WriteFile(file, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	config := Read(file)
	if !reflect.DeepEqual(config["plan"].Tools, []string{"read", "server__tool", "*"}) {
		t.Fatalf("plan tools = %v", config["plan"].Tools)
	}
	if !config["plan"].MCP.Allowed || !reflect.DeepEqual(config["plan"].MCP.Patterns, []string{"*"}) {
		t.Fatalf("plan mcp = %+v", config["plan"].MCP)
	}
}

func TestReadKeepsExplicitEmptyList(t *testing.T) {
	file := filepath.Join(t.TempDir(), "modes.json")
	if err := os.WriteFile(file, []byte(`{"modes":{"agent":{"tools":[],"mcp":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config := Read(file)
	if len(config["agent"].Tools) != 0 {
		t.Fatalf("agent tools = %v", config["agent"].Tools)
	}
}

func TestMatchesToolAndMCP(t *testing.T) {
	if !MatchesTool("read", []string{"read"}) || !MatchesTool("run_command", []string{"run_*"}) {
		t.Fatal("exact and prefix patterns must match")
	}
	if MatchesTool("write", []string{"read"}) {
		t.Fatal("write matched read")
	}
	if !MatchesMCPTool("mcp__srv__tool", []string{"srv__tool"}) {
		t.Fatal("short MCP name must match the transport id")
	}
	if !MatchesMCPTool("mcp__srv__tool", []string{"mcp__srv__tool"}) {
		t.Fatal("transport MCP name must match itself")
	}
}
