package transport

import (
	"net/http"
	"strings"
	"unicode/utf8"
)

// FilterObjectMetadata returns an empty string for unsafe object metadata.
func FilterObjectMetadata(value string, maxBytes int, credentials ...string) string {
	if maxBytes < 0 || len(value) > maxBytes || !utf8.ValidString(value) {
		return ""
	}
	for i := range len(value) {
		if value[i] < 0x20 || value[i] == 0x7f {
			return ""
		}
	}
	if RedactErrorText(value, credentials...) != value {
		return ""
	}
	return value
}

// ObjectScalarHeader filters one unambiguous object metadata header.
func ObjectScalarHeader(header http.Header, name string, maxBytes int, credentials ...string) string {
	value := ""
	seen := false
	for key, values := range header {
		if !strings.EqualFold(key, name) {
			continue
		}
		if seen || len(values) != 1 {
			return ""
		}
		seen = true
		value = values[0]
	}
	return FilterObjectMetadata(value, maxBytes, credentials...)
}
