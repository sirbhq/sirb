package adapter

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func plant(t *testing.T, home, rel, content string) {
	t.Helper()
	p := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSaveSession(t *testing.T) {
	a, b := "/w/ws/a.1", "/w/ws/b"
	meta := func(cwd string) string {
		return `{"timestamp":"t","type":"session_meta","payload":{"id":"i","cwd":"` + cwd + `"}}` + "\n" + `{"type":"response_item"}` + "\n"
	}
	for _, tc := range []struct {
		cli   string
		plant map[string]string // in home
		want  []string          // keys for Worktree a
	}{
		{"claude", map[string]string{
			".claude/projects/-w-ws-a-1/s1.jsonl":          "a1",
			".claude/projects/-w-ws-a-1/s2.jsonl":          "a2",
			".claude/projects/-w-ws-a-1/s1/tool-results/x": "skip",
			".claude/projects/-w-ws-b/s3.jsonl":            "b",
		}, []string{".claude/projects/-w-ws-a-1/s1.jsonl", ".claude/projects/-w-ws-a-1/s2.jsonl"}},
		{"codex", map[string]string{
			".codex/sessions/2026/11/25/rollout-2026-11-25T10-00-00-a.jsonl": meta(a),
			".codex/sessions/2026/11/26/rollout-2026-11-26T10-00-00-b.jsonl": meta(b),
			".codex/sessions/2026/11/26/other.jsonl":                         meta(a),
		}, []string{".codex/sessions/2026/11/25/rollout-2026-11-25T10-00-00-a.jsonl"}},
		{"gemini", map[string]string{
			".gemini/tmp/a-1/.project_root":        a,
			".gemini/tmp/a-1/chats/session-1.json": "{}",
			".gemini/tmp/a-1/logs.json":            "[]",
			".gemini/tmp/b/.project_root":          b + "\n",
			".gemini/tmp/b/chats/session-2.json":   "{}",
		}, []string{".gemini/tmp/a-1/.project_root", ".gemini/tmp/a-1/chats/session-1.json"}},
	} {
		t.Run(tc.cli, func(t *testing.T) {
			home := t.TempDir()
			for rel, c := range tc.plant {
				plant(t, home, rel, c)
			}
			ad, _ := Get(tc.cli)
			got, err := ad.SaveSession(home, a)
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for k, v := range got {
				keys = append(keys, k)
				if string(v) != tc.plant[k] {
					t.Fatalf("%s = %q, want %q", k, v, tc.plant[k])
				}
			}
			sort.Strings(keys)
			if !reflect.DeepEqual(keys, tc.want) {
				t.Fatalf("keys = %v, want %v", keys, tc.want)
			}
			if _, err := ad.SaveSession(home, "/w/ws/none"); !errors.Is(err, ErrNoSession) {
				t.Fatalf("no session: err = %v", err)
			}
		})
	}
	ad, _ := Get("opencode")
	if _, err := ad.SaveSession(t.TempDir(), a); !errors.Is(err, ErrNoSession) {
		t.Fatalf("opencode: err = %v", err)
	}
}
