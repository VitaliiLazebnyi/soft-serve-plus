package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

// diffPatch and diffStat return the two texts callers take from a Diff.
func diffPatch(d *Diff) string { return d.Patch }
func diffStat(d *Diff) string  { return d.Stat }

// diffRepo is a work tree for building commits in diff tests.
type diffRepo struct {
	t   *testing.T
	dir string
	// limits, when set, replaces the diff limits of the repositories open
	// returns.
	limits *DiffLimits
}

func newDiffRepo(t *testing.T) *diffRepo {
	t.Helper()
	r := &diffRepo{t: t, dir: filepath.Join(t.TempDir(), "repo")}
	r.git("", "init", "-q", "-b", "main", r.dir)
	return r
}

// git runs git in the work tree with a fixed identity, no line ending
// conversion and no user or system config.
func (r *diffRepo) git(stdin string, args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", append([]string{
		"-c", "user.email=test@example.com", "-c", "user.name=Test",
		"-c", "core.autocrlf=false", "-c", "core.protectNTFS=false",
	}, args...)...)
	if _, err := os.Stat(r.dir); err == nil {
		cmd.Dir = r.dir
	}
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// put stages content at path straight into the index, so names that are not
// valid on every file system (tabs, quotes, backslashes) work too.
func (r *diffRepo) put(path, content string) {
	r.t.Helper()
	blob := r.git(content, "hash-object", "-w", "--stdin")
	r.git("", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+path)
}

// rm removes path from the index.
func (r *diffRepo) rm(path string) {
	r.t.Helper()
	r.git("", "update-index", "--force-remove", "--", path)
}

// commit commits the index and returns the commit.
func (r *diffRepo) commit(msg string) *Commit {
	r.t.Helper()
	r.git("", "commit", "-q", "--allow-empty", "-m", msg)
	return r.head()
}

func (r *diffRepo) open() *Repository {
	r.t.Helper()
	repo, err := Open(r.t.Context(), r.dir)
	if err != nil {
		r.t.Fatal(err)
	}
	if r.limits != nil {
		repo.diffLimits = *r.limits
	}
	return repo
}

func (r *diffRepo) head() *Commit {
	r.t.Helper()
	c, err := r.open().CatFileCommit("HEAD")
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

func (r *diffRepo) diff(c *Commit) *Diff {
	r.t.Helper()
	d, err := r.open().Diff(c)
	if err != nil {
		r.t.Fatalf("Diff: %v", err)
	}
	return d
}

func wantContains(t *testing.T, what, s string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, s)
		}
	}
}

func wantLacks(t *testing.T, what, s string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(s, n) {
			t.Errorf("%s has %q:\n%s", what, n, s)
		}
	}
}

// A root commit's diff shows every file as new.
func TestDiffPinRootCommit(t *testing.T) {
	r := newDiffRepo(t)
	r.put("a.txt", "one\n")
	d := r.diff(r.commit("root"))
	wantContains(t, "patch", diffPatch(d),
		"diff --git a/a.txt b/a.txt\nnew file mode 100644\n",
		"--- /dev/null\n+++ b/a.txt\n",
		"\n+one\n")
	wantContains(t, "stat", diffStat(d), "a.txt", "1 file changed, 1 insertion(+)")
}

// A merge commit's diff is against its first parent: it shows what the merge
// brought in from the other branch, not the first parent's own changes.
func TestDiffPinMergeFirstParent(t *testing.T) {
	r := newDiffRepo(t)
	r.put("base.txt", "base\n")
	r.commit("base")
	r.git("", "checkout", "-q", "-b", "feature")
	r.put("feature.txt", "from-feature\n")
	r.commit("feature")
	r.git("", "checkout", "-q", "main")
	r.put("main.txt", "from-main\n")
	r.commit("main")
	r.git("", "merge", "-q", "--no-ff", "-m", "merge", "feature")
	d := r.diff(r.head())
	wantContains(t, "patch", diffPatch(d), "diff --git a/feature.txt b/feature.txt", "+from-feature")
	wantLacks(t, "patch", diffPatch(d), "main.txt", "from-main")
}

