package adapter

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func (claude) Profile() []string {
	return []string{".claude/CLAUDE.md", ".claude/skills", ".claude/agents", ".claude/commands", ".claude/plugins"}
}
func (codex) Profile() []string  { return []string{".codex/AGENTS.md", ".codex/prompts"} }
func (gemini) Profile() []string { return []string{".gemini/GEMINI.md"} }
func (opencode) Profile() []string {
	return []string{".config/opencode/AGENTS.md", ".config/opencode/agent", ".config/opencode/command"}
}

// PackProfile writes a tar of the paths (relative to home) that exist, as
// regular files and directories only. Symlinks and anything whose real path
// leaves home are skipped.
func PackProfile(home string, paths []string, w io.Writer) error {
	realHome, err := filepath.EvalSymlinks(home)
	if os.IsNotExist(err) {
		return nil // no home, nothing to send
	}
	if err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	for _, p := range paths {
		root := filepath.Join(home, p)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if path == root && os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if d.IsDir() && d.Name() == ".git" {
				return filepath.SkipDir
			}
			if !d.IsDir() && !d.Type().IsRegular() { // symlink, socket, ...
				return nil
			}
			if real, err := filepath.EvalSymlinks(path); err != nil || !strings.HasPrefix(real, realHome+string(filepath.Separator)) {
				if d.IsDir() {
					return filepath.SkipDir // a symlinked parent leaves home
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(home, path)
			h, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			h.Name, h.Uid, h.Gid, h.Uname, h.Gname = filepath.ToSlash(rel), 0, 0, "", ""
			if err := tw.WriteHeader(h); err != nil || d.IsDir() {
				return err
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.CopyN(tw, f, h.Size)
			return err
		})
		if err != nil {
			return err
		}
	}
	return tw.Close()
}

// profilePrefixes is every CLI's Profile paths: all a tar may write under.
func profilePrefixes() (ps []string) {
	for _, a := range all {
		ps = append(ps, a.Profile()...)
	}
	return ps
}

// UnpackProfile extracts a PackProfile tar under home. A name that is not
// clean, relative and local, or not under a Profile path, or an entry that
// is not a regular file or directory, is an error. Nothing is deleted.
func UnpackProfile(home string, r io.Reader) error {
	prefixes := profilePrefixes()
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		ok := false
		for _, p := range prefixes {
			ok = ok || name == p || strings.HasPrefix(name, p+"/")
		}
		if name != filepath.Clean(name) || !filepath.IsLocal(name) || !ok {
			return fmt.Errorf("profile: refusing %q", h.Name)
		}
		dst := filepath.Join(home, name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(dst, 0o755)
		case tar.TypeReg:
			err = writeAtomic(dst, tr, os.FileMode(h.Mode).Perm())
		default:
			err = fmt.Errorf("profile: refusing %q: not a file or directory", h.Name)
		}
		if err != nil {
			return err
		}
	}
}

func writeAtomic(dst string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".sirb-tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// ReadClaudeMCP returns the user-scope mcpServers of Claude's state file.
func ReadClaudeMCP() (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(claudeConfig())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var top struct {
		MCP map[string]json.RawMessage `json:"mcpServers"`
	}
	return top.MCP, json.Unmarshal(b, &top)
}

// MergeClaudeMCP sets servers in Claude's state file, replacing same-named
// ones and keeping every other key. Written atomically, as trustClaude does.
// ponytail: MCP sync for Claude only; codex/gemini/opencode MCP when someone asks.
func MergeClaudeMCP(servers map[string]json.RawMessage) error {
	return updateJSONFile(claudeConfig(), func(top map[string]json.RawMessage) error {
		cur := map[string]json.RawMessage{}
		if raw, ok := top["mcpServers"]; ok {
			if err := json.Unmarshal(raw, &cur); err != nil {
				return err
			}
		}
		for k, v := range servers {
			cur[k] = v
		}
		raw, err := json.Marshal(cur)
		top["mcpServers"] = raw
		return err
	})
}

// errNoChange is returned by an edit that left top as it was.
var errNoChange = errors.New("no change")

// updateJSONFile read-modify-writes the JSON object at path under an flock
// on path+".lock", through a temp file in the same dir and a rename. The
// result is always 0600: it may hold MCP secrets.
func updateJSONFile(path string, edit func(map[string]json.RawMessage) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		b, err = []byte("{}"), nil
	}
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if top == nil {
		top = map[string]json.RawMessage{}
	}
	if err := edit(top); err != nil {
		if errors.Is(err, errNoChange) {
			return nil // leave the file untouched
		}
		return err
	}
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".claude-*.tmp") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(out, '\n'))
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
