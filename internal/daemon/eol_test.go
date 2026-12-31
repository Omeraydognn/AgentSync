package daemon

import (
	"bytes"
	"testing"
)

func TestLineEndingConversion(t *testing.T) {
	for _, c := range []struct {
		name, in, lf string
		crlf, known  bool
	}{
		{"unix", "a\nb\n", "a\nb\n", false, true},
		{"windows", "a\r\nb\r\n", "a\nb\n", true, true},
		{"no final newline", "a\r\nb", "a\nb", true, true},
		{"one line", "a", "a", false, false},
		{"empty", "", "", false, false},
		{"mostly windows", "a\r\nb\r\nc\n", "a\nb\nc\n", true, true},
		{"mostly unix", "a\nb\nc\r\n", "a\nb\nc\n", false, true},
		{"old mac", "a\rb\r", "a\rb\r", false, false},
		{"doubled", "a\r\r\nb\r\n", "a\r\r\nb\r\n", false, true},
		{"NUL", "a\x00\r\n", "a\x00\r\n", false, true},
		{"not UTF-8", "\xff\r\n", "\xff\r\n", false, true},
	} {
		lf := toLF([]byte(c.in))
		if string(lf) != c.lf || !bytes.Equal(toLF(lf), lf) {
			t.Errorf("%s: toLF = %q", c.name, lf)
		}
		crlf, known := usesCRLF([]byte(c.in))
		if crlf != c.crlf || known != c.known {
			t.Errorf("%s: usesCRLF = %v, %v", c.name, crlf, known)
		}
		// What is written to disk must read back as the same text, or it would count as an edit.
		for _, style := range []bool{false, true} {
			if back := toLF(withEOL(lf, style)); !bytes.Equal(back, lf) {
				t.Errorf("%s: %q does not survive being written with crlf=%v", c.name, lf, style)
			}
		}
	}
}
