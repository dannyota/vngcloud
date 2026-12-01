package transport

import (
	"strings"
	"testing"
)

func TestLegacyScreenedCookieError(t *testing.T) {
	err := checkRequestHeaders(Request{Headers: map[string]string{"Cookie": "value"}}, true)
	if err == nil || strings.Contains(err.Error(), "authorization") {
		t.Fatalf("error=%v", err)
	}
	if err := checkRequestHeaders(Request{Headers: map[string]string{"Authorization": "custom"}}, true); err != nil {
		t.Fatal(err)
	}
}
