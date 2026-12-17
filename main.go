// Yoone's terminal UI runs on macOS and Linux without a desktop session.
package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lodjim/yoone/internal/yoone"
	"golang.org/x/sys/unix"
)

func main() {
	cfg := yoone.Flags()
	n, err := yoone.Start(cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer n.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	d := dashboard{node: n, ids: map[string]int{}}
	d.run(ctx)
}

const (
	reset = "\x1b[0m"
	mint  = "\x1b[1;38;5;79m"
	quiet = "\x1b[38;5;245m"
	bold  = "\x1b[1m"
	gold  = "\x1b[38;5;215m"
)

type dashboard struct {
	node   *yoone.Node
	ids    map[string]int
	input  []rune
	notice string
	page   int
}

// Don't let a filename, error or remote name inject terminal control codes.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
}
func trim(s string, w int) string {
	if w <= 1 {
		return ""
	}
	if utf8.RuneCountInString(s) > w {
		return string([]rune(s)[:w-1]) + "…"
	}
	return s
}
func pathFrom(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[0] == s[len(s)-1] {
		s = s[1 : len(s)-1]
	} else {
		s = strings.ReplaceAll(s, "\\ ", " ")
	}
	if strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			s = filepath.Join(home, s[2:])
		}
	}
	return s
}

func (d *dashboard) command(line string) bool {
	verb, args, _ := strings.Cut(strings.TrimSpace(line), " ")
	num, path, _ := strings.Cut(strings.TrimSpace(args), " ")
	id, _ := strconv.Atoi(num)
	d.notice = ""
	switch verb {
	case "quit", "q", "exit":
		return true
	case "", "clear":
		d.page = 0
	case "more":
		d.page++
	case "id":
		d.notice = d.node.Self.ID
	case "accept", "decline", "cancel":
		if err := d.node.Control(id, verb); err != nil {
			d.notice = err.Error()
		}
	case "send":
		if strings.TrimSpace(path) == "" {
			d.notice = "Usage: send DEVICE_NUMBER FILE_PATH"
			break
		}
		peers, _ := d.node.Snapshot()
		d.notice = "Device unavailable. Check the nearby list."
		for _, p := range peers {
			if id > 0 && d.ids[p.ID] == id {
				d.notice = ""
				if err := d.node.Send(p, pathFrom(path)); err != nil {
					d.notice = err.Error()
				}
				d.page = 0
				break
			}
		}
	default:
		d.notice = "Commands: send, accept, decline, cancel, more, id, clear, quit"
	}
	return false
}

