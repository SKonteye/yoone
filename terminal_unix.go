//go:build darwin || linux

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func setupTerminal() (func(), error) {
	fd := int(os.Stdin.Fd())
	term, err := unix.IoctlGetTermios(fd, getTerm)
	if err != nil {
		return nil, err
	}
	mode := *term
	mode.Lflag &^= unix.ICANON | unix.ECHO
	mode.Cc[unix.VMIN] = 1
	mode.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, setTerm, &mode); err != nil {
		return nil, err
	}
	return func() { unix.IoctlSetTermios(fd, setTerm, term) }, nil
}

func terminalSize() (int, int) {
	size, err := unix.IoctlGetWinsize(int(os.Stdin.Fd()), unix.TIOCGWINSZ)
	if err != nil {
		return 80, 24
	}
	return int(size.Col), int(size.Row)
}
