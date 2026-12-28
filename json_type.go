package main

import (
	"encoding/json"
	"errors"
)

// Type assertions validate changing values without coercion or a schema engine.
// Reuse strict decoding and pointer parsing so every JSON assertion has the
// same Unicode, duplicate-member, nesting and selector rules.
func parseJSONTypeExpectation(raw string) (*jsonExpectation, error) {
	invalid := errors.New("expect-json-type requires an object with string pointer and type fields, a valid JSON Pointer, one of object/array/string/number/boolean/null, and at most 64 KiB")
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
	typeName, ok := object["type"].(string)
	if !ok {
		return nil, invalid
	}
	switch typeName {
	case "object", "array", "string", "number", "boolean", "null":
	default:
		return nil, invalid
	}
	tokens, valid := parseJSONPointerTokens(pointer)
	if !valid {
		return nil, invalid
	}
	return &jsonExpectation{tokens: tokens, typeName: typeName}, nil
}

// Only values produced by decodeStrictJSON are classified. In particular,
// numbers retain their spelling and precision as json.Number, not float64.
func jsonValueType(value any) string {
	switch value.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	default:
		return ""
	}
}
