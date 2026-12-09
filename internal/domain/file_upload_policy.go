package domain

import (
	"mime"
	"strings"
)

const MarkdownMIME = "text/markdown"

func FileUploadTypes(raw string) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range strings.Split(raw, ",") {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" && !seen[value] {
			result = append(result, value)
			seen[value] = true
		}
	}
	return result
}

func ValidFileUploadTypes(raw string) bool {
	if len(raw) > 2048 {
		return false
	}
	for _, value := range FileUploadTypes(raw) {
		if value == "*" {
			continue
		}
		parsed, params, err := mime.ParseMediaType(value)
		typ, subtype, found := strings.Cut(parsed, "/")
		if err != nil || len(params) > 0 || !found || strings.Contains(typ, "*") ||
			(strings.Contains(subtype, "*") && subtype != "*") {
			return false
		}
	}
	return true
}

func FileTypeAllowed(raw, contentType string) bool {
	typ, _, _ := strings.Cut(contentType, "/")
	for _, allowed := range FileUploadTypes(raw) {
		// Preserve uploads that were accepted as plain text before Markdown
		// received its own MIME type.
		if allowed == "*" || allowed == contentType || allowed == typ+"/*" ||
			(contentType == MarkdownMIME && allowed == "text/plain") {
			return true
		}
	}
	return false
}
