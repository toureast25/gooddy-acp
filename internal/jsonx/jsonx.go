// Package jsonx is the small JSON codec the provider needs. It parses into a
// generic value tree and encodes the same tree back. It deliberately skips
// struct tags, custom marshalers and the rest of encoding/json: the DevTools
// protocol only exchanges objects, arrays, strings, numbers, booleans and null,
// and the standard package costs about a megabyte of binary.
//
// Values are represented as:
//
//	nil, bool, string, int64, float64, []any, map[string]any
package jsonx

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Parse decodes one JSON value. The input must not contain trailing data.
func Parse(data []byte) (any, error) {
	p := &parser{data: data}
	p.skipSpace()
	value, err := p.value()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.pos != len(p.data) {
		return nil, p.errorf("trailing data")
	}
	return value, nil
}

// Encode writes a value tree as JSON. Map keys are sorted so output is stable.
func Encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	if err := encode(&buffer, value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// EncodeIndent writes a value tree as indented JSON: indent is one level. An
// empty indent produces the same bytes as Encode.
func EncodeIndent(value any, indent string) ([]byte, error) {
	var buffer bytes.Buffer
	if err := encodeIndented(&buffer, value, "", indent, 0); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func encodeIndented(buffer *bytes.Buffer, value any, prefix, indent string, level int) error {
	switch typed := value.(type) {
	case []any:
		if len(typed) == 0 {
			buffer.WriteString("[]")
			return nil
		}
		buffer.WriteByte('[')
		for index, item := range typed {
			if index > 0 {
				buffer.WriteByte(',')
			}
			writeNewline(buffer, prefix, indent, level+1)
			if err := encodeIndented(buffer, item, prefix, indent, level+1); err != nil {
				return err
			}
		}
		writeNewline(buffer, prefix, indent, level)
		buffer.WriteByte(']')
		return nil
	case map[string]any:
		if len(typed) == 0 {
			buffer.WriteString("{}")
			return nil
		}
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buffer.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				buffer.WriteByte(',')
			}
			writeNewline(buffer, prefix, indent, level+1)
			encodeString(buffer, key)
			buffer.WriteByte(':')
			if indent != "" {
				buffer.WriteByte(' ')
			}
			if err := encodeIndented(buffer, typed[key], prefix, indent, level+1); err != nil {
				return err
			}
		}
		writeNewline(buffer, prefix, indent, level)
		buffer.WriteByte('}')
		return nil
	default:
		return encode(buffer, value)
	}
}

func writeNewline(buffer *bytes.Buffer, prefix, indent string, level int) {
	if indent == "" {
		return
	}
	buffer.WriteByte('\n')
	buffer.WriteString(prefix)
	for index := 0; index < level; index++ {
		buffer.WriteString(indent)
	}
}

type parser struct {
	data []byte
	pos  int
}

func (p *parser) errorf(format string, args ...any) error {
	return fmt.Errorf("jsonx: %s at byte %d", fmt.Sprintf(format, args...), p.pos)
}

func (p *parser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) value() (any, error) {
	if p.pos >= len(p.data) {
		return nil, p.errorf("unexpected end of input")
	}
	switch c := p.data[p.pos]; c {
	case '{':
		return p.object()
	case '[':
		return p.array()
	case '"':
		return p.parseString()
	case 't':
		return p.literal("true", true)
	case 'f':
		return p.literal("false", false)
	case 'n':
		return p.literal("null", nil)
	default:
		if c == '-' || (c >= '0' && c <= '9') {
			return p.number()
		}
		return nil, p.errorf("unexpected character %q", c)
	}
}

func (p *parser) literal(word string, value any) (any, error) {
	if p.pos+len(word) > len(p.data) || string(p.data[p.pos:p.pos+len(word)]) != word {
		return nil, p.errorf("expected %q", word)
	}
	p.pos += len(word)
	return value, nil
}

