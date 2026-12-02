package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

// Tokens is what one Agent CLI session has used.
type Tokens struct {
	In         int64 `json:"in"`
	Out        int64 `json:"out"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Total is every token the session sent or got, cache reads included.
func (t Tokens) Total() int64 { return t.In + t.Out + t.CacheRead + t.CacheWrite }

// Short is t's total as 950, 41k or 1.2M.
func (t Tokens) Short() string {
	switch n := t.Total(); {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", n/1000)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
}

// ClaudeHome is Claude Code's config folder; tests change it.
var ClaudeHome = func() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

var notAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// ClaudeTokens is the token use of the session that the claude process pid
// runs. Claude Code names it in ~/.claude/sessions/<pid>.json; ok is false
// when that file or the transcript is missing.
// ponytail: sub-agent transcripts are not counted.
func ClaudeTokens(pid int) (Tokens, bool) {
	id, cwd := ClaudeSession(pid)
	if id == "" {
		return Tokens{}, false
	}
	return transcriptTokens(filepath.Join(ClaudeHome(), "projects", notAlnum.ReplaceAllString(cwd, "-"), id+".jsonl"))
}

var sessionID = regexp.MustCompile(`^[0-9a-fA-F-]{8,64}$`)

// ClaudeSession is the conversation (session ID) the claude process pid runs
// and its directory, from ~/.claude/sessions/<pid>.json; "" when unknown.
// The ID is only hex digits and hyphens: safe to type into a shell.
func ClaudeSession(pid int) (id, cwd string) {
	b, err := os.ReadFile(filepath.Join(ClaudeHome(), "sessions", fmt.Sprintf("%d.json", pid)))
	if err != nil {
		return "", ""
	}
	var s struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
	}
	if json.Unmarshal(b, &s) != nil || !sessionID.MatchString(s.SessionID) || s.Cwd == "" {
		return "", ""
	}
	return s.SessionID, s.Cwd
}

type transcript struct {
	off  int64
	seen map[string]bool // message IDs counted: a reply is written once per content block
	tok  Tokens
}

var transcripts = struct {
	sync.Mutex
	m map[string]*transcript
}{m: map[string]*transcript{}}

// transcriptTokens sums the usage of every assistant message in the
// transcript at path, reading only what was appended since the last call.
func transcriptTokens(path string) (Tokens, bool) {
	transcripts.Lock()
	defer transcripts.Unlock()
	t := transcripts.m[path]
	if t == nil {
		t = &transcript{seen: map[string]bool{}}
		transcripts.m[path] = t
	}
	f, err := os.Open(path)
	if err != nil {
		return Tokens{}, false
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() < t.off { // rewritten: start over
		*t = transcript{seen: map[string]bool{}}
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return Tokens{}, false
	}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // EOF or a line still being written: read it next time
			break
		}
		t.off += int64(len(line))
		if !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		var e struct {
			Message struct {
				ID    string `json:"id"`
				Usage *struct {
					In         int64 `json:"input_tokens"`
					Out        int64 `json:"output_tokens"`
					CacheRead  int64 `json:"cache_read_input_tokens"`
					CacheWrite int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Message.Usage == nil || t.seen[e.Message.ID] {
			continue
		}
		if e.Message.ID != "" {
			t.seen[e.Message.ID] = true
		}
		u := e.Message.Usage
		t.tok.In += u.In
		t.tok.Out += u.Out
		t.tok.CacheRead += u.CacheRead
		t.tok.CacheWrite += u.CacheWrite
	}
	return t.tok, true
}
