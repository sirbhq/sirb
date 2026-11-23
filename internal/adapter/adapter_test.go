package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func readClaudeSettings(t *testing.T, allow []string, hook string) (map[string]any, []string) {
	t.Helper()
	a, err := Get("claude")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	_, args, err := a.Prepare(dir, allow, hook)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "claude-settings.json")
	if !reflect.DeepEqual(args, []string{"--settings", path}) {
		t.Fatalf("args = %q", args)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s, args
}

func settingsHook(t *testing.T, s map[string]any, event string) string {
	t.Helper()
	groups := s["hooks"].(map[string]any)[event].([]any)
	return groups[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
}

func TestClaudeSettings(t *testing.T) {
	s, _ := readClaudeSettings(t, []string{"pnpm test", "git commit"}, "/x/sirb")
	allow := s["permissions"].(map[string]any)["allow"].([]any)
	if !reflect.DeepEqual(allow, []any{"Bash(pnpm test:*)", "Bash(git commit:*)"}) {
		t.Fatalf("permissions.allow = %v", allow)
	}
	if got := settingsHook(t, s, "Stop"); got != "/x/sirb hook done" {
		t.Fatalf("Stop hook = %q", got)
	}
	n := s["hooks"].(map[string]any)["Notification"].([]any)[0].(map[string]any)
	if n["matcher"] != "permission_prompt" || settingsHook(t, s, "Notification") != "/x/sirb hook blocked" {
		t.Fatalf("Notification hook = %v", n)
	}
}

func TestClaudeNoRules(t *testing.T) {
	s, _ := readClaudeSettings(t, nil, "/x/sirb")
	if _, ok := s["permissions"]; ok {
		t.Fatalf("permissions key present with no rules: %v", s["permissions"])
	}
}

func TestHookPathWithSpaces(t *testing.T) {
	s, _ := readClaudeSettings(t, nil, "/Users/a b/it's/sirb")
	if got, want := settingsHook(t, s, "Stop"), `'/Users/a b/it'\''s/sirb' hook done`; got != want {
		t.Fatalf("Stop hook = %q, want %q", got, want)
	}
}

func TestPrepareNeverLeaksLogin(t *testing.T) {
	for _, name := range []string{"claude", "codex", "gemini", "opencode"} {
		a, _ := Get(name)
		env, _, err := a.Prepare(t.TempDir(), []string{"pnpm test"}, "/x/sirb")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for k := range env {
			if strings.Contains(k, "KEY") || strings.Contains(k, "TOKEN") {
				t.Errorf("%s: Prepare set login-like env %s", name, k)
			}
		}
	}
}

func TestBlockedFixtures(t *testing.T) {
	for _, name := range []string{"claude", "codex", "gemini", "opencode"} {
		a, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		for file, want := range map[string]bool{name + "-blocked.txt": true, name + "-working.txt": false} {
			b, err := os.ReadFile(filepath.Join("testdata", file))
			if err != nil {
				t.Fatal(err)
			}
			if got := a.Blocked(string(b)); got != want {
				t.Errorf("%s.Blocked(%s) = %v, want %v", name, file, got, want)
			}
		}
	}
}

func TestBlockedIgnoresOldScrollback(t *testing.T) {
	a, _ := Get("claude")
	screen := " Do you want to proceed?\n" + strings.Repeat("⏺ working on it\n", 15) + "✻ Thinking… (esc to interrupt)\n"
	if a.Blocked(screen) {
		t.Fatal("prompt older than the last 15 non-empty lines counted as blocked")
	}
}

func TestGetUnknown(t *testing.T) {
	_, err := Get("aider")
	want := `unknown agent CLI "aider" (supported: claude, codex, gemini, opencode)`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
}
