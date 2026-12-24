package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"strings"
	"unsafe"

	"github.com/MoeForge/moego/ojson"
)

// conversationKeyOf hashes the start of a conversation, its first user and
// first assistant message, so the key stays the same as turns are appended and
// is shared by a fork that copied the history under a new session ID. Every
// cache_control member is left out, because clients move breakpoints between
// turns, and whitespace outside strings is ignored. Only the shortened hex
// SHA-256 leaves the function, never message content.
func conversationKeyOf(firstUser, firstAssistant string) string {
	hasher := conversationHasher{h: sha256.New()}
	hasher.value(firstUser)
	hasher.write("\n")
	hasher.value(firstAssistant)
	var sum [sha256.Size]byte
	hasher.h.Sum(sum[:0])
	return hex.EncodeToString(sum[:16])
}

// maxEscapedName bounds the strings rawPlainString decodes: the longest name it
// is compared with, cache_control, fully written as \uXXXX plus the quotes.
const maxEscapedName = 13*6 + 2

// conversationHasher writes raw JSON values to h in a compact form without
// cache_control members. It reads string views of the request body and never
// copies or decodes them.
type conversationHasher struct {
	h hash.Hash
}

func (c conversationHasher) write(s string) {
	if s == "" {
		return
	}
	_, _ = c.h.Write(unsafe.Slice(unsafe.StringData(s), len(s)))
}

func (c conversationHasher) value(raw string) {
	switch {
	case raw == "":
	case raw[0] == '{':
		c.write("{")
		first := true
		rawObjectMembers(raw, func(key, value string) bool {
			if rawPlainString(key) == `"cache_control"` {
				return true
			}
			if !first {
				c.write(",")
			}
			first = false
			c.write(key)
			c.write(":")
			c.value(value)
			return true
		})
		c.write("}")
	case raw[0] == '[':
		c.write("[")
		first := true
		rawArrayElements(raw, func(value string) bool {
			if !first {
				c.write(",")
			}
			first = false
			c.value(value)
			return true
		})
		c.write("]")
	default:
		c.write(raw)
	}
}

// The raw helpers below walk JSON that ojson.ValidBytes accepted, as string
// views of the caller's buffer. Keys are returned with their quotes and values
// as raw JSON text starting at their first byte. They stop early on malformed
// input instead of panicking.

func firstRaw(current, value string) string {
	if current != "" {
		return current
	}
	return value
}

// rawPlainString returns a short raw JSON string with its escapes resolved, still
// quoted, so an escaped spelling of a name ("\u0074tl") compares like the plain
// one. Anything else, including long strings, is returned unchanged; without a
// backslash nothing is allocated.
func rawPlainString(raw string) string {
	if len(raw) > maxEscapedName || raw == "" || raw[0] != '"' || strings.IndexByte(raw, '\\') < 0 {
		return raw
	}
	return `"` + ojson.Parse(raw).String() + `"`
}

func isRawObject(raw string) bool {
	return raw != "" && raw[0] == '{'
}

// rawListItems calls fn for each element of an array, or once for any other
// present value, matching ojson.Result.Array.
func rawListItems(raw string, fn func(value string)) {
	switch {
	case raw == "", raw == "null":
	case raw[0] == '[':
		rawArrayElements(raw, func(value string) bool {
			fn(value)
			return true
		})
	default:
		fn(raw)
	}
}

// rawObjectMember returns the first value of key in an object, or "".
func rawObjectMember(raw, key string) string {
	found := ""
	rawObjectMembers(raw, func(k, value string) bool {
		if rawPlainString(k) == key {
			found = value
			return false
		}
		return true
	})
	return found
}

func rawObjectMembers(raw string, fn func(key, value string) bool) {
	i := rawSkipSpace(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return
	}
	i++
	for {
		i = rawSkipSpace(raw, i)
		if i >= len(raw) || raw[i] == '}' {
			return
		}
		if raw[i] == ',' {
			i++
			continue
		}
		if raw[i] != '"' {
			return
		}
		keyEnd := rawStringEnd(raw, i)
		key := raw[i:keyEnd]
		i = rawSkipSpace(raw, keyEnd)
		if i >= len(raw) || raw[i] != ':' {
			return
		}
		i = rawSkipSpace(raw, i+1)
		end := rawValueEnd(raw, i)
		if end <= i || !fn(key, raw[i:end]) {
			return
		}
		i = end
	}
}

func rawArrayElements(raw string, fn func(value string) bool) {
	i := rawSkipSpace(raw, 0)
	if i >= len(raw) || raw[i] != '[' {
		return
	}
	i++
	for {
		i = rawSkipSpace(raw, i)
		if i >= len(raw) || raw[i] == ']' {
			return
		}
		if raw[i] == ',' {
			i++
			continue
		}
		end := rawValueEnd(raw, i)
		if end <= i || !fn(raw[i:end]) {
			return
		}
		i = end
	}
}

func rawSkipSpace(raw string, i int) int {
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// rawStringEnd returns the index just past the string starting at raw[start].
func rawStringEnd(raw string, start int) int {
	i := start + 1
	for {
		j := strings.IndexByte(raw[i:], '"')
		if j < 0 {
			return len(raw)
		}
		i += j
		backslashes := 0
		for k := i - 1; k > start && raw[k] == '\\'; k-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return i + 1
		}
		i++
	}
}

// rawValueEnd returns the index just past the value starting at raw[i].
func rawValueEnd(raw string, i int) int {
	if i >= len(raw) {
		return i
	}
	switch raw[i] {
	case '"':
		return rawStringEnd(raw, i)
	case '{', '[':
		depth := 0
		for i < len(raw) {
			switch raw[i] {
			case '"':
				i = rawStringEnd(raw, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return len(raw)
	default:
		for i < len(raw) {
			switch raw[i] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return i
			}
			i++
		}
		return i
	}
}
