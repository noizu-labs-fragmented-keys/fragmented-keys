// Command refshim is a conformance shim (spec/tck/PROTOCOL.md) over a literal,
// implementation of FK-SPEC 2.0. It exists to prove that the spec
// and the TCK cases agree; it is not a library.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type keyDef struct {
	name, group string
	tags        []*tag
	ringPrefix  *string // 12.2: ring default prefix; the epoch is read at resolution
}

type spec struct {
	name, kind, instance string
	hasInstance          bool
	version              *int64
	prefix, handler      *string
}

type ring struct {
	name            string
	prefix, handler *string
	specs           []spec
}

type server struct {
	clock      atomic.Int64 // unix ms; <0 = system clock
	profile    string
	prefix     string
	epoch      int64
	stores     map[string]*handler
	ttlDefault ttl
	ttlKinds   map[string]ttl
	tags       map[string]*tag
	keys       map[string]*keyDef
	rings      map[string]*ring
}

func newServer() *server {
	s := &server{}
	s.reset()
	return s
}

func (s *server) now() int64 {
	if c := s.clock.Load(); c >= 0 {
		return c
	}
	return time.Now().UnixMilli()
}

func (s *server) reset() {
	s.clock.Store(-1)
	s.profile, s.prefix, s.epoch = "fk2", "", 1
	s.stores = map[string]*handler{"default": newHandler("default", newMem(s.now))}
	s.ttlDefault, s.ttlKinds = secs(21*24*3600), map[string]ttl{} // 13.8
	s.tags, s.keys, s.rings = map[string]*tag{}, map[string]*keyDef{}, map[string]*ring{}
}

func (s *server) handlerByName(n string) (*handler, error) {
	if n == "" {
		n = "default"
	}
	h, ok := s.stores[n]
	if !ok {
		return nil, ferr("unknown_ref", "no handler %q", n)
	}
	return h, nil
}

func (s *server) handlerFor(t *tag) (*handler, error) { return s.handlerByName(t.handler) }

// ---- parameter helpers: panic with *fkErr, recovered in handle ----

type params map[string]any

func bad(f string, a ...any) { panic(ferr("bad_request", f, a...)) }

func (p params) has(k string) bool { _, ok := p[k]; return ok && p[k] != nil }

// flushParam reads store.use's optional boolean "flush" (default true).
func flushParam(p params) bool {
	if !p.has("flush") {
		return true
	}
	f, ok := p["flush"].(bool)
	if !ok {
		bad("flush must be a boolean")
	}
	return f
}

func (p params) str(k string) string {
	v, ok := p[k]
	if !ok {
		bad("missing %q", k)
	}
	s, ok := v.(string)
	if !ok {
		bad("%q must be a string", k)
	}
	return s
}

func (p params) optStr(k string) *string {
	if !p.has(k) {
		return nil
	}
	s := p.str(k)
	return &s
}

func (p params) strOr(k, d string) string {
	if s := p.optStr(k); s != nil {
		return *s
	}
	return d
}

func (p params) integer(k string) int64 {
	n, ok := p[k].(json.Number)
	if !ok {
		bad("%q must be an integer", k)
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		bad("%q must be an integer", k)
	}
	return v
}

func (p params) optInt(k string) *int64 {
	if !p.has(k) {
		return nil
	}
	v := p.integer(k)
	return &v
}

// version accepts an integer or canonical string (PROTOCOL.md section 1).
func (p params) version(k string) *int64 {
	if !p.has(k) {
		return nil
	}
	var text string
	switch x := p[k].(type) {
	case json.Number:
		text = string(x)
	case string:
		text = x
	default:
		panic(ferr("invalid_input", "%q is not a version", k))
	}
	v, ok := parseVersion(text)
	if !ok {
		panic(ferr("invalid_input", "%q is not a valid int64 version", text))
	}
	return &v
}

func parseTTL(v any) ttl {
	switch x := v.(type) {
	case json.Number:
		n, err := strconv.ParseInt(string(x), 10, 64)
		if err != nil || n < 0 {
			bad("ttl must be a non-negative integer or \"none\"")
		}
		return secs(n)
	case string:
		if x == "none" {
			return ttlNoneV
		}
	}
	bad("ttl must be a non-negative integer or \"none\"")
	return ttl{}
}

