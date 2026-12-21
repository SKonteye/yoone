package yoone

import "testing"

func TestWindowsFileNames(t *testing.T) {
	for _, name := range []string{"CON", "nul.txt", "CoM1.log", "LPT2 .pdf", "file.", "a:b", "a?b", "a*b", "a|b", "a<b", "a>b", `a"b`, ".Yoone-test.part"} {
		if safeName(name) {
			t.Errorf("accepted invalid Windows filename %q", name)
		}
	}
	for _, name := range []string{"COM10.txt", "étude 2.dat", ".gitignore", "auxiliary.pdf"} {
		if !safeName(name) {
			t.Errorf("rejected valid Windows filename %q", name)
		}
	}
}
