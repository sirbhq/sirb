package adapter

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

// SaveSession returns ~/.claude/projects/<worktree, every non-alphanumeric
// character as ->/*.jsonl.
func (claude) SaveSession(home, worktree string) (map[string][]byte, error) {
	dir := filepath.Join(home, ".claude", "projects", claudeUnsafe.ReplaceAllString(worktree, "-"))
	paths, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	return readFiles(home, paths)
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

// SaveSession: OpenCode 1.4.7 keeps sessions in an SQLite database
// (~/.local/share/opencode/opencode.db), not in files sirb can move.
func (opencode) SaveSession(home, worktree string) (map[string][]byte, error) {
	return nil, ErrNoSession
}
