// Package notify shows a desktop notification.
package notify

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Send shows a desktop notification: osascript on macOS, notify-send on
// Linux. A missing tool is not an error.
func Send(title, body string) error {
	name, args := command(runtime.GOOS, title, body)
	if name == "" {
		return nil
	}
	if _, err := exec.LookPath(name); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Run()
}

// command returns the program and argv for goos, or "" when there is none.
func command(goos, title, body string) (string, []string) {
	switch goos {
	case "darwin":
		script := `display notification "` + escape(body) + `" with title "` + escape(title) + `"`
		return "osascript", []string{"-e", script}
	case "linux":
		return "notify-send", []string{"--", title, body}
	}
	return "", nil
}

// escape makes s safe inside an AppleScript string literal.
func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}
