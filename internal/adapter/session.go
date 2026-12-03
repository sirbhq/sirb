package adapter

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ErrNoSession means the CLI keeps no conversation for the Worktree that
// sirb can move.
var ErrNoSession = errors.New("no saved conversation sirb can move")

// readFiles returns the regular files at paths (absolute, under home), keyed
// by path relative to home; ErrNoSession when there are none.
func readFiles(home string, paths []string) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, p := range paths {
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(home, p)
		if err != nil {
			return nil, err
		}
		files[filepath.ToSlash(rel)] = b
	}
	if len(files) == 0 {
		return nil, ErrNoSession
	}
	return files, nil
}

var claudeUnsafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// claudeDir is ~/.claude/projects/<worktree, every non-alphanumeric
// character as ->, relative to home.
func claudeDir(worktree string) string {
	return ".claude/projects/" + claudeUnsafe.ReplaceAllString(worktree, "-")
}

// SaveSession returns claudeDir's *.jsonl and, beside each, its <uuid>/
// dir (tool-results/, subagents/).
func (claude) SaveSession(home, worktree string) (map[string][]byte, error) {
	dir := filepath.Join(home, claudeDir(worktree))
	paths, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		filepath.WalkDir(strings.TrimSuffix(p, ".jsonl"), func(f string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				paths = append(paths, f)
			}
			return nil
		})
	}
	return readFiles(home, paths)
}

// RestoreSession moves claudeDir(old)'s files to claudeDir(new).
func (claude) RestoreSession(home, old, new string, files map[string][]byte) error {
	return restoreFiles(home, files, claudeDir(old)+"/", claudeDir(new)+"/",
		old, new, claudeUnsafe.ReplaceAllString(old, "-"), claudeUnsafe.ReplaceAllString(new, "-"))
}

// SaveSession returns every ~/.codex/sessions/**/rollout-*.jsonl whose first
// line, the session_meta record, has the Worktree as cwd.
func (codex) SaveSession(home, worktree string) (map[string][]byte, error) {
	var paths []string
	err := filepath.WalkDir(filepath.Join(home, ".codex", "sessions"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		name := d.Name()
		if d.Type().IsRegular() && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl") && codexCwd(p) == filepath.Clean(worktree) {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return readFiles(home, paths)
}

// codexCwd is the cwd in rollout file p's session_meta line, "" if none.
func codexCwd(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(f, 64<<10).ReadBytes('\n')
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &meta) != nil || meta.Type != "session_meta" || meta.Payload.Cwd == "" {
		return ""
	}
	return filepath.Clean(meta.Payload.Cwd)
}

// RestoreSession: Codex 0.172.0 lists sessions for `resume --last` from its
// state DB (state_5.sqlite, filled from rollout files once, by a startup
// backfill), and that a rollout file written later is found is unconfirmed.
func (codex) RestoreSession(home, old, new string, files map[string][]byte) error {
	return ErrNoSession
}

// SaveSession returns ~/.gemini/tmp/<project>/chats/** and .project_root for
// the project whose .project_root is the Worktree.
func (gemini) SaveSession(home, worktree string) (map[string][]byte, error) {
	roots, err := filepath.Glob(filepath.Join(home, ".gemini", "tmp", "*", ".project_root"))
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, root := range roots {
		b, err := os.ReadFile(root)
		if err != nil || filepath.Clean(string(bytes.TrimSpace(b))) != filepath.Clean(worktree) {
			continue
		}
		chats := filepath.Join(filepath.Dir(root), "chats")
		var found []string
		filepath.WalkDir(chats, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				found = append(found, p)
			}
			return nil
		})
		if len(found) > 0 {
			paths = append(append(paths, root), found...)
		}
	}
	return readFiles(home, paths)
}

// RestoreSession writes the files under the project name projects.json gives
// new (adding an entry, under the old name when no other path has it), with
// old as new in them, .project_root included.
func (gemini) RestoreSession(home, old, new string, files map[string][]byte) error {
	var from string
	for k := range files {
		if p := strings.Split(k, "/"); len(p) > 3 && p[0] == ".gemini" && p[1] == "tmp" {
			from = p[2]
		}
	}
	if from == "" {
		return ErrNoSession
	}
	// Before projects.json is touched: one project dir, nothing else.
	if err := checkKeys(files, ".gemini/tmp/"+from+"/"); err != nil {
		return err
	}
	pjPath := filepath.Join(home, ".gemini", "projects.json")
	pj := map[string]any{}
	if b, err := os.ReadFile(pjPath); err == nil {
		if err := json.Unmarshal(b, &pj); err != nil {
			return fmt.Errorf("%s: %w", pjPath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	projects, _ := pj["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
	}
	name, _ := projects[new].(string)
	if name == "" {
		used := map[string]bool{}
		for _, v := range projects {
			if s, ok := v.(string); ok {
				used[s] = true
			}
		}
		name = from
		for i := 1; used[name]; i++ {
			name = fmt.Sprintf("%s-%d", from, i)
		}
		projects[new] = name
		pj["projects"] = projects
		if _, err := writeJSON(filepath.Dir(pjPath), "projects.json", pj); err != nil {
			return err
		}
	}
	return restoreFiles(home, files, ".gemini/tmp/"+from+"/", ".gemini/tmp/"+name+"/", old, new)
}

// SaveSession: OpenCode 1.4.7 keeps sessions in an SQLite database
// (~/.local/share/opencode/opencode.db), not in files sirb can move.
func (opencode) SaveSession(home, worktree string) (map[string][]byte, error) {
	return nil, ErrNoSession
}

func (opencode) RestoreSession(home, old, new string, files map[string][]byte) error {
	return ErrNoSession
}

// checkKeys refuses any key that is not a clean relative path under from,
// the CLI's own session dir: a session ref the Agent can rewrite must never
// plant a .bashrc or .ssh/authorized_keys.
func checkKeys(files map[string][]byte, from string) error {
	for k := range files {
		if path.IsAbs(k) || path.Clean(k) != k || slices.Contains(strings.Split(k, "/"), "..") || !strings.HasPrefix(k, from) {
			return fmt.Errorf("session file %q is not inside %s", k, from)
		}
	}
	return nil
}

// restoreFiles writes files under home, each key's prefix from replaced by
// to, each content with repl's old/new pairs replaced. Unless every key
// passes checkKeys it writes nothing.
func restoreFiles(home string, files map[string][]byte, from, to string, repl ...string) error {
	if err := checkKeys(files, from); err != nil {
		return err
	}
	r := strings.NewReplacer(repl...)
	for k, b := range files {
		k = to + strings.TrimPrefix(k, from)
		p := filepath.Join(home, filepath.FromSlash(k))
		if _, err := writeFile(filepath.Dir(p), filepath.Base(p), []byte(r.Replace(string(b)))); err != nil {
			return err
		}
	}
	return nil
}
