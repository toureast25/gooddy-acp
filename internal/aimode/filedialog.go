package aimode

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// selectFileDialogScript fills the Windows file dialog Google raises for an
// attachment: it watches the desktop for the new dialog, writes the path into
// its filename field and presses Open.
//
//go:embed select-file-dialog.ps1
var selectFileDialogScript string

// dialogMu keeps two attachments from fighting over the same desktop dialog.
var dialogMu sync.Mutex

// dialogResult is the one JSON line the helper prints when it finishes.
type dialogResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// focusChromeWindow brings the gooddy Chrome window to the front, so the native
// dialog Google raises for its attachment control can appear on the desktop. It
// is best-effort: without a window the upload fails with its own error.
func focusChromeWindow() {
	script := `Add-Type @"
using System;
using System.Runtime.InteropServices;
public class GooddyForeground {
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr handle);
    [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr handle, int command);
    [DllImport("user32.dll")] public static extern void keybd_event(byte key, byte scan, uint flags, UIntPtr extra);
}
"@
$window = Get-CimInstance Win32_Process -Filter "Name = 'chrome.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.CommandLine -like '*chrome-profile*' } |
    ForEach-Object { Get-Process -Id $_.ProcessId -ErrorAction SilentlyContinue } |
    Where-Object { $_.MainWindowHandle -ne 0 -and $_.MainWindowTitle -like '*Google Chrome*' } |
    Select-Object -First 1
if (-not $window) { exit 0 }
[void][GooddyForeground]::ShowWindow($window.MainWindowHandle, 9)
# Windows refuses SetForegroundWindow from a background helper unless the
# helper first sends an ALT keystroke; the first process on the profile can be
# Coddy, whose window is not the one that owns the file dialog.
[GooddyForeground]::keybd_event(0x12, 0, 0, [UIntPtr]::Zero)
[GooddyForeground]::keybd_event(0x12, 0, 2, [UIntPtr]::Zero)
[void][GooddyForeground]::SetForegroundWindow($window.MainWindowHandle)
Start-Sleep -Milliseconds 250`
	_, _ = runPowerShell(script)
}

// runPowerShell runs one Windows PowerShell script and returns its output.
func runPowerShell(script string) (string, error) {
	output, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v (%s)", err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}

// fillFileDialog runs the file dialog helper. The helper reports READY as soon
// as it watches the desktop; openDialog then presses the page control that
// raises the dialog, and the helper fills it and closes it. This is the upload
// path Google accepts: a file input filled through DevTools shows the "added to
// the input context" toast and leaves the composer empty.
func fillFileDialog(ctx context.Context, path string, timeout time.Duration, openDialog func() error) error {
	if !dialogMu.TryLock() {
		return fmt.Errorf("another file dialog is already open")
	}
	defer dialogMu.Unlock()

	directory, err := os.MkdirTemp("", "gooddy-dialog-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	script := filepath.Join(directory, "select-file-dialog.ps1")
	if err := os.WriteFile(script, []byte(selectFileDialogScript), 0o600); err != nil {
		return err
	}
	seconds := int(timeout.Seconds()) - 5
	if seconds < 1 {
		seconds = 1
	}
	command := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", script, "-Path", path, "-TimeoutSeconds", fmt.Sprint(seconds))
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	stdin, err := command.StdinPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return err
	}

	finished := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		ready := false
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			if line == "READY" {
				ready = true
				if err := openDialog(); err != nil {
					_, _ = io.WriteString(stdin, "CANCEL\n")
					finished <- err
					return
				}
				continue
			}
			var parsed dialogResult
			if json.Unmarshal([]byte(line), &parsed) != nil {
				// The helper also prints the dialog handle, which is not a result.
				continue
			}
			if parsed.OK {
				finished <- nil
				return
			}
			finished <- fmt.Errorf("%s", parsed.Error)
			return
		}
		if !ready {
			finished <- fmt.Errorf("the file dialog helper did not start (%s)", strings.TrimSpace(stderr.String()))
			return
		}
		finished <- fmt.Errorf("the file dialog helper exited without a result (%s)", strings.TrimSpace(stderr.String()))
	}()

	// cancel gives the helper a moment to close the dialog it opened: it closes
	// the window on CANCEL, and a helper killed before it reads that line leaves
	// the dialog standing on the desktop.
	cancel := func() {
		_, _ = io.WriteString(stdin, "CANCEL\n")
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
		}
		_ = command.Process.Kill()
		_ = command.Wait()
	}

	select {
	case err := <-finished:
		// The helper's UI Automation watcher can outlive its result line, so the
		// process is stopped instead of awaited: waiting here would hang the turn.
		cancel()
		return err
	case <-time.After(timeout):
		cancel()
		return fmt.Errorf("the Windows file dialog did not finish in %s", timeout)
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}
