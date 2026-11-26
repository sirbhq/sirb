package cli

import (
	"encoding/json"
	"testing"
)

func TestMachineLsJSON(t *testing.T) {
	isolate(t)
	if _, err := runErr(t, "machine", "add", "homebox", "--ssh", "me@h", "--max-agents", "3"); err != nil {
		t.Fatal(err)
	}
	out, err := runErr(t, "machine", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	if len(got) != 1 || got[0]["name"] != "homebox" || got[0]["ssh"] != "me@h" || got[0]["max_agents"] != float64(3) {
		t.Fatalf("got %s", out)
	}
	if _, err := runErr(t, "machine", "rm", "homebox"); err != nil {
		t.Fatal(err)
	}
	out, _ = runErr(t, "machine", "ls", "--json")
	if out != "[]\n" {
		t.Fatalf("after rm: %q", out)
	}
}
