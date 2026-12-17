package main

import (
	"fmt"
	"math/big"
	"regexp"
	"sort"
)

// match compares an expectation to an actual value (both decoded with
// json.Decoder.UseNumber). It returns "" on success or a path-qualified reason.
// See spec/tck/PROTOCOL.md section 6.
func match(expect, actual any, path string) string {
	if m, ok := expect.(map[string]any); ok && len(m) == 1 {
		if _, ok := m["$any"]; ok {
			return ""
		}
		if r, ok := m["$range"]; ok {
			lohi, ok := r.([]any)
			n, isNum := actual.(jsonNumber)
			if !ok || len(lohi) != 2 {
				return fmt.Sprintf("%s: $range needs [min,max]", path)
			}
			if !isNum {
				return fmt.Sprintf("%s: $range needs a number, got %s", path, kind(actual))
			}
			lo, _ := lohi[0].(jsonNumber)
			hi, _ := lohi[1].(jsonNumber)
			x, _ := new(big.Rat).SetString(string(n))
			l, _ := new(big.Rat).SetString(string(lo))
			h, _ := new(big.Rat).SetString(string(hi))
			if x == nil || l == nil || h == nil || x.Cmp(l) < 0 || x.Cmp(h) > 0 {
				return fmt.Sprintf("%s: %s is outside [%s,%s]", path, n, lo, hi)
			}
			return ""
		}
		if p, ok := m["$regex"]; ok {
			pat, ok := p.(string)
			if !ok {
				return fmt.Sprintf("%s: $regex pattern must be a string", path)
			}
			s, ok := actual.(string)
			if !ok {
				return fmt.Sprintf("%s: $regex needs a string, got %s", path, kind(actual))
			}
			re, err := regexp.Compile(pat)
			if err != nil {
				return fmt.Sprintf("%s: bad $regex: %v", path, err)
			}
			if !re.MatchString(s) {
				return fmt.Sprintf("%s: %q does not match /%s/", path, s, pat)
			}
			return ""
		}
	}
	switch e := expect.(type) {
	case nil:
		if actual != nil {
			return fmt.Sprintf("%s: expected null, got %s", path, kind(actual))
		}
	case bool:
		if a, ok := actual.(bool); !ok || a != e {
			return fmt.Sprintf("%s: expected %v, got %v", path, e, actual)
		}
	case string:
		if a, ok := actual.(string); !ok || a != e {
			return fmt.Sprintf("%s: expected %q, got %v", path, e, show(actual))
		}
	case jsonNumber:
		a, ok := actual.(jsonNumber)
		if !ok || !numEq(string(e), string(a)) {
			return fmt.Sprintf("%s: expected number %s, got %v", path, e, show(actual))
		}
	case []any:
		a, ok := actual.([]any)
		if !ok {
			return fmt.Sprintf("%s: expected array, got %s", path, kind(actual))
		}
		if len(a) != len(e) {
			return fmt.Sprintf("%s: expected %d elements, got %d", path, len(e), len(a))
		}
		for i := range e {
			if r := match(e[i], a[i], fmt.Sprintf("%s[%d]", path, i)); r != "" {
				return r
			}
		}
	case map[string]any:
		a, ok := actual.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: expected object, got %s", path, kind(actual))
		}
		keys := make([]string, 0, len(e))
		for k := range e {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			av, ok := a[k]
			if !ok {
				return fmt.Sprintf("%s: missing key %q", path, k)
			}
			if r := match(e[k], av, path+"."+k); r != "" {
				return r
			}
		}
		for k := range a {
			if _, ok := e[k]; !ok {
				return fmt.Sprintf("%s: unexpected key %q", path, k)
			}
		}
	default:
		return fmt.Sprintf("%s: unsupported expectation type %T", path, expect)
	}
	return ""
}

func numEq(a, b string) bool {
	x, ok1 := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	return ok1 && ok2 && x.Cmp(y) == 0
}

func kind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case jsonNumber:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

func show(v any) string {
	if s, ok := v.(string); ok {
		return fmt.Sprintf("%q", s)
	}
	return fmt.Sprintf("%v (%s)", v, kind(v))
}
