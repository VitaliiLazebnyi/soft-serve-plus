package git

// IsObjectID reports whether s is a full-length SHA-1 (40 hex digits) or
// SHA-256 (64 hex digits) object ID in lower-case hex, as git prints it. An
// upper-case or abbreviated ID is not one, so callers that need an ID from
// git output or from a file they wrote reject it rather than guess.
func IsObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
