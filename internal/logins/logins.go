// Package logins stores Provider Logins (one secret per agent CLI) in the OS
// keychain. Secrets are never written anywhere else.
package logins

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/zalando/go-keyring"
)

// DefaultEnv maps each supported CLI to the env var its Provider Login is
// injected as. opencode has no default: it depends on the model provider.
var DefaultEnv = map[string]string{
	"claude":   "CLAUDE_CODE_OAUTH_TOKEN",
	"codex":    "OPENAI_API_KEY",
	"gemini":   "GEMINI_API_KEY",
	"opencode": "",
}

const indexAccount = "_index"

// ErrNotFound is returned by Remove when no login is saved for the CLI.
var ErrNotFound = errors.New("no login saved")

// service is read at call time so tests and manual checks can override it.
func service() string {
	if s := os.Getenv("SIRB_KEYCHAIN_SERVICE"); s != "" {
		return s
	}
	return "sirb"
}

type entry struct {
	Env    string `json:"env"`
	Secret string `json:"secret"`
}

// Set saves the Provider Login for cli and records it in the index.
func Set(cli, envVar, secret string) error {
	if err := checkName(cli); err != nil {
		return err
	}
	b, err := json.Marshal(entry{Env: envVar, Secret: secret})
	if err != nil {
		return err
	}
	if err := keyring.Set(service(), cli, string(b)); err != nil {
		return err
	}
	idx, err := List()
	if err != nil {
		return err
	}
	for _, n := range idx {
		if n == cli {
			return nil
		}
	}
	return writeIndex(append(idx, cli))
}

// Get returns the stored env var name and secret; ok is false if none is saved.
func Get(cli string) (envVar, secret string, ok bool, err error) {
	v, err := keyring.Get(service(), cli)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	var e entry
	if err := json.Unmarshal([]byte(v), &e); err != nil {
		return "", "", false, fmt.Errorf("corrupt login for %s: %w", cli, err)
	}
	return e.Env, e.Secret, true, nil
}

// List returns the sorted CLI names that have a saved login.
func List() ([]string, error) {
	v, err := keyring.Get(service(), indexAccount)
	if errors.Is(err, keyring.ErrNotFound) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal([]byte(v), &names); err != nil {
		return nil, fmt.Errorf("corrupt login index: %w", err)
	}
	sort.Strings(names)
	return names, nil
}

// Remove deletes the login for cli and drops it from the index.
func Remove(cli string) error {
	if err := checkName(cli); err != nil {
		return err
	}
	err := keyring.Delete(service(), cli)
	if errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("%w for %s", ErrNotFound, cli)
	}
	if err != nil {
		return err
	}
	idx, err := List()
	if err != nil {
		return err
	}
	out := make([]string, 0, len(idx))
	for _, n := range idx {
		if n != cli {
			out = append(out, n)
		}
	}
	return writeIndex(out)
}

func writeIndex(names []string) error {
	sort.Strings(names)
	b, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return keyring.Set(service(), indexAccount, string(b))
}

// checkName rejects reserved names such as the _index account.
func checkName(cli string) error {
	if cli == "" || strings.HasPrefix(cli, "_") {
		return fmt.Errorf("invalid CLI name %q", cli)
	}
	return nil
}
