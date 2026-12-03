package jsonx

import (
	"strings"
	"testing"
)

func TestParseNestedDocument(t *testing.T) {
	input := `{"id":7,"method":"Runtime.evaluate","params":{"expression":"6*7","returnByValue":true,"depth":null},` +
		`"result":{"items":[1,2.5,-3e2,false,"ok"]}}`
	value, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	object, err := Object(value)
	if err != nil {
		t.Fatalf("object: %v", err)
	}
	if got := Int(Field(object, "id")); got != 7 {
		t.Fatalf("id = %d", got)
	}
	if got := String(Field(object, "method")); got != "Runtime.evaluate" {
		t.Fatalf("method = %q", got)
	}
	params, err := Object(Field(object, "params"))
	if err != nil {
		t.Fatalf("params: %v", err)
	}
	if got := String(Field(params, "expression")); got != "6*7" {
		t.Fatalf("expression = %q", got)
	}
	if !Bool(Field(params, "returnByValue")) {
		t.Fatal("returnByValue must be true")
	}
	if !IsNull(Field(params, "depth")) {
		t.Fatal("depth must be null")
	}
	result, err := Object(Field(object, "result"))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	items, ok := Field(result, "items").([]any)
	if !ok || len(items) != 5 {
		t.Fatalf("items = %#v", Field(result, "items"))
	}
	if got := Number(items[1]); got != 2.5 {
		t.Fatalf("items[1] = %v", got)
	}
	if got := Number(items[2]); got != -300 {
		t.Fatalf("items[2] = %v", got)
	}
	if items[3] != false {
		t.Fatalf("items[3] = %v", items[3])
	}
}

func TestParseStringEscapesAndSurrogatePairs(t *testing.T) {
	value, err := Parse([]byte(`"line\nnext\t\"quoted\" \\ \u041f\u0440\u0438\u0432\u0435\u0442 \ud83d\ude00"`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := "line\nnext\t\"quoted\" \\ Привет 😀"
	if got := String(value); got != want {
		t.Fatalf("string = %q, want %q", got, want)
	}
}

func TestEncodeIsStableAndEscapes(t *testing.T) {
	value := map[string]any{
		"z": "quote\" backslash\\ newline\n tab\t control\x01",
		"a": []any{int64(1), 2.5, true, nil},
	}
	first, err := Encode(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	second, err := Encode(value)
	if err != nil {
		t.Fatalf("encode twice: %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("encode is not stable:\n%s\n%s", first, second)
	}
	want := `{"a":[1,2.5,true,null],"z":"quote\" backslash\\ newline\n tab\t control\u0001"}`
	if string(first) != want {
		t.Fatalf("encoded = %s, want %s", first, want)
	}
}

func TestParseEncodeRoundTrip(t *testing.T) {
	input := `{"id":1,"sessionId":"abc","result":{"type":"number","value":42}}`
	value, err := Parse([]byte(input))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	encoded, err := Encode(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := `{"id":1,"result":{"type":"number","value":42},"sessionId":"abc"}`
	if string(encoded) != want {
		t.Fatalf("round trip = %s", encoded)
	}
}

func TestParseRejectsMalformedInput(t *testing.T) {
	cases := []string{
		``,
		`{`,
		`{"a":1`,
		`{"a" 1}`,
		`[1,]`,
		`{"a":01}`,
		`"unterminated`,
		`"bad \q escape"`,
		`{"a":1} trailing`,
		`tru`,
	}
	for _, input := range cases {
		if _, err := Parse([]byte(input)); err == nil {
			t.Fatalf("Parse(%q) must fail", input)
		} else if !strings.Contains(err.Error(), "jsonx:") {
			t.Fatalf("Parse(%q) error = %v", input, err)
		}
	}
}

func TestEncodeRejectsUnknownTypes(t *testing.T) {
	if _, err := Encode(struct{}{}); err == nil {
		t.Fatal("encoding a struct must fail without reflection")
	}
}
