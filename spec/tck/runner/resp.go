package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// A tiny stdlib RESP client: just enough to SELECT and FLUSHDB so the runner
// can reset the shared Redis db itself (interop mode, PROTOCOL.md section 9).

// respCommand encodes args as a RESP array of bulk strings.
func respCommand(args ...string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	return []byte(b.String())
}

// respReadStatus reads one reply that must be a simple string or an integer;
// an error reply or anything else is an error.
func respReadStatus(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return "", fmt.Errorf("empty reply")
	}
	switch line[0] {
	case '+', ':':
		return line[1:], nil
	case '-':
		return "", fmt.Errorf("redis error: %s", line[1:])
	}
	return "", fmt.Errorf("unexpected reply %q", line)
}

func respRoundTrip(rw io.ReadWriter, r *bufio.Reader, args ...string) error {
	if _, err := rw.Write(respCommand(args...)); err != nil {
		return err
	}
	_, err := respReadStatus(r)
	return err
}

// flushRedisDB connects to addr, SELECTs db and issues FLUSHDB.
func flushRedisDB(addr string, db int) error {
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	if err := respRoundTrip(c, r, "SELECT", strconv.Itoa(db)); err != nil {
		return err
	}
	return respRoundTrip(c, r, "FLUSHDB")
}
