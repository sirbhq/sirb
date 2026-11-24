package logins

import (
	"errors"
	"reflect"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestSetGetList(t *testing.T) {
	keyring.MockInit()
	if err := Set("codex", "OPENAI_API_KEY", "sk-1"); err != nil {
		t.Fatal(err)
	}
	if err := Set("claude", "CLAUDE_CODE_OAUTH_TOKEN", "tok"); err != nil {
		t.Fatal(err)
	}
	if err := Set("claude", "CLAUDE_CODE_OAUTH_TOKEN", "tok2"); err != nil {
		t.Fatal(err)
	}
	env, secret, ok, err := Get("claude")
	if err != nil || !ok || env != "CLAUDE_CODE_OAUTH_TOKEN" || secret != "tok2" {
		t.Fatalf("got %q %q %v %v", env, secret, ok, err)
	}
	if _, _, ok, _ := Get("gemini"); ok {
		t.Fatal("gemini should be missing")
	}
	if got, _ := List(); !reflect.DeepEqual(got, []string{"claude", "codex"}) {
		t.Fatalf("List = %v", got)
	}
}

func TestRemove(t *testing.T) {
	keyring.MockInit()
	Set("claude", "A", "x")
	Set("codex", "B", "y")
	if err := Remove("claude"); err != nil {
		t.Fatal(err)
	}
	if got, _ := List(); !reflect.DeepEqual(got, []string{"codex"}) {
		t.Fatalf("List = %v", got)
	}
	if err := Remove("claude"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestServiceFromEnv(t *testing.T) {
	keyring.MockInit()
	t.Setenv("SIRB_KEYCHAIN_SERVICE", "sirb-x")
	Set("claude", "A", "x")
	if _, err := keyring.Get("sirb-x", "claude"); err != nil {
		t.Fatal(err)
	}
}

func TestReservedNames(t *testing.T) {
	keyring.MockInit()
	Set("claude", "A", "x")
	if Set("_index", "A", "x") == nil || Remove("_index") == nil {
		t.Fatal("expected rejection")
	}
	if got, _ := List(); !reflect.DeepEqual(got, []string{"claude"}) {
		t.Fatalf("List = %v", got)
	}
}