func (p *parser) object() (any, error) {
	p.pos++ // '{'
	object := make(map[string]any)
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return object, nil
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			return nil, p.errorf("expected object key")
		}
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			return nil, p.errorf("expected ':' after object key")
		}
		p.pos++
		p.skipSpace()
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		object[key] = value
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.errorf("unterminated object")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return object, nil
		default:
			return nil, p.errorf("expected ',' or '}'")
		}
	}
}

func (p *parser) array() (any, error) {
	p.pos++ // '['
	array := make([]any, 0)
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return array, nil
	}
	for {
		p.skipSpace()
		value, err := p.value()
		if err != nil {
			return nil, err
		}
		array = append(array, value)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.errorf("unterminated array")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return array, nil
		default:
			return nil, p.errorf("expected ',' or ']'")
		}
	}
}

func (p *parser) parseString() (string, error) {
	if p.pos >= len(p.data) || p.data[p.pos] != '"' {
		return "", p.errorf("expected string")
	}
	p.pos++
	var buffer []byte
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch c {
		case '"':
			p.pos++
			return string(buffer), nil
		case '\\':
			p.pos++
			if p.pos >= len(p.data) {
				return "", p.errorf("unfinished escape")
			}
			escape := p.data[p.pos]
			p.pos++
			switch escape {
			case '"', '\\', '/':
				buffer = append(buffer, escape)
			case 'b':
				buffer = append(buffer, '\b')
			case 'f':
				buffer = append(buffer, '\f')
			case 'n':
				buffer = append(buffer, '\n')
			case 'r':
				buffer = append(buffer, '\r')
			case 't':
				buffer = append(buffer, '\t')
			case 'u':
				r, err := p.hexRune()
				if err != nil {
					return "", err
				}
				if utf16.IsSurrogate(r) {
					if p.pos+1 < len(p.data) && p.data[p.pos] == '\\' && p.data[p.pos+1] == 'u' {
						saved := p.pos
						p.pos += 2
						low, err := p.hexRune()
						if err != nil {
							return "", err
						}
						if decoded := utf16.DecodeRune(r, low); decoded != unicode.ReplacementChar {
							buffer = utf8.AppendRune(buffer, decoded)
							continue
						}
						p.pos = saved
					}
					r = unicode.ReplacementChar
				}
				buffer = utf8.AppendRune(buffer, r)
			default:
				return "", p.errorf("unknown escape %q", escape)
			}
		default:
			if c < 0x20 {
				return "", p.errorf("control character in string")
			}
			buffer = append(buffer, c)
			p.pos++
		}
	}
	return "", p.errorf("unterminated string")
}

func (p *parser) hexRune() (rune, error) {
	if p.pos+4 > len(p.data) {
		return 0, p.errorf("short \\u escape")
	}
	value, err := strconv.ParseUint(string(p.data[p.pos:p.pos+4]), 16, 32)
	if err != nil {
		return 0, p.errorf("bad \\u escape")
	}
	p.pos += 4
	return rune(value), nil
}

