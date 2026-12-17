package main

import (
	"bufio"
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestRoute(t *testing.T) {
	cases := []struct {
		shim any
		swap bool
		want []string
		bad  bool
	}{
		{"a", false, []string{"a"}, false},
		{"b", false, []string{"b"}, false},
		{"a", true, []string{"b"}, false},
		{"b", true, []string{"a"}, false},
		{"both", false, []string{"a", "b"}, false},
		{"both", true, []string{"a", "b"}, false},
		{"c", false, nil, true},
		{nil, false, nil, true},
	}
	for _, c := range cases {
		step := map[string]any{"op": "x"}
		if c.shim != nil {
			step["shim"] = c.shim
		}
		got, err := route(step, c.swap)
		if (err != nil) != c.bad || !reflect.DeepEqual(got, c.want) {
			t.Errorf("route(%v, swap=%v) = %v, %v", c.shim, c.swap, got, err)
		}
	}
}

func TestRespCommand(t *testing.T) {
	got := string(respCommand("SELECT", "15"))
	if got != "*2\r\n$6\r\nSELECT\r\n$2\r\n15\r\n" {
		t.Fatalf("got %q", got)
	}
}

func TestRespReadStatus(t *testing.T) {
	for in, want := range map[string]string{"+OK\r\n": "OK", ":1\r\n": "1"} {
		got, err := respReadStatus(bufio.NewReader(strings.NewReader(in)))
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := respReadStatus(bufio.NewReader(bytes.NewReader([]byte("-ERR no\r\n")))); err == nil {
		t.Error("error reply should be an error")
	}
}

func TestInteropAvailable(t *testing.T) {
	h := map[string]any{"profiles": map[string]any{"fk2": []any{"core", "storage"}}, "stores": []any{"memory", "redis"}}
	if w := interopAvailable(h, testCase{Profile: "fk2", Level: "storage"}); w != "" {
		t.Error(w)
	}
	if w := interopAvailable(h, testCase{Profile: "fk2", Level: "metadata"}); w == "" {
		t.Error("metadata should be unavailable")
	}
	h["stores"] = []any{"memory"}
	if w := interopAvailable(h, testCase{Profile: "fk2", Level: "core"}); w == "" {
		t.Error("no redis should be unavailable")
	}
}
