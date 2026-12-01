package transport

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"danny.vn/vngcloud/internal/jsonresponse"
)

// MessageIDAbsence classifies a bounded message response naming the requested ID.
func MessageIDAbsence(status int, _ string, body []byte, target DecisionTarget) AbsenceMatch {
	id := target.ResourceID
	if status != http.StatusNotFound {
		return NoAbsence
	}
	if id == "" || len(body) < 65 || len(body) > 256 {
		return AbsenceCandidate
	}
	var response struct {
		Message string `json:"message"`
	}
	if jsonresponse.DecodeExact(body, &response, jsonresponse.ExactSchema{Required: []string{"message"}}) != nil {
		return AbsenceCandidate
	}
	for offset := 0; offset <= len(response.Message)-len(id); {
		index := strings.Index(response.Message[offset:], id)
		if index < 0 {
			break
		}
		index += offset
		end := index + len(id)
		before, _ := utf8.DecodeLastRuneInString(response.Message[:index])
		after, _ := utf8.DecodeRuneInString(response.Message[end:])
		if (index == 0 || !messageIDTokenRune(before)) && (end == len(response.Message) || !messageIDTokenRune(after)) {
			return Absent
		}
		offset = index + 1
	}
	return AbsenceCandidate
}

func messageIDTokenRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_'
}
