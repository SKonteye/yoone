// Package yoone runs a bidirectional LAN file transfer node for both UIs.
package yoone

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/quic"
)

type Config struct {
	Name, Inbox, ConfigDir, Direct string
	Port                           int
	MaxBytes                       int64
}

func Flags() Config {
	home, _ := os.UserHomeDir()
	dir, _ := os.UserConfigDir()
	host, _ := os.Hostname()
	var cfg Config
	flag.StringVar(&cfg.Name, "name", strings.TrimSuffix(host, ".local"), "device display name")
	flag.StringVar(&cfg.ConfigDir, "config", filepath.Join(dir, "yoone"), "private device identity directory")
	flag.StringVar(&cfg.Inbox, "inbox", filepath.Join(home, "Downloads", "Yoone"), "received files directory")
	flag.IntVar(&cfg.Port, "port", 4242, "QUIC UDP port (0 for an available port)")
	flag.Int64Var(&cfg.MaxBytes, "max-bytes", 1<<40, "largest incoming file allowed")
	flag.StringVar(&cfg.Direct, "peer", "", "additional IPv4:port@full-fingerprint if multicast is blocked")
	flag.Parse()
	return cfg
}

type Transfer struct {
	Number                  int
	Peer                    Peer
	Name, Phase, Problem    string
	Incoming, Pending, Done bool
	Bytes, Size             int64
}
type job struct {
	Transfer
	cancel context.CancelFunc
	choice chan bool
}
type entry struct {
	peer    Peer
	expires time.Time
}
type Node struct {
	Self      Peer
	Inbox     string
	Addresses []string
	Warning   string

	ctx      context.Context
	stop     context.CancelFunc
	cert     tls.Certificate
	ep       *quic.Endpoint
	maxBytes int64
	mu       sync.Mutex
	peers    map[string]entry
	jobs     []*job
	serial   int
	wg       sync.WaitGroup
}

func Start(cfg Config) (*Node, error) {
	if !printable(cfg.Name, 64) {
		return nil, errors.New("use -name with 1–64 printable bytes")
	}
	if cfg.Port < 0 || cfg.Port > 65535 || cfg.MaxBytes < 0 {
		return nil, errors.New("invalid port or file size limit")
	}
	cert, id, err := identity(cfg.ConfigDir)
	if err != nil {
		return nil, err
	}
	inbox, err := filepath.Abs(cfg.Inbox)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(inbox, 0700); err != nil {
		return nil, err
	}
	var direct Peer
	if cfg.Direct != "" {
		addr, pin, _ := strings.Cut(cfg.Direct, "@")
		ap, e := netip.ParseAddrPort(addr)
		pin = strings.ToLower(pin)
		if e != nil || !ap.Addr().Is4() || ap.Port() == 0 || !validID(pin) || pin == id {
			return nil, errors.New("use -peer IPv4:port@full-fingerprint of another device")
		}
		direct = Peer{ID: pin, Addr: ap, Name: addr, Platform: "direct"}
	}
	ep, err := quic.Listen("udp4", fmt.Sprintf("0.0.0.0:%d", cfg.Port), transport(cert, ""))
	if err != nil {
		return nil, fmt.Errorf("QUIC listen (try -port 0): %w", err)
	}
	self := Peer{ID: id, Name: cfg.Name, Platform: runtime.GOOS, Addr: ep.LocalAddr()}
	n := newNode(self, cert, ep, inbox, cfg.MaxBytes)
	if direct.ID != "" {
		n.peers[direct.ID] = entry{peer: direct}
	}
	n.Addresses, err = discover(n.ctx, &n.wg, self, n.seen)
	if err != nil {
		n.Warning = "mDNS: " + err.Error()
	}
	return n, nil
}

func newNode(self Peer, cert tls.Certificate, ep *quic.Endpoint, inbox string, maxBytes int64) *Node {
	ctx, stop := context.WithCancel(context.Background())
	n := &Node{Self: self, Inbox: inbox, ctx: ctx, stop: stop, ep: ep, cert: cert, maxBytes: maxBytes, peers: make(map[string]entry)}
	n.wg.Add(1)
	go n.listen()
	return n
}

func (n *Node) Close() {
	n.mu.Lock()
	n.stop()
	n.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	n.ep.Close(ctx)
	n.wg.Wait()
}

