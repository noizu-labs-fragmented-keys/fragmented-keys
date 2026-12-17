package main

// Literal implementation of FK-SPEC 2.0 (profile FK/2) and the derivation part
// of FK/1 (Appendix B). Section numbers refer to spec/fk-spec-2.md. This file
// is a proof that spec and cases agree, not a library.

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type fkErr struct{ code, msg string }

func (e *fkErr) Error() string { return e.code + ": " + e.msg }

func ferr(code, f string, a ...any) error { return &fkErr{code, fmt.Sprintf(f, a...)} }

// FK_EPOCH_MS is 2026-01-01T00:00:00Z (5.3).
const fkEpochMS int64 = 1767225600000

// seed implements 5.4.
func seed(nowMS int64) int64 { return (nowMS - fkEpochMS) * 10 }

// enc implements Section 7: only %, _ and : are replaced, in one pass.
var encoder = strings.NewReplacer("%", "%25", "_", "%5F", ":", "%3A")

func enc(s string) string { return encoder.Replace(s) }

// parseVersion implements 13.5 "valid version": canonical base-10 int64.
func parseVersion(s string) (int64, bool) {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || strconv.FormatInt(v, 10) != s {
		return 0, false
	}
	return v, true
}

type tag struct {
	constant bool
	name     string
	instance string
	prefix   string
	handler  string
	version  int64  // constants (FK/2)
	text     string // FK/1 version_text
	hasText  bool
}

// rendered implements 4.4.
func (t *tag) rendered() string { return enc(t.name) + "_" + enc(t.instance) + "_" + enc(t.prefix) }

// versionKey implements 13.2.
func (t *tag) versionKey() string { return "fk2:v:" + t.rendered() }

func checkUTF8(ss ...string) error {
	for _, s := range ss {
		if !utf8.ValidString(s) {
			return ferr("invalid_input", "text is not valid UTF-8")
		}
	}
	return nil
}

// canonical implements Section 6: sort by raw (name, instance, prefix) bytes
// (Go string comparison is bytewise), then collapse identities.
func canonical(tags []*tag) ([]*tag, error) {
	ts := append([]*tag(nil), tags...)
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if a.name != b.name {
			return a.name < b.name
		}
		if a.instance != b.instance {
			return a.instance < b.instance
		}
		return a.prefix < b.prefix
	})
	var out []*tag
	for _, t := range ts {
		if n := len(out); n > 0 {
			p := out[n-1]
			if p.name == t.name && p.instance == t.instance && p.prefix == t.prefix {
				if p.constant != t.constant || (p.constant && p.version != t.version) { // 6.3
					return nil, ferr("conflict", "tag %s/%s has conflicting definitions", t.name, t.instance)
				}
				continue
			}
		}
		out = append(out, t)
	}
	return out, nil
}

// seedAndRead is step 2 of 13.3: set_nx the seed, then read back.
func (s *server) seedAndRead(t *tag, plant *string) (int64, error) {
	h, err := s.handlerFor(t)
	if err != nil {
		return 0, err
	}
	if plant != nil { // tag.seed: a concurrent seeder wins the race
		if err := h.be.rawSet(t.versionKey(), *plant); err != nil {
			return 0, err
		}
	}
	if _, err := h.SetNX(t.versionKey(), strconv.FormatInt(seed(s.now()), 10), s.ttlFor(t)); err != nil {
		return 0, err
	}
	raw, ok, err := h.Get(t.versionKey())
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ferr("internal", "version key vanished after set_nx")
	}
	if v, ok := parseVersion(raw); ok {
		return v, nil
	}
	return s.legacyOverwrite(t, h)
}

// legacyOverwrite is 13.5: plain set of a fresh seed, then read back.
func (s *server) legacyOverwrite(t *tag, h *handler) (int64, error) {
	if err := h.Set(t.versionKey(), strconv.FormatInt(seed(s.now()), 10), s.ttlFor(t)); err != nil {
		return 0, err
	}
	raw, _, err := h.Get(t.versionKey())
	if err != nil {
		return 0, err
	}
	v, ok := parseVersion(raw)
	if !ok {
		return 0, ferr("internal", "version unreadable after legacy overwrite")
	}
	return v, nil
}

// resolveOne is 13.3.
func (s *server) resolveOne(t *tag) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	h, err := s.handlerFor(t)
	if err != nil {
		return 0, err
	}
	raw, ok, err := h.Get(t.versionKey())
	if err != nil {
		return 0, err
	}
	if !ok {
		return s.seedAndRead(t, nil)
	}
	if v, ok := parseVersion(raw); ok {
		return v, nil
	}
	return s.legacyOverwrite(t, h)
}

