package chrome

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Port returns the DevTools port the provider should use.
func Port() int {
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOODDY_CDP_PORT"))); err == nil && value > 0 {
		return value
	}
	return 9222
}

// Headless reports whether the browser must start without a window. Headless
// is the default, matching src/config.js.
func Headless() bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv("GOODDY_HEADLESS")))
	if value == "" {
		return true
	}
	return !(value == "0" || value == "false" || value == "no" || value == "off")
}

// Home returns the Coddy home directory.
func Home() string {
	if value := strings.TrimSpace(os.Getenv("CODDY_HOME")); value != "" {
		return value
	}
	directory, err := os.UserHomeDir()
	if err != nil {
		return ".coddy"
	}
	return filepath.Join(directory, ".coddy")
}

// LaunchProfile returns the profile the provider may open itself. The Coddy
// desktop profile is deliberately never used: that window belongs to the IDE.
func LaunchProfile() string {
	if value := strings.TrimSpace(os.Getenv("GOODDY_CHROME_PROFILE")); value != "" {
		return value
	}
	return filepath.Join(Home(), "gooddy", "chrome-profile")
}

// Version reads the installed browser version from the version-named
// subdirectory next to the executable. Running `chrome.exe --version` would
// open a window on Windows, so the directory listing is the safe source.
func Version(executable string) string {
	entries, err := os.ReadDir(filepath.Dir(executable))
	if err != nil {
		return ""
	}
	best := ""
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isVersion(name) {
			continue
		}
		if best == "" || compareVersions(name, best) > 0 {
			best = name
		}
	}
	return best
}

func isVersion(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		if _, err := strconv.Atoi(part); err != nil {
			return false
		}
	}
	return true
}

func compareVersions(left, right string) int {
	leftParts := strings.Split(left, ".")
	rightParts := strings.Split(right, ".")
	for index := 0; index < 4; index++ {
		leftNumber, _ := strconv.Atoi(leftParts[index])
		rightNumber, _ := strconv.Atoi(rightParts[index])
		if leftNumber < rightNumber {
			return -1
		}
		if leftNumber > rightNumber {
			return 1
		}
	}
	return 0
}

// UserAgentFor builds the desktop Chrome User-Agent headless mode must present:
// Google AI Mode refuses the "HeadlessChrome" token.
func UserAgentFor(executable string, headless bool) string {
	if !headless {
		return ""
	}
	version := Version(executable)
	if version == "" {
		version = "120.0.0.0"
	}
	platform := "X11; Linux x86_64"
	switch runtime.GOOS {
	case "windows":
		platform = "Windows NT 10.0; Win64; x64"
	case "darwin":
		platform = "Macintosh; Intel Mac OS X 10_15_7"
	}
	return "Mozilla/5.0 (" + platform + ") AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" +
		version + " Safari/537.36"
}

// LaunchArgs mirrors launchArgs in src/chrome.js.
func LaunchArgs(port int, profile string, headless bool, userAgent string) []string {
	args := []string{
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		// The model works while the window is minimized or absent; these flags
		// keep timers and the renderer running at full speed anyway.
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
	}
	if headless {
		// Images stay enabled: a picture Google drew for the answer is read from
		// the page as a data URI, and a disabled image has no pixels to read.
		// Video, audio and remote fonts remain blocked, which is where the load
		// savings come from.
		args = append(args, "--headless=new", "--window-size=1280,900", "--disable-gpu", "--hide-scrollbars",
			"--mute-audio", "--disable-blink-features=AutomationControlled",
			"--disable-remote-fonts",
			"--disable-extensions", "--disable-sync", "--disable-background-networking",
			"--disable-default-apps", "--no-pings", "--disable-component-update",
			"--disable-domain-reliability", "--metrics-recording-only",
			"--safebrowsing-disable-auto-update",
			"--disable-features=Translate,BackForwardCache,OptimizationHints,MediaRouter")
		if userAgent != "" {
			args = append(args, "--user-agent="+userAgent)
		}
	} else {
		args = append(args, "--start-minimized")
	}
	return append(args, "about:blank")
}

// Ensure reuses a browser already listening on the port or starts one and
// waits for its DevTools endpoint. The returned bool reports whether a new
// browser was launched.
func Ensure(port int, timeout time.Duration) (string, bool, error) {
	if endpoint, err := DebuggerURL(port, 2*time.Second); err == nil {
		return endpoint, false, nil
	}
	executable := FindExecutable()
	if executable == "" {
		return "", false, fmt.Errorf("Chrome, Edge or Brave was not found; set GOODDY_CHROME_PATH")
	}
	headless := Headless()
	profile := LaunchProfile()
	args := LaunchArgs(port, profile, headless, UserAgentFor(executable, headless))
	command := exec.Command(executable, args...)
	if err := command.Start(); err != nil {
		return "", false, fmt.Errorf("could not start %s: %w", executable, err)
	}
	// Release the process handle: the browser must outlive this command.
	_ = command.Process.Release()

	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		endpoint, err := DebuggerURL(port, 1200*time.Millisecond)
		if err == nil {
			return endpoint, true, nil
		}
		last = err
		time.Sleep(250 * time.Millisecond)
	}
	message := fmt.Sprintf("Chrome did not open the DevTools port %d within %s; close any browser using the profile %s and retry", port, timeout, profile)
	if last != nil {
		return "", true, fmt.Errorf("%s: %w", message, last)
	}
	return "", true, fmt.Errorf("%s", message)
}
