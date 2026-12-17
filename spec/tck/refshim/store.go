package main

import (
	"strconv"
	"sync"
)

// ttl is a TTL argument: keep what is there, set N seconds, or remove it.
type ttlKind int

const (
	ttlKeep ttlKind = iota
	ttlSecs
	ttlNone
)

type ttl struct {
	kind ttlKind
	secs int64
}

var ttlNoneV = ttl{kind: ttlNone}

func secs(n int64) ttl { return ttl{ttlSecs, n} }

// backend is the storage primitive set a handler (FK-SPEC 13.1) is built on.
// Each method is atomic on its own. raw* bypass the handler's fault/stat layer.
type backend interface {
	get(k string) (string, bool, error)
	set(k, v string, t ttl) error
	getMulti(keys []string) (map[string]string, error)
	setNX(k, v string, t ttl) (bool, error)
	incr(k string, t ttl) (int64, error)
	setMulti(es []setEntry) error
	rawGet(k string) (string, bool, error)
	rawSet(k, v string) error
	rawTTL(k string) (*int64, error)
}

type setEntry struct {
	key, val string
	ttl      ttl
}

// handler adds call counting and fault injection around a backend.
type handler struct {
	mu    sync.Mutex
	name  string
	be    backend
	down  bool
	stats map[string]int
}

func newHandler(name string, be backend) *handler {
	return &handler{name: name, be: be, stats: map[string]int{}}
}

func (h *handler) enter(op string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stats[op]++
	if h.down {
		return &fkErr{"backend_unavailable", "handler " + h.name + " is down"}
	}
	return nil
}

func (h *handler) Get(k string) (string, bool, error) {
	if err := h.enter("get"); err != nil {
		return "", false, err
	}
	return h.be.get(k)
}
func (h *handler) Set(k, v string, t ttl) error {
	if err := h.enter("set"); err != nil {
		return err
	}
	return h.be.set(k, v, t)
}
func (h *handler) GetMulti(keys []string) (map[string]string, error) {
	if err := h.enter("get_multi"); err != nil {
		return nil, err
	}
	return h.be.getMulti(keys)
}
func (h *handler) SetNX(k, v string, t ttl) (bool, error) {
	if err := h.enter("set_nx"); err != nil {
		return false, err
	}
	return h.be.setNX(k, v, t)
}
func (h *handler) Incr(k string, t ttl) (int64, error) {
	if err := h.enter("incr"); err != nil {
		return 0, err
	}
	return h.be.incr(k, t)
}
func (h *handler) SetMulti(es []setEntry) error {
	if err := h.enter("set_multi"); err != nil {
		return err
	}
	return h.be.setMulti(es)
}

// ---- memory backend: honours TTLs against the shim clock ----

type memBackend struct {
	mu   sync.Mutex
	now  func() int64
	data map[string]entry
}

type entry struct {
	val string
	exp int64 // unix ms; 0 = none
}

func newMem(now func() int64) *memBackend { return &memBackend{now: now, data: map[string]entry{}} }

func (m *memBackend) live(k string) (entry, bool) {
	e, ok := m.data[k]
	if ok && e.exp != 0 && m.now() >= e.exp {
		delete(m.data, k)
		return entry{}, false
	}
	return e, ok
}

func (m *memBackend) expiry(t ttl) int64 {
	if t.kind != ttlSecs {
		return 0
	}
	return m.now() + t.secs*1000
}

func (m *memBackend) get(k string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.live(k)
	return e.val, ok, nil
}

func (m *memBackend) set(k, v string, t ttl) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[k] = entry{v, m.expiry(t)}
	return nil
}

func (m *memBackend) getMulti(keys []string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for _, k := range keys {
		if e, ok := m.live(k); ok {
			out[k] = e.val
		}
	}
	return out, nil
}

// setNX is atomic: it holds the lock across check and write.
func (m *memBackend) setNX(k, v string, t ttl) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.live(k); ok {
		return false, nil
	}
	m.data[k] = entry{v, m.expiry(t)}
	return true, nil
}

// incr is atomic. A missing key counts as 0 (result 1), as in Redis.
func (m *memBackend) incr(k string, t ttl) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.live(k)
	cur := int64(0)
	if ok {
		v, okv := parseVersion(e.val)
		if !okv || v == 9223372036854775807 {
			return 0, &fkErr{"not_integer", "value is not an integer or out of range"}
		}
		cur = v
	}
	e.val = strconv.FormatInt(cur+1, 10)
	switch t.kind {
	case ttlSecs:
		e.exp = m.expiry(t)
	case ttlNone:
		e.exp = 0
	}
	m.data[k] = e
	return cur + 1, nil
}

func (m *memBackend) setMulti(es []setEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range es {
		m.data[e.key] = entry{e.val, m.expiry(e.ttl)}
	}
	return nil
}

func (m *memBackend) rawGet(k string) (string, bool, error) { return m.get(k) }

func (m *memBackend) rawSet(k, v string) error { return m.set(k, v, ttlNoneV) }

func (m *memBackend) rawTTL(k string) (*int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.live(k)
	if !ok || e.exp == 0 {
		return nil, nil
	}
	r := e.exp - m.now()
	return &r, nil
}