// A binary file is named in the patch with git's "Binary files" line, not
// its contents.
func TestDiffPinBinary(t *testing.T) {
	r := newDiffRepo(t)
	r.put("data.bin", "bin\x00ary\x01")
	r.commit("one")
	r.put("data.bin", "bin\x00ary\x02")
	d := r.diff(r.commit("two"))
	wantContains(t, "patch", diffPatch(d),
		"diff --git a/data.bin b/data.bin\n",
		"Binary files a/data.bin and b/data.bin differ\n")
	wantLacks(t, "patch", diffPatch(d), "\x00", "ary\x02")
	wantContains(t, "stat", diffStat(d), "data.bin", "1 file changed")
}

// A rename between plain names shows as a rename.
func TestDiffPinPlainRename(t *testing.T) {
	r := newDiffRepo(t)
	body := strings.Repeat("same line\n", 20)
	r.put("old.txt", body)
	r.commit("one")
	r.rm("old.txt")
	r.put("new.txt", body+"one more\n")
	d := r.diff(r.commit("rename"))
	wantContains(t, "patch", diffPatch(d),
		"diff --git a/old.txt b/new.txt\n", "rename from old.txt\n", "rename to new.txt\n", "+one more\n")
}

// A stash's diff is its work tree change against the commit it was made on.
func TestDiffPinStash(t *testing.T) {
	r := newDiffRepo(t)
	r.git("", "commit", "-q", "--allow-empty", "-m", "root")
	if err := os.WriteFile(filepath.Join(r.dir, "f.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.git("", "add", "f.txt")
	r.commit("one")
	if err := os.WriteFile(filepath.Join(r.dir, "f.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.git("", "stash", "-q")
	d, err := r.open().StashDiff(0)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, "patch", diffPatch(d), "diff --git a/f.txt b/f.txt\n", "\n one\n+two\n")
	wantContains(t, "stat", diffStat(d), "f.txt", "1 file changed, 1 insertion(+)")
}

// quotedNames are file names git C-quotes in a diff header by default: a
// non-ASCII character, a tab, a double quote and a backslash. Git refuses the
// last three as paths on Windows.
func quotedNames() []string {
	names := []string{"café.txt"}
	if runtime.GOOS != "windows" {
		names = append(names, "tab\there.txt", `quo"te.txt`, `back\slash.txt`)
	}
	return names
}

// Renaming a file to or from a name git quotes made the diff parser
// slice with -1 in a goroutine without a recover, which ended the process.
// The diff must come back, showing both names.
func TestDiffRenameQuotedName(t *testing.T) {
	body := strings.Repeat("same line\n", 20)
	for _, name := range quotedNames() {
		for _, dir := range []struct{ from, to string }{{"plain.txt", name}, {name, "plain.txt"}} {
			t.Run(fmt.Sprintf("%q to %q", dir.from, dir.to), func(t *testing.T) {
				r := newDiffRepo(t)
				r.put(dir.from, body)
				r.commit("one")
				r.rm(dir.from)
				r.put(dir.to, body+"changed\n")
				d := r.diff(r.commit("rename"))
				patch := diffPatch(d)
				wantContains(t, "patch", patch, "rename from ", "rename to ", "+changed\n")
				for _, n := range []string{dir.from, dir.to} {
					// Names git still quotes keep their escapes; the plain
					// part is there either way.
					wantContains(t, "patch", patch, strings.SplitN(n, ".", 2)[0][:3])
				}
			})
		}
	}
}

// The patch is git's own text, so it applies and gives back a file
// without a trailing newline.
func TestDiffPatchAppliesNoNewline(t *testing.T) {
	r := newDiffRepo(t)
	r.put("a.txt", "one\ntwo")
	r.put("b.txt", "keep\n")
	root := r.commit("root")
	r.put("a.txt", "one\nTWO")
	r.put("b.txt", "keep\nno newline")
	head := r.commit("change")
	d, err := r.open().Patch(head)
	if err != nil {
		t.Fatal(err)
	}
	patch := d.Patch
	if got := strings.Count(patch, "\\ No newline at end of file\n"); got != 3 {
		t.Errorf("patch has %d no-newline markers, want 3:\n%s", got, patch)
	}

	r.git("", "checkout", "-q", root.ID.String())
	r.git(patch, "apply", "--index", "-")
	if diff := r.git("", "diff", "--cached", head.ID.String()); diff != "" {
		t.Errorf("applied patch differs from the commit:\n%s", diff)
	}
}

// A commit's diff has a total size cap, not only caps per
// file and per line. 20 files of 1000 lines of 999 bytes (one blob, a few
// KiB in the repository) give a patch of about 19 MiB.
func TestDiffTotalCap(t *testing.T) {
	wantMax := DiffMaxBytes
	r := newDiffRepo(t)
	r.git("", "commit", "-q", "--allow-empty", "-m", "root")
	var b strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&b, "%04d%s\n", i, strings.Repeat("x", 994))
	}
	blob := r.git(b.String(), "hash-object", "-w", "--stdin")
	for i := range 20 {
		r.git("", "update-index", "--add", "--cacheinfo", fmt.Sprintf("100644,%s,f%02d.txt", blob, i))
	}
	d := r.diff(r.commit("big"))
	patch := diffPatch(d)
	if len(patch) > wantMax+1024 {
		t.Errorf("patch is %d bytes, want at most about %d", len(patch), wantMax)
	}
	if !strings.HasSuffix(patch, "[diff truncated]\n") {
		t.Errorf("cut patch does not end with the truncation marker: %q", patch[max(0, len(patch)-200):])
	}
	if !d.Truncated {
		t.Error("Truncated = false for a cut diff")
	}
	// The patch is cut at a line, before the marker.
	if body := strings.TrimSuffix(patch, DiffTruncated); !strings.HasSuffix(body, "\n") {
		t.Errorf("patch cut inside a line: %q", body[max(0, len(body)-80):])
	}
}

// withMaxBytes returns r with its repositories' total diff cap lowered to n,
// the other limits left at their defaults.
func (r *diffRepo) withMaxBytes(n int) *diffRepo {
	l := DefaultDiffLimits()
	l.Bytes = n
	r.limits = &l
	return r
}

// capsRepo returns a commit changing four files: a.txt with 2 lines,
// b.txt with 50 lines, c.txt with one 200-byte line and d.txt with 2
// lines.
func capsRepo(t *testing.T) (*diffRepo, *Commit) {
	t.Helper()
	r := newDiffRepo(t)
	r.git("", "commit", "-q", "--allow-empty", "-m", "root")
	var many strings.Builder
	for i := range 50 {
		fmt.Fprintf(&many, "line %d\n", i)
	}
	r.put("a.txt", "a1\na2\n")
	r.put("b.txt", many.String())
	r.put("c.txt", strings.Repeat("y", 200)+"\n")
	r.put("d.txt", "d1\nd2\n")
	return r, r.commit("four files")
}

// Each cap cuts the diff where it says, marks it truncated, and leaves what
// is under the caps as git printed it.
func TestDiffCaps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits DiffLimits
		want   []string
		lacks  []string
		cut    bool
	}{
		{
			name:   "under every cap",
			limits: DiffLimits{Files: 10, FileLines: 100, LineBytes: 1000, Bytes: 1 << 20},
			want:   []string{"+a1\n", "+line 49\n", "+" + strings.Repeat("y", 200) + "\n", "+d2\n"},
		},
		{
			name:   "files",
			limits: DiffLimits{Files: 2},
			want:   []string{"diff --git a/a.txt", "diff --git a/b.txt", "+line 49\n"},
			lacks:  []string{"c.txt b/c.txt", "d.txt b/d.txt"},
			cut:    true,
		},
		{
			name:   "file lines",
			limits: DiffLimits{FileLines: 10},
			want:   []string{"+line 3\n" + diffFileTruncated + "diff --git a/c.txt", "+d2\n"},
			lacks:  []string{"+line 4\n"},
			cut:    true,
		},
		{
			name:   "line bytes",
			limits: DiffLimits{LineBytes: 100},
			want:   []string{"\n+" + strings.Repeat("y", 99) + "\n", "+d2\n"},
			lacks:  []string{strings.Repeat("y", 100)},
			cut:    true,
		},
		{
			name:   "bytes",
			limits: DiffLimits{Bytes: 600},
			want:   []string{"+a1\n"},
			lacks:  []string{"+d2\n"},
			cut:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := capsRepo(t)
			d, err := r.open().DiffLimited(c, tc.limits)
			if err != nil {
				t.Fatal(err)
			}
			wantContains(t, "patch", d.Patch, tc.want...)
			wantLacks(t, "patch", d.Patch, tc.lacks...)
			if d.Truncated != tc.cut || strings.HasSuffix(d.Patch, DiffTruncated) != tc.cut {
				t.Errorf("Truncated = %v, marker = %v; want %v:\n%s", d.Truncated, strings.HasSuffix(d.Patch, DiffTruncated), tc.cut, d.Patch)
			}
			if tc.limits.Bytes > 0 && len(d.Stat)+len(d.Patch) > tc.limits.Bytes+len(DiffTruncated) {
				t.Errorf("diff is %d bytes, over the %d byte cap", len(d.Stat)+len(d.Patch), tc.limits.Bytes)
			}
			wantContains(t, "stat", d.Stat, "a.txt", "files changed")
		})
	}
}

