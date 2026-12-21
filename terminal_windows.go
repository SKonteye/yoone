package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func setupTerminal() (func(), error) {
	in := windows.Handle(os.Stdin.Fd())
	out := windows.Handle(os.Stdout.Fd())
	var input, output uint32
	if err := windows.GetConsoleMode(in, &input); err != nil {
		return nil, err
	}
	if err := windows.GetConsoleMode(out, &output); err != nil {
		return nil, err
	}
	// Read one key at a time while keeping Ctrl+C as an interrupt.
	mode := input &^ (windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT)
	if err := windows.SetConsoleMode(in, mode|windows.ENABLE_PROCESSED_INPUT); err != nil {
		return nil, err
	}
	mode = output | windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if err := windows.SetConsoleMode(out, mode&^windows.DISABLE_NEWLINE_AUTO_RETURN); err != nil {
		windows.SetConsoleMode(in, input)
		return nil, err
	}
	return func() {
		windows.SetConsoleMode(out, output)
		windows.SetConsoleMode(in, input)
	}, nil
}

func terminalSize() (int, int) {
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(windows.Handle(os.Stdout.Fd()), &info); err != nil {
		return 80, 24
	}
	w := info.Window
	return int(w.Right-w.Left) + 1, int(w.Bottom-w.Top) + 1
}
