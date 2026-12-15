// Package jsonc owns source-preserving theme JSON decoding. Successful decoding alone is not schema validation.
package jsonc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Mode uint8

const (
	StrictJSON Mode = iota
	ThemeJSONC
)

// Limits bound one decode. MaxKeyBytes caps a single object key and
// MaxPointerBytes caps the summed length of every node's JSON pointer, so a
// consumer that materializes all pointers stays within a known budget even
// though decoding itself never builds them.
type Limits struct {
	MaxBytes, MaxDepth, MaxNodes, MaxNumberBytes, MaxExponent int
	MaxKeyBytes, MaxPointerBytes                              int
}
type DecodeOptions struct {
	Mode   Mode
	Limits Limits
}
type Span struct{ Start, End int }
type DecodeError struct {
	Code, Message, Pointer string
	Span                   Span
	Previous               *Span
}

func (e *DecodeError) Error() string {
	return fmt.Sprintf("%s at %s [%d:%d]: %s", e.Code, e.Pointer, e.Span.Start, e.Span.End, e.Message)
}

type Property struct {
	Name  string
	Key   Span
	Value *Node
}

// Node is one decoded value. It records its parent and its own segment (an
// object key or array index) instead of a full pointer string: storing a
// pointer per node costs key length × descendants.
type Node struct {
	Kind       string
	Value      any
	Span       Span
	Properties []Property
	Items      []*Node

	parent     *Node
	key        string
	index      int
	names      map[string]int // property name -> Properties index
	pointerLen int
}

// Pointer builds the node's RFC 6901 JSON pointer by walking its parents.
func (n *Node) Pointer() string {
	if n == nil || n.parent == nil {
		return ""
	}
	segments := []string{}
	for node := n; node.parent != nil; node = node.parent {
		if node.parent.Kind == "array" {
			segments = append(segments, strconv.Itoa(node.index))
		} else {
			segments = append(segments, EscapePointer(node.key))
		}
	}
	var b strings.Builder
	b.Grow(n.pointerLen)
	for i := len(segments) - 1; i >= 0; i-- {
		b.WriteByte('/')
		b.WriteString(segments[i])
	}
	return b.String()
}

// Walk visits every node depth-first, parents before children.
func (n *Node) Walk(visit func(*Node)) {
	if n == nil {
		return
	}
	visit(n)
	for _, property := range n.Properties {
		property.Value.Walk(visit)
	}
	for _, item := range n.Items {
		item.Walk(visit)
	}
}

type Document struct {
	Root       *Node
	Normalized []byte
}

// Lookup resolves an RFC 6901 JSON pointer ("" is the root); nil when absent.
func (d *Document) Lookup(pointer string) *Node {
	if d == nil || d.Root == nil {
		return nil
	}
	node := d.Root
	if pointer == "" {
		return node
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil
	}
	for _, segment := range strings.Split(pointer[1:], "/") {
		switch node.Kind {
		case "object":
			name := strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
			at, ok := node.names[name]
			if !ok {
				return nil
			}
			node = node.Properties[at].Value
		case "array":
			at, err := strconv.Atoi(segment)
			if err != nil || at < 0 || at >= len(node.Items) || strconv.Itoa(at) != segment {
				return nil
			}
			node = node.Items[at]
		default:
			return nil
		}
	}
	return node
}

func (l Limits) withDefaults() Limits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = 4 << 20
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = 128
	}
	if l.MaxNodes <= 0 {
		l.MaxNodes = 100000
	}
	if l.MaxNumberBytes <= 0 {
		l.MaxNumberBytes = 128
	}
	if l.MaxExponent <= 0 {
		l.MaxExponent = 1024
	}
	if l.MaxKeyBytes <= 0 {
		l.MaxKeyBytes = 1 << 10
	}
	if l.MaxPointerBytes <= 0 {
		l.MaxPointerBytes = 32 << 20
	}
	return l
}

func Decode(source []byte, options DecodeOptions) (*Document, error) {
	return decode(source, options, true)
}

// Normalize applies every Decode check (limits, duplicate keys, syntax) and
// returns the comment-masked bytes without building a tree: only the current
// path is held, so memory stays proportional to the input.
func Normalize(source []byte, options DecodeOptions) ([]byte, error) {
	document, err := decode(source, options, false)
	if err != nil {
		return nil, err
	}
	return document.Normalized, nil
}

func decode(source []byte, options DecodeOptions, tree bool) (*Document, error) {
	limits := options.Limits.withDefaults()
	if len(source) > limits.MaxBytes {
		return nil, &DecodeError{Code: "resource-limit", Message: "JSON byte budget exceeded", Span: Span{0, 0}}
	}
	if !utf8.Valid(source) {
		return nil, &DecodeError{Code: "syntax", Message: "JSON must be UTF-8", Span: Span{0, len(source)}}
	}
	normalized, err := normalize(source, options.Mode)
	if err != nil {
		return nil, err
	}
	document := &Document{Normalized: normalized}
	state := decoder{json: json.NewDecoder(bytes.NewReader(normalized)), document: document, limits: limits, tree: tree}
	state.json.UseNumber()
	root, err := state.value(nil, "", 0, 1)
	if err != nil {
		return nil, err
	}
	if tree {
		document.Root = root
	}
	if _, err := state.json.Token(); err != io.EOF {
		if err != nil {
			return nil, state.syntax(err, "")
		}
		return nil, &DecodeError{Code: "syntax", Message: "multiple JSON root values", Span: Span{root.Span.End, len(source)}}
	}
	return document, nil
}