// The default limits apply to Diff; PatchLimits caps only the total.
func TestDiffDefaultAndPatchLimits(t *testing.T) {
	t.Parallel()
	r, c := capsRepo(t)
	r.limits = &DiffLimits{Files: 1000, FileLines: 10, LineBytes: 1000, Bytes: 1 << 20}
	if d := r.diff(c); !d.Truncated || strings.Contains(d.Patch, "+line 49\n") {
		t.Errorf("Diff ignores DiffMaxFileLines:\n%s", d.Patch)
	}
	d, err := r.open().Patch(c)
	if err != nil {
		t.Fatal(err)
	}
	if d.Truncated || !strings.Contains(d.Patch, "+line 49\n") {
		t.Errorf("Patch cut the diff by lines:\n%s", d.Patch)
	}
	// A patch has no stat to use up its size cap.
	if d.Stat != "" || !strings.HasPrefix(d.Patch, "diff --git ") {
		t.Errorf("Patch has a stat: %q", d.Stat)
	}
}

// Patch refuses, without running the patch, a commit that changes a blob
// over the size cap, before or after: --binary would spend seconds and
// gigabytes encoding it only for the result to be cut.
func TestPatchRefusesLargeBlob(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("\x00binary\x01", 1000) // 8000 bytes
	r := newDiffRepo(t).withMaxBytes(2000)
	r.put("small.txt", "small\n")
	r.commit("root")
	r.put("big.bin", big)
	added := r.commit("add big")
	r.put("small.txt", "small\nchanged\n")
	small := r.commit("change small")
	r.rm("big.bin")
	removed := r.commit("remove big")

	r.put("big.bin", big)
	r.commit("add big again")
	r.rm("big.bin")
	r.put("moved.bin", big+"edited")
	renamed := r.commit("rename and edit big")
	// A submodule (gitlink) change: its commit is not in this repository
	// and must not be looked up.
	r.git("", "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",sub")
	r.commit("add submodule")
	r.git("", "update-index", "--cacheinfo", "160000,"+strings.Repeat("2", 40)+",sub")
	gitlink := r.commit("move submodule")

	repo := r.open()
	if d, err := repo.Patch(gitlink); err != nil || d.Truncated || !strings.Contains(d.Patch, "Subproject commit") {
		t.Errorf("gitlink change: %+v, %v; want the patch", d, err)
	}
	for name, c := range map[string]*Commit{"added": added, "removed": removed, "renamed": renamed} {
		d, err := repo.Patch(c)
		if err != nil {
			t.Fatal(err)
		}
		if !d.Truncated || d.Patch != "" {
			t.Errorf("%s: Truncated = %v, patch %d bytes; want refused before running", name, d.Truncated, len(d.Patch))
		}
	}
	d, err := repo.Patch(small)
	if err != nil {
		t.Fatal(err)
	}
	if d.Truncated || !strings.Contains(d.Patch, "+changed\n") {
		t.Errorf("a small change was refused: %+v", d)
	}
}

// A path that looks like a raw header must not be read as one: its "IDs"
// would reach cat-file as revisions, where ":/text" walks the whole history
// and "HEAD:big.bin" names a large blob that is not part of the change.
func TestPatchHeaderLikePath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("git refuses ':' in a path on Windows")
	}
	r := newDiffRepo(t).withMaxBytes(2000)
	r.put("big.bin", strings.Repeat("\x00binary\x01", 1000))
	r.commit("root")
	for _, path := range []string{
		":100644 100644 HEAD :/zzz M",
		":100644 100644 HEAD:big.bin HEAD:big.bin M",
	} {
		r.put(path, "small\n")
	}
	c := r.commit("header-like paths")
	d, err := r.open().Patch(c)
	if err != nil {
		t.Fatal(err)
	}
	if d.Truncated || !strings.Contains(d.Patch, "+small\n") {
		t.Errorf("Truncated = %v; want the patch:\n%s", d.Truncated, d.Patch)
	}
}