// ttlOpt: absent means keep/none depending on the call.
func (p params) ttlOpt(k string) ttl {
	if !p.has(k) {
		return ttl{}
	}
	return parseTTL(p[k])
}

func (p params) ttlPtr(k string) *ttl {
	if !p.has(k) {
		return nil
	}
	t := parseTTL(p[k])
	return &t
}

func (p params) strs(k string) []string {
	l, ok := p[k].([]any)
	if !ok {
		bad("%q must be an array", k)
	}
	out := make([]string, len(l))
	for i, x := range l {
		if out[i], ok = x.(string); !ok {
			bad("%q must hold strings", k)
		}
	}
	return out
}

func (s *server) tag(p params, k string) *tag {
	t, ok := s.tags[p.str(k)]
	if !ok {
		panic(ferr("unknown_ref", "no tag %q", p.str(k)))
	}
	return t
}

func (s *server) key(name string) *keyDef {
	k, ok := s.keys[name]
	if !ok {
		panic(ferr("unknown_ref", "no key %q", name))
	}
	return k
}

func (s *server) store(p params) *handler {
	h, err := s.handlerByName(p.strOr("handler", "default"))
	if err != nil {
		panic(err)
	}
	return h
}

// withEpoch implements 12.1/12.2: the epoch constant tag is added unless the
// key already carries a tag named epoch with instance global; its version and
// prefix are read now (resolution time), not when the key was built.
func (s *server) withEpoch(k *keyDef) []*tag {
	for _, t := range k.tags {
		if t.name == "epoch" && t.instance == "global" {
			return k.tags
		}
	}
	pfx := s.prefix
	if k.ringPrefix != nil {
		pfx = *k.ringPrefix
	}
	e := &tag{constant: true, name: "epoch", instance: "global", prefix: pfx, version: s.epoch, handler: "default"}
	return append(append([]*tag(nil), k.tags...), e)
}

func rawTag(t *tag) string { return t.name + "_" + t.instance + t.prefix }

// ---- derivation ----

func (s *server) composite(k *keyDef) (string, []resolved, error) {
	if err := checkUTF8(k.name, k.group); err != nil {
		return "", nil, err
	}
	if s.profile == "fk1" {
		return compositeFK1(k.name, k.group, k.tags), nil, nil
	}
	if k.name == "" {
		return "", nil, ferr("invalid_input", "key name must not be empty")
	}
	rs, err := s.resolve(s.withEpoch(k))
	if err != nil {
		return "", nil, err
	}
	return compositeFK2(k.name, k.group, rs), rs, nil
}

func (s *server) newTag(p params, constant bool, pfx, handler *string) *tag {
	t := &tag{constant: constant, name: p.str("name"), instance: p.strOr("instance", "")}
	t.prefix = s.prefix
	if pfx != nil {
		t.prefix = *pfx
	}
	if v := p.optStr("prefix"); v != nil { // 4.3: explicit > ring > process
		t.prefix = *v
	}
	t.handler = "default"
	if handler != nil {
		t.handler = *handler
	}
	if v := p.optStr("handler"); v != nil {
		t.handler = *v
	}
	if err := checkUTF8(t.name, t.instance, t.prefix); err != nil {
		panic(err)
	}
	if s.profile == "fk1" {
		if !p.has("version_text") {
			panic(ferr("unsupported", "FK/1 tags need version_text"))
		}
		t.text, t.hasText = p.str("version_text"), true
		return t
	}
	if t.name == "" {
		panic(ferr("invalid_input", "tag name must not be empty"))
	}
	if constant {
		t.version = 1
		if v := p.version("version"); v != nil {
			t.version = *v
		}
	}
	return t
}

