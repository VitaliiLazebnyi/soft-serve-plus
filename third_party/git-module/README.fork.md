# Fork of github.com/aymanbagabas/git-module

This is github.com/aymanbagabas/git-module at
v1.8.4-0.20250826192401-1f81c5471e53, used through a `replace` directive in
the root go.mod. It differs from upstream in SHA-256 repository support:

- `SHA1`, the object ID type, holds a 20-byte SHA-1 or a 32-byte SHA-256 hash.
  `NewIDFromString` accepts 40 or 64 hex digits, `NewID` 20 or 32 bytes.
  Both wrap `ErrIDLength` for any other length, so callers match it with
  `errors.Is` rather than the message text.
- `EmptyIDSHA256` is the 64-zero ID.
- `MustID` and `MustIDFromString` panic on a value that is not a valid ID
  instead of zero-padding it into a SHA-1 ID, so a truncated SHA-256 cannot
  pass as a plausible one. The fork's own `LsTree`, `CatFileCommit`,
  `CatFileBlob`, `BlobByIndex` and batch commit reads use the validating
  constructors and return the error. Use `Must*` only with a known-good
  literal.
- Tree and blame parsing read an ID of either length.
- `InitOptions.ObjectFormat` passes `--object-format` to git init.
- Diff parsing reads file modes as 31-bit octal values, which every git
  mode fits, so converting one to `EntryMode`, an int, cannot overflow even
  where int is 32 bits.
- `RevParse` runs `git rev-parse --verify --end-of-options` with the
  revision, so a revision that starts with `-` is never read as an option to
  git and an unknown one fails with `ErrRevisionNotExist`. Upstream passes
  the revision bare, so `--git-dir` would print git's answer for that option.
- A command stopped by its context's cancellation returns that context's
  error, so `errors.Is(err, context.Canceled)` matches; only a deadline
  returns `ErrExecTimeout`. A process that finished successfully as the
  context ended keeps its result.
- `Command.AddOptions` leaves the context and timeout alone when the options
  carry none, so a zero `CommandOptions` no longer clears an earlier one.
- `CatFileCommit` passes the caller's context and environment to its
  `rev-parse`, not only the timeout.
- `CatFileCommit` resolves the revision with `^{commit}`, so for an annotated
  tag the returned commit has the commit's ID, not the tag object's.
- `CatFileCommit` reads at most `MaxCommitObjectSize` bytes (1 MiB by
  default, a variable) of the commit object and cuts what it read to whole
  header lines, so a huge commit message cannot exhaust memory.
- `CatFileCommits` returns the commits for many IDs with one
  `git cat-file --batch` process, where `CatFileCommit` runs two for each. A
  commit that cannot be parsed, even by a panic in the parser
  (`ErrCommitParsePanic`), reports its error in its own position of the
  second result.

Upstream's tests are left out but for sha1_test.go: they need upstream's
test repository and network access. Doc comments use a placeholder,
<EMAIL>, in place of upstream's example author's address.

The fork also leaves out upstream's `.github/` directory and `.golangci.yml`.
Upstream's workflows run only on its own repository and its lint settings
are not used by this build, so they would suggest checks that never run.

The fork is its own Go module, so the root repository's `go vet ./...`,
`go test -race ./...` and golangci-lint do not reach it. The build workflow
runs `go vet`, `go test` and `go test -race` inside this directory instead
(the race detector not on Windows). golangci-lint is not run on it: the root
`.golangci.yml` reports findings in upstream's code, such as deprecated
`ioutil` calls, that the fork keeps to stay close to upstream.