// A mass rename of short paths has a raw listing (a delete and an add per
// file) well over twice its patch; a patch that fits its cap must not be
// refused for it.
func TestPatchMassRenameFits(t *testing.T) {
	t.Parallel()
	r := newDiffRepo(t)
	for i := range 50 {
		r.put(fmt.Sprintf("a%02d", i), fmt.Sprintf("content %d\n", i))
	}
	r.commit("root")
	for i := range 50 {
		r.rm(fmt.Sprintf("a%02d", i))
		r.put(fmt.Sprintf("b%02d", i), fmt.Sprintf("content %d\n", i))
	}
	c := r.commit("rename all")
	full, err := r.open().Patch(c)
	if err != nil || full.Truncated {
		t.Fatalf("Patch = %+v, %v", full, err)
	}

	limit := len(full.Patch) + 100
	d, err := r.withMaxBytes(limit).open().Patch(c)
	if err != nil {
		t.Fatal(err)
	}
	if d.Truncated {
		t.Errorf("a %d-byte rename patch under a %d-byte cap was refused", len(full.Patch), limit)
	}
}

// rawBlobIDs reads diff-tree --raw -z by position: a header, then one path,
// or two for R and C, whatever the paths look like; it takes only full hex
// IDs and leaves out zero IDs and submodule commits.
func TestRawBlobIDs(t *testing.T) {
	id := func(c string, n int) string { return strings.Repeat(c, n) }
	zero := id("0", 40)
	for _, tc := range []struct {
		name, raw string
		want      []string
		err       bool
	}{
		{"empty", "", nil, false},
		{
			"add, then a path that looks like a header",
			":000000 100644 " + zero + " " + id("a", 40) + " A\x00:100644 100644 HEAD :/zzz M\x00",
			[]string{id("a", 40)},
			false,
		},
		{
			"delete",
			":100644 000000 " + id("a", 40) + " " + zero + " D\x00p\x00",
			[]string{id("a", 40)},
			false,
		},
		{
			"rename, two paths",
			":100644 100644 " + id("b", 40) + " " + id("c", 40) + " R100\x00old\x00:1 2 HEAD x y\x00",
			[]string{id("b", 40), id("c", 40)},
			false,
		},
		{
			"copy, two paths",
			":100644 100644 " + id("b", 40) + " " + id("c", 40) + " C075\x00from\x00to\x00",
			[]string{id("b", 40), id("c", 40)},
			false,
		},
		{
			"type change",
			":120000 100644 " + id("d", 40) + " " + id("e", 40) + " T\x00p\x00",
			[]string{id("d", 40), id("e", 40)},
			false,
		},
		{
			"mode change only",
			":100644 100755 " + id("f", 40) + " " + id("f", 40) + " M\x00p\x00",
			[]string{id("f", 40), id("f", 40)},
			false,
		},
		{
			"file replaced by a submodule",
			":100644 160000 " + id("a", 40) + " " + id("1", 40) + " T\x00sub\x00",
			[]string{id("a", 40)},
			false,
		},
		{
			"submodule moved",
			":160000 160000 " + id("1", 40) + " " + id("2", 40) + " M\x00sub\x00",
			nil, false,
		},
		{
			"SHA-256 IDs",
			":100644 100644 " + id("a", 64) + " " + id("b", 64) + " M\x00p\x00",
			[]string{id("a", 64), id("b", 64)},
			false,
		},
		{"revisions for IDs", ":100644 100644 HEAD :/zzz M\x00p\x00", nil, true},
		{"short IDs", ":100644 100644 abc def M\x00p\x00", nil, true},
		{"uppercase IDs", ":100644 100644 " + id("A", 40) + " " + id("B", 40) + " M\x00p\x00", nil, true},
		{"path where a header belongs", "p\x00", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := rawBlobIDs(tc.raw)
			if (err != nil) != tc.err {
				t.Fatalf("err = %v, want error %v", err, tc.err)
			}
			if strings.Join(ids, ",") != strings.Join(tc.want, ",") {
				t.Errorf("rawBlobIDs = %q, want %q", ids, tc.want)
			}
		})
	}
}