func (n *Node) seen(p Peer, life uint32) {
	n.mu.Lock()
	defer n.mu.Unlock()
	prev, exists := n.peers[p.ID]
	if exists && prev.expires.IsZero() {
		return
	}
	if life == 0 {
		if prev.peer.Addr == p.Addr {
			delete(n.peers, p.ID)
		}
	} else if exists || len(n.peers) < 128 {
		n.peers[p.ID] = entry{p, time.Now().Add(time.Duration(life) * time.Second)}
	}
}

// Snapshot returns immutable copies, with the newest transfers first.
func (n *Node) Snapshot() ([]Peer, []Transfer) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var peers []Peer
	for id, v := range n.peers {
		if !v.expires.IsZero() && time.Now().After(v.expires) {
			delete(n.peers, id)
			continue
		}
		peers = append(peers, v.peer)
	}
	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Name == peers[j].Name {
			return peers[i].ID < peers[j].ID
		}
		return peers[i].Name < peers[j].Name
	})
	var jobs []Transfer
	for i := len(n.jobs) - 1; i >= 0; i-- {
		jobs = append(jobs, n.jobs[i].Transfer)
	}
	return peers, jobs
}

func (n *Node) begin(t Transfer) (*job, context.Context, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.ctx.Err(); err != nil {
		return nil, nil, err
	}
	var keep []*job
	active := 0
	for _, j := range n.jobs {
		if !j.Done {
			active++
		}
		if !j.Done || j.Number > n.serial-19 {
			keep = append(keep, j)
		}
	}
	if active >= 8 {
		return nil, nil, errors.New("too many active transfers")
	}
	n.serial++
	t.Number = n.serial
	ctx, cancel := context.WithCancel(n.ctx)
	j := &job{Transfer: t, cancel: cancel, choice: make(chan bool, 1)}
	n.jobs = append(keep, j)
	if !t.Incoming {
		n.wg.Add(1)
	}
	return j, ctx, nil
}

func (n *Node) Control(number int, action string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, j := range n.jobs {
		if j.Number != number || j.Done {
			continue
		}
		if action == "cancel" {
			j.cancel()
			return nil
		}
		if j.Pending && (action == "accept" || action == "decline") {
			j.Pending = false
			if action == "accept" {
				j.Phase = "Preparing inbox"
			} else {
				j.Phase = "Declining"
			}
			j.choice <- action == "accept"
			return nil
		}
	}
	return errors.New("no matching active request")
}

func (n *Node) finish(j *job, err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	j.cancel()
	j.Done = true
	j.Pending = false
	switch {
	case err == nil:
		if j.Incoming {
			j.Phase = "Saved"
		} else {
			j.Phase = "Sent"
		}
	case errors.Is(err, errDeclined):
		j.Phase = "Declined"
	case errors.Is(err, context.Canceled):
		j.Phase = "Cancelled"
	default:
		j.Phase = "Failed"
		j.Problem = err.Error()
	}
}

func (n *Node) phase(j *job, s string) {
	n.mu.Lock()
	j.Phase = s
	n.mu.Unlock()
}

func (n *Node) Send(p Peer, path string) error {
	if !validID(p.ID) || p.ID == n.Self.ID || !p.Addr.IsValid() {
		return errors.New("invalid destination")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	if !info.Mode().IsRegular() || !safeName(name) {
		return errors.New("choose a regular file with a safe, printable name")
	}
	j, ctx, err := n.begin(Transfer{Peer: p, Name: name, Size: info.Size(), Phase: "Connecting"})
	if err != nil {
		return err
	}
	go func() {
		defer n.wg.Done()
		err := n.send(ctx, j, path, info)
		n.finish(j, err)
	}()
	return nil
}

func (n *Node) listen() {
	defer n.wg.Done()
	slots := make(chan struct{}, 12)
	for {
		conn, err := n.ep.Accept(n.ctx)
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			n.wg.Add(1)
			go func() {
				defer n.wg.Done()
				defer func() { <-slots }()
				defer conn.Abort(nil)
				n.receive(conn)
			}()
		default:
			conn.Abort(nil)
		}
	}
}

func Size(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	v := float64(b)
	for _, u := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}
	return fmt.Sprintf("%d B", b)
}
