// Command fk-tck runs the Fragmented Keys conformance cases against a shim
// process speaking the protocol in spec/tck/PROTOCOL.md.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type jsonNumber = json.Number

var levelRank = map[string]int{"core": 1, "storage": 2, "metadata": 3}

type testCase struct {
	Name        string           `json:"name"`
	Level       string           `json:"level"`
	Profile     string           `json:"profile"`
	Requires    []string         `json:"requires"`
	Description string           `json:"description"`
	Steps       []map[string]any `json:"steps"`
	file        string
}

type shim struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	nextID int
}

type response struct {
	ID     int  `json:"id"`
	OK     bool `json:"ok"`
	Result any  `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(v)
}

func startShim(command string) (*shim, error) {
	cmd := exec.Command("sh", "-c", command)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &shim{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20)}, nil
}

// call sends one request and waits (bounded) for its response.
func (d *shim) call(op string, params map[string]any) (*response, error) {
	d.nextID++
	req := map[string]any{"id": d.nextID, "op": op}
	for k, v := range params {
		if k == "op" || k == "id" || k == "expect" || k == "expect_error" || k == "comment" || k == "shim" {
			continue
		}
		req[k] = v
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := d.in.Write(append(b, '\n')); err != nil {
		return nil, fmt.Errorf("write to shim: %w", err)
	}
	type lineRes struct {
		line []byte
		err  error
	}
	ch := make(chan lineRes, 1)
	go func() {
		l, err := d.out.ReadBytes('\n')
		ch <- lineRes{l, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, fmt.Errorf("read from shim: %w", r.err)
		}
		var resp response
		if err := decode(r.line, &resp); err != nil {
			return nil, fmt.Errorf("shim sent invalid JSON %q: %w", strings.TrimSpace(string(r.line)), err)
		}
		if resp.ID != d.nextID {
			return nil, fmt.Errorf("response id %d does not match request id %d", resp.ID, d.nextID)
		}
		return &resp, nil
	case <-time.After(15 * time.Second):
		return nil, fmt.Errorf("timeout waiting for response to %s", op)
	}
}

func (d *shim) close() {
	d.call("bye", nil)
	d.in.Close()
	done := make(chan struct{})
	go func() { d.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		d.cmd.Process.Kill()
	}
}

func loadCases(dir string, skipInterop bool) ([]testCase, error) {
	var files []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() && skipInterop && info.Name() == "interop" {
			return filepath.SkipDir
		}
		if !info.IsDir() && strings.HasSuffix(p, ".json") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []testCase
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var list []testCase
		if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '[' {
			err = decode(b, &list)
		} else {
			var one testCase
			err = decode(b, &one)
			list = []testCase{one}
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		rel, _ := filepath.Rel(dir, f)
		for _, c := range list {
			c.file = rel
			if c.Name == "" || levelRank[c.Level] == 0 || (c.Profile != "fk1" && c.Profile != "fk2") {
				return nil, fmt.Errorf("%s: case %q needs name, level core|storage|metadata, profile fk1|fk2", rel, c.Name)
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func compact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// runCase returns "" on pass, else a failure description.
func runCase(d *shim, c testCase, redis string, redisDB int) string {
	if r, err := d.call("reset", nil); err != nil || !r.OK {
		return fmt.Sprintf("setup: reset failed: %v %s", err, compact(r))
	}
	if r, err := d.call("profile.set", map[string]any{"profile": c.Profile}); err != nil || !r.OK {
		return fmt.Sprintf("setup: profile.set failed: %v %s", err, compact(r))
	}
	if redis != "" && !has(c.Requires, "memory") {
		p := map[string]any{"kind": "redis", "addr": redis, "db": redisDB}
		if r, err := d.call("store.use", p); err != nil || !r.OK {
			return fmt.Sprintf("setup: store.use redis failed: %v %s", err, compact(r))
		}
	}
	for i, step := range c.Steps {
		if why := execStep(d, i, step, ""); why != "" {
			return why
		}
	}
	return ""
}

func main() {
	run := flag.NewFlagSet("run", flag.ExitOnError)
	drv := run.String("shim", "", "command that starts the conformance shim (run through sh -c)")
	level := run.String("level", "metadata", "highest level to run: core|storage|metadata")
	profile := run.String("profile", "all", "fk1|fk2|all")
	casesDir := run.String("cases", defaultCases(), "directory holding case files")
	redis := run.String("redis", "", "host:port of a Redis to run store cases against")
	redisDB := run.Int("redis-db", 15, "dedicated Redis db index (flushed by the shim)")
	verbose := run.Bool("v", false, "print the description of failing cases")
	if len(os.Args) >= 2 && os.Args[1] == "interop" {
		os.Exit(runInteropCommand(os.Args[2:]))
	}
	if len(os.Args) < 2 || os.Args[1] != "run" {
		fmt.Fprintln(os.Stderr, "usage: fk-tck interop --shim-a ... --shim-b ... --redis addr [--both-directions]\n       fk-tck run --shim \"<command>\" [--level core|storage|metadata] [--profile fk1|fk2|all] [--cases dir] [--redis addr]")
		os.Exit(3)
	}
	run.Parse(os.Args[2:])
	if *drv == "" || levelRank[*level] == 0 || !has([]string{"fk1", "fk2", "all"}, *profile) {
		fmt.Fprintln(os.Stderr, "fk-tck: need --shim, a valid --level and --profile")
		os.Exit(3)
	}
	cases, err := loadCases(*casesDir, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fk-tck:", err)
		os.Exit(3)
	}
	d, err := startShim(*drv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fk-tck: cannot start shim:", err)
		os.Exit(3)
	}
	hr, err := d.call("hello", nil)
	if err != nil || !hr.OK {
		fmt.Fprintf(os.Stderr, "fk-tck: hello failed: %v %s\n", err, compact(hr))
		os.Exit(3)
	}
	hello, _ := hr.Result.(map[string]any)
	profiles, _ := hello["profiles"].(map[string]any)
	stores := map[string]bool{}
	if sl, ok := hello["stores"].([]any); ok {
		for _, s := range sl {
			if str, ok := s.(string); ok {
				stores[str] = true
			}
		}
	}
	fmt.Printf("shim: %v %v (protocol %v)\n", hello["implementation"], hello["version"], hello["protocol"])

	pass, fail, skip := 0, 0, 0
	counts := map[string]*[3]int{} // "profile/level" -> pass, fail, skip
	for _, c := range cases {
		id := fmt.Sprintf("%s#%s", c.file, c.Name)
		key := c.Profile + "/" + c.Level
		if counts[key] == nil {
			counts[key] = &[3]int{}
		}
		reason := ""
		declared := false
		if ls, ok := profiles[c.Profile].([]any); ok {
			for _, l := range ls {
				if l == c.Level {
					declared = true
				}
			}
		}
		switch {
		case *profile != "all" && *profile != c.Profile:
			reason = "profile filtered"
		case levelRank[c.Level] > levelRank[*level]:
			reason = "level filtered"
		case !declared:
			reason = "shim does not declare " + key
		default:
			for _, r := range c.Requires {
				if !stores[r] {
					reason = "shim lacks store " + r
				}
			}
			if *redis != "" && !stores["redis"] && !has(c.Requires, "memory") {
				reason = "shim lacks store redis"
			}
			if has(c.Requires, "redis") && *redis == "" {
				reason = "needs --redis"
			}
		}
		if reason != "" {
			skip++
			counts[key][2]++
			continue
		}
		if why := runCase(d, c, *redis, *redisDB); why != "" {
			fail++
			counts[key][1]++
			fmt.Printf("FAIL %s\n    %s\n", id, why)
			if *verbose {
				fmt.Printf("    case: %s\n", c.Description)
			}
		} else {
			pass++
			counts[key][0]++
			fmt.Printf("PASS %s\n", id)
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Println()
	for _, k := range keys {
		c := counts[k]
		fmt.Printf("  %-18s pass %-3d fail %-3d skipped %d\n", k, c[0], c[1], c[2])
	}
	fmt.Printf("SUMMARY: %d passed, %d failed, %d skipped\n", pass, fail, skip)
	d.close()
	if fail > 0 {
		os.Exit(1)
	}
}

// defaultCases finds spec/tck/cases relative to the executable or the cwd.
func defaultCases() string {
	cands := []string{"cases", "../cases"}
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "cases"), filepath.Join(filepath.Dir(exe), "../cases"))
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return "cases"
}

// execStep sends one step to a shim and checks expect/expect_error. It
// returns "" on success else a failure text; tag prefixes the step label.
func execStep(d *shim, i int, step map[string]any, tag string) string {
	op, _ := step["op"].(string)
	resp, err := d.call(op, step)
	label := fmt.Sprintf("step %d %s(%s)", i+1, tag, op)
	if err != nil {
		return fmt.Sprintf("%s: %v", label, err)
	}
	if want, ok := step["expect_error"]; ok {
		if resp.OK {
			return fmt.Sprintf("%s: expected error %v, got success result %s\n      step: %s", label, want, compact(resp.Result), compact(step))
		}
		if resp.Error == nil || resp.Error.Code != want {
			return fmt.Sprintf("%s: expected error %v, got %s\n      step: %s", label, want, compact(resp.Error), compact(step))
		}
		return ""
	}
	if !resp.OK {
		return fmt.Sprintf("%s: unexpected error %s\n      step: %s", label, compact(resp.Error), compact(step))
	}
	if want, ok := step["expect"]; ok {
		if why := match(want, resp.Result, "$"); why != "" {
			return fmt.Sprintf("%s: %s\n      expected: %s\n      actual:   %s\n      step: %s",
				label, why, compact(want), compact(resp.Result), compact(step))
		}
	}
	return ""
}

func newFlagSet(name string) *flag.FlagSet { return flag.NewFlagSet(name, flag.ExitOnError) }
