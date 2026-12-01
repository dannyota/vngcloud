package transport

import (
	"strings"
	"unicode"
)

func safeWireHeaderValue(value string) bool {
	return strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}
