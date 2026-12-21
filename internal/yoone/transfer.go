package yoone

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/quic"
)

const approvalTimeout = 90 * time.Second

var errDeclined = errors.New("transfer declined")

type offer struct {
	From string
	Name string
	Size int64
}

func safeName(name string) bool {
	if !printable(name, 240) || name == "." || name == ".." || strings.ContainsAny(name, "/\\:") || strings.HasPrefix(name, ".yoone-") {
		return false
	}
	if runtime.GOOS == "windows" {
		// Check the stem separately since Windows versions differ on whether
		// an extension makes a reserved device name usable (e.g. NUL.txt).
		stem, _, _ := strings.Cut(name, ".")
		if stem != "" && !filepath.IsLocal(strings.TrimRight(stem, " ")) {
			return false
		}
		return !strings.ContainsAny(name, `<>"|?*`) && !strings.HasSuffix(name, ".") &&
			!strings.HasPrefix(strings.ToLower(name), ".yoone-")
	}
	return true
}

// Each connection carries one bidirectional stream. The size-prefixed JSON
// offer is followed by a one-byte decision. Only then can the file start.
func writeOffer(w io.Writer, o offer) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if len(b) > 2048 {
		return errors.New("offer too large")
	}
	if err = binary.Write(w, binary.BigEndian, uint16(len(b))); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

func readOffer(r io.Reader, limit int64) (offer, error) {
	var size uint16
	var o offer
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return o, err
	}
	if size == 0 || size > 2048 {
		return o, errors.New("invalid offer length")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		return o, err
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return o, err
	}
	if !printable(o.From, 64) || !safeName(o.Name) || o.Size < 0 || o.Size > limit {
		return o, errors.New("invalid filename, device or file size")
	}
	return o, nil
}

func (n *Node) send(ctx context.Context, j *job, path string, info os.FileInfo) error {
	c, err := n.ep.Dial(ctx, "udp4", j.Peer.Addr.String(), transport(n.cert, j.Peer.ID))
	if err != nil {
		return err
	}
	defer c.Abort(nil)
	s, err := c.NewStream(ctx)
	if err != nil {
		return err
	}
	s.SetWriteContext(ctx)
	wait, cancel := context.WithTimeout(ctx, approvalTimeout+10*time.Second)
	defer cancel()
	s.SetReadContext(wait)
	if err = writeOffer(s, offer{n.Self.Name, j.Name, j.Size}); err != nil {
		return err
	}
	if err = s.Flush(); err != nil {
		return err
	}
	n.phase(j, "Awaiting approval")
	code, err := s.ReadByte()
	if err != nil {
		return err
	}
	if code == 'N' {
		return errDeclined
	}
	if code != 'Y' {
		return errors.New("receiver could not accept this file")
	}
	s.SetReadContext(ctx)

	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return errors.New("source file changed while awaiting approval")
	}
	n.phase(j, "Sending")
	digest, err := n.copy(ctx, j, s, f)
	if err != nil {
		return err
	}
	if _, err = s.Write(digest); err != nil {
		return err
	}
	s.CloseWrite()
	n.phase(j, "Confirming receipt")
	code, err = s.ReadByte()
	if err != nil {
		return fmt.Errorf("receipt unconfirmed: %w", err)
	}
	if code != 'K' {
		return errors.New("receiver could not verify or save the file")
	}
	return nil
}

func (n *Node) receive(c *quic.Conn) {
	id, err := remoteID(c.ConnectionState())
	if err != nil || id == n.Self.ID {
		return
	}
	header, cancel := context.WithTimeout(n.ctx, 10*time.Second)
	defer cancel()
	s, err := c.AcceptStream(header)
	if err != nil {
		return
	}
	s.SetReadContext(header)
	s.SetWriteContext(header)
	o, err := readOffer(s, n.maxBytes)
	if err != nil {
		reply(s, 'E')
		return
	}
	p := Peer{ID: id, Name: o.From, Addr: c.RemoteAddr()}
	j, ctx, err := n.begin(Transfer{Peer: p, Incoming: true, Pending: true, Name: o.Name, Size: o.Size, Phase: "Accept or decline"})
	if err != nil {
		reply(s, 'E')
		return
	}
	s.SetReadContext(ctx)
	s.SetWriteContext(ctx)
	n.finish(j, n.accept(ctx, j, c, s))
}

func reply(s *quic.Stream, b byte) {
	if s.WriteByte(b) == nil {
		s.Close()
	}
}

func (n *Node) accept(ctx context.Context, j *job, c *quic.Conn, s *quic.Stream) error {
	// Stop showing the request if the sender disconnects while waiting.
	wait, stop := context.WithTimeout(ctx, approvalTimeout)
	defer stop()
	disconnected := make(chan struct{})
	go func() { c.Wait(wait); close(disconnected) }()
	select {
	case <-disconnected:
		if wait.Err() != nil {
			return wait.Err()
		}
		return errors.New("sender disconnected")
	case yes := <-j.choice:
		if !yes {
			reply(s, 'N')
			return errDeclined
		}
	}
	stop()
	f, err := os.CreateTemp(n.Inbox, ".yoone-*.part")
	if err != nil {
		reply(s, 'E')
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = s.WriteByte('Y'); err != nil {
		return err
	}
	if err = s.Flush(); err != nil {
		return err
	}
	n.phase(j, "Receiving")
	name, err := n.save(ctx, j, f, s)
	if err != nil {
		reply(s, 'E')
		return err
	}
	n.mu.Lock()
	j.Name = name
	n.mu.Unlock()
	reply(s, 'K')
	return nil
}

// Hash the stream in one pass, with bounded memory and progress updates.
func (n *Node) copy(ctx context.Context, j *job, dst io.Writer, src io.Reader) ([]byte, error) {
	h := sha256.New()
	out := io.MultiWriter(dst, h)
	buf := make([]byte, 128<<10)
	for count := int64(0); count < j.Size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chunk := buf[:min(int64(len(buf)), j.Size-count)]
		if _, err := io.ReadFull(src, chunk); err != nil {
			return nil, err
		}
		if _, err := out.Write(chunk); err != nil {
			return nil, err
		}
		count += int64(len(chunk))
		n.mu.Lock()
		j.Bytes = count
		n.mu.Unlock()
	}
	return h.Sum(nil), nil
}

func (n *Node) save(ctx context.Context, j *job, f *os.File, r io.Reader) (string, error) {
	digest, err := n.copy(ctx, j, f, r)
	if err != nil {
		return "", err
	}
	var expected [sha256.Size]byte
	if _, err = io.ReadFull(r, expected[:]); err != nil {
		return "", err
	}
	if !bytes.Equal(expected[:], digest) {
		return "", errors.New("SHA-256 mismatch")
	}
	var extra [1]byte
	if count, err := r.Read(extra[:]); count != 0 || err != io.EOF {
		return "", errors.New("invalid end of file")
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	// Publish atomically without ever replacing an existing file or symlink.
	ext := filepath.Ext(j.Name)
	base := strings.TrimSuffix(j.Name, ext)
	for i := 0; i < 10000; i++ {
		name := j.Name
		if i != 0 {
			name = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		err = os.Link(f.Name(), filepath.Join(n.Inbox, name))
		if !errors.Is(err, os.ErrExist) {
			return name, err
		}
	}
	return "", errors.New("too many duplicate names")
}
