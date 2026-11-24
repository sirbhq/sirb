package agent

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecordRoundTripAndOrder(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	base := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	recs := []Record{
		{Workspace: "shop-api", Name: "fix-login", CLI: "claude", State: Working, CreatedAt: base},
		{Workspace: "blog", Name: "typo", CLI: "codex", State: Done, CreatedAt: base.Add(time.Minute)},
		{Workspace: "shop-api", Name: "add-cart", CLI: "gemini", State: Blocked, CreatedAt: base.Add(2 * time.Minute), SubAgents: 2, Seen: true},
	}
	for _, r := range recs {
		if err := Save(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Load("shop-api/add-cart")
	if err != nil {
		t.Fatal(err)
	}
	if got.CLI != "gemini" || got.SubAgents != 2 || !got.Seen || !got.CreatedAt.Equal(recs[2].CreatedAt) {
		t.Fatalf("Load = %+v", got)
	}
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID())
	}
	want := []string{"shop-api/add-cart", "blog/typo", "shop-api/fix-login"}
	if len(ids) != len(want) {
		t.Fatalf("List ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("List ids = %v, want %v", ids, want)
		}
	}
	if err := Delete("blog/typo"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("blog/typo"); err == nil {
		t.Fatal("Load after Delete succeeded")
	}
}

func TestUpdateConcurrent(t *testing.T) {
	t.Setenv("SIRB_HOME", t.TempDir())
	if err := Save(Record{Workspace: "ws", Name: "a", State: Working}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Update("ws/a", func(r *Record) { r.SubAgents++ }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	r, err := Load("ws/a")
	if err != nil {
		t.Fatal(err)
	}
	if r.SubAgents != 20 {
		t.Fatalf("SubAgents = %d, want 20", r.SubAgents)
	}
}

func TestListSkipsVanishedAndNamesCorrupt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SIRB_HOME", home)
	if err := Save(Record{Workspace: "ws", Name: "ok"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "agents", "ws")
	// A dangling symlink is listed by Glob but gone on read, like a record
	// deleted between the two.
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "gone.json")); err != nil {
		t.Fatal(err)
	}
	list, err := List()
	if err != nil || len(list) != 1 || list[0].Name != "ok" {
		t.Fatalf("List = %v, %v; want just ws/ok", list, err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := List(); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("List err = %v, want it to name %s", err, bad)
	}
}

// An id must never reach outside $SIRB_HOME/agents/<workspace>/.
func TestBadIDRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SIRB_HOME", home)
	os.WriteFile(filepath.Join(home, "dash.json"), []byte(`{}`), 0o600)
	for _, id := range []string{"../dash", "ws/..", "../..", "ws/.x", "Ws/x", "ws/-x"} {
		if _, err := Load(id); err == nil || !strings.Contains(err.Error(), "bad agent id") {
			t.Errorf("Load(%q) err = %v", id, err)
		}
		if err := Delete(id); err == nil || !strings.Contains(err.Error(), "bad agent id") {
			t.Errorf("Delete(%q) err = %v", id, err)
		}
	}
	if err := Save(Record{Workspace: "..", Name: "dash"}); err == nil {
		t.Error("Save with workspace .. succeeded")
	}
}
