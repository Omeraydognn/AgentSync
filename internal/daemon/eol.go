package daemon

import (
	"bytes"
	"unicode/utf8"
)

// Git for Windows checks text files out with CRLF line endings, so teammates can have the same
// file with different bytes. Everything that is compared, merged, sent or remembered therefore
// uses LF. On disk each file keeps the line endings it has.

// toLF returns text with LF line endings, and anything else unchanged. Text with "\r\r\n" is
// left alone, because converting it back would not restore it. toLF(toLF(x)) equals toLF(x).
func toLF(data []byte) []byte {
	if !bytes.Contains(data, []byte("\r\n")) || bytes.Contains(data, []byte("\r\r\n")) ||
		bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return data
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

// usesCRLF reports whether most lines of a text end with CRLF. known is false if the content
// does not tell: it has no line ending, or toLF does not convert it.
func usesCRLF(data []byte) (crlf, known bool) {
	lines := bytes.Count(data, []byte("\n"))
	if lines == 0 || len(toLF(data)) == len(data) {
		return false, lines > 0
	}
	return 2*bytes.Count(data, []byte("\r\n")) > lines, true
}

// withEOL returns text that has LF line endings the way it is written to disk.
func withEOL(data []byte, crlf bool) []byte {
	if !crlf || bytes.Contains(data, []byte("\r\n")) || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return data
	}
	return bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))
}
