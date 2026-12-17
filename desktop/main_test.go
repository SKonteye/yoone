package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/test"
	"github.com/lodjim/yoone/internal/yoone"
)

func TestSendRequiresFileAndOnlinePeer(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	w := a.NewWindow("Yoone")
	defer w.Close()
	u := window{node: &yoone.Node{Self: yoone.Peer{Name: "Mac", ID: strings.Repeat("a", 64)}}, w: w}
	w.SetContent(u.content(a))
	path := filepath.Join(t.TempDir(), "hello world.txt")
	if err := os.WriteFile(path, []byte("Hello"), 0600); err != nil {
		t.Fatal(err)
	}
	u.choose(storage.NewFileURI(path))
	if !u.send.Disabled() || u.path != path {
		t.Fatal("selecting a file without a peer should leave Send disabled")
	}
	peer := yoone.Peer{ID: strings.Repeat("b", 64), Name: "Linux"}
	u.peers = []yoone.Peer{peer}
	u.selected = peer.ID
	u.drawPeers()
	if u.send.Disabled() || !strings.Contains(u.target.Text, peer.Short()) {
		t.Fatal("expected a ready transfer with a visible device code")
	}
	u.peers = nil
	u.drawPeers()
	if !u.send.Disabled() || u.selected != "" {
		t.Fatal("departed peer remained selectable")
	}
}
