package jsonfmt

import (
	"fmt"
	"unicode/utf8"
)

// syntaxError re-validates src a byte at a time and describes its first
// error, or returns nil if src is valid. The fast path calls it only after
// detecting that the input is invalid, so it favors precise messages over
// speed. It shares only the lexical predicates in syntax.go with the fast
// path, so that it stays an independent reference (see ErrInternal).
func syntaxError(src []byte) *SyntaxError {
	v := validator{src: src}
	v.skipSpace()
	if err := v.value(); err != nil {
		return err
	}
	v.skipSpace()
	if v.pos < len(v.src) {
		return v.errorf("unexpected %s after top-level value", v.describe())
	}
	return nil
}

type validator struct {
	src   []byte
	pos   int
	depth int
}

func (v *validator) value() *SyntaxError {
	switch c := v.peek(); {
	case c == '{':
		return v.container('}')
	case c == '[':
		return v.container(']')
	case c == '"':
		return v.str()
	case c == '-' || isDigit(c):
		return v.number()
	default:
		return v.literal()
	}
}

// container validates an object or array; v.pos is at its opening bracket.
func (v *validator) container(closer byte) *SyntaxError {
	if v.depth++; v.depth > maxNesting {
		return v.errorf("exceeded max nesting depth of %d", maxNesting)
	}
	defer func() { v.depth-- }()

	v.pos++
	v.skipSpace()
	if v.peek() == closer {
		v.pos++
		return nil
	}
	for {
		if err := v.member(closer == '}'); err != nil {
			return err
		}
		v.skipSpace()
		switch v.peek() {
		case ',':
			v.pos++
			v.skipSpace()
		case closer:
			v.pos++
			return nil
		default:
			return v.errorf("expected ',' or '%c', found %s", closer, v.describe())
		}
	}
}

// member validates one array element or one object "key": value pair.
func (v *validator) member(object bool) *SyntaxError {
	if object {
		if v.peek() != '"' {
			return v.errorf("expected string object key, found %s", v.describe())
		}
		if err := v.str(); err != nil {
			return err
		}
		v.skipSpace()
		if v.peek() != ':' {
			return v.errorf("expected ':' after object key, found %s", v.describe())
		}
		v.pos++
		v.skipSpace()
	}
	return v.value()
}

func (v *validator) str() *SyntaxError {
	v.pos++ // opening quote
	for v.pos < len(v.src) {
		switch c := v.src[v.pos]; {
		case c == '"':
			v.pos++
			return nil
		case c == '\\':
			if err := v.escape(); err != nil {
				return err
			}
		case c < 0x20:
			return v.errorf("invalid control character %q in string", c)
		default:
			v.pos++
		}
	}
	return v.errorf("unterminated string")
}

func (v *validator) escape() *SyntaxError {
	v.pos++ // backslash
	switch v.peek() {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		v.pos++
		return nil
	case 'u':
		v.pos++
		for range 4 {
			if !isHex(v.peek()) {
				return v.errorf("invalid \\u escape: expected hex digit, found %s", v.describe())
			}
			v.pos++
		}
		return nil
	default:
		return v.errorf("invalid escape character %s in string", v.describe())
	}
}

// number validates -?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?.
func (v *validator) number() *SyntaxError {
	if v.peek() == '-' {
		v.pos++
	}
	switch c := v.peek(); {
	case c == '0':
		v.pos++
	case isDigit(c):
		v.digits()
	default:
		return v.errorf("expected digit in number, found %s", v.describe())
	}
	if v.peek() == '.' {
		v.pos++
		if !isDigit(v.peek()) {
			return v.errorf("expected digit after decimal point, found %s", v.describe())
		}
		v.digits()
	}
	if c := v.peek(); c == 'e' || c == 'E' {
		v.pos++
		if c := v.peek(); c == '+' || c == '-' {
			v.pos++
		}
		if !isDigit(v.peek()) {
			return v.errorf("expected digit in exponent, found %s", v.describe())
		}
		v.digits()
	}
	return nil
}

func (v *validator) digits() {
	for isDigit(v.peek()) {
		v.pos++
	}
}

func (v *validator) literal() *SyntaxError {
	for _, lit := range [...]string{"true", "false", "null"} {
		if len(v.src)-v.pos >= len(lit) && string(v.src[v.pos:v.pos+len(lit)]) == lit {
			v.pos += len(lit)
			return nil
		}
	}
	return v.errorf("expected JSON value, found %s", v.describe())
}

func (v *validator) skipSpace() {
	for v.pos < len(v.src) && isSpace(v.src[v.pos]) {
		v.pos++
	}
}

// peek returns the current byte, or 0 at end of input.
func (v *validator) peek() byte {
	if v.pos < len(v.src) {
		return v.src[v.pos]
	}
	return 0
}

func (v *validator) describe() string {
	if v.pos >= len(v.src) {
		return "end of input"
	}
	r, _ := utf8.DecodeRune(v.src[v.pos:])
	return fmt.Sprintf("%q", r)
}

func (v *validator) errorf(format string, args ...any) *SyntaxError {
	return newSyntaxError(v.src, v.pos, fmt.Sprintf(format, args...))
}

func newSyntaxError(src []byte, off int, msg string) *SyntaxError {
	off = min(off, len(src))
	line, lineStart := 1, 0
	for i, c := range src[:off] {
		if c == '\n' {
			line++
			lineStart = i + 1
		}
	}
	return &SyntaxError{Msg: msg, Offset: off, Line: line, Column: utf8.RuneCount(src[lineStart:off]) + 1}
}
