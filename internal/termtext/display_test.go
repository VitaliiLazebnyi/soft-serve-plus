package termtext

import "testing"

func TestFilename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in, want string
	}{
		{"file.txt", "file.txt"},
		{`a"`, `a"`},
		{`"a`, `"a`},
		{"café.txt", "café.txt"},
		{`a\b`, `a\b`},
		{"a\tb", `a\tb`},
		{"a\tb\"", `a\tb\"`},
		{"\xffa", `\xffa`},
	} {
		if got := Filename(tc.in); got != tc.want {
			t.Errorf("Filename(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Text removes bidirectional controls along with what Sanitize
// removes, and keeps joiners that emoji need.
func TestTextBidi(t *testing.T) {
	t.Parallel()
	in := "a\u202eb\x1b[31mc\u200dd\u061ce\u200ff"
	if got, want := Text(in), "abc\u200ddef"; got != want {
		t.Fatalf("Text(%q) = %q; want %q", in, got, want)
	}
	if got := Text("plain\ttext\n"); got != "plain\ttext\n" {
		t.Fatalf("plain text changed to %q", got)
	}
}

// Line keeps a field on one line: a line break in it becomes a space, and
// the bidi controls Text removes stay removed.
func TestLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, in, want string
	}{
		{"plain", "a description", "a description"},
		{"newline", "x\nOwner: forged", "x Owner: forged"},
		{"crlf", "x\r\nPrivate: true", "x Private: true"},
		{"lone cr", "x\ry", "xy"},
		{"separators", "a\u2028b\u2029c\u0085d", "a b cd"},
		{"run of breaks", "a\n\n\nb", "a   b"},
		{"trailing break", "a\n", "a "},
		{"escape and bidi", "a\x1b[31m\u202eb\nc", "ab c"},
	} {
		if got := Line(tc.in); got != tc.want {
			t.Errorf("%s: Line(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}
