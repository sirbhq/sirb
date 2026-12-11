package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sirbhq/sirb/internal/cloud"
	"github.com/sirbhq/sirb/internal/config"
)

// sirb machine rm on a Cloud Machine: refused while an Agent there runs;
// a stopped Agent's unfetched work is fetched first (starting the Machine);
// a failed fetch deletes nothing.
func TestFetchThenDeleteCloud(t *testing.T) {
	e, fp, m, _ := cloudWatchEnv(t)
	ctx := context.Background()
	live := Record{Workspace: Tabs, Name: "b", CLI: Shell, Machine: "aws-1", Root: e.root, State: Idle, PaneID: "%998"}
	if err := Save(live); err != nil {
		t.Fatal(err)
	}
	if err := FetchThenDeleteCloud(ctx, m, nil); err == nil || !strings.Contains(err.Error(), "still runs b") {
		t.Fatalf("live Agent: %v", err)
	}
	if len(fp.events) != 0 || !inConfig(t, "aws-1") {
		t.Fatal("touched with a live Agent", fp.events)
	}
	live.State = Stopped // a stopped plain tab has nothing to fetch
	if err := Save(live); err != nil {
		t.Fatal(err)
	}

	commitRef(t, e.root, "refs/sirb/checkpoints/a", "old checkpoint")
	newer := commitRef(t, e.root, "refs/sirb/newer", "newer checkpoint")
	r := stoppedFor(t, e, fp, time.Now(), time.Hour, newer)
	pollStatus = func(config.Machine) (RemoteStatus, error) {
		return RemoteStatus{Agents: []RemoteAgent{{ID: r.ID(), State: Stopped, Checkpoint: newer, Head: branchHead(t, e)}}}, nil
	}
	fail := errors.New("fetch failed")
	sweepFetch = func(config.Machine, Record) error {
		fp.event("fetch")
		if fail != nil {
			return fail
		}
		sh(t, e.root, "git", "update-ref", "refs/sirb/checkpoints/a", newer)
		return nil
	}
	if err := FetchThenDeleteCloud(ctx, m, nil); err == nil || !strings.Contains(err.Error(), "aws-1 was not deleted: sirb could not fetch its work") {
		t.Fatalf("failed fetch: %v", err)
	}
	if want := []string{"start 101", "fetch"}; !slices.Equal(fp.events, want) || !inConfig(t, "aws-1") {
		t.Fatalf("events %q (want %q), in config %v", fp.events, want, inConfig(t, "aws-1"))
	}

	// Running now and the fetch works: fetched, then deleted.
	fail, fp.events = nil, nil
	if err := FetchCloud(ctx, m, nil); err != nil {
		t.Fatal(err)
	}
	if err := FetchThenDeleteCloud(ctx, m, nil); err != nil {
		t.Fatal(err)
	}
	// The second call saw everything fetched on a running Machine: no
	// second fetch.
	if want := []string{"fetch", "delete 101"}; !slices.Equal(fp.events, want) {
		t.Fatalf("events %q, want %q", fp.events, want)
	}
	if inConfig(t, "aws-1") || lastState(t, "aws-1") != cloud.Gone {
		t.Fatal("not forgotten")
	}
	if got := reload(t, r); got.State != Stopped {
		t.Fatalf("record %+v", got)
	}
}

// No Agent ever ran there: deleted without starting it.
func TestFetchThenDeleteCloudNothingToFetch(t *testing.T) {
	_, fp, m, _ := cloudWatchEnv(t)
	fp.stopped["101"] = cloud.Stopped
	if err := FetchThenDeleteCloud(context.Background(), m, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"delete 101"}; !slices.Equal(fp.events, want) {
		t.Fatalf("events %q, want %q", fp.events, want)
	}
	if err := FetchThenDeleteCloud(context.Background(), config.Machine{Name: "box", SSH: "me@h"}, nil); err == nil {
		t.Fatal("an Owned Machine deleted")
	}
}
