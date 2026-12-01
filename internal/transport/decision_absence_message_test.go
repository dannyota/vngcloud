package transport

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMessageIDAbsence(t *testing.T) {
	body := func(message string) string {
		b, err := json.Marshal(map[string]string{"message": message})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	prefix := strings.Repeat("x", 45) + " "
	valid := body(prefix + "server-1 not found")
	tests := []struct {
		name     string
		status   int
		id, body string
		want     AbsenceMatch
	}{
		{"valid", 404, "server-1", valid, Absent},
		{"non-404", http.StatusOK, "server-1", valid, NoAbsence},
		{"empty ID", 404, "", valid, AbsenceCandidate},
		{"wrong ID", 404, "server-2", valid, AbsenceCandidate},
		{"prefix ID", 404, "server-1", body(prefix + "server-12 not found"), AbsenceCandidate},
		{"suffix ID", 404, "server-1", body(prefix + "xserver-1 not found"), AbsenceCandidate},
		{"hyphen extension", 404, "server-1", body(prefix + "server-1-other not found"), AbsenceCandidate},
		{"underscore extension", 404, "server-1", body(prefix + "server-1_other not found"), AbsenceCandidate},
		{"extra field", 404, "server-1", `{"message":"` + prefix + `server-1 not found","other":1}`, AbsenceCandidate},
		{"duplicate key", 404, "server-1", `{"message":"` + prefix + `server-1 not found","message":"x"}`, AbsenceCandidate},
		{"wrong case", 404, "server-1", `{"Message":"` + prefix + `server-1 not found"}`, AbsenceCandidate},
		{"null message", 404, "server-1", `{"message":null}` + strings.Repeat(" ", 60), AbsenceCandidate},
		{"short body", 404, "server-1", body("server-1"), AbsenceCandidate},
		{"minimum length", 404, "server-1", body(strings.Repeat("x", 42) + " server-1"), Absent},
		{"below minimum", 404, "server-1", body(strings.Repeat("x", 41) + " server-1"), AbsenceCandidate},
		{"maximum length", 404, "server-1", body(strings.Repeat("x", 233) + " server-1"), Absent},
		{"above maximum", 404, "server-1", body(strings.Repeat("x", 234) + " server-1"), AbsenceCandidate},
		{"unicode adjacent", 404, "server-1", body(prefix + "éserver-1 not found"), AbsenceCandidate},
		{"trailing JSON", 404, "server-1", valid + `{}`, AbsenceCandidate},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MessageIDAbsence(tt.status, "application/json", []byte(tt.body), DecisionTarget{ResourceID: tt.id}); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
