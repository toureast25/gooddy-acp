//go:build windows

// The summarizer has to answer outside the ACP agent process: Coddy's "Сжать
// сейчас" runs when the agent may not be alive at all, so the endpoint is
// started detached and registered to start at logon.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	// runKeyPath is the per-user Run key of the current account.
	runKeyPath = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	// runValueName is the entry this binary owns there.
	runValueName = "gooddy-summarizer"
	// detachedProcess keeps the summarizer free of a console window.
	detachedProcess = 0x00000008
)

// startSummarizerDetached launches `gooddy summarizer` in the background so the
// endpoint answers right away, without waiting for a new logon.
func startSummarizerDetached(executable string) error {
	if strings.TrimSpace(executable) == "" {
		return fmt.Errorf("cannot tell the path of this binary")
	}
	command := exec.Command(executable, "summarizer")
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}

// installSummarizerAutostart registers the endpoint in the per-user Run key. The
// entry launches a hidden VBScript shim, because a console program started by
// the Run key would otherwise open a window at every logon.
func installSummarizerAutostart(executable string) (string, error) {
	if strings.TrimSpace(executable) == "" {
		return "", fmt.Errorf("cannot tell the path of this binary")
	}
	launcher, err := writeSummarizerLauncher(executable)
	if err != nil {
		launcher = ""
	}
	command := `"` + executable + `" summarizer`
	if launcher != "" {
		command = `wscript.exe "` + launcher + `"`
	}
	output, err := exec.Command("reg", "add", runKeyPath, "/v", runValueName, "/t", "REG_SZ", "/d", command, "/f").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("register autostart: %v: %s", err, strings.TrimSpace(string(output)))
	}
	return command, nil
}

// removeSummarizerAutostart drops the Run entry this binary owns.
func removeSummarizerAutostart() error {
	output, err := exec.Command("reg", "delete", runKeyPath, "/v", runValueName, "/f").CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if strings.Contains(strings.ToLower(message), "unable to find") || strings.Contains(message, "не удается найти") {
			return nil
		}
		return fmt.Errorf("remove autostart: %v: %s", err, message)
	}
	return nil
}

// writeSummarizerLauncher writes the hidden launcher next to the other provider
// files. It returns "" when the file cannot be written: the caller then falls
// back to registering the program itself.
func writeSummarizerLauncher(executable string) (string, error) {
	home := os.Getenv("CODDY_HOME")
	if strings.TrimSpace(home) == "" {
		if directory, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(directory, ".coddy")
		}
	}
	if strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("no Coddy home to keep the launcher in")
	}
	directory := filepath.Join(home, "gooddy")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(directory, "summarizer.vbs")
	quoted := strings.ReplaceAll(executable, `"`, `""`)
	content := "CreateObject(\"WScript.Shell\").Run \"\"\"" + quoted + "\"\" summarizer\", 0, False\r\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