// A line cut by LineBytes never ends inside a UTF-8 character, however the
// output is split into writes.
func TestDiffWriterCutsWholeRunes(t *testing.T) {
	in := "diff --git a/x b/x\n+" + strings.Repeat("é", 20) + "\n+" + strings.Repeat("日", 20) + "\n+ok\n"
	for lim := 11; lim <= 16; lim++ {
		for chunk := 1; chunk <= 7; chunk++ {
			w := &diffWriter{limits: DiffLimits{LineBytes: lim}, statEnd: -1}
			for s := in; len(s) > 0; {
				n := min(chunk, len(s))
				if _, err := w.Write([]byte(s[:n])); err != nil {
					t.Fatal(err)
				}
				s = s[n:]
			}
			d := w.diff()
			for _, l := range strings.Split(strings.TrimSuffix(d.Patch, DiffTruncated), "\n") {
				if !utf8.ValidString(l) || len(l) > max(lim, len(diffHeader)) {
					t.Fatalf("lim %d chunk %d: line %q is cut inside a character or too long", lim, chunk, l)
				}
			}
			if !strings.Contains(d.Patch, "\n+ok\n") || !d.Truncated {
				t.Fatalf("lim %d chunk %d: patch = %q", lim, chunk, d.Patch)
			}
		}
	}
}

