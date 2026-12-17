package main

import (
	"strconv"
	"sync"
)

// memStore is a handler (FK-SPEC 13.1) over a map. TTLs follow the driver clock.
type memStore struct {
	mu    sync.Mutex
	name  string
	now   func() int64
	data  map[string]entry
	down  bool
	stats map[string]int
}

type entry struct {
	val string
	exp int64 // unix ms; 0 = none
}

func newMem(name string, now func() int64) *memStore {
	return &memStore{name: name, now: now, data: map[string]entry{}, stats: map[string]int{}}
}

func (m *memStore) live(k string) (entry, bool) {
	e, ok := m.data[k]
	if ok && e.exp != 0 && m.now() >= e.exp {
		delete(m.data, k)
		return entry{}, false
	}
	return e, ok
}

func (m *memStore) expiry(ttl *int64) int64 {
	if ttl == nil {
		return 0
	}
	return m.now() + *ttl*1000
}

// enter counts the call and applies fault injection. Caller holds the lock.
func (m *memStore) enter(op string) error {
	m.stats[op]++
	if m.down {
		return &fkErr{"backend_unavailable", "handler " + m.name + " is down"}
	}
	return nil
}

func (m *memStore) Get(k string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.enter("get"); err != nil {
		return "", false, err
	}
	e, ok := m.live(k)
	return e.val, ok, nil
}

func (m *memStore) Set(k, v string, ttl *int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.enter("set"); err != nil {
		return err
	}
	m.data[k] = entry{v, m.expiry(ttl)}
	return nil
}

func (m *memStore) GetMulti(keys []string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.enter("get_multi"); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, k := range keys {
		if e, ok := m.live(k); ok {
			out[k] = e.val
		}
	}
	return out, nil
}

// SetNX is atomic: it holds the store lock across check and write.
func (m *memStore) SetNX(k, v string, ttl *int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.enter("set_nx"); err != nil {
		return false, err
	}
	if _, ok := m.live(k); ok {
		return false, nil
	}
	m.data[k] = entry{v, m.expiry(ttl)}
	return true, nil
}

// Incr is atomic. A missing key counts as 0 (result 1), as in Redis.
func (m *memStore) Incr(k string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.enter("incr"); err != nil {
		return 0, err
	}
	e, ok := m.live(k)
	cur := int64(0)
	if ok {
		v, okv := parseVersion(e.val)
		if !okv || v == 9223372036854775807 {
			return 0, &fkErr{"not_integer", "value is not an integer or out of range"}
		}
		cur = v
	}
	e.val = strconv.FormatInt(cur+1, 10) // keeps the existing expiry
	m.data[k] = e
	return cur + 1, nil
}

type setEntry struct {
	key, val string
	ttl      *int64
}

func (m *memStore) SetMulti(es []setEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.enter("set_multi"); err != nil {
		return err
	}
	for _, e := range es {
		m.data[e.key] = entry{e.val, m.expiry(e.ttl)}
	}
	return nil
}

func (m *memStore) rawGet(k string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.live(k)
	return e.val, ok
}

func (m *memStore) rawSet(k, v string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[k] = entry{v, 0}
}
