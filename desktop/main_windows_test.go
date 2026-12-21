package main

import "testing"

func TestWindowsInboxURL(t *testing.T) {
	for path, want := range map[string]string{
		`C:\Users\Jane Doe\Downloads\Yoone #1`: "file:///C:/Users/Jane%20Doe/Downloads/Yoone%20%231",
		`\\server\share\My inbox`:              "file://server/share/My%20inbox",
	} {
		if got := inboxURL(path).String(); got != want {
			t.Errorf("inboxURL(%q) = %q, want %q", path, got, want)
		}
	}
}
