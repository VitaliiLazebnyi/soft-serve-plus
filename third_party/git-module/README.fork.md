# Fork of github.com/aymanbagabas/git-module

This is github.com/aymanbagabas/git-module at
v1.8.4-0.20250826192401-1f81c5471e53, used through a `replace` directive in
the root go.mod. It differs from upstream in SHA-256 repository support:

- `SHA1`, the object ID type, holds a 20-byte SHA-1 or a 32-byte SHA-256 hash.
  `NewIDFromString` accepts 40 or 64 hex digits, `NewID` 20 or 32 bytes.
- `EmptyIDSHA256` is the 64-zero ID.
- Tree and blame parsing read an ID of either length.
- `InitOptions.ObjectFormat` passes `--object-format` to git init.
- Diff parsing reads file modes as 31-bit octal values, which every git
  mode fits, so converting one to `EntryMode`, an int, cannot overflow even
  where int is 32 bits.

Upstream's tests are left out but for sha1_test.go: they need upstream's
test repository and network access. Doc comments use a placeholder,
<EMAIL>, in place of upstream's example author's address.
