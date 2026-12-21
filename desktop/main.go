// Native desktop front end. Keep graphics dependencies separate so the
// terminal executable can also be built on a headless Linux host.
package main

import (
	"errors"
	"fmt"
	"image/color"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/lodjim/yoone/internal/yoone"
)

var (
	ink    = color.NRGBA{22, 48, 55, 255}
	teal   = color.NRGBA{0, 113, 100, 255}
	slate  = color.NRGBA{83, 104, 111, 255}
	pale   = color.NRGBA{225, 244, 237, 255}
	border = color.NRGBA{216, 227, 226, 255}
	paper  = color.NRGBA{245, 248, 248, 255}
)

type palette struct{ fyne.Theme }

func (p palette) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNamePrimary:
		return teal
	case theme.ColorNameBackground:
		return paper
	case theme.ColorNameForeground:
		return ink
	}
	return p.Theme.Color(name, theme.VariantLight)
}

func title(s string, size float32, c color.Color) *canvas.Text {
	t := canvas.NewText(s, c)
	t.TextSize = size
	t.TextStyle = fyne.TextStyle{Bold: true}
	return t
}
func label(s string) *widget.Label {
	l := widget.NewLabel(s)
	l.Wrapping = fyne.TextWrapBreak
	return l
}
func pad(n float32, o fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewCustomPaddedLayout(n, n, n, n), o)
}
func surface(c color.Color, o fyne.CanvasObject) fyne.CanvasObject {
	r := canvas.NewRectangle(c)
	r.CornerRadius = 12
	r.StrokeColor = border
	r.StrokeWidth = 1
	return container.NewStack(r, pad(12, o))
}
func action(s string, f func()) *widget.Button {
	b := widget.NewButton(s, f)
	b.Importance = widget.HighImportance
	return b
}
func spacer(h float32) fyne.CanvasObject {
	r := canvas.NewRectangle(color.Transparent)
	r.SetMinSize(fyne.NewSize(1, h))
	return r
}

type window struct {
	node            *yoone.Node
	w               fyne.Window
	people, history *fyne.Container
	target, file    *widget.Label
	send            *widget.Button
	selected, path  string
	peers           []yoone.Peer
	jobs            []yoone.Transfer
	bars            map[int]*widget.ProgressBar
}

func (u *window) choose(uri fyne.URI) {
	if uri.Scheme() != "file" {
		dialog.ShowError(errors.New("choose a local file"), u.w)
		return
	}
	path := filepath.FromSlash(uri.Path())
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("choose a single regular file")
	}
	if err != nil {
		dialog.ShowError(err, u.w)
		return
	}
	u.path = path
	u.file.SetText(info.Name() + "  ·  " + yoone.Size(info.Size()))
	u.updateSend()
}

func (u *window) open() {
	d := dialog.NewFileOpen(func(r fyne.URIReadCloser, err error) {
		if err != nil {
			dialog.ShowError(err, u.w)
			return
		}
		if r == nil {
			return
		}
		uri := r.URI()
		r.Close()
		u.choose(uri)
	}, u.w)
	d.Resize(fyne.NewSize(680, 480))
	d.Show()
}

func (u *window) updateSend() {
	u.send.Disable()
	if u.selected != "" && u.path != "" {
		u.send.Enable()
	}
}
func (u *window) submit() {
	peers, _ := u.node.Snapshot()
	for _, p := range peers {
		if p.ID != u.selected {
			continue
		}
		if err := u.node.Send(p, u.path); err != nil {
			dialog.ShowError(err, u.w)
			return
		}
		u.path = ""
		u.file.SetText("Drop a file here or choose one below.")
		u.updateSend()
		return
	}
	dialog.ShowError(errors.New("device went offline"), u.w)
}

func (u *window) drawPeers() {
	u.people.RemoveAll()
	u.target.SetText("Select a nearby device.")
	found := false
	if len(u.peers) == 0 {
		msg := "Looking for devices…\n\nOpen Yoone on a second device connected to this network."
		if u.node.Warning != "" {
			msg = u.node.Warning
		}
		u.people.Add(label(msg))
	}
	for _, p := range u.peers {
		var bg color.Color = color.White
		choose := widget.NewButton("Select", func() { u.selected = p.ID; u.drawPeers() })
		if u.selected == p.ID {
			found = true
			bg = pale
			choose.SetText("Selected")
			choose.Disable()
			u.target.SetText("To " + p.Name + "  ·  " + p.Short())
		}
		device := label(p.Name)
		device.TextStyle = fyne.TextStyle{Bold: true}
		u.people.Add(surface(bg, container.NewVBox(
			container.NewBorder(nil, nil, nil, choose, device),
			title(p.Short(), 14, teal),
			label(p.Platform+"  ·  "+p.Addr.String()),
		)))
	}
	if !found {
		u.selected = ""
	}
	u.updateSend()
}

