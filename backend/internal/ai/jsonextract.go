package ai

import "strings"

// ExtractJSON pulls out the outermost {...} object. Models are told not to
// fence the JSON or add prose, and usually comply, but "usually" is not a
// contract, so the whole string is not trusted to parse as-is.
func ExtractJSON(content string) string {
	start := strings.IndexByte(content, '{')
	end := strings.LastIndexByte(content, '}')
	if start >= 0 && end > start {
		return content[start : end+1]
	}
	return strings.TrimSpace(content)
}