func (s *server) ringKey(p params) *keyDef {
	r, ok := s.rings[p.str("ring")]
	if !ok {
		panic(ferr("unknown_ref", "no ring %q", p.str("ring")))
	}
	inst := map[string]string{}
	if m, ok := p["instances"].(map[string]any); ok {
		for k, v := range m {
			inst[k], _ = v.(string)
		}
	}
	k := &keyDef{name: r.name, group: p.strOr("group", "")}
	for _, sp := range r.specs {
		// 11.4: tag spec > ring default > process default > built-in.
		pfx, h := r.prefix, r.handler
		if sp.prefix != nil {
			pfx = sp.prefix
		}
		if sp.handler != nil {
			h = sp.handler
		}
		t := &tag{constant: sp.kind == "constant", name: sp.name, handler: "default", prefix: s.prefix}
		if pfx != nil {
			t.prefix = *pfx
		}
		if h != nil {
			t.handler = *h
		}
		switch { // 11.5
		case sp.hasInstance:
			t.instance = sp.instance
		default:
			if v, ok := inst[sp.name]; ok {
				t.instance = v
			} else if !t.constant {
				panic(ferr("bad_request", "no instance for tag %q", sp.name))
			}
		}
		if t.constant {
			t.version = 1
			if sp.version != nil {
				t.version = *sp.version
			}
		}
		if err := checkUTF8(t.name, t.instance, t.prefix); err != nil {
			panic(err)
		}
		k.tags = append(k.tags, t)
	}
	k.ringPrefix = r.prefix // 11.6
	return k
}