type decoder struct {
	json         *json.Decoder
	document     *Document
	limits       Limits
	tree         bool
	nodes        int
	pointerBytes int
}

func (d *decoder) start() int {
	start := int(d.json.InputOffset())
	source := d.document.Normalized
	for start < len(source) && (space(source[start]) || source[start] == ',' || source[start] == ':') {
		start++
	}
	return start
}
func (d *decoder) syntax(err error, pointer string) error {
	offset := d.start()
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		offset = max(0, int(syntax.Offset)-1)
	}
	offset = min(offset, len(d.document.Normalized))
	return &DecodeError{Code: "syntax", Message: err.Error(), Pointer: pointer, Span: Span{offset, min(offset+1, len(d.document.Normalized))}}
}

// value decodes the next value as the child of parent named key (objects) or
// at index (arrays). Pointers are built only when an error reports one.
func (d *decoder) value(parent *Node, key string, index int, depth int) (*Node, error) {
	start := d.start()
	node := &Node{Span: Span{Start: start}, parent: parent, key: key, index: index}
	if parent != nil {
		segment := len(key) + strings.Count(key, "~") + strings.Count(key, "/")
		if parent.Kind == "array" {
			segment = len(strconv.Itoa(index))
		}
		node.pointerLen = parent.pointerLen + 1 + segment
	}
	d.nodes++
	d.pointerBytes += node.pointerLen
	if depth > d.limits.MaxDepth || d.nodes > d.limits.MaxNodes {
		return nil, &DecodeError{Code: "resource-limit", Message: "JSON depth/node budget exceeded", Pointer: node.Pointer(), Span: Span{start, start}}
	}
	if d.pointerBytes > d.limits.MaxPointerBytes {
		return nil, &DecodeError{Code: "resource-limit", Message: "JSON pointer budget exceeded", Pointer: parent.Pointer(), Span: Span{start, start}}
	}
	token, err := d.json.Token()
	if err != nil {
		return nil, d.syntax(err, node.Pointer())
	}
	switch token := token.(type) {
	case json.Delim:
		switch token {
		case '{':
			node.Kind = "object"
			var object map[string]any
			if d.tree {
				object = map[string]any{}
			}
			node.names = map[string]int{}
			for d.json.More() {
				keyStart := d.start()
				key, err := d.json.Token()
				if err != nil {
					return nil, d.syntax(err, node.Pointer())
				}
				name, ok := key.(string)
				if !ok {
					return nil, d.syntax(fmt.Errorf("object key must be string"), node.Pointer())
				}
				keySpan := Span{keyStart, int(d.json.InputOffset())}
				if len(name) > d.limits.MaxKeyBytes {
					return nil, &DecodeError{Code: "resource-limit", Message: fmt.Sprintf("JSON object key exceeds %d bytes", d.limits.MaxKeyBytes), Pointer: node.Pointer(), Span: keySpan}
				}
				if unpairedEscape(d.document.Normalized[keySpan.Start:keySpan.End]) {
					return nil, &DecodeError{Code: "resource-limit", Message: "unpaired Unicode escape cannot be represented losslessly", Pointer: node.Pointer(), Span: keySpan}
				}
				if at, duplicate := node.names[name]; duplicate {
					first := node.Properties[at].Key
					return nil, &DecodeError{Code: "duplicate-key", Message: "duplicate key " + strconv.Quote(name), Pointer: node.Pointer() + "/" + EscapePointer(name), Span: keySpan, Previous: &first}
				}
				child, err := d.value(node, name, 0, depth+1)
				if err != nil {
					return nil, err
				}
				node.names[name] = len(node.Properties)
				if d.tree {
					node.Properties = append(node.Properties, Property{Name: name, Key: keySpan, Value: child})
					object[name] = child.Value
				} else {
					// Without a tree, keep only the key span a duplicate error reports.
					node.Properties = append(node.Properties, Property{Key: keySpan})
				}
			}
			closing, err := d.json.Token()
			if err != nil {
				return nil, d.syntax(err, node.Pointer())
			}
			if closing != json.Delim('}') {
				return nil, d.syntax(fmt.Errorf("expected object closer"), node.Pointer())
			}
			if d.tree {
				node.Value = object
			} else {
				node.names, node.Properties = nil, nil
			}
		case '[':
			node.Kind = "array"
			var values []any
			if d.tree {
				values = []any{}
			}
			for count := 0; d.json.More(); count++ {
				child, err := d.value(node, "", count, depth+1)
				if err != nil {
					return nil, err
				}
				if d.tree {
					node.Items = append(node.Items, child)
					values = append(values, child.Value)
				}
			}
			closing, err := d.json.Token()
			if err != nil {
				return nil, d.syntax(err, node.Pointer())
			}
			if closing != json.Delim(']') {
				return nil, d.syntax(fmt.Errorf("expected array closer"), node.Pointer())
			}
			node.Value = values
		default:
			return nil, d.syntax(fmt.Errorf("unexpected JSON delimiter"), node.Pointer())
		}
	case json.Number:
		text := string(token)
		oversized := len(text) > d.limits.MaxNumberBytes
		if index := strings.IndexAny(text, "eE"); index >= 0 {
			exponent, err := strconv.Atoi(text[index+1:])
			oversized = oversized || err != nil || exponent < -d.limits.MaxExponent || exponent > d.limits.MaxExponent
		}
		if oversized {
			return nil, &DecodeError{Code: "resource-limit", Message: "JSON numeric representation budget exceeded", Pointer: node.Pointer(), Span: Span{start, int(d.json.InputOffset())}}
		}
		node.Kind = "number"
		node.Value = token
	case string:
		if unpairedEscape(d.document.Normalized[start:int(d.json.InputOffset())]) {
			return nil, &DecodeError{Code: "resource-limit", Message: "unpaired Unicode escape cannot be represented losslessly", Pointer: node.Pointer(), Span: Span{start, int(d.json.InputOffset())}}
		}
		node.Kind = "string"
		node.Value = token
	case bool:
		node.Kind = "boolean"
		node.Value = token
	case nil:
		node.Kind = "null"
	}
	node.Span.End = int(d.json.InputOffset())
	if !d.tree {
		node.Value = nil
	}
	return node, nil
}

