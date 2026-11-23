package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sirbhq/sirb/internal/logins"
	"github.com/zalando/go-keyring"
)

func runAuth(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := Root()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestOpencodeNeedsEnv(t *testing.T) {
	keyring.MockInit()
	_, err := runAuth(t, "s\n", "auth", "add", "opencode")
	if err == nil || err.Error() != "opencode needs --env, e.g. --env ANTHROPIC_API_KEY" {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthAddValidation(t *testing.T) {
	keyring.MockInit()
	if _, err := runAuth(t, "s\n", "auth", "add", "vim"); err == nil || !strings.Contains(err.Error(), "claude, codex, gemini, opencode") {
		t.Fatalf("err = %v", err)
	}
	if _, err := runAuth(t, "s\n", "auth", "add", "codex", "--env", "bad-name"); err == nil {
		t.Fatal("expected env validation error")
	}
	if _, err := runAuth(t, "  \n", "auth", "add", "codex"); err == nil || err.Error() != "no secret entered; nothing saved" {
		t.Fatalf("err = %v", err)
	}
}

func TestAuthAddEnvDoesNotLeak(t *testing.T) {
	keyring.MockInit()
	if _, err := runAuth(t, " sek \n", "auth", "add", "opencode", "--env", "ANTHROPIC_API_KEY"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAuth(t, "k2\n", "auth", "add", "codex"); err != nil {
		t.Fatal(err)
	}
	env, secret, _, _ := logins.Get("codex")
	if env != "OPENAI_API_KEY" || secret != "k2" {
		t.Fatalf("env leaked: %q %q", env, secret)
	}
	_, secret, _, _ = logins.Get("opencode")
	if secret != "sek" {
		t.Fatalf("secret = %q", secret)
	}
}

func TestClaudeHint(t *testing.T) {
	keyring.MockInit()
	out, err := runAuth(t, "t\n", "auth", "add", "claude")
	if err != nil || !strings.Contains(out, "Run: claude setup-token   then paste the token here") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestLsNeverPrintsSecret(t *testing.T) {
	keyring.MockInit()
	const secret = "super-secret-value"
	if _, err := runAuth(t, secret+"\n", "auth", "add", "codex"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"auth", "ls", "--json"}, {"auth", "ls"}} {
		out, err := runAuth(t, "", args...)
		if err != nil || strings.Contains(out, secret) {
			t.Fatalf("%v: %q %v", args, out, err)
		}
	}
	out, _ := runAuth(t, "", "auth", "ls", "--json")
	var got []map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got) != 1 || got[0]["cli"] != "codex" || got[0]["env"] != "OPENAI_API_KEY" {
		t.Fatalf("%q %v", out, err)
	}
	if out, _ := runAuth(t, "", "auth", "ls"); out != "codex  OPENAI_API_KEY\n" {
		t.Fatalf("%q", out)
	}
}

func TestAuthRm(t *testing.T) {
	keyring.MockInit()
	if _, err := runAuth(t, "", "auth", "rm", "claude"); err == nil || err.Error() != "no login saved for claude" {
		t.Fatalf("err = %v", err)
	}
	if _, err := runAuth(t, "x\n", "auth", "add", "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAuth(t, "", "auth", "rm", "_index"); err == nil || !strings.Contains(err.Error(), "claude, codex, gemini, opencode") {
		t.Fatalf("err = %v", err)
	}
	if l, _ := logins.List(); len(l) != 1 {
		t.Fatalf("index damaged: %v", l)
	}
	if _, err := runAuth(t, "", "auth", "rm", "claude"); err != nil {
		t.Fatal(err)
	}
	if l, _ := logins.List(); len(l) != 0 {
		t.Fatal(l)
	}
}

func TestAuthAddJSONAndNoSecretOutput(t *testing.T) {
	keyring.MockInit()
	const secret = "tok-very-secret"
	var out, errb bytes.Buffer
	cmd := Root()
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetIn(strings.NewReader(secret + "\n"))
	cmd.SetArgs([]string{"auth", "add", "claude", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout not JSON: %q %v", out.String(), err)
	}
	if !strings.Contains(errb.String(), "claude setup-token") {
		t.Fatalf("hint missing from stderr: %q", errb.String())
	}
	if strings.Contains(out.String()+errb.String(), secret) {
		t.Fatal("secret printed")
	}
}

func TestAuthAddNoTrailingNewlineAndBadEnvNotEchoed(t *testing.T) {
	keyring.MockInit()
	if _, err := runAuth(t, "abc", "auth", "add", "codex"); err != nil {
		t.Fatal(err)
	}
	if _, s, _, _ := logins.Get("codex"); s != "abc" {
		t.Fatalf("secret = %q", s)
	}
	_, err := runAuth(t, "x\n", "auth", "add", "codex", "--env", "sk-leaky-token")
	if err == nil || strings.Contains(err.Error(), "sk-leaky-token") {
		t.Fatalf("err = %v", err)
	}
}