func (u *window) drawJobs() {
	u.history.RemoveAll()
	u.bars = map[int]*widget.ProgressBar{}
	if len(u.jobs) == 0 {
		u.history.Add(label("Incoming requests and recent files will appear here."))
	}
	for _, j := range u.jobs {
		direction, icon := "To ", theme.UploadIcon()
		if j.Incoming {
			direction, icon = "From ", theme.DownloadIcon()
		}
		name := label(j.Name + "  ·  " + yoone.Size(j.Size))
		name.TextStyle = fyne.TextStyle{Bold: true}
		info := container.NewVBox(container.NewBorder(nil, nil, widget.NewIcon(icon), nil, name),
			label(direction+j.Peer.Name+"  ·  "+j.Peer.Short()))
		click := func(s string) func() {
			return func() {
				if err := u.node.Control(j.Number, s); err != nil {
					dialog.ShowError(err, u.w)
				}
				u.refresh()
			}
		}
		var bg color.Color = color.White
		var controls fyne.CanvasObject
		switch {
		case j.Pending:
			bg = pale
			controls = container.NewVBox(action("Accept", click("accept")), widget.NewButton("Decline", click("decline")))
			info.Add(label("Compare the sender’s device code before accepting."))
		case !j.Done:
			controls = widget.NewButton("Cancel", click("cancel"))
			info.Add(label(j.Phase))
			if j.Phase == "Receiving" || j.Phase == "Sending" {
				bar := widget.NewProgressBar()
				u.bars[j.Number] = bar
				info.Add(bar)
			}
		default:
			if j.Problem != "" {
				info.Add(label(j.Phase + " · " + j.Problem))
			} else {
				controls = title(j.Phase, 14, teal)
			}
		}
		u.history.Add(surface(bg, container.NewBorder(nil, nil, nil, controls, info)))
	}
}
func (u *window) refresh() {
	peers, jobs := u.node.Snapshot()
	if !slices.Equal(peers, u.peers) {
		u.peers = peers
		u.drawPeers()
	}
	rebuild := len(jobs) != len(u.jobs)
	for i, j := range jobs {
		if rebuild {
			break
		}
		j.Bytes = u.jobs[i].Bytes
		if j != u.jobs[i] {
			rebuild = true
		}
	}
	u.jobs = jobs
	if rebuild {
		u.drawJobs()
	}
	for _, j := range jobs {
		if bar := u.bars[j.Number]; bar != nil && j.Size > 0 {
			value := float64(j.Bytes) / float64(j.Size)
			if bar.Value != value {
				bar.SetValue(value)
			}
		}
	}
}

func inboxURL(path string) *url.URL {
	p := filepath.ToSlash(path)
	u := &url.URL{Scheme: "file", Path: p}
	if filepath.VolumeName(path) != "" {
		if strings.HasPrefix(p, "//") {
			// A UNC path uses the server as the URL authority.
			host, share, _ := strings.Cut(p[2:], "/")
			u.Host, u.Path = host, "/"+share
		} else {
			u.Path = "/" + p // file:///C:/...
		}
	}
	return u
}

func (u *window) content(a fyne.App) fyne.CanvasObject {
	n := u.node
	u.people = container.NewVBox()
	u.history = container.NewVBox()
	u.target = label("")
	u.file = label("Drop a file here or choose one below.")
	u.send = action("Send file", u.submit)
	u.drawPeers()
	u.drawJobs()
	u.w.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
		if len(uris) != 1 {
			dialog.ShowError(errors.New("drop one file at a time"), u.w)
			return
		}
		u.choose(uris[0])
	})
	identity := widget.NewButtonWithIcon(n.Self.Short(), theme.ContentCopyIcon(), func() {
		u.w.Clipboard().SetContent(n.Self.ID)
		dialog.ShowInformation("Full device fingerprint copied", n.Self.ID+"\n\n"+strings.Join(n.Addresses, "\n"), u.w)
	})
	header := container.NewBorder(nil, nil, container.NewHBox(title("Yoone", 30, teal), pad(6, title("LOCAL TRANSFER", 11, slate))),
		identity, container.NewHBox(layout.NewSpacer(), widget.NewLabel(n.Self.Name)))
	nearby := container.NewVBox(title("Nearby devices", 19, ink), label("Compare the code with the one on the other device."), spacer(4))
	left := container.NewBorder(nearby, nil, nil, nil, container.NewVScroll(u.people))
	picker := widget.NewButtonWithIcon("Choose file", theme.FolderOpenIcon(), u.open)
	composer := surface(color.White, container.NewVBox(title("Send a file", 19, ink), u.target,
		surface(pale, container.NewVBox(u.file, container.NewBorder(nil, nil, picker, u.send))),
	))
	top := container.NewVBox(composer, spacer(10), title("Transfers", 19, ink), spacer(2))
	right := container.NewBorder(top, nil, nil, nil, container.NewVScroll(u.history))
	split := container.NewHSplit(pad(6, left), pad(6, right))
	split.Offset = 0.35
	inbox := widget.NewButtonWithIcon("Open inbox", theme.FolderOpenIcon(), func() {
		if err := a.OpenURL(inboxURL(n.Inbox)); err != nil {
			dialog.ShowError(err, u.w)
		}
	})
	status := fmt.Sprintf("QUIC  ·  UDP %d  ·  mDNS", n.Self.Addr.Port())
	if n.Warning != "" {
		status = n.Warning
	}
	footer := container.NewVBox(widget.NewSeparator(), container.NewBorder(nil, nil, nil, inbox, label(status)))
	return pad(16, container.NewBorder(container.NewVBox(header, spacer(8)), footer, nil, nil, split))
}

func main() {
	cfg := yoone.Flags()
	a := app.NewWithID("app.yoone.transfer")
	a.Settings().SetTheme(palette{theme.LightTheme()})
	w := a.NewWindow("Yoone")
	n, err := yoone.Start(cfg)
	if err != nil {
		// Windows GUI builds have no console for startup errors.
		log.Print(err)
		w.SetContent(pad(16, container.NewVBox(
			title("Yoone couldn't start", 20, ink),
			label(err.Error()),
			action("Close", w.Close),
		)))
		w.Resize(fyne.NewSize(480, 200))
		w.ShowAndRun()
		return
	}
	defer n.Close()
	u := &window{node: n, w: w}
	w.SetContent(u.content(a))
	w.Resize(fyne.NewSize(910, 680))
	done := make(chan struct{})
	w.SetOnClosed(func() { close(done) })
	go func() {
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				fyne.Do(u.refresh)
			}
		}
	}()
	w.ShowAndRun()
}
