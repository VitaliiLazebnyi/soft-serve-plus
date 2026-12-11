// Package termtext makes text safe to write to a terminal.
package termtext

import (
	"strings"
	"unicode"
)

// Sanitize returns s without ANSI escape sequences (CSI, OSC, DCS, APC, SOS
// and PM strings included) and without any other C0 or C1 control character
// except newline and tab, so that the result can be written to a terminal
// without the terminal acting on it.
//
// Invalid UTF-8 is replaced with U+FFFD first, so a stray 8-bit byte from a
// legacy-encoded file cannot act as a C1 introducer. Escape sequences are
// matched within a single line, and a string sequence (DCS, OSC, SOS, PM,
// APC) is removed only when it is terminated on that line; otherwise only its
// ESC is dropped and the rest stays visible as plain text. An unterminated
// sequence therefore never hides the content that follows it.
func Sanitize(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = stripLineEscapes(line)
	}
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.Join(lines, "\n"))
}

// stripLineEscapes removes the complete 7-bit escape sequences in line. An
// incomplete sequence loses only its ESC; the control characters left behind
// are removed by Sanitize.
func stripLineEscapes(line string) string {
	if !strings.ContainsRune(line, '\x1b') {
		return line
	}
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] != '\x1b' {
			b.WriteByte(line[i])
			i++
			continue
		}
		if n := escapeLen(line[i:]); n > 0 {
			i += n
		} else {
			i++ // drop the lone ESC, keep what follows
		}
	}
	return b.String()
}

// escapeLen returns the length of the complete escape sequence at the start of
// s (which begins with ESC), or 0 when the sequence is incomplete.
func escapeLen(s string) int {
	if len(s) < 2 {
		return 0
	}
	switch s[1] {
	case '[': // CSI: parameters and intermediates, then a final byte.
		for j := 2; j < len(s); j++ {
			switch c := s[j]; {
			case c >= 0x20 && c <= 0x3f:
			case c >= 0x40 && c <= 0x7e:
				return j + 1
			default:
				return 0
			}
		}
		return 0
	case 'P', ']', 'X', '^', '_': // DCS, OSC, SOS, PM, APC: up to ST or BEL.
		for j := 2; j < len(s); j++ {
			switch s[j] {
			case '\a':
				return j + 1
			case '\x1b':
				if j+1 < len(s) && s[j+1] == '\\' {
					return j + 2
				}
			}
		}
		return 0
	default: // ESC, intermediates, then a final byte (e.g. ESC ( B, ESC 7).
		for j := 1; j < len(s); j++ {
			switch c := s[j]; {
			case c >= 0x20 && c <= 0x2f:
			case c >= 0x30 && c <= 0x7e:
				return j + 1
			default:
				return 0
			}
		}
		return 0
	}
}

// KeepStyles returns s, the output of a renderer, with every escape sequence
// and control character removed except newline, tab and the SGR sequences
// that only set colours and text attributes.
//
// Sanitize cannot protect that output: glamour decodes HTML numeric entities
// such as &#27; into real ESC and BEL characters after the input was
// sanitised, so a document can make it write any sequence. Hyperlinks (OSC 8)
// are dropped with the rest; the link text stays. An SGR sequence that
// conceals text (parameter 8) is dropped as well, as it could hide what the
// rest of the line says.
func KeepStyles(s string) string {
	s = strings.ToValidUTF8(s, "�")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = keepLineStyles(line)
	}
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && r != '\x1b' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.Join(lines, "\n"))
}

// keepLineStyles drops the escape sequences in line other than the SGR
// sequences that are safe. It leaves the ESC of a kept sequence in place for
// KeepStyles, which removes every other ESC left in the line.
func keepLineStyles(line string) string {
	if !strings.ContainsRune(line, '\x1b') {
		return line
	}
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] != '\x1b' {
			b.WriteByte(line[i])
			i++
			continue
		}
		n := escapeLen(line[i:])
		if n == 0 {
			i++ // drop the lone ESC, keep what follows
			continue
		}
		if safeSGR(line[i : i+n]) {
			b.WriteString(line[i : i+n])
		}
		i += n
	}
	return b.String()
}

// safeSGR reports whether seq is an SGR sequence (ESC [ parameters m) whose
// parameters are digits, ';' and ':' only and do not conceal text.
func safeSGR(seq string) bool {
	if len(seq) < 3 || seq[1] != '[' || seq[len(seq)-1] != 'm' {
		return false
	}
	params := seq[2 : len(seq)-1]
	for i := 0; i < len(params); i++ {
		if c := params[i]; (c < '0' || c > '9') && c != ';' && c != ':' {
			return false
		}
	}
	// Walk the parameters; the colour parameters 38 and 48 take arguments
	// that may be 8 without meaning conceal.
	fields := strings.FieldsFunc(params, func(r rune) bool { return r == ';' || r == ':' })
	for i := 0; i < len(fields); i++ {
		switch strings.TrimLeft(fields[i], "0") {
		case "8":
			return false
		case "38", "48", "58":
			if i+1 < len(fields) {
				switch strings.TrimLeft(fields[i+1], "0") {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		}
	}
	return true
}