func (s *server) parallel(n int64, f func() error) error {
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := int64(0); i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- f() }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func (s *server) handle(op string, p params) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			if fe, ok := r.(*fkErr); ok {
				res, err = nil, fe
				return
			}
			panic(r)
		}
	}()
	fk1 := s.profile == "fk1"
	needFK2 := func() {
		if fk1 {
			panic(ferr("unsupported", "%s is not available under FK/1", op))
		}
	}
	vs := func(v int64, e error) (any, error) {
		if e != nil {
			return nil, e
		}
		return strconv.FormatInt(v, 10), nil
	}
	switch op {
	case "hello":
		return map[string]any{"implementation": "fk-refshim", "version": "0.1.0", "protocol": "fk-tck/1",
			"profiles": map[string]any{"fk1": []string{"core"}, "fk2": []string{"core", "storage", "metadata"}},
			"stores":   []string{"memory", "redis"}}, nil
	case "reset":
		s.reset()
		return nil, nil
	case "profile.set":
		pr := p.str("profile")
		if pr != "fk1" && pr != "fk2" {
			return nil, ferr("unsupported", "profile %q", pr)
		}
		s.profile = pr
		return nil, nil
	case "clock.set":
		if p.has("ms") {
			s.clock.Store(p.integer("ms"))
		} else {
			t, e := time.Parse(time.RFC3339Nano, p.str("iso"))
			if e != nil {
				return nil, ferr("bad_request", "bad iso time: %v", e)
			}
			s.clock.Store(t.UnixMilli())
		}
		return nil, nil
	case "config.set":
		if v := p.optStr("prefix"); v != nil {
			s.prefix = *v
		}
		if v := p.optInt("epoch"); v != nil {
			s.epoch = *v
		}
		if p.has("version_ttl_default") {
			s.ttlDefault = parseTTL(p["version_ttl_default"])
		}
		if kinds, ok := p["version_ttl_kinds"].(map[string]any); ok {
			s.ttlKinds = map[string]ttl{}
			for name, v := range kinds {
				s.ttlKinds[name] = parseTTL(v)
			}
		}
		return nil, nil
	case "bye":
		return nil, nil

	case "store.use":
		n := p.strOr("name", "default")
		switch p.str("kind") {
		case "memory":
			s.stores[n] = newHandler(n, newMem(s.now))
		case "redis":
			rb, e := dialRedis(p.str("addr"), p.integer("db"), flushParam(p))
			if e != nil {
				return nil, e
			}
			s.stores[n] = newHandler(n, rb)
		default:
			return nil, ferr("unsupported", "store kind %q", p.str("kind"))
		}
		return nil, nil
	case "store.set":
		return nil, s.store(p).Set(p.str("key"), p.str("value"), p.ttlOpt("ttl_s"))
	case "store.get":
		v, ok, e := s.store(p).Get(p.str("key"))
		if e != nil || !ok {
			return nil, e
		}
		return v, nil
	case "store.get_multi":
		m, e := s.store(p).GetMulti(p.strs("keys"))
		if e != nil {
			return nil, e
		}
		return m, nil
	case "store.set_nx":
		return s.store(p).SetNX(p.str("key"), p.str("value"), p.ttlOpt("ttl_s"))
	case "store.incr":
		return vs(s.store(p).Incr(p.str("key"), p.ttlOpt("ttl_s")))
	case "store.raw_get":
		v, ok, e := s.store(p).be.rawGet(p.str("key"))
		if e != nil || !ok {
			return nil, e
		}
		return v, nil
	case "store.raw_ttl":
		v, e := s.store(p).be.rawTTL(p.str("key"))
		if e != nil || v == nil {
			return nil, e
		}
		return *v, nil
	case "store.raw_set":
		return nil, s.store(p).be.rawSet(p.str("key"), p.str("value"))
	case "store.stats":
		h := s.store(p)
		h.mu.Lock()
		defer h.mu.Unlock()
		out := map[string]any{}
		for _, k := range []string{"get", "set", "set_nx", "incr", "get_multi", "set_multi"} {
			out[k] = h.stats[k]
		}
		return out, nil
	case "store.stats_reset":
		hs := []*handler{}
		if p.has("handler") {
			hs = append(hs, s.store(p))
		} else {
			for _, h := range s.stores {
				hs = append(hs, h)
			}
		}
		for _, h := range hs {
			h.mu.Lock()
			h.stats = map[string]int{}
			h.mu.Unlock()
		}
		return nil, nil
	case "store.fault":
		h := s.store(p)
		h.mu.Lock()
		h.down, _ = p["down"].(bool)
		h.mu.Unlock()
		return nil, nil

	case "tag.standard", "tag.constant", "tag.epoch":
		constant := op != "tag.standard"
		if op == "tag.epoch" {
			needFK2()
			p["name"], p["instance"] = "epoch", "global"
			if !p.has("version") {
				p["version"] = json.Number(strconv.FormatInt(s.epoch, 10))
			}
		}
		t := s.newTag(p, constant, nil, nil)
		s.tags[p.str("ref")] = t
		if fk1 {
			return map[string]any{"rendered": rawTag(t)}, nil
		}
		return map[string]any{"rendered": t.rendered()}, nil
	case "tag.version":
		needFK2()
		t := s.tag(p, "tag")
		return vs(s.resolveOne(t))
	case "tag.increment":
		needFK2()
		return vs(s.increment(s.tag(p, "tag"), p.ttlPtr("ttl")))
	case "tag.reset":
		needFK2()
		return vs(s.resetTag(s.tag(p, "tag"), p.ttlPtr("ttl")))
	case "tag.seed":
		needFK2()
		t := s.tag(p, "tag")
		if t.constant {
			return strconv.FormatInt(t.version, 10), nil
		}
		return vs(s.seedAndRead(t, p.optStr("plant")))
	case "tag.increment_parallel":
		needFK2()
		t, times := s.tag(p, "tag"), p.integer("times")
		return nil, s.parallel(p.integer("workers"), func() error {
			for i := int64(0); i < times; i++ {
				if _, e := s.increment(t, nil); e != nil {
					return e
				}
			}
			return nil
		})
	case "tag.version_parallel":
		needFK2()
		t := s.tag(p, "tag")
		var mu sync.Mutex
		seen := map[int64]bool{}
		e := s.parallel(p.integer("workers"), func() error {
			v, e := s.resolveOne(t)
			mu.Lock()
			seen[v] = true
			mu.Unlock()
			return e
		})
		return map[string]any{"distinct": len(seen)}, e

	case "key.new":
		k := &keyDef{name: p.str("name"), group: p.strOr("group", "")}
		for _, r := range p.strs("tags") {
			t, ok := s.tags[r]
			if !ok {
				return nil, ferr("unknown_ref", "no tag %q", r)
			}
			k.tags = append(k.tags, t)
		}
		s.keys[p.str("ref")] = k
		return map[string]any{}, nil
	case "key.raw":
		c, _, e := s.composite(s.key(p.str("key")))
		return c, e
	case "key.digest":
		c, _, e := s.composite(s.key(p.str("key")))
		if e != nil {
			return nil, e
		}
		return digest(c), nil
	case "key.vtags": // Section 10
		needFK2()
		k := s.key(p.str("key"))
		_, rs, e := s.composite(k)
		if e != nil {
			return nil, e
		}
		vt, sk := []string{}, []string{}
		for _, r := range rs {
			vt = append(vt, r.t.name+":"+r.t.instance+"@v"+strconv.FormatInt(r.v, 10))
			sk = append(sk, r.t.name+":"+r.t.instance)
		}
		return map[string]any{"vtags": vt, "surrogate_keys": sk}, nil

	case "ring.define":
		needFK2()
		r := &ring{name: p.str("name")}
		if d, ok := p["defaults"].(map[string]any); ok {
			dp := params(d)
			r.prefix, r.handler = dp.optStr("prefix"), dp.optStr("handler")
		}
		seen := map[string]bool{}
		specs, _ := p["tags"].([]any)
		for _, x := range specs {
			m, _ := x.(map[string]any)
			sp := params(m)
			e := spec{name: sp.str("name"), kind: sp.strOr("kind", "standard"), version: sp.version("version"),
				prefix: sp.optStr("prefix"), handler: sp.optStr("handler")}
			if sp.has("instance") {
				e.instance, e.hasInstance = sp.str("instance"), true
			}
			if e.name == "" || seen[e.name] {
				return nil, ferr("invalid_input", "ring tag names must be non-empty and unique")
			}
			seen[e.name] = true
			r.specs = append(r.specs, e)
		}
		s.rings[p.str("ring")] = r
		return map[string]any{}, nil
	case "ring.key":
		needFK2()
		s.keys[p.str("ref")] = s.ringKey(p)
		return map[string]any{}, nil

	case "meta.put": // Section 16
		needFK2()
		c, _, e := s.composite(s.key(p.str("key")))
		if e != nil {
			return nil, e
		}
		d, ttlv := digest(c), p.optInt("ttl_s")
		ttlJSON, et := "null", ttlNoneV
		if ttlv != nil {
			ttlJSON, et = strconv.FormatInt(*ttlv, 10), secs(*ttlv)
		}
		meta := `{"stored_at":` + jsonStr(isoSeconds(s.now())) + `,"origin_request_id":` +
			jsonStr(p.str("origin_request_id")) + `,"ttl_s":` + ttlJSON + `}`
		e = s.store(p).SetMulti([]setEntry{{d, p.str("value"), et}, {d + ":meta", meta, et}})
		return map[string]any{"digest": d}, e
	case "meta.get":
		needFK2()
		var ds, ks []string
		for _, r := range p.strs("keys") {
			c, _, e := s.composite(s.key(r))
			if e != nil {
				return nil, e
			}
			d := digest(c)
			ds = append(ds, d)
			ks = append(ks, d, d+":meta")
		}
		got, e := s.store(p).GetMulti(ks) // one round trip (16.4)
		if e != nil {
			return nil, e
		}
		out := []any{}
		for _, d := range ds {
			v, ok := got[d]
			if !ok { // 16.5: sidecar without value is a miss
				out = append(out, map[string]any{"value": nil, "meta": nil})
				continue
			}
			out = append(out, map[string]any{"value": v, "meta": parseMeta(got[d+":meta"])})
		}
		return out, nil
	}
	return nil, ferr("unsupported", "unknown op %q", op)
}