func EscapePointer(name string) string {
	return strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1")
}
func space(c byte) bool { return c == ' ' || c == '\n' || c == '\r' || c == '\t' }
func quotedEnd(source []byte, start int) int {
	for i := start + 1; i < len(source); i++ {
		if source[i] == '\\' {
			i++
			continue
		}
		if source[i] == '"' {
			return i + 1
		}
	}
	return len(source)
}

// normalize masks syntax trivia in place so every decoder offset still points
// into original input. Strings are copied exactly, even when they contain URLs,
// comment markers, escaped quotes or apparent trailing commas.
func normalize(source []byte, mode Mode) ([]byte, error) {
	if mode != StrictJSON && mode != ThemeJSONC {
		return nil, &DecodeError{Code: "policy", Message: "unknown JSON mode"}
	}
	result := bytes.Clone(source)
	if mode == StrictJSON {
		return result, nil
	}
	mask := func(start, end int) {
		for i := start; i < end; i++ {
			if result[i] != '\n' && result[i] != '\r' {
				result[i] = ' '
			}
		}
	}
	for i := 0; i < len(result); {
		if result[i] == '"' {
			i = quotedEnd(result, i)
			continue
		}
		if i+1 < len(result) && result[i] == '/' && result[i+1] == '/' {
			end := i + 2
			for end < len(result) && result[end] != '\n' && result[end] != '\r' {
				end++
			}
			mask(i, end)
			i = end
			continue
		}
		if i+1 < len(result) && result[i] == '/' && result[i+1] == '*' {
			end := bytes.Index(result[i+2:], []byte("*/"))
			if end < 0 {
				return nil, &DecodeError{Code: "syntax", Message: "unterminated JSON comment", Span: Span{i, len(result)}}
			}
			end += i + 4
			mask(i, end)
			i = end
			continue
		}
		i++
	}
	for i := 0; i < len(result); {
		if result[i] == '"' {
			i = quotedEnd(result, i)
			continue
		}
		if result[i] == ',' {
			next := i + 1
			for next < len(result) && space(result[next]) {
				next++
			}
			// A trailing comma still needs a preceding value; the standard decoder
			// rejects leading/doubled commas once this final comma is masked.
			previous := i - 1
			for previous >= 0 && space(result[previous]) {
				previous--
			}
			if next < len(result) && previous >= 0 && result[previous] != '[' && result[previous] != '{' && (result[next] == '}' || result[next] == ']') {
				result[i] = ' '
			}
		}
		i++
	}
	return result, nil
}

// encoding/json replaces lone UTF-16 surrogates with U+FFFD. Reject that local
// representation boundary before key comparison so distinct source keys never
// silently collapse. Valid surrogate pairs and literal U+FFFD remain supported.
func unpairedEscape(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			return false
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		if i+6 > len(raw) {
			return false
		}
		code, err := strconv.ParseUint(string(raw[i+2:i+6]), 16, 16)
		if err != nil {
			return false
		}
		i += 5
		if code >= 0xdc00 && code <= 0xdfff {
			return true
		}
		if code >= 0xd800 && code <= 0xdbff {
			if i+7 > len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return true
			}
			low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return true
			}
			i += 6
		}
	}
	return false
}