// increment is 13.4.
func (s *server) increment(t *tag, ov *ttl) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	h, err := s.handlerFor(t)
	if err != nil {
		return 0, err
	}
	eff := s.ttlFor(t) // 13.8: applied on seed and on increment
	if ov != nil {
		eff = *ov
	}
	if _, err := h.SetNX(t.versionKey(), strconv.FormatInt(seed(s.now()), 10), eff); err != nil {
		return 0, err
	}
	for attempt := 0; ; attempt++ {
		v, err := h.Incr(t.versionKey(), eff)
		if err == nil {
			return v, nil
		}
		if fe, ok := err.(*fkErr); !ok || fe.code != "not_integer" || attempt > 0 {
			return 0, err
		}
		raw, _, gerr := h.Get(t.versionKey())
		if gerr != nil {
			return 0, gerr
		}
		if _, valid := parseVersion(raw); valid {
			return 0, ferr("overflow", "version is at int64 maximum")
		}
		if _, err := s.legacyOverwrite(t, h); err != nil {
			return 0, err
		}
	}
}

// reset is 13.7.
func (s *server) resetTag(t *tag, ov *ttl) (int64, error) {
	if t.constant {
		return t.version, nil
	}
	v, err := s.resolveOne(t)
	if err != nil {
		return 0, err
	}
	eff := s.ttlFor(t)
	if ov != nil {
		eff = *ov
	}
	if sd := seed(s.now()); sd > v {
		h, _ := s.handlerFor(t)
		if err := h.Set(t.versionKey(), strconv.FormatInt(sd, 10), eff); err != nil {
			return 0, err
		}
		return sd, nil
	}
	h, _ := s.handlerFor(t)
	return h.Incr(t.versionKey(), eff)
}

type resolved struct {
	t *tag
	v int64
}

// resolve implements Sections 6, 13.3 and 13.6 for a key's tags.
func (s *server) resolve(tags []*tag) ([]resolved, error) {
	ts, err := canonical(tags)
	if err != nil {
		return nil, err
	}
	groups := map[string][]*tag{}
	var order []string
	for _, t := range ts {
		if t.constant {
			continue // 4.6, 13.6
		}
		if _, ok := groups[t.handler]; !ok {
			order = append(order, t.handler)
		}
		groups[t.handler] = append(groups[t.handler], t)
	}
	found := map[*tag]int64{}
	for _, name := range order { // one get_multi per handler group (13.6)
		h, err := s.handlerByName(name)
		if err != nil {
			return nil, err
		}
		var keys []string
		for _, t := range groups[name] {
			keys = append(keys, t.versionKey())
		}
		got, err := h.GetMulti(keys)
		if err != nil {
			return nil, err
		}
		for _, t := range groups[name] {
			if raw, ok := got[t.versionKey()]; ok {
				if v, ok := parseVersion(raw); ok {
					found[t] = v
				}
			}
		}
	}
	out := make([]resolved, 0, len(ts))
	for _, t := range ts {
		v := t.version
		if !t.constant {
			var ok bool
			if v, ok = found[t]; !ok {
				if v, err = s.resolveOne(t); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, resolved{t, v})
	}
	return out, nil
}

// compositeFK2 implements Section 8.
func compositeFK2(name, group string, rs []resolved) string {
	var b strings.Builder
	b.WriteString("fk2:" + enc(name) + "_" + enc(group))
	for _, r := range rs {
		b.WriteString(":t" + r.t.rendered() + ":v" + strconv.FormatInt(r.v, 10))
	}
	return b.String()
}

// compositeFK1 implements Appendix B.1: insertion order, no encoding.
func compositeFK1(name, group string, tags []*tag) string {
	var b strings.Builder
	b.WriteString(name + "_" + group)
	for _, t := range tags {
		b.WriteString(":t" + t.name + "_" + t.instance + t.prefix + ":v" + t.text)
	}
	return b.String()
}

// digest implements Section 9.
func digest(composite string) string {
	sum := md5.Sum([]byte(composite))
	return hex.EncodeToString(sum[:])
}

func isoSeconds(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05Z")
}

// jsonStr implements the escaping rule of 16.2.
func jsonStr(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r < 0x20:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// ttlFor implements the lookup order of 13.8: per-kind entry (kind = raw tag
// name), then the default. The table is in-process and static.
func (s *server) ttlFor(t *tag) ttl {
	if e, ok := s.ttlKinds[t.name]; ok {
		return e
	}
	return s.ttlDefault
}