// parseMeta applies 16.5: anything unusable is "metadata absent".
func parseMeta(raw string) any {
	if raw == "" {
		return nil
	}
	var m map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&m) != nil {
		return nil
	}
	_, a := m["stored_at"].(string)
	_, b := m["origin_request_id"].(string)
	t, has := m["ttl_s"]
	if _, isNum := t.(json.Number); !a || !b || !has || (t != nil && !isNum) {
		return nil
	}
	return m
}

func main() {
	s := newServer()
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	out := bufio.NewWriter(os.Stdout)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var req map[string]any
			d := json.NewDecoder(bytes.NewReader(line))
			d.UseNumber()
			resp := map[string]any{}
			if e := d.Decode(&req); e != nil {
				resp["ok"], resp["error"] = false, map[string]any{"code": "bad_request", "message": e.Error()}
			} else {
				resp["id"] = req["id"]
				op, _ := req["op"].(string)
				res, e := s.handle(op, params(req))
				if e != nil {
					fe, ok := e.(*fkErr)
					if !ok {
						fe = &fkErr{"internal", e.Error()}
					}
					resp["ok"], resp["error"] = false, map[string]any{"code": fe.code, "message": fe.msg}
				} else {
					resp["ok"], resp["result"] = true, res
				}
				if op == "bye" {
					writeLine(out, resp)
					return
				}
			}
			writeLine(out, resp)
		}
		if err != nil {
			return
		}
	}
}

func writeLine(w *bufio.Writer, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal:", err)
		return
	}
	w.Write(b)
	w.WriteByte('\n')
	w.Flush()
}
