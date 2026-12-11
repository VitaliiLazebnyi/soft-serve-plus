package proto

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/soft-serve/internal/termtext"
	"golang.org/x/text/unicode/norm"
)

// SanitizeRepo returns the canonical repository name; the result is a fixed point.
func SanitizeRepo(repo string) string {
	// We're using path instead of filepath here because this is not OS dependent
	// looking at you Windows
	segs := strings.Split(path.Clean("/" + termtext.Sanitize(repo))[1:], "/")
	for len(segs) > 0 {
		last := segs[len(segs)-1]
		for strings.HasSuffix(last, ".git") {
			last = strings.TrimSuffix(last, ".git")
		}
		switch last {
		case "", ".":
			segs = segs[:len(segs)-1]
		case "..":
			segs = segs[:max(len(segs)-2, 0)]
		default:
			segs[len(segs)-1] = last
			return strings.Join(segs, "/")
		}
	}
	return ""
}

// ErrInvalidUsername is matched, with errors.Is, by the error of a username
// that ValidateUsername or ValidateNewUsername refuses. Its message says
// why, and is safe to show a client.
var ErrInvalidUsername = errors.New("invalid username")

// usernameError is a reason a username is refused.
type usernameError string

func (e usernameError) Error() string { return string(e) }

func (e usernameError) Is(target error) bool { return target == ErrInvalidUsername }

// invalidUsername returns the reason, formatted, as an error that matches
// ErrInvalidUsername.
func invalidUsername(format string, args ...any) error {
	return usernameError(fmt.Sprintf(format, args...))
}

// ValidateUsername returns an error if any of the given usernames are invalid.
func ValidateUsername(username string) error {
	if username == "" {
		return invalidUsername("username cannot be empty")
	}

	// Lookups accept a name whose first byte, read as Latin-1, is a letter,
	// as older versions did, so that accounts they created stay reachable,
	// and a name whose first character is a letter, as ValidateNewUsername
	// requires.
	if first, _ := utf8.DecodeRuneInString(username); !unicode.IsLetter(first) && !unicode.IsLetter(rune(username[0])) {
		return invalidUsername("username must start with a letter")
	}

	for _, r := range username {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' {
			return invalidUsername("username can only contain letters, numbers, and hyphens")
		}
	}

	return nil
}

// ValidateNewUsername returns an error if username is not valid for a new
// account or a rename. On top of ValidateUsername, it requires the first
// character, not just its first byte, to be a letter, and it rejects letters from
// scripts that are not normally mixed, such as a Cyrillic "а" in "аdmin",
// which would make the name look like another one. It also requires the
// name to be in its NFKC form, which refuses fullwidth letters such as "ａdmin",
// and refuses Latin letters outside the ranges of the everyday Latin
// alphabets (see allowedLatin), such as the IPA "ɑ" in "ɑdmin", that look
// like an ASCII letter. It also refuses invisible characters such as the
// Hangul fillers and zero-width joiners, and digits other than 0 to 9.
// Existing accounts are looked up with ValidateUsername, so they stay reachable.
func ValidateNewUsername(username string) error {
	if err := ValidateUsername(username); err != nil {
		return err
	}
	if first, _ := utf8.DecodeRuneInString(username); !unicode.IsLetter(first) {
		return invalidUsername("username must start with a letter")
	}
	if mixedScripts(username) {
		return invalidUsername("username cannot mix letters from different scripts")
	}
	if !norm.NFKC.IsNormalString(username) {
		return invalidUsername("username must be in its NFKC normalised form")
	}
	for _, r := range username {
		switch {
		case ignorable(r):
			return invalidUsername("username cannot contain the invisible character %U", r)
		case unicode.IsDigit(r) && r > unicode.MaxASCII:
			return invalidUsername("username cannot contain the digit %q, which looks like another digit", r)
		case unicode.Is(unicode.Latin, r) && !allowedLatin(r):
			return invalidUsername("username cannot contain the letter %q, which looks like another letter", r)
		}
	}
	return nil
}

// Policy on whole-script look-alikes: a name written entirely in Cyrillic or
// Greek may be spelled like a Latin one ("аррӏе"), and no per-character rule
// can tell it from a real word in that language. Refusing them would lock
// out every Russian, Ukrainian or Greek user, so they are allowed, as in
// UTS #39's "highly restrictive" profile. What is refused is mixing scripts
// in one name, which is how a look-alike is placed next to real Latin
// letters.

// ignorable reports whether r is invisible or renders as blank: a default
// ignorable code point (which holds the Hangul fillers U+115F, U+1160,
// U+3164 and U+FFA0, and the variation selectors) or a format character such
// as a zero-width joiner. The fillers are classed as letters, so
// ValidateUsername lets them through.
func ignorable(r rune) bool {
	return unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) ||
		unicode.Is(unicode.Variation_Selector, r) ||
		unicode.Is(unicode.Cf, r)
}

// allowedLatin reports whether the Latin letter r is one a new username may
// use: the letters of Basic Latin, Latin-1 Supplement, Latin Extended-A and
// -B, which cover the European alphabets, and Latin Extended Additional,
// which holds precomposed accented letters such as Vietnamese. The IPA,
// phonetic and modifier letters, Latin Extended-C to E and the fullwidth
// forms are left out, as they hold look-alikes of the ASCII letters.
//
// Inside those ranges it still leaves out the letters that are not part of
// an everyday alphabet and pass for ASCII: the dotless i and j, which read
// as "i" and "j", kra (U+0138), which reads as "k", and the letters of
// category Lo, which hold the click letters U+01C0 to U+01C3 that read as
// "|" and "!". The dotless i is a Turkish letter, so a Turkish name with
// one must be spelled with the dotted "i" instead.
func allowedLatin(r rune) bool {
	switch r {
	case 0x0131, 0x0237, 0x0138:
		return false
	}
	if unicode.Is(unicode.Lo, r) {
		return false
	}
	return r <= 0x024F || (r >= 0x1E00 && r <= 0x1EFF)
}

