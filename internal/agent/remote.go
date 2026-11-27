package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/sirbhq/sirb/internal/adapter"
	"github.com/sirbhq/sirb/internal/config"
	"github.com/sirbhq/sirb/internal/remote"
	"github.com/sirbhq/sirb/internal/workspace"
)

// machineFor returns the Owned Machine named on, or an error naming
// `sirb machine ls`.
func machineFor(on string) (config.Machine, error) {
	g, err := config.LoadGlobal()
	if err != nil {
		return config.Machine{}, err
	}
	m, ok := config.FindMachine(g, on)
	if !ok {
		return config.Machine{}, fmt.Errorf("no machine named %q; see: sirb machine ls", on)
	}
	return m, nil
}

// startReq is helper.StartReq (helper imports agent, so it can't be used here).
type startReq struct {
	Workspace, Name, CLI, Task, Branch, Base string
	Login                                    map[string]string
	Resume                                   bool
	Start, OldWorktree                       string
	Session                                  map[string][]byte
	Extra                                    map[string]ExtraFile
}

// startRemote starts rec on Machine m: the base goes over git, the Helper
// starts the Agent with the Provider Login on its ssh stdin, and a local
// window attaches to it (`sirb exec-remote`). The laptop gets a record but
// no Worktree. A failure after `helper start` runs `helper rm`.
func startRemote(o StartOpts, m config.Machine, ws workspace.Workspace, rec Record) (Record, error) {
	c := remote.Dial(m)
	id := rec.ID()
	rec.Machine = m.Name
	if err := remote.PushBase(c, ws.Root, ws.Name, rec.Name, rec.Base); err != nil {
		return Record{}, err
	}
	extra, warns := syncExtra(ws.Root)
	if o.Note != nil {
		for _, w := range warns {
			o.Note(w)
		}
	}
	syncProfileOnce(c, rec.CLI, o.Note)
	login, err := loginEnv(rec.CLI, os.Stderr)
	if err != nil {
		return Record{}, err
	}
	in, err := json.Marshal(startReq{Workspace: ws.Name, Name: rec.Name, CLI: rec.CLI, Task: rec.Task,
		Branch: rec.Branch, Base: rec.Base, Login: login, Extra: extra})
	if err != nil {
		return Record{}, err
	}
	out, err := c.Run(bytes.NewReader(in), remote.HelperPath, "helper", "start")
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err = json.Unmarshal([]byte(out), &r); err != nil {
		err = fmt.Errorf("machine %s: helper start: %w", m.Name, err)
	} else {
		rec.Worktree = r.Worktree
		rec, err = Launch(o.Tmux, rec, o.SirbPath, nil)
	}
	if err != nil {
		_, rmErr := c.Run(nil, remote.HelperPath, "helper", "rm", id)
		return Record{}, errors.Join(err, rmErr)
	}
	return rec, nil
}

// maxExtraBytes caps the Extra Files sent to a Machine in total.
const maxExtraBytes int64 = 50 << 20

// ExtraFile is one Extra File's content for the Helper to write.
type ExtraFile struct {
	Data []byte
	Mode os.FileMode
}

// syncExtra reads the Workspace's extra_files. A missing, invalid or
// over-the-cap file is a warning, never fatal.
func syncExtra(root string) (files map[string]ExtraFile, warnings []string) {
	cfg, err := config.LoadWorkspace(root)
	if err != nil {
		return nil, nil
	}
	total := 0
	for _, f := range cfg.Sync.ExtraFiles {
		abs, err := extraFileOK(root, f)
		var data []byte
		var info os.FileInfo
		if err == nil {
			if info, err = os.Stat(abs); err == nil && int64(total)+info.Size() > maxExtraBytes {
				err = errors.New("over the 50 MB limit")
			}
		}
		if err == nil {
			data, err = os.ReadFile(abs)
		}
		if err != nil {
			warnings = append(warnings, "warning: not copying "+f+": "+err.Error())
			continue
		}
		total += len(data)
		if files == nil {
			files = map[string]ExtraFile{}
		}
		files[filepath.Clean(f)] = ExtraFile{Data: data, Mode: info.Mode().Perm()}
	}
	return files, warnings
}

// profileSynced remembers Machine+CLI pairs synced by this process.
var profileSynced sync.Map

// syncProfileOnce runs syncProfile once per Machine per CLI per process. A
// failure is a warning, never fatal, and is retried at the next start.
func syncProfileOnce(c remote.Conn, cli string, warn func(string)) {
	if _, done := profileSynced.Load(c.Name + "\x00" + cli); done {
		return
	}
	g, _ := config.LoadGlobal()
	if err := syncProfile(c, cli, g.Sync.MCP); err != nil {
		if warn != nil {
			warn("warning: Agent Profile not synced to " + c.Name + ": " + err.Error())
		}
		return
	}
	profileSynced.Store(c.Name+"\x00"+cli, true)
}

// syncProfile sends the CLI's Agent Profile (a tar on ssh stdin) and, for
// Claude, its user-scope MCP servers to the Machine. Servers with env or
// headers go only when named in mcpOptIn. Nothing is deleted remotely.
func syncProfile(c remote.Conn, cli string, mcpOptIn []string) error {
	a, err := adapter.Get(cli)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var tarball bytes.Buffer
	if err := adapter.PackProfile(home, a.Profile(), &tarball); err != nil {
		return err
	}
	if _, err := c.Run(&tarball, remote.HelperPath, "helper", "profile"); err != nil {
		return err
	}
	if cli != "claude" {
		return nil
	}
	all, err := adapter.ReadClaudeMCP()
	if err != nil {
		return err
	}
	send := map[string]json.RawMessage{}
	for name, raw := range all {
		var s struct{ Env, Headers json.RawMessage }
		json.Unmarshal(raw, &s)
		secret := len(s.Env) > 0 && string(s.Env) != "null" || len(s.Headers) > 0 && string(s.Headers) != "null"
		if !secret || slices.Contains(mcpOptIn, name) {
			send[name] = raw
		}
	}
	if len(send) == 0 {
		return nil
	}
	in, err := json.Marshal(send)
	if err != nil {
		return err
	}
	_, err = c.Run(bytes.NewReader(in), remote.HelperPath, "helper", "mcp", "claude")
	return err
}
