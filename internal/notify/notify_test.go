package notify

import (
	"reflect"
	"testing"
)

func TestCommandDarwinEscapes(t *testing.T) {
	name, args := command("darwin", `a"b`, `c\d`)
	want := []string{"-e", `display notification "c\\d" with title "a\"b"`}
	if name != "osascript" || !reflect.DeepEqual(args, want) {
		t.Fatalf("got %s %q", name, args)
	}
}

func TestCommandLinuxArgv(t *testing.T) {
	name, args := command("linux", "t", `"b"`)
	if name != "notify-send" || !reflect.DeepEqual(args, []string{"--", "t", `"b"`}) {
		t.Fatalf("got %s %q", name, args)
	}
}

func TestCommandOtherOS(t *testing.T) {
	if name, _ := command("windows", "t", "b"); name != "" {
		t.Fatalf("name = %q", name)
	}
}
