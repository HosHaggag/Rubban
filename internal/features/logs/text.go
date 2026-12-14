package logs

import (
	"strings"
	"unicode/utf8"
)

// The log sockets send text frames, and a browser closes a socket whose text frame is not valid
// UTF-8. kubectl's output arrives in reads that can end inside a character, and a container can
// write bytes that are not UTF-8 at all, so every frame goes through a textCarry.

// textCarry holds back an incomplete character at the end of a read until the next one, and
// replaces bytes that can never be UTF-8 with U+FFFD.
type textCarry struct{ rest []byte }

func (c *textCarry) next(chunk []byte) string {
	data := append(c.rest, chunk...)
	cut := len(data)
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax+1; i-- {
		if utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				cut = i
			}
			break
		}
	}
	c.rest = append([]byte(nil), data[cut:]...)
	return validText(data[:cut])
}

// flush returns what is held back, at the end of the stream.
func (c *textCarry) flush() string {
	out := validText(c.rest)
	c.rest = nil
	return out
}

func validText(b []byte) string { return strings.ToValidUTF8(string(b), "�") }
