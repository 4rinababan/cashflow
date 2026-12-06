package ai

import "strings"

// ExtractJSON pulls out the first balanced {...} object. Models are told not
// to fence the JSON or add prose, and usually comply, but "usually" is not a
// contract, so the whole string is not trusted to parse as-is.
//
// Outside string literals it drops the Markdown characters models leak into
// otherwise valid JSON ('*' emphasis, '`' fences, '_'): none of them is valid
// JSON there, so removing them never changes a value, while text inside
// strings is kept byte for byte. It stops at the brace that closes the first
// object, so prose or a second object after it is ignored. An object that
// never closes (truncated output) is returned as far as it goes and still
// fails to parse, as before.
func ExtractJSON(content string) string {
	start := strings.IndexByte(content, '{')
	if start < 0 {
		return strings.TrimSpace(content)
	}
	var b strings.Builder
	depth := 0
	inString, escaped := false, false
	for i := start; i < len(content); i++ {
		c := content[i]
		if inString {
			b.WriteByte(c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '*', '`', '_':
			continue
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
		}
		b.WriteByte(c)
		if depth == 0 {
			break
		}
	}
	return b.String()
}