// Patch carries binary changes, so they apply too.
func TestPatchAppliesBinary(t *testing.T) {
	r := newDiffRepo(t)
	r.put("data.bin", "bin\x00ary\x01")
	root := r.commit("one")
	r.put("data.bin", "bin\x00ary\x02 changed")
	r.put("new.bin", "\x00\x01\x02")
	head := r.commit("two")
	d, err := r.open().Patch(head)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, "patch", d.Patch, "GIT binary patch")
	r.git("", "read-tree", root.ID.String())
	r.git(d.Patch, "apply", "--cached", "-")
	if diff := r.git("", "diff", "--cached", head.ID.String()); diff != "" {
		t.Errorf("applied patch differs from the commit:\n%s", diff)
	}
}

// The writer gives the same result however git's output is split into
// writes, and keeps no more than the line cap of an unfinished line.
func TestDiffWriterChunks(t *testing.T) {
	in := " a | 2 +-\n 1 file changed\n\n" +
		"diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-" + strings.Repeat("o", 50) + "\n+new\n" +
		"diff --git a/b b/b\n--- a/b\n+++ b/b\n@@ -1,3 +1,3 @@\n+1\n+2\n+3\n+4\n" +
		"diff --git a/c b/c\n+last"
	limits := DiffLimits{FileLines: 6, LineBytes: 20}
	var want *Diff
	for chunk := 1; chunk <= len(in); chunk++ {
		w := &diffWriter{limits: limits, statEnd: -1}
		for s := in; len(s) > 0; {
			n := min(chunk, len(s))
			if got, err := w.Write([]byte(s[:n])); err != nil || got != n {
				t.Fatalf("chunk %d: Write = %d, %v", chunk, got, err)
			}
			if len(w.line) > max(limits.LineBytes, len(diffHeader))+1 {
				t.Fatalf("chunk %d: holds %d bytes of a line", chunk, len(w.line))
			}
			s = s[n:]
		}
		w.flushLine()
		got := w.diff()
		if want == nil {
			want = got
			continue
		}
		if *got != *want {
			t.Fatalf("chunk %d: got %+v, want %+v", chunk, got, want)
		}
	}
	if want.Stat != " a | 2 +-\n 1 file changed\n" {
		t.Errorf("Stat = %q", want.Stat)
	}
	wantPatch := "diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-" + strings.Repeat("o", 19) + "\n+new\n" +
		"diff --git a/b b/b\n--- a/b\n+++ b/b\n@@ -1,3 +1,3 @@\n+1\n+2\n" + diffFileTruncated +
		"diff --git a/c b/c\n+last\n" + DiffTruncated
	if want.Patch != wantPatch || !want.Truncated {
		t.Errorf("Patch = %q, Truncated = %v\nwant %q", want.Patch, want.Truncated, wantPatch)
	}
}