// cjkScripts are the scripts that are written together, and with Latin, in
// Chinese, Japanese and Korean, as Unicode's "highly restrictive" profile
// (UTS #39) allows.
var cjkScripts = map[string]bool{
	"Han": true, "Hiragana": true, "Katakana": true, "Hangul": true, "Bopomofo": true,
}

// mixedScripts reports whether the letters of s come from more than one
// script, other than Latin and the CJK scripts written together. Letters of
// no particular script ("Common" or "Inherited") go with any.
func mixedScripts(s string) bool {
	var other string // the script other than Latin and CJK, if any
	var latinOrCJK bool
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		switch script := scriptOf(r); {
		case script == "", script == "Common", script == "Inherited":
		case script == "Latin", cjkScripts[script]:
			latinOrCJK = true
		case other == "":
			other = script
		case other != script:
			return true
		}
	}
	return other != "" && latinOrCJK
}

// scriptOf returns the name of the Unicode script r belongs to, or "" if
// none.
func scriptOf(r rune) string {
	if r < utf8.RuneSelf {
		if unicode.IsLetter(r) {
			return "Latin"
		}
		return ""
	}
	for name, table := range unicode.Scripts {
		if unicode.Is(table, r) {
			return name
		}
	}
	return ""
}

// ValidateRepo rejects names that are not canonical, whose segments end in
// ".git", which would nest one repository inside another, or that are not
// valid for a new repository (see ValidateRepoSegments).
func ValidateRepo(repo string) error {
	if err := ValidateExistingRepo(repo); err != nil {
		return err
	}
	return ValidateRepoSegments(repo)
}

// MaxRepoSegments is the most path segments a new repository name may have,
// as in "a/b/c" (three). The HTTP server resolves a go get path only within
// its first MaxRepoSegments segments, so the work of one request stays
// bounded however deep the package path is. A repository nested deeper,
// created before this limit, is found only when the import path names the
// repository itself, and a bearer token for it gets 403 on the go get paths
// of its subpackages.
const MaxRepoSegments = 32

// ErrInvalidRepo matches every error ValidateRepo, ValidateRepoSegments and
// ValidateExistingRepo return, so a caller can tell a refused name from a
// server fault. The errors keep their own messages.
var ErrInvalidRepo = errors.New("invalid repository name")

// invalidRepoError is a repository name refused by validation.
type invalidRepoError struct {
	msg string
}

func (e *invalidRepoError) Error() string { return e.msg }

// Is reports whether target is ErrInvalidRepo.
func (e *invalidRepoError) Is(target error) bool { return target == ErrInvalidRepo }

// invalidRepo returns an error matching ErrInvalidRepo with the message
// fmt.Sprintf(format, args...).
func invalidRepo(format string, args ...any) error {
	return &invalidRepoError{msg: fmt.Sprintf(format, args...)}
}

// DeletedRepoDirPrefix starts the name of the directory a deleted
// repository is renamed to, ".deleted-<repository id>-<unix nanoseconds>",
// while it is removed.
const DeletedRepoDirPrefix = ".deleted-"

// DeletedRepoDirTime reports whether name, a single path segment, has the
// form of that directory name, and when the repository was deleted. Such a
// name is not allowed in a new repository name, so a sweep of leftovers
// cannot take a repository's group directory for one.
func DeletedRepoDirTime(name string) (time.Time, bool) {
	id, ns, ok := strings.Cut(strings.TrimPrefix(name, DeletedRepoDirPrefix), "-")
	if !ok || !strings.HasPrefix(name, DeletedRepoDirPrefix) || !allDigits(id) || !allDigits(ns) {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(ns, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, n), true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ValidateRepoSegments rejects repo path segments that start with a hyphen,
// which a git command would read as an option, or consist only of periods,
// such as "...", which Windows does not keep as a directory name, or that
// look like DeletedRepoDirTime's. It also
// rejects names of more than MaxRepoSegments segments.
func ValidateRepoSegments(repo string) error {
	segments := strings.Split(repo, "/")
	if len(segments) > MaxRepoSegments {
		return invalidRepo("repo name cannot have more than %d path segments", MaxRepoSegments)
	}
	for _, segment := range segments {
		if strings.HasPrefix(segment, "-") {
			return invalidRepo("repo path segments cannot start with a hyphen")
		}
		if strings.Trim(segment, ".") == "" {
			return invalidRepo("repo path segments cannot consist only of periods")
		}
		if _, ok := DeletedRepoDirTime(segment); ok {
			return invalidRepo("repo path segments cannot look like the directory of a deleted repository")
		}
	}
	return nil
}

// ValidateExistingRepo is ValidateRepo without the rules of
// ValidateRepoSegments, which repositories created before them may break.
// It is for naming a repository that already exists, such as the one being
// renamed.
func ValidateExistingRepo(repo string) error {
	if repo == "" {
		return invalidRepo("repo cannot be empty")
	}

	for _, r := range repo {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.' && r != '/' {
			return invalidRepo("repo can only contain letters, numbers, hyphens, underscores, periods, and slashes")
		}
	}

	if SanitizeRepo(repo) != repo {
		return invalidRepo("repo name is not in its canonical form")
	}

	for _, segment := range strings.Split(repo, "/") {
		if strings.HasSuffix(strings.ToLower(segment), ".git") {
			return invalidRepo("repo path segments cannot end in .git")
		}
	}

	return nil
}
