package chrome

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionPicksTheNewestVersionDirectory(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"157.0.8103.52", "158.0.8127.37", "160.0", "not-a-version"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
	}
	if got := Version(filepath.Join(directory, "chrome.exe")); got != "158.0.8127.37" {
		t.Fatalf("version = %q", got)
	}
}

func TestVersionWithoutVersionDirectories(t *testing.T) {
	if got := Version(filepath.Join(t.TempDir(), "chrome.exe")); got != "" {
		t.Fatalf("version = %q", got)
	}
}

func TestLaunchArgsHeadless(t *testing.T) {
	profile := filepath.Join("C:", "tmp", "profile")
	args := strings.Join(LaunchArgs(9333, profile, true, "TestAgent/1.0"), "\n")
	for _, want := range []string{
		"--remote-debugging-port=9333",
		"--user-data-dir=" + profile,
		"--headless=new",
		"--window-size=1280,900",
		"--disable-blink-features=AutomationControlled",
		"--user-agent=TestAgent/1.0",
		"about:blank",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("args are missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "--start-minimized") {
		t.Fatal("headless args must not start a minimized window")
	}
}

func TestLaunchArgsVisible(t *testing.T) {
	args := strings.Join(LaunchArgs(9222, filepath.Join("C:", "tmp", "profile"), false, "TestAgent/1.0"), "\n")
	if !strings.Contains(args, "--start-minimized") {
		t.Fatalf("visible args are missing --start-minimized:\n%s", args)
	}
	if strings.Contains(args, "--headless=new") || strings.Contains(args, "--user-agent=") {
		t.Fatalf("visible args must not force headless mode or a User-Agent:\n%s", args)
	}
}

func TestUserAgentFor(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "158.0.8127.37"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	agent := UserAgentFor(filepath.Join(directory, "chrome.exe"), true)
	if !strings.Contains(agent, "Chrome/158.0.8127.37") || !strings.HasPrefix(agent, "Mozilla/5.0 (") {
		t.Fatalf("user agent = %q", agent)
	}
	fallback := UserAgentFor(filepath.Join(t.TempDir(), "chrome.exe"), true)
	if !strings.Contains(fallback, "Chrome/120.0.0.0") {
		t.Fatalf("fallback user agent = %q", fallback)
	}
	if got := UserAgentFor(filepath.Join(directory, "chrome.exe"), false); got != "" {
		t.Fatalf("visible mode user agent = %q", got)
	}
}

func TestPortAndHeadlessEnvironment(t *testing.T) {
	t.Setenv("GOODDY_CDP_PORT", "9444")
	if got := Port(); got != 9444 {
		t.Fatalf("port = %d", got)
	}
	t.Setenv("GOODDY_CDP_PORT", "")
	if got := Port(); got != 9222 {
		t.Fatalf("default port = %d", got)
	}
	t.Setenv("GOODDY_HEADLESS", "false")
	if Headless() {
		t.Fatal("GOODDY_HEADLESS=false must disable headless mode")
	}
	t.Setenv("GOODDY_HEADLESS", "")
	if !Headless() {
		t.Fatal("headless must be the default")
	}
}

func TestLaunchProfile(t *testing.T) {
	t.Setenv("GOODDY_CHROME_PROFILE", filepath.Join("C:", "tmp", "custom"))
	if got := LaunchProfile(); got != filepath.Join("C:", "tmp", "custom") {
		t.Fatalf("profile = %q", got)
	}
	t.Setenv("GOODDY_CHROME_PROFILE", "")
	t.Setenv("CODDY_HOME", filepath.Join("C:", "tmp", "home"))
	if got := LaunchProfile(); got != filepath.Join("C:", "tmp", "home", "gooddy", "chrome-profile") {
		t.Fatalf("default profile = %q", got)
	}
}
