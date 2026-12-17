package yoone

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/quic"
)

// Substitute only packet delivery. The endpoints, TLS, QUIC streams,
// application protocol and disk I/O are the same as in a live transfer.
type wire struct {
	local   *net.UDPAddr
	other   *wire
	packets chan []byte
	closed  chan struct{}
}

func (w *wire) LocalAddr() net.Addr              { return w.local }
func (w *wire) SetDeadline(time.Time) error      { return nil }
func (w *wire) SetReadDeadline(time.Time) error  { return nil }
func (w *wire) SetWriteDeadline(time.Time) error { return nil }
func (w *wire) Close() error                     { close(w.closed); return nil }
func (w *wire) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case d := <-w.packets:
		return copy(b, d), w.other.local, nil
	case <-w.closed:
		return 0, nil, net.ErrClosed
	}
}
func (w *wire) WriteTo(b []byte, addr net.Addr) (int, error) {
	if addr.String() != w.other.local.String() {
		return 0, errors.New("unexpected peer")
	}
	select {
	case w.other.packets <- bytes.Clone(b):
		return len(b), nil
	case <-w.closed:
		return 0, net.ErrClosed
	case <-w.other.closed:
		return len(b), nil
	}
}

func pair(t *testing.T) (*Node, *Node) {
	t.Helper()
	link := func(last byte) *wire {
		return &wire{local: &net.UDPAddr{IP: net.IPv4(192, 168, 1, last).To4(), Port: 4242}, packets: make(chan []byte, 4096), closed: make(chan struct{})}
	}
	a, b := link(10), link(11)
	a.other = b
	b.other = a
	makeNode := func(w *wire, name string) *Node {
		cert, id, err := identity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ep, err := quic.NewEndpoint(w, transport(cert, ""))
		if err != nil {
			t.Fatal(err)
		}
		n := newNode(Peer{ID: id, Addr: ep.LocalAddr(), Name: name, Platform: "linux"}, cert, ep, t.TempDir(), 1<<30)
		t.Cleanup(n.Close)
		return n
	}
	return makeNode(a, "MacBook"), makeNode(b, "Linux")
}

func until(t *testing.T, n *Node, number int, pending bool) Transfer {
	t.Helper()
	end := time.Now().Add(8 * time.Second)
	for time.Now().Before(end) {
		_, jobs := n.Snapshot()
		for _, j := range jobs {
			if j.Number == number && (j.Done || pending && j.Pending) {
				return j
			}
		}
		time.Sleep(3 * time.Millisecond)
	}
	_, js := n.Snapshot()
	t.Fatalf("timed out waiting for %s, jobs: %+v", n.Self.Name, js)
	return Transfer{}
}

func TestQUIC(t *testing.T) {
	a, b := pair(t)
	path := filepath.Join(a.Inbox, "étude 2.dat")
	for i, data := range [][]byte{bytes.Repeat([]byte("Yoone!"), 450001), {}, []byte("decline"), []byte("cancel")} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.Send(b.Self, path); err != nil {
			t.Fatal(err)
		}
		req := until(t, b, i+1, true)
		if !req.Pending || req.Peer.ID != a.Self.ID || req.Size != int64(len(data)) {
			t.Fatalf("bad offer %+v", req)
		}
		if i == 3 {
			if err := a.Control(i+1, "cancel"); err != nil {
				t.Fatal(err)
			}
			if j := until(t, a, i+1, false); j.Phase != "Cancelled" {
				t.Fatalf("%+v", j)
			}
			if j := until(t, b, i+1, false); j.Phase == "Saved" {
				t.Fatalf("%+v", j)
			}
			break
		}
		action := "accept"
		if i == 2 {
			action = "decline"
		}
		if err := b.Control(req.Number, action); err != nil {
			t.Fatal(err)
		}
		sent := until(t, a, i+1, false)
		saved := until(t, b, i+1, false)
		if i == 2 {
			if saved.Phase != "Declined" || sent.Phase != "Declined" {
				t.Fatalf("%+v %+v", sent, saved)
			}
			continue
		}
		if sent.Phase != "Sent" || saved.Phase != "Saved" || saved.Bytes != req.Size {
			t.Fatalf("%+v %+v", sent, saved)
		}
		want := []string{"étude 2.dat", "étude 2 (1).dat"}[i]
		got, err := os.ReadFile(filepath.Join(b.Inbox, want))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("wrong content for %s: %v", want, err)
		}
	}
	files, err := os.ReadDir(b.Inbox)
	if err != nil || len(files) != 2 {
		t.Fatalf("unexpected files: %v %v", files, err)
	}
}

