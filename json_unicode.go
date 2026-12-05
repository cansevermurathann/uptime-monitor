package main

// encoding/json replaces unpaired UTF-16 surrogate escapes with U+FFFD. Check
// the original spelling first so strict comparisons never silently repair it.
// Raw UTF-8 and full JSON grammar are validated by the existing decoder.
func validJSONUnicodeEscapes(data []byte) bool {
	inString := false
	for i := 0; i < len(data); i++ {
		if data[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || data[i] != '\\' {
			continue
		}
		i++
		if i >= len(data) {
			return false
		}
		if data[i] != 'u' {
			continue
		} // Consume escaped quotes/backslashes as one unit.
		code, ok := jsonHexQuad(data, i+1)
		if !ok {
			return false
		}
		i += 4
		switch {
		case code >= 0xd800 && code <= 0xdbff:
			// A high surrogate must be immediately followed by a low surrogate escape.
			if i+6 >= len(data) || data[i+1] != '\\' || data[i+2] != 'u' {
				return false
			}
			low, ok := jsonHexQuad(data, i+3)
			if !ok || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		case code >= 0xdc00 && code <= 0xdfff:
			return false
		}
	}
	return true
}

func jsonHexQuad(data []byte, start int) (uint16, bool) {
	if start < 0 || start > len(data)-4 {
		return 0, false
	}
	var value uint16
	for _, c := range data[start : start+4] {
		value <<= 4
		switch {
		case c >= '0' && c <= '9':
			value |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			value |= uint16(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			value |= uint16(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return value, true
}
