// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bufio"
	"errors"
	"io"
)

// payloadPaths reports whether the JSON string value at path is a payload
// that the decoder never reads. path has one entry per open container: the
// current key of an object, or "[]" for an array. deep is true when the value
// is nested more than maxPayloadPathDepth containers deep, so path holds only
// the outer keys.
type payloadPaths func(path []string, deep bool) bool

// maxPayloadPathDepth bounds the keys kept while reading a record. Payload
// paths are shallower, so deeper values match only through an outer key.
const maxPayloadPathDepth = 8

// errInvalidString marks a string that json.Unmarshal would reject.
var errInvalidString = errors.New("stream record has an invalid JSON string")

// readRecord reads one NDJSON record like readBoundedLine, but it writes ""
// for string values at payload paths instead of keeping their bytes. A Claude
// image Read holds about 1.3 MB of base64 that no decoder needs, so this keeps
// the maxStreamLineBytes memory bound without failing such turns (ADR-0004).
//
// Every string is checked as json.Unmarshal would check it, so readRecord
// finds the same string boundaries. Keys, numbers and the structure are
// copied. The result is valid JSON exactly when the input is, and the decoder
// still validates the whole record.
func readRecord(reader *bufio.Reader, payload payloadPaths) ([]byte, error) {
	if payload == nil {
		return readBoundedLine(reader)
	}
	var (
		out   []byte
		kinds []byte   // '{' or '[' for each open container
		path  []string // key or "[]" for the outer maxPayloadPathDepth containers
		last  byte     // last structural byte outside strings; a key follows '{' or ','
	)
	keep := func(b byte) error {
		if len(out) >= maxStreamLineBytes {
			return ErrLineTooLong
		}
		out = append(out, b)
		return nil
	}
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return out, err
		}
		switch b {
		case '\n':
			return out, nil
		case '"':
			isKey := len(kinds) > 0 && kinds[len(kinds)-1] == '{' && (last == '{' || last == ',')
			drop := !isKey && payload(path, len(kinds) > len(path))
			start := len(out)
			if err := keep(b); err != nil {
				return nil, err
			}
			closed, err := readString(reader, drop, keep)
			if errors.Is(err, io.EOF) || err == nil && !closed {
				// The string is still open, so the decoder rejects the record.
				return out, err
			}
			if err != nil {
				return nil, err
			}
			if isKey && len(kinds) <= len(path) {
				// Keys stay in out, so remembered keys never exceed the record cap.
				path[len(kinds)-1] = string(out[start+1 : len(out)-1])
			}
			last = b
			continue
		case '{', '[':
			kinds = append(kinds, b)
			if len(path) == len(kinds)-1 && len(path) < maxPayloadPathDepth {
				entry := ""
				if b == '[' {
					entry = "[]"
				}
				path = append(path, entry)
			}
			last = b
		case '}', ']':
			// Mismatched brackets are kept for json.Unmarshal to reject.
			if len(kinds) > 0 {
				kinds = kinds[:len(kinds)-1]
			}
			if len(path) > len(kinds) {
				path = path[:len(kinds)]
			}
			last = b
		case ' ', '\t', '\r':
		default:
			last = b
		}
		if err := keep(b); err != nil {
			return nil, err
		}
	}
}

// readString consumes a JSON string after its opening quote. It keeps the
// bytes, or with drop only the closing quote. closed is false when a newline
// ends the record inside the string.
func readString(reader *bufio.Reader, drop bool, keep func(byte) error) (closed bool, err error) {
	pending := 0 // -1 after a backslash, else hex digits left in a \u escape
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return false, err
		}
		switch {
		case b == '\n':
			return false, nil
		case pending > 0:
			if !isHex(b) {
				return false, errInvalidString
			}
			pending--
		case pending < 0:
			pending = 0
			switch b {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				pending = 4
			default:
				return false, errInvalidString
			}
		case b == '\\':
			pending = -1
		case b == '"':
			return true, keep(b)
		case b < 0x20:
			return false, errInvalidString
		}
		if !drop {
			if err := keep(b); err != nil {
				return false, err
			}
		}
	}
}

func isHex(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'f' || 'A' <= b && b <= 'F'
}