func TestWrongPin(t *testing.T) {
	a, b := pair(t)
	wrong := b.Self
	_, wrong.ID, _ = identity(t.TempDir())
	path := filepath.Join(a.Inbox, "private")
	if err := os.WriteFile(path, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Send(wrong, path); err != nil {
		t.Fatal(err)
	}
	if j := until(t, a, 1, false); j.Phase != "Failed" {
		t.Fatalf("%+v", j)
	}
	if _, js := b.Snapshot(); len(js) != 0 {
		t.Fatal("sent offer to wrong key")
	}
}

func TestDiscovery(t *testing.T) {
	a, b := pair(t)
	for _, life := range []uint32{ttl, ttl, 0} {
		data, err := announce(a.Self, life)
		if err != nil {
			t.Fatal(err)
		}
		var msg dns.Message
		if err = msg.Unpack(data); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := parsePeer(msg, netip.MustParseAddr("192.168.1.99")); ok {
			t.Fatal("redirect accepted")
		}
		p, l, ok := parsePeer(msg, a.Self.Addr.Addr())
		if !ok || p != a.Self || life != l {
			t.Fatalf("discovery: %+v %d %v", p, l, ok)
		}
		b.seen(p, l)
		peers, _ := b.Snapshot()
		if len(peers) != min(1, int(life)) {
			t.Fatalf("registry: %+v", peers)
		}
	}
	b.seen(a.Self, ttl)
	v := b.peers[a.Self.ID]
	v.expires = time.Now().Add(-time.Second)
	b.peers[a.Self.ID] = v
	if peers, _ := b.Snapshot(); len(peers) != 0 {
		t.Fatal("expired peer retained")
	}
}

func TestIdentity(t *testing.T) {
	dir := t.TempDir()
	_, a, err := identity(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, b, err := identity(dir)
	if err != nil || a != b || !validID(a) {
		t.Fatal("unstable device identity")
	}
}

func TestInvalidOffers(t *testing.T) {
	for _, o := range []offer{{"Mac", "../evil", 0}, {"Mac", "/tmp/evil", 0}, {"Mac", "a\\b", 0}, {"Mac", "a\n", 1}, {"Mac", "a\u202eb", 1}, {"Mac", "..", 0}, {"Mac", "a", -1}, {"Mac", "a", 101}, {"\033[2J", "a", 0}} {
		var b bytes.Buffer
		if err := writeOffer(&b, o); err != nil {
			t.Fatal(err)
		}
		if _, err := readOffer(&b, 100); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
}
func TestInvalidPayload(t *testing.T) {
	n := &Node{Inbox: t.TempDir()}
	sum := sha256.Sum256([]byte("abc"))
	for _, data := range [][]byte{[]byte("ab"), append([]byte("abc"), make([]byte, 32)...), append(append([]byte("abc"), sum[:]...), 1)} {
		f, err := os.CreateTemp(n.Inbox, ".part-*")
		if err != nil {
			t.Fatal(err)
		}
		j := &job{Transfer: Transfer{Name: "target", Size: 3}}
		_, err = n.save(context.Background(), j, f, bytes.NewReader(data))
		f.Close()
		if err == nil {
			t.Fatal("accepted malformed payload")
		}
		if _, err = os.Stat(filepath.Join(n.Inbox, "target")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("published malformed payload")
		}
	}
}

func TestSimultaneousTransfers(t *testing.T) {
	a, b := pair(t)
	for _, n := range []*Node{a, b} {
		if err := os.WriteFile(filepath.Join(n.Inbox, n.Self.Name), []byte(n.Self.ID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Send(b.Self, filepath.Join(a.Inbox, a.Self.Name)); err != nil {
		t.Fatal(err)
	}
	if err := b.Send(a.Self, filepath.Join(b.Inbox, b.Self.Name)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*Node{a, b} {
		var req Transfer
		for i := 1; i <= 2; i++ {
			_, js := n.Snapshot()
			if len(js) == 1 && !js[0].Incoming {
				req = until(t, n, 2, true)
				break
			}
			if len(js) == 2 {
				for _, j := range js {
					if j.Incoming {
						req = j
					}
				}
				break
			}
		}
		if !req.Pending {
			t.Fatalf("not pending: %+v", req)
		}
		if err := n.Control(req.Number, "accept"); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []*Node{a, b} {
		for i := 1; i <= 2; i++ {
			j := until(t, n, i, false)
			if j.Phase != "Saved" && j.Phase != "Sent" {
				t.Fatalf("%+v", j)
			}
			if j.Incoming {
				b, err := os.ReadFile(filepath.Join(n.Inbox, j.Name))
				if err != nil || string(b) != j.Peer.ID {
					t.Fatalf("invalid transfer: %v", err)
				}
			}
		}
	}
}

// TestLAN is opt-in because it advertises two temporary identities on the LAN.
// It approves only the test sender's key, even on a shared network.
func TestLAN(t *testing.T) {
	if os.Getenv("YOONE_LAN_TEST") != "1" {
		t.Skip("set YOONE_LAN_TEST=1 for live mDNS + QUIC")
	}
	start := func(name string) *Node {
		n, err := Start(Config{Name: name, ConfigDir: t.TempDir(), Inbox: t.TempDir(), MaxBytes: 1024})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(n.Close)
		if n.Warning != "" {
			t.Fatal(n.Warning)
		}
		return n
	}
	a, b := start("Yoone Test A"), start("Yoone Test B")
	find := func(n *Node, id string) Peer {
		end := time.Now().Add(18 * time.Second)
		for time.Now().Before(end) {
			ps, _ := n.Snapshot()
			for _, p := range ps {
				if p.ID == id {
					return p
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("mDNS discovery timed out")
		return Peer{}
	}
	peer := find(a, b.Self.ID)
	find(b, a.Self.ID)
	path := filepath.Join(a.Inbox, "hello.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Send(peer, path); err != nil {
		t.Fatal(err)
	}
	r := until(t, b, 1, true)
	if !r.Pending || r.Peer.ID != a.Self.ID {
		t.Fatal("unexpected sender")
	}
	if err := b.Control(r.Number, "accept"); err != nil {
		t.Fatal(err)
	}
	if j := until(t, a, 1, false); j.Phase != "Sent" {
		t.Fatalf("%+v", j)
	}
	data, err := os.ReadFile(filepath.Join(b.Inbox, "hello.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("wrong file: %v", err)
	}
}