func (d *dashboard) render(w, h int) string {
	n := d.node
	peers, jobs := n.Snapshot()
	var out strings.Builder
	line := func(style, s string) { fmt.Fprintf(&out, "%s%s%s\x1b[K\n", style, trim(clean(s), w-1), reset) }
	line(mint, "  ◈  YOONE     /     Local file transfer")
	line(bold, fmt.Sprintf("  %s    ·    %s    ·    UDP %d", n.Self.Name, n.Self.Short(), n.Self.Addr.Port()))
	line(quiet, "  Inbox   "+n.Inbox)
	if n.Warning != "" {
		line(gold, "  "+n.Warning)
	} else {
		line(quiet, "  LAN     "+strings.Join(n.Addresses, "   "))
	}
	line(mint, fmt.Sprintf("  NEARBY   %d", len(peers)))
	count := max(1, min(6, (h-12)/3))
	rows := max(1, (h-12-min(max(len(peers), 1), count))/2)
	pages := max(1, (len(jobs)+rows-1)/rows, (len(peers)+count-1)/count)
	d.page %= pages
	if len(peers) == 0 {
		line(quiet, "  Searching for devices on this network…")
	}
	for i, p := range peers {
		if _, ok := d.ids[p.ID]; !ok {
			d.ids[p.ID] = len(d.ids) + 1
		}
		if i/count != d.page%max(1, (len(peers)+count-1)/count) {
			continue
		}
		line(bold, fmt.Sprintf("  %2d   %s    %-20s   %-7s   %s", d.ids[p.ID], p.Short(), trim(p.Name, 20), p.Platform, p.Addr))
	}
	line(mint, fmt.Sprintf("  TRANSFERS    ·    Page %d/%d", d.page+1, pages))
	if len(jobs) == 0 {
		line(quiet, "  No files yet. Compare the device codes before sending or accepting.")
	}
	for i, j := range jobs {
		if i/rows != d.page%max(1, (len(jobs)+rows-1)/rows) {
			continue
		}
		dir, style := "↑", bold
		if j.Incoming {
			dir = "↓"
		}
		if j.Pending || j.Problem != "" {
			style = gold
		}
		line(style, fmt.Sprintf("  #%d  %s  %s  ·  %s  ·  %s  ·  %s", j.Number, dir, j.Peer.Short(), trim(j.Peer.Name, 15), yoone.Size(j.Size), j.Name))
		status := j.Phase
		if j.Problem != "" {
			status += "  " + j.Problem
		}
		if j.Pending {
			status = fmt.Sprintf("accept %d   /   decline %d     ·     %s", j.Number, j.Number, j.Peer.Addr)
		} else if !j.Done && j.Size > 0 {
			fill := int(float64(j.Bytes) * 16 / float64(j.Size))
			status += fmt.Sprintf("   %s%s  %s", strings.Repeat("━", fill), strings.Repeat("─", 16-fill), yoone.Size(j.Bytes))
		}
		line(style, "      "+status)
	}
	line(quiet, "  send <device> <path>    accept / decline / cancel <transfer>    more    id    q")
	if d.notice != "" {
		line(gold, "  "+d.notice)
	} else {
		line(quiet, "  Tip   Type send 1 then drag a file into this terminal.")
	}
	input := d.input
	if len(input) > w-6 {
		input = input[len(input)-(w-6):]
	}
	fmt.Fprintf(&out, "%s  › %s%s\x1b[K", mint, reset, string(input))
	return out.String()
}

func (d *dashboard) run(ctx context.Context) {
	fd := int(os.Stdin.Fd())
	term, err := unix.IoctlGetTermios(fd, getTerm)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Open Yoone in an interactive terminal.")
		return
	}
	mode := *term
	mode.Lflag &^= unix.ICANON | unix.ECHO
	mode.Cc[unix.VMIN] = 1
	mode.Cc[unix.VTIME] = 0
	if err = unix.IoctlSetTermios(fd, setTerm, &mode); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer unix.IoctlSetTermios(fd, setTerm, term)
	fmt.Print("\x1b[?1049h\x1b[?7l")
	defer fmt.Print("\x1b[0m\x1b[?7h\x1b[?1049l")
	keys := make(chan rune, 128)
	go func() {
		defer close(keys)
		in := bufio.NewReader(os.Stdin)
		for {
			r, _, err := in.ReadRune()
			if err != nil {
				return
			}
			select {
			case keys <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(180 * time.Millisecond)
	defer tick.Stop()
	var last string
	escape := false
	for {
		width, height := 80, 24
		if size, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err == nil {
			width, height = max(12, int(size.Col)), int(size.Row)
		}
		screen := d.render(width, height)
		if screen != last {
			fmt.Print("\x1b[H" + screen + "\x1b[J")
			last = screen
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case r, ok := <-keys:
			if !ok || r == 4 {
				return
			}
			if escape && r != '\n' && r != '\r' {
				if r >= 0x40 && r <= 0x7e && r != '[' {
					escape = false
				}
				continue
			}
			switch r {
			case 27:
				escape = true
			case '\n', '\r':
				escape = false
				if d.command(string(d.input)) {
					return
				}
				d.input = nil
			case 127, 8:
				if len(d.input) > 0 {
					d.input = d.input[:len(d.input)-1]
				}
			case 21:
				d.input = nil
			default:
				if unicode.IsPrint(r) && len(d.input) < 8192 {
					d.input = append(d.input, r)
				}
			}
		}
	}
}
