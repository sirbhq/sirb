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
	"time"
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

// ClaudeDir is where Claude Code keeps its session transcripts; tests change it.
var ClaudeDir = func() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

var notAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// ClaudeTokens is the token use of the Claude Code session running in dir:
// the transcript in dir's project folder written most recently, at or after
// since (when the claude process started). ok is false when there is none.
// ponytail: two claude sessions in the same folder can't be told apart; the
// newer transcript wins. Sub-agent transcripts are not counted.
func ClaudeTokens(dir string, since time.Time) (Tokens, bool) {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	files, _ := filepath.Glob(filepath.Join(ClaudeDir(), notAlnum.ReplaceAllString(dir, "-"), "*.jsonl"))
	var best string
	var bestAt time.Time
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && !fi.ModTime().Before(since) && fi.ModTime().After(bestAt) {
			best, bestAt = f, fi.ModTime()
		}
	}
	if best == "" {
		return Tokens{}, false
	}
	return transcriptTokens(best)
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
