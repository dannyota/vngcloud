package jsonresponse

import "testing"

func TestRequiredNull(t *testing.T) {
	schema := ExactSchema{RequiredNull: []string{"message"}}
	for _, tc := range []struct {
		body  string
		valid bool
	}{{`{"message":null}`, true}, {`{}`, false}, {`{"message":"x"}`, false}, {`{"Message":null}`, false}} {
		var out struct {
			Message *string `json:"message"`
		}
		err := DecodeExact([]byte(tc.body), &out, schema)
		if (err == nil) != tc.valid {
			t.Fatalf("body %s: %v", tc.body, err)
		}
	}
}

func TestDecodeExactScreenedAcrossTokens(t *testing.T) {
	raw := []byte(`{"a":"one","b":"two"}`)
	var out struct {
		A string `json:"a"`
		B string `json:"b"`
	}
	if err := DecodeExactScreened(raw, &out, ExactSchema{Required: []string{"a", "b"}}, []string{`one","b`}); err == nil {
		t.Fatal("accepted raw secret spanning tokens")
	}
	if err := DecodeExactScreened([]byte(`{"a":"s\u0065cret","b":"two"}`), &out, ExactSchema{Required: []string{"a", "b"}}, []string{"secret"}); err == nil {
		t.Fatal("accepted escaped secret")
	}
}