func (p *parser) number() (any, error) {
	start := p.pos
	if p.data[p.pos] == '-' {
		p.pos++
	}
	if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
		return nil, p.errorf("expected digits")
	}
	if p.data[p.pos] == '0' {
		p.pos++
		if p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			return nil, p.errorf("leading zero")
		}
	} else {
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	isFloat := false
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		isFloat = true
		p.pos++
		fraction := p.pos
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == fraction {
			return nil, p.errorf("expected digits after '.'")
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		isFloat = true
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		exponent := p.pos
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == exponent {
			return nil, p.errorf("expected exponent digits")
		}
	}
	text := string(p.data[start:p.pos])
	if !isFloat {
		if value, err := strconv.ParseInt(text, 10, 64); err == nil {
			return value, nil
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil, p.errorf("bad number %q", text)
	}
	return value, nil
}

func encode(buffer *bytes.Buffer, value any) error {
	switch typed := value.(type) {
	case nil:
		buffer.WriteString("null")
	case bool:
		if typed {
			buffer.WriteString("true")
		} else {
			buffer.WriteString("false")
		}
	case string:
		encodeString(buffer, typed)
	case int:
		buffer.WriteString(strconv.FormatInt(int64(typed), 10))
	case int8:
		buffer.WriteString(strconv.FormatInt(int64(typed), 10))
	case int16:
		buffer.WriteString(strconv.FormatInt(int64(typed), 10))
	case int32:
		buffer.WriteString(strconv.FormatInt(int64(typed), 10))
	case int64:
		buffer.WriteString(strconv.FormatInt(typed, 10))
	case uint:
		buffer.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint8:
		buffer.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint16:
		buffer.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint32:
		buffer.WriteString(strconv.FormatUint(uint64(typed), 10))
	case uint64:
		buffer.WriteString(strconv.FormatUint(typed, 10))
	case float32:
		encodeFloat(buffer, float64(typed), 32)
	case float64:
		encodeFloat(buffer, typed, 64)
	case []any:
		buffer.WriteByte('[')
		for index, item := range typed {
			if index > 0 {
				buffer.WriteByte(',')
			}
			if err := encode(buffer, item); err != nil {
				return err
			}
		}
		buffer.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buffer.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				buffer.WriteByte(',')
			}
			encodeString(buffer, key)
			buffer.WriteByte(':')
			if err := encode(buffer, typed[key]); err != nil {
				return err
			}
		}
		buffer.WriteByte('}')
	default:
		return fmt.Errorf("jsonx: cannot encode %T", value)
	}
	return nil
}

func encodeFloat(buffer *bytes.Buffer, value float64, bits int) {
	if value != value || value > 1.7976931348623157e308 || value < -1.7976931348623157e308 {
		buffer.WriteString("null")
		return
	}
	buffer.WriteString(strconv.FormatFloat(value, 'g', -1, bits))
}

func encodeString(buffer *bytes.Buffer, value string) {
	buffer.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			buffer.WriteString(`\"`)
		case '\\':
			buffer.WriteString(`\\`)
		case '\n':
			buffer.WriteString(`\n`)
		case '\r':
			buffer.WriteString(`\r`)
		case '\t':
			buffer.WriteString(`\t`)
		case '\b':
			buffer.WriteString(`\b`)
		case '\f':
			buffer.WriteString(`\f`)
		default:
			if r < 0x20 {
				const hex = "0123456789abcdef"
				buffer.WriteString(`\u00`)
				buffer.WriteByte(hex[(r>>4)&0xF])
				buffer.WriteByte(hex[r&0xF])
				continue
			}
			buffer.WriteRune(r)
		}
	}
	buffer.WriteByte('"')
}

// Field reads a member out of an object value. Missing members and non-object
// values yield nil.
func Field(value any, key string) any {
	if object, ok := value.(map[string]any); ok {
		return object[key]
	}
	return nil
}

// String reads a string value. Anything else yields "".
func String(value any) string {
	text, _ := value.(string)
	return text
}

// Int reads an integer value. Floats are truncated, anything else is 0.
func Int(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	}
	return 0
}

// Number reads a numeric value as float64. Anything else is 0.
func Number(value any) float64 {
	switch typed := value.(type) {
	case int64:
		return float64(typed)
	case int:
		return float64(typed)
	case float64:
		return typed
	}
	return 0
}

// Bool reads a boolean value. Anything else is false.
func Bool(value any) bool {
	flag, _ := value.(bool)
	return flag
}

// IsNull reports whether the value is JSON null (or absent).
func IsNull(value any) bool { return value == nil }

var errNotObject = errors.New("jsonx: value is not an object")

// Object asserts that the value is an object.
func Object(value any) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errNotObject
	}
	return object, nil
}