// A huge line or a huge file costs memory by the caps, not by its size.
//
// The file is twice DiffMaxBytes, and a quarter of it is still far over
// what the caps keep. Removing the line bytes cap, the file lines cap or
// Patch's blob-size check fails a case, and so does removing the blob-size
// check and the Patch total together, down to a file of about 2 MiB. The
// Diff total is not reached here, as the line caps keep about 16 KB of the
// file; TestDiffTotalCap and TestDiffCaps/bytes cover it. The many lines are
// 16 bytes each, well under DiffMaxLineBytes, and 512 Ki of them, hundreds
// of times DiffMaxFileLines. The test's time goes by the line: under -race
// -cover each line costs about a microsecond of atomic coverage counters,
// and 16 Mi 2-byte lines ran past git-module's one-minute command timeout
// on a loaded runner.
func TestDiffHugeMemory(t *testing.T) {
	const size = 8 << 20
	many := strings.Repeat(strings.Repeat("x", 15)+"\n", size/16)
	for _, tc := range []struct {
		name, content string
		patch         bool // Repository.Patch: no line caps, only the total
	}{
		{"one line", strings.Repeat("x", size), false},
		{"many lines", many, false},
		{"one line patch", strings.Repeat("x", size), true},
		{"many lines patch", many, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newDiffRepo(t)
			r.git("", "commit", "-q", "--allow-empty", "-m", "root")
			r.put("big.txt", tc.content)
			r.put("z.txt", "after\n")
			c := r.commit("big")
			const patchCap = 1 << 20
			if tc.patch {
				// Under the total cap the big file alone is over it.
				r.withMaxBytes(patchCap)
			}
			repo := r.open()
			var d *Diff
			var err error
			n := allocated(func() {
				if tc.patch {
					d, err = repo.Patch(c)
				} else {
					d, err = repo.Diff(c)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if n > size/4 {
				t.Errorf("allocated %d bytes for a %d byte file", n, size)
			}
			if tc.patch {
				if !d.Truncated || len(d.Patch) > patchCap+len(DiffTruncated) {
					t.Errorf("Truncated = %v, %d bytes", d.Truncated, len(d.Patch))
				}
				return
			}
			if !d.Truncated || !strings.Contains(d.Patch, "+after\n") {
				t.Errorf("Truncated = %v, the file after the big one shown = %v", d.Truncated, strings.Contains(d.Patch, "+after\n"))
			}
		})
	}
}

// TestDiffIgnoresOutputConfig checks that config which changes git's diff
// output does not reach the diff parser, whether it comes from the system
// config or from the repository's own config.
func TestDiffIgnoresOutputConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the external diff driver is a shell script")
	}
	ctx := context.Background()
	dir := t.TempDir()
	repoPath := filepath.Join(dir, "repo")
	ext := filepath.Join(dir, "ext-diff.sh")
	if err := os.WriteFile(ext, []byte("#!/bin/sh\necho GARBAGE\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A system and a global config that the diff commands must keep out.
	// GIT_CONFIG_SYSTEM and GIT_CONFIG_GLOBAL point git at them for this
	// test only, and the test binary's own GIT_CONFIG_NOSYSTEM=1 is undone,
	// so only the variables the diff commands set themselves keep the
	// configs out. Each names an attributes file that marks f.txt as not
	// diffable, which turns the patch into "Binary files differ" and which
	// the plumbing diff commands do read, unlike diff.noprefix. Forced color
	// is there too, although --no-color also covers it.
	sysAttrs := filepath.Join(dir, "sys-attributes")
	globalAttrs := filepath.Join(dir, "global-attributes")
	for _, f := range []string{sysAttrs, globalAttrs} {
		if err := os.WriteFile(f, []byte("f.txt -diff\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sysConfig := filepath.Join(dir, "system-gitconfig")
	globalConfig := filepath.Join(dir, "global-gitconfig")
	for f, attrs := range map[string]string{sysConfig: sysAttrs, globalConfig: globalAttrs} {
		cfg := "[core]\n\tattributesFile = " + attrs + "\n[color]\n\tui = always\n\tdiff = always\n"
		if err := os.WriteFile(f, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_SYSTEM", sysConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)

	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoPath
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repoPath, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := []string{"-c", "user.email=test@example.com", "-c", "user.name=Test", "commit", "-q", "-a", "-m"}
	run("init", "-q")
	write("one\n")
	run("add", ".")
	run(append(commit, "first")...)
	write("two\n")
	run(append(commit, "second")...)
	write("three\n")
	run("-c", "user.email=test@example.com", "-c", "user.name=Test", "stash", "-q")

	repo, err := Open(t.Context(), repoPath)
	if err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, d *Diff, err error, wantAdd string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(d.Patch, "diff --git a/f.txt b/f.txt\n") || strings.Count(d.Patch, "diff --git ") != 1 {
			t.Errorf("patch is not git's for f.txt alone:\n%s", d.Patch)
		}
		var added []string
		for _, l := range strings.Split(d.Patch, "\n") {
			if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
				added = append(added, l)
			}
		}
		if len(added) != 1 || added[0] != "+"+wantAdd {
			t.Errorf("added lines = %q, want [%q]", added, "+"+wantAdd)
		}
		if strings.Contains(d.Patch+d.Stat, "GARBAGE") || strings.Contains(d.Patch+d.Stat, "\x1b") {
			t.Errorf("diff config reached the output:\n%s%s", d.Stat, d.Patch)
		}
	}

	checkAll := func(t *testing.T) {
		for _, tc := range []struct{ rev, want string }{
			{"HEAD", "two"},   // git diff against the parent
			{"HEAD~1", "one"}, // git show for the root commit
		} {
			t.Run(tc.rev, func(t *testing.T) {
				c, err := repo.CatFileCommit(tc.rev)
				if err != nil {
					t.Fatal(err)
				}
				d, err := repo.Diff(c)
				check(t, d, err, tc.want)
			})
		}
		t.Run("stash", func(t *testing.T) {
			d, err := repo.StashDiff(0)
			check(t, d, err, "three")
		})
	}

	// The attributes file and color from the system and global config only.
	t.Run("system", checkAll)
	// An external diff driver and forced color from the repository's config,
	// which is always read and so is covered by the command-line flags.
	run("config", "diff.external", ext)
	run("config", "color.ui", "always")
	t.Run("repository", checkAll)
}

// TestPlainCommandIgnoresConfig checks that the git commands Patch runs to
// size the changed blobs set GIT_CONFIG_GLOBAL and GIT_CONFIG_NOSYSTEM
// themselves. Neither changes their output, so a git wrapper on PATH logs
// what the child sees, with the test binary's own values undone.
func TestPlainCommandIgnoresConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git wrapper is a shell script")
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	r := newDiffRepo(t)
	r.put("a.txt", "one\n")
	r.commit("root")
	r.put("a.txt", "two\n")
	c := r.commit("change")
	repo := r.open()

	bin := t.TempDir()
	logFile := filepath.Join(bin, "calls")
	script := "#!/bin/sh\nprintf '%s|%s|%s\\n' \"$GIT_CONFIG_GLOBAL\" \"$GIT_CONFIG_NOSYSTEM\" \"$*\" >> '" + logFile + "'\nexec '" + gitPath + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(bin, "global-gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")

	if _, err := repo.Patch(c); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	var seen int
	for line := range strings.Lines(string(b)) {
		parts := strings.SplitN(strings.TrimSuffix(line, "\n"), "|", 3)
		global, nosystem, args := parts[0], parts[1], parts[2]
		if !strings.HasPrefix(args, "diff-tree -r --raw") && !strings.HasPrefix(args, "cat-file --batch-check") {
			continue
		}
		seen++
		if global != os.DevNull || nosystem != "1" {
			t.Errorf("git %s ran with GIT_CONFIG_GLOBAL=%q GIT_CONFIG_NOSYSTEM=%q, want %q and 1", args, global, nosystem, os.DevNull)
		}
	}
	if seen != 2 {
		t.Errorf("saw %d sizing commands, want 2:\n%s", seen, b)
	}
}
