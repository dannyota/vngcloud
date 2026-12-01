package jsonresponse

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

type decisionProjection struct {
	ProjectID string `json:"projectId"`
	Nested    struct {
		Name string `json:"name"`
	} `json:"nested"`
}

func TestDecisionExactDecode(t *testing.T) {
	schema := ExactSchema{Required: []string{"projectId", "nested"}, Fields: map[string]ExactSchema{"nested": {Required: []string{"name"}}}, Aliases: map[string]string{"project_id": "projectId"}, Ignored: []string{"extension"}}
	cases := []struct {
		name, input string
		ok          bool
	}{
		{"success", `{"projectId":"p","nested":{"name":"n"}}`, true},
		{"alias extension", `{"project_id":"p","nested":{"name":"n"},"extension":{"x":1}}`, true},
		{"lone case", `{"ProjectId":"p","nested":{"name":"n"}}`, false},
		{"nested case", `{"projectId":"p","nested":{"Name":"n"}}`, false},
		{"duplicates ignored", `{"projectId":"p","nested":{"name":"n"},"extension":{"x":1,"x":2}}`, false},
		{"alias duplicate", `{"projectId":"p","project_id":"q","nested":{"name":"n"}}`, false},
		{"trailing", `{"projectId":"p","nested":{"name":"n"}} {}`, false},
		{"utf8", "{\"projectId\":\"\xff\",\"nested\":{\"name\":\"n\"}}", false},
		{"wrong type", `{"projectId":1,"nested":{"name":"n"}}`, false},
		{"missing", `{"nested":{"name":"n"}}`, false},
		{"null", `{"projectId":null,"nested":{"name":"n"}}`, false},
		{"null root", `null`, false},
		{"unknown", `{"projectId":"p","nested":{"name":"n"},"other":1}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got decisionProjection
			err := DecodeExact([]byte(tc.input), &got, schema)
			if (err == nil) != tc.ok {
				t.Fatalf("error = %v; want success %v", err, tc.ok)
			}
			if tc.ok && (got.ProjectID != "p" || got.Nested.Name != "n") {
				t.Fatalf("decoded %+v", got)
			}
		})
	}
}

func TestOrdinaryDecodeAcceptsCaseVariant(t *testing.T) {
	var got decisionProjection
	if err := json.Unmarshal([]byte(`{"ProjectId":"p"}`), &got); err != nil || got.ProjectID != "p" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestExactRejectsNullArrayElementWithRequiredFields(t *testing.T) {
	var values []struct {
		ID string `json:"id"`
	}
	err := DecodeExact([]byte(`[null]`), &values, ExactSchema{Required: []string{"id"}})
	if err == nil {
		t.Fatalf("null element accepted: %+v", values)
	}
}

func TestExactDepthLimitIncludesIgnoredExtensions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		arrays int
		ok     bool
	}{{"at limit", 63, true}, {"above limit", 64, false}} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"extension":` + strings.Repeat("[", tc.arrays) + `0` + strings.Repeat("]", tc.arrays) + `}`)
			var out struct{}
			err := DecodeExact(raw, &out, ExactSchema{Open: true})
			if (err == nil) != tc.ok {
				t.Fatalf("error=%v want success=%v", err, tc.ok)
			}
		})
	}
}

func BenchmarkExactNestedWide(b *testing.B) {
	for _, count := range []int{1024, 4096} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			raw := []byte(`{"items":[` + strings.Repeat(`{"id":"synthetic-value"},`, count-1) + `{"id":"synthetic-value"}]}`)
			var out struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			}
			schema := ExactSchema{Required: []string{"items"}, Fields: map[string]ExactSchema{"items": {Required: []string{"id"}}}}
			b.SetBytes(int64(len(raw)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := DecodeExact(raw, &out, schema); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestExactRequiredFieldsApplyToMapValues(t *testing.T) {
	var out map[string]struct {
		ID string `json:"id"`
	}
	if err := DecodeExact([]byte(`{"first":{"id":"one"}}`), &out, ExactSchema{Required: []string{"id"}}); err != nil || out["first"].ID != "one" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

type mergingKey string

func (k *mergingKey) UnmarshalText([]byte) error { *k = "same"; return nil }

func TestExactRejectsShapeChanges(t *testing.T) {
	tests := []struct {
		name, raw string
		out       any
		schema    ExactSchema
	}{
		{"string null", `{"n":"null"}`, new(struct {
			N *int `json:"n,string"`
		}), ExactSchema{Required: []string{"n"}}},
		{"map key hook", `{"a":1,"b":2}`, new(map[mergingKey]int), ExactSchema{}},
		{"array extra", `[1,2]`, new([1]int), ExactSchema{}},
		{"array wrong extra", `[1,"bad"]`, new([1]int), ExactSchema{}},
		{"array missing", `[1]`, new([2]int), ExactSchema{}},
		{"surrogate key", `{"\ud800":1}`, new(map[string]int), ExactSchema{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := DecodeExact([]byte(tt.raw), tt.out, tt.schema); err == nil {
				t.Fatal("accepted invalid value")
			}
		})
	}
}

type absentHook string

func (*absentHook) UnmarshalJSON([]byte) error { return nil }

func TestExactRejectsAbsentHooks(t *testing.T) {
	for _, out := range []any{new(struct {
		Value absentHook `json:"value"`
	}), new(struct {
		Value map[mergingKey]int `json:"value"`
	})} {
		if err := DecodeExact([]byte(`{}`), out, ExactSchema{}); err == nil {
			t.Fatal("accepted absent hook")
		}
	}
}

func TestExactScreenedChecksIgnoredAndRawContent(t *testing.T) {
	for _, raw := range []string{`{"ignored":"secret"}`, `{"secret":0}`, `{"ignore":"secret"}`, `{"a":1,"b":2}`} {
		secret := "secret"
		if raw == `{"a":1,"b":2}` {
			secret = `1,"b"`
		}
		var out struct{}
		if err := DecodeExactScreened([]byte(raw), &out, ExactSchema{Open: true}, []string{secret}); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestExactScreenedQuotedStringFinalValue(t *testing.T) {
	out := struct {
		Value string `json:"value,string"`
	}{Value: "unchanged"}
	err := DecodeExactScreened([]byte(`{"value":"\"\\u0073ecret\""}`), &out, ExactSchema{}, []string{"secret"})
	if err == nil || out.Value != "unchanged" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	value := struct {
		Number float64 `json:"number,string"`
	}{Number: 42}
	err = DecodeExactScreened([]byte(`{"number":"1e3"}`), &value, ExactSchema{}, []string{"1000"})
	if err == nil || value.Number != 42 {
		t.Fatalf("out=%+v err=%v", value, err)
	}
}

func TestExactRejectsStringFieldKinds(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  string
		out  any
	}{
		{"bool", `{"value":"true"}`, new(struct {
			Value bool `json:"value,string"`
		})},
		{"int", `{"value":"12"}`, new(struct {
			Value *int `json:"value,string"`
		})},
		{"float", `{"value":"1.5"}`, new(struct {
			Value float64 `json:"value,string"`
		})},
		{"string", `{"value":"\"ok\""}`, new(struct {
			Value string `json:"value,string"`
		})},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := DecodeExact([]byte(tt.raw), tt.out, ExactSchema{}); err == nil {
				t.Fatal("accepted quoted projection")
			}
		})
	}
}
