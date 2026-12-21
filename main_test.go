package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lodjim/yoone/internal/yoone"
)

func TestTerminal(t *testing.T) {
	d := dashboard{node: &yoone.Node{Self: yoone.Peer{Name: "Mac", ID: strings.Repeat("a", 64)}, Inbox: "/tmp/Yoone"}, ids: map[string]int{}}
	s := d.render(86, 24)
	if !strings.Contains(s, "Searching for devices") || !strings.Contains(s, "AAAAAAAAAAAAAAAA") {
		t.Fatal(s)
	}
	if d.command("send 1 /tmp/a") || !strings.Contains(d.notice, "unavailable") {
		t.Fatal("sent to a missing device")
	}
	if d.command("id") || !strings.Contains(d.render(86, 24), d.node.Self.ID) {
		t.Fatal("missing fingerprint")
	}
	if !d.command("quit") {
		t.Fatal("quit did not exit")
	}
	if strings.Contains(clean("abc\x1b[H\nfoo"), "\x1b") {
		t.Fatal("ANSI injection")
	}
	for _, s := range []string{`"/tmp/hello there"`, `'/tmp/hello there'`} {
		if pathFrom(s) != "/tmp/hello there" {
			t.Fatal(s)
		}
	}
	if filepath.Separator == '/' && pathFrom(`/tmp/hello\ there`) != "/tmp/hello there" {
		t.Fatal("escaped space")
	}
}

func TestHomePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got := pathFrom("~" + string(os.PathSeparator) + "report.pdf"); got != filepath.Join(home, "report.pdf") {
		t.Fatal(got)
	}
}
