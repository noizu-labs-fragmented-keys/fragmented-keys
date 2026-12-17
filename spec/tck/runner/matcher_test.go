package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func dec(t *testing.T, s string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMatch(t *testing.T) {
	cases := []struct {
		name, expect, actual string
		ok                   bool
	}{
		{"string eq", `"a"`, `"a"`, true},
		{"string ne", `"a"`, `"b"`, false},
		{"string vs number", `"1"`, `1`, false},
		{"null", `null`, `null`, true},
		{"null vs value", `null`, `0`, false},
		{"bool", `true`, `true`, true},
		{"number forms", `1`, `1.0`, true},
		{"big number exact", `9223372036854775807`, `9223372036854775807`, true},
		{"big number differs", `9223372036854775807`, `9223372036854775806`, false},
		{"array eq", `[1,"a"]`, `[1,"a"]`, true},
		{"array order", `[1,2]`, `[2,1]`, false},
		{"array length", `[1]`, `[1,2]`, false},
		{"object eq", `{"a":1,"b":[true]}`, `{"b":[true],"a":1}`, true},
		{"object extra key", `{"a":1}`, `{"a":1,"b":2}`, false},
		{"object missing key", `{"a":1,"b":2}`, `{"a":1}`, false},
		{"any matches null", `{"$any":true}`, `null`, true},
		{"any matches object", `{"$any":true}`, `{"x":1}`, true},
		{"any nested", `{"a":{"$any":true},"b":2}`, `{"a":"zz","b":2}`, true},
		{"regex match", `{"$regex":"^[0-9a-f]{32}$"}`, `"0123456789abcdef0123456789abcdef"`, true},
		{"regex upper", `{"$regex":"^[0-9a-f]{32}$"}`, `"0123456789ABCDEF0123456789abcdef"`, false},
		{"regex unanchored", `{"$regex":"bc"}`, `"abcd"`, true},
		{"regex non-string", `{"$regex":"1"}`, `1`, false},
		{"regex in array", `[{"$regex":"^a"},"b"]`, `["ab","b"]`, true},
		{"range inside", `{"$range":[10,20]}`, `15`, true},
		{"range edge", `{"$range":[10,20]}`, `20`, true},
		{"range outside", `{"$range":[10,20]}`, `21`, false},
		{"range non-number", `{"$range":[10,20]}`, `"15"`, false},
		{"range null", `{"$range":[10,20]}`, `null`, false},
		{"object type mismatch", `{"a":1}`, `[1]`, false},
	}
	for _, c := range cases {
		got := match(dec(t, c.expect), dec(t, c.actual), "$")
		if (got == "") != c.ok {
			t.Errorf("%s: ok=%v but reason=%q", c.name, c.ok, got)
		}
	}
}

func TestMatchPath(t *testing.T) {
	got := match(dec(t, `{"a":[1,{"b":"x"}]}`), dec(t, `{"a":[1,{"b":"y"}]}`), "$")
	if !strings.HasPrefix(got, "$.a[1].b:") {
		t.Fatalf("path not reported: %q", got)
	}
}
