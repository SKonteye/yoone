package main

import "testing"

func TestWindowsPaths(t *testing.T) {
	for _, path := range []string{`C:\My Files\étude.txt`, `\\server\share\a file.txt`, `C:\ leading space\file.txt`} {
		for _, input := range []string{path, `"` + path + `"`, "'" + path + "'"} {
			if got := pathFrom(input); got != path {
				t.Errorf("pathFrom(%q) = %q, want %q", input, got, path)
			}
		}
	}
}
