package jsonresponse

import "testing"

func TestDeclaredField(t *testing.T) {
	schema := ExactSchema{Required: []string{"id"}, Fields: map[string]ExactSchema{"items": {Required: []string{"name"}}}, Aliases: map[string]string{"ID": "id"}, Ignored: []string{"extra"}, Open: true}
	for _, name := range []string{"id", "ID", "items"} {
		if _, ok := schema.DeclaredField(name); !ok {
			t.Fatalf("%s not declared", name)
		}
	}
	for _, name := range []string{"extra", "unknown"} {
		if _, ok := schema.DeclaredField(name); ok {
			t.Fatalf("%s incorrectly declared", name)
		}
	}
	child, _ := schema.DeclaredField("items")
	if _, ok := child.DeclaredField("name"); !ok {
		t.Fatal("nested name not declared")
	}
}
