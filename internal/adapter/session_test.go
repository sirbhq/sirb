package adapter

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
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
			".claude/projects/-w-ws-a-1/s1/tool-results/x": "r",
			".claude/projects/-w-ws-b/s3.jsonl":            "b",
		}, []string{".claude/projects/-w-ws-a-1/s1.jsonl", ".claude/projects/-w-ws-a-1/s1/tool-results/x", ".claude/projects/-w-ws-a-1/s2.jsonl"}},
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

// A conversation saved for Worktree A in one home comes back for Worktree B
// in another: the same files, with A's path (and its encodings) as B's.
func TestRestoreSession(t *testing.T) {
	a, b := "/home/me/.sirb/w/ws/a", "/Users/you/.sirb/w/ws/a"
	for _, tc := range []struct {
		cli   string
		plant map[string]string
	}{
		{"claude", map[string]string{
			".claude/projects/-home-me--sirb-w-ws-a/s1.jsonl":               `{"cwd":"` + a + `","x":"/home/me/.claude/projects/-home-me--sirb-w-ws-a/s1/tool-results/r1.txt"}`,
			".claude/projects/-home-me--sirb-w-ws-a/s1/tool-results/r1.txt": "ran in " + a,
		}},
		{"gemini", map[string]string{
			".gemini/tmp/a/.project_root":        a,
			".gemini/tmp/a/chats/session-1.json": `{"dir":"` + a + `/x"}`,
		}},
	} {
		t.Run(tc.cli, func(t *testing.T) {
			home1, home2 := t.TempDir(), t.TempDir()
			for rel, c := range tc.plant {
				plant(t, home1, rel, c)
			}
			ad, _ := Get(tc.cli)
			saved, err := ad.SaveSession(home1, a)
			if err != nil {
				t.Fatal(err)
			}
			if len(saved) != len(tc.plant) {
				t.Fatalf("saved %d files, want %d: %v", len(saved), len(tc.plant), saved)
			}
			if err := ad.RestoreSession(home2, a, b, saved); err != nil {
				t.Fatal(err)
			}
			got, err := ad.SaveSession(home2, b)
			if err != nil {
				t.Fatal(err)
			}
			enc := func(s string) string { return claudeUnsafe.ReplaceAllString(s, "-") }
			want := map[string][]byte{}
			for k, v := range saved {
				r := strings.NewReplacer(a, b, enc(a), enc(b))
				want[r.Replace(k)] = []byte(r.Replace(string(v)))
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("restored:\n%q\nwant:\n%q", got, want)
			}
			for _, v := range got {
				if strings.Contains(string(v), a) {
					t.Fatalf("old path left in %q", v)
				}
			}
		})
	}
	for _, cli := range []string{"codex", "opencode"} {
		ad, _ := Get(cli)
		if err := ad.RestoreSession(t.TempDir(), a, b, map[string][]byte{"x": nil}); !errors.Is(err, ErrNoSession) {
			t.Fatalf("%s: err = %v", cli, err)
		}
	}
	// Only the CLI's own session dir: a rewritten session ref must not plant
	// files elsewhere in home. Nothing at all is written then.
	ok := map[string]string{"claude": ".claude/projects/-home-me--sirb-w-ws-a/s1.jsonl", "gemini": ".gemini/tmp/a/chats/s.json"}
	for cli, good := range ok {
		for _, bad := range []string{".bashrc", ".ssh/authorized_keys", "/etc/passwd", "../x",
			".claude/projects/-home-me--sirb-w-ws-a/../../../.bashrc", ".claude/projects/-other/s.jsonl",
			".gemini/tmp/b/chats/s.json", ".gemini/tmp/a/./x", ".gemini/projects.json"} {
			home := t.TempDir()
			ad, _ := Get(cli)
			if err := ad.RestoreSession(home, a, b, map[string][]byte{good: []byte("{}"), bad: []byte("x")}); err == nil {
				t.Fatalf("%s: key %q accepted", cli, bad)
			}
			if ents, _ := os.ReadDir(home); len(ents) != 0 {
				t.Fatalf("%s: key %q: wrote %v", cli, bad, ents)
			}
		}
	}
}

// Gemini names a project in projects.json; a restored one gets an entry for
// the new path, and a name already taken by another path is not reused.
func TestGeminiRestoreNamesProject(t *testing.T) {
	home := t.TempDir()
	plant(t, home, ".gemini/projects.json", `{"projects":{"/other/a":"a"}}`)
	ad, _ := Get("gemini")
	err := ad.RestoreSession(home, "/old/a", "/new/a", map[string][]byte{
		".gemini/tmp/a/.project_root": []byte("/old/a"), ".gemini/tmp/a/chats/s.json": []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".gemini/projects.json"))
	var pj struct{ Projects map[string]string }
	if err := json.Unmarshal(b, &pj); err != nil {
		t.Fatal(err)
	}
	name := pj.Projects["/new/a"]
	if name == "" || name == "a" || pj.Projects["/other/a"] != "a" {
		t.Fatalf("projects.json = %s", b)
	}
	if root, _ := os.ReadFile(filepath.Join(home, ".gemini/tmp", name, ".project_root")); string(root) != "/new/a" {
		t.Fatalf(".project_root = %q", root)
	}
}
