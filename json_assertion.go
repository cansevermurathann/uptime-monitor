package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

const jsonBodyLimit = 64 * 1024

type jsonExpectation struct {
	tokens     []string
	value      any
	existsOnly bool
	typeName   string
}

// Keep configuration diagnostics generic: expected values may be sensitive.
func parseJSONExpectation(raw string) (*jsonExpectation, error) {
	invalid := errors.New("expect-json requires an object with string pointer and value fields, valid JSON Pointer escapes, and at most 64 KiB")
	if len(raw) > jsonBodyLimit {
		return nil, invalid
	}
	document, err := decodeStrictJSON([]byte(raw))
	if err != nil {
		return nil, invalid
	}
	object, ok := document.(map[string]any)
	if !ok || len(object) != 2 {
		return nil, invalid
	}
	pointer, ok := object["pointer"].(string)
	if !ok {
		return nil, invalid
	}
	expected, ok := object["value"]
	if !ok {
		return nil, invalid
	}
	tokens, valid := parseJSONPointerTokens(pointer)
	if !valid {
		return nil, invalid
	}
	return &jsonExpectation{tokens: tokens, value: expected}, nil
}

func parseJSONPresence(pointer string) (*jsonExpectation, error) {
	invalid := errors.New("expect-json-exists requires a valid JSON Pointer of at most 64 KiB")
	if len(pointer) > jsonBodyLimit || !utf8.ValidString(pointer) {
		return nil, invalid
	}
	tokens, valid := parseJSONPointerTokens(pointer)
	if !valid {
		return nil, invalid
	}
	return &jsonExpectation{tokens: tokens, existsOnly: true}, nil
}

// Both assertion forms use the same string-form JSON Pointer decoding rules.
func parseJSONPointerTokens(pointer string) ([]string, bool) {
	var tokens []string
	if pointer != "" {
		if !strings.HasPrefix(pointer, "/") {
			return nil, false
		}
		for _, token := range strings.Split(pointer[1:], "/") {
			var decoded strings.Builder
			for i := 0; i < len(token); i++ {
				if token[i] != '~' {
					decoded.WriteByte(token[i])
					continue
				}
				if i+1 >= len(token) || (token[i+1] != '0' && token[i+1] != '1') {
					return nil, false
				}
				i++
				if token[i] == '0' {
					decoded.WriteByte('~')
				} else {
					decoded.WriteByte('/')
				}
			}
			tokens = append(tokens, decoded.String())
		}
	}
	return tokens, true
}

// All selectors share one immutable decoded document for each response.
type jsonExpectations []*jsonExpectation

// Reject proven value/type contradictions at the same decoded pointer.
// Presence assertions and different pointers remain independent. Diagnostics
// never include pointers, type inputs or expected values.
func validateJSONExpectations(expectations jsonExpectations) error {
	values := make(map[string]any)
	types := make(map[string]string)
	for _, expected := range expectations {
		if expected.existsOnly {
			continue
		}
		// Length prefixes preserve token boundaries even when keys contain
		// slashes, colons, empty strings or NUL bytes.
		var identity strings.Builder
		for _, token := range expected.tokens {
			identity.WriteString(strconv.Itoa(len(token)))
			identity.WriteByte(':')
			identity.WriteString(token)
		}
		key := identity.String()
		if expected.typeName != "" {
			if previous, found := types[key]; found && previous != expected.typeName {
				return errors.New("JSON assertions have conflicting types for the same JSON Pointer")
			}
			types[key] = expected.typeName
			continue
		}
		if previous, found := values[key]; found && !reflect.DeepEqual(previous, expected.value) {
			return errors.New("expect-json has conflicting values for the same JSON Pointer")
		}
		values[key] = expected.value
	}
	for key, typeName := range types {
		if value, found := values[key]; found && jsonValueType(value) != typeName {
			return errors.New("JSON assertions have conflicting types for the same JSON Pointer")
		}
	}
	return nil
}

func (expectations jsonExpectations) matches(body []byte) bool {
	if len(expectations) == 0 {
		return true
	}
	if len(body) > jsonBodyLimit {
		return false
	}
	document, err := decodeStrictJSON(body)
	if err != nil {
		return false
	}
	for _, expected := range expectations {
		if !expected.matchesValue(document) {
			return false
		}
	}
	return true
}

func (expected *jsonExpectation) matches(body []byte) bool {
	return jsonExpectations{expected}.matches(body)
}

func (expected *jsonExpectation) matchesValue(current any) bool {
	for _, token := range expected.tokens {
		switch value := current.(type) {
		case map[string]any:
			var found bool
			current, found = value[token]
			if !found {
				return false
			}
		case []any:
			if token == "" || (len(token) > 1 && token[0] == '0') {
				return false
			}
			for i := 0; i < len(token); i++ {
				if token[i] < '0' || token[i] > '9' {
					return false
				}
			}
			index, err := strconv.Atoi(token)
			if err != nil || index >= len(value) {
				return false
			}
			current = value[index]
		default:
			return false
		}
	}
	if expected.existsOnly {
		return true
	}
	if expected.typeName != "" {
		return jsonValueType(current) == expected.typeName
	}
	return reflect.DeepEqual(current, expected.value)
}

// Token decoding rejects duplicate object members rather than resolving an
// ambiguous pointer. Numbers retain their JSON spelling; no float64 rounding.
// Depth is bounded independently of body size for small but deeply nested JSON.
func decodeStrictJSON(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("invalid UTF-8")
	}
	if !validJSONUnicodeEscapes(data) {
		return nil, errors.New("invalid Unicode escape")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeJSONValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON data")
	}
	return value, nil
}

func decodeJSONValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, errors.New("JSON nesting exceeds 128 levels")
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, errors.New("invalid JSON object key")
			}
			if _, exists := object[key]; exists {
				return nil, errors.New("duplicate JSON object key")
			}
			value, err := decodeJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return nil, errors.New("incomplete JSON object")
		}
		return object, nil
	case json.Delim('['):
		array := make([]any, 0)
		for decoder.More() {
			value, err := decodeJSONValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return nil, errors.New("incomplete JSON array")
		}
		return array, nil
	default:
		if _, ok := token.(json.Delim); ok {
			return nil, errors.New("unexpected JSON delimiter")
		}
		return token, nil
	}
}
