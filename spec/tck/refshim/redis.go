package main

// Minimal stdlib RESP client and a backend over it. Commands used: SELECT,
// FLUSHDB, SET [NX] [PX], GET, MGET, INCR, PEXPIRE, PERSIST, PTTL, MULTI, EXEC.

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

type redisErr string

func (e redisErr) Error() string { return string(e) }

type redisBackend struct {
	mu   sync.Mutex // one connection; commands are serialised
	conn net.Conn
	rd   *bufio.Reader
}

func dialRedis(addr string, db int64, flush bool) (*redisBackend, error) {
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return nil, &fkErr{"backend_unavailable", err.Error()}
	}
	r := &redisBackend{conn: c, rd: bufio.NewReader(c)}
	if _, err := r.do("SELECT", strconv.FormatInt(db, 10)); err != nil {
		return nil, err
	}
	if flush {
		if _, err := r.do("FLUSHDB"); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *redisBackend) write(args []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	_, err := r.conn.Write([]byte(b.String()))
	return err
}

func (r *redisBackend) read() (any, error) {
	line, err := r.rd.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return nil, fmt.Errorf("empty reply")
	}
	body := line[1:]
	switch line[0] {
	case '+':
		return body, nil
	case '-':
		return redisErr(body), nil
	case ':':
		return strconv.ParseInt(body, 10, 64)
	case '$':
		n, _ := strconv.Atoi(body)
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := ioReadFull(r.rd, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, _ := strconv.Atoi(body)
		if n < 0 {
			return nil, nil
		}
		out := make([]any, n)
		for i := range out {
			if out[i], err = r.read(); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("bad reply %q", line)
}

func ioReadFull(rd *bufio.Reader, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := rd.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// do runs one command; a Redis error reply is returned as a redisErr value's error.
func (r *redisBackend) do(args ...string) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.doLocked(args...)
}

func (r *redisBackend) doLocked(args ...string) (any, error) {
	if err := r.write(args); err != nil {
		return nil, &fkErr{"backend_unavailable", err.Error()}
	}
	v, err := r.read()
	if err != nil {
		return nil, &fkErr{"backend_unavailable", err.Error()}
	}
	if e, ok := v.(redisErr); ok {
		return nil, e
	}
	return v, nil
}

// pipeline sends several commands, then reads one reply each (errors stay in place).
func (r *redisBackend) pipeline(cmds [][]string) ([]any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range cmds {
		if err := r.write(c); err != nil {
			return nil, &fkErr{"backend_unavailable", err.Error()}
		}
	}
	out := make([]any, len(cmds))
	for i := range cmds {
		v, err := r.read()
		if err != nil {
			return nil, &fkErr{"backend_unavailable", err.Error()}
		}
		out[i] = v
	}
	return out, nil
}

func px(t ttl) []string {
	if t.kind == ttlSecs {
		return []string{"PX", strconv.FormatInt(t.secs*1000, 10)}
	}
	return nil
}

func (r *redisBackend) get(k string) (string, bool, error) {
	v, err := r.do("GET", k)
	if err != nil || v == nil {
		return "", false, err
	}
	return v.(string), true, nil
}

func (r *redisBackend) set(k, v string, t ttl) error {
	_, err := r.do(append([]string{"SET", k, v}, px(t)...)...)
	return err
}

func (r *redisBackend) getMulti(keys []string) (map[string]string, error) {
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	v, err := r.do(append([]string{"MGET"}, keys...)...)
	if err != nil {
		return nil, err
	}
	for i, x := range v.([]any) {
		if s, ok := x.(string); ok {
			out[keys[i]] = s
		}
	}
	return out, nil
}

func (r *redisBackend) setNX(k, v string, t ttl) (bool, error) {
	x, err := r.do(append([]string{"SET", k, v, "NX"}, px(t)...)...)
	return x != nil, err
}

func (r *redisBackend) incr(k string, t ttl) (int64, error) {
	cmds := [][]string{{"MULTI"}, {"INCR", k}}
	switch t.kind {
	case ttlSecs:
		cmds = append(cmds, []string{"PEXPIRE", k, strconv.FormatInt(t.secs*1000, 10)})
	case ttlNone:
		cmds = append(cmds, []string{"PERSIST", k})
	}
	cmds = append(cmds, []string{"EXEC"})
	rs, err := r.pipeline(cmds)
	if err != nil {
		return 0, err
	}
	exec, _ := rs[len(rs)-1].([]any)
	if len(exec) == 0 {
		return 0, &fkErr{"internal", fmt.Sprintf("EXEC failed: %v", rs)}
	}
	if e, ok := exec[0].(redisErr); ok {
		return 0, &fkErr{"not_integer", string(e)}
	}
	return exec[0].(int64), nil
}

func (r *redisBackend) setMulti(es []setEntry) error {
	cmds := [][]string{{"MULTI"}}
	for _, e := range es {
		cmds = append(cmds, append([]string{"SET", e.key, e.val}, px(e.ttl)...))
	}
	cmds = append(cmds, []string{"EXEC"})
	_, err := r.pipeline(cmds)
	return err
}

func (r *redisBackend) rawGet(k string) (string, bool, error) { return r.get(k) }

func (r *redisBackend) rawSet(k, v string) error { return r.set(k, v, ttlNoneV) }

func (r *redisBackend) rawTTL(k string) (*int64, error) {
	v, err := r.do("PTTL", k)
	if err != nil {
		return nil, err
	}
	if n := v.(int64); n >= 0 {
		return &n, nil
	}
	return nil, nil
}
