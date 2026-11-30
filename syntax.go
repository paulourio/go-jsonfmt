package jsonfmt

// Lexical facts of JSON: the nesting limit and digits, shared by the fast
// path (tape.go) and the reference validator (validate.go), and predicates
// only the validator needs. Everything else in validate.go is an
// independent reimplementation of the grammar on purpose: it is the
// reference that ErrInternal and FuzzSyntaxError check the fast path
// against, so do not merge the two.

// maxNesting bounds container depth, matching encoding/json.
const maxNesting = 10000

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func isHex(c byte) bool {
	return isDigit(c) || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
