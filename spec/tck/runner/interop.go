package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Interop mode (PROTOCOL.md section 9): two shims, one shared Redis db.

// swapName maps shim "a" to "b" and back; "both" and anything else is unchanged.
func swapName(s string) string {
	switch s {
	case "a":
		return "b"
	case "b":
		return "a"
	}
	return s
}

// route returns the shim names a step must be sent to: "a" and/or "b".
// A step without "shim" is an error; "both" addresses both (a first).
// With swap, the roles of a and b are exchanged.
func route(step map[string]any, swap bool) ([]string, error) {
	v, ok := step["shim"]
	if !ok {
		return nil, fmt.Errorf("interop step has no \"shim\" field")
	}
	s, _ := v.(string)
	if swap {
		s = swapName(s)
	}
	switch s {
	case "a":
		return []string{"a"}, nil
	case "b":
		return []string{"b"}, nil
	case "both":
		return []string{"a", "b"}, nil
	}
	return nil, fmt.Errorf("interop step has bad \"shim\" %v (want a, b or both)", v)
}

// interopAvailable reports why a case cannot run on the given shim hello, or "".
func interopAvailable(h map[string]any, c testCase) string {
	profiles, _ := h["profiles"].(map[string]any)
	declared := false
	if ls, ok := profiles[c.Profile].([]any); ok {
		for _, l := range ls {
			if l == c.Level {
				declared = true
			}
		}
	}
	if !declared {
		return "does not declare " + c.Profile + "/" + c.Level
	}
	has := false
	if sl, ok := h["stores"].([]any); ok {
		for _, s := range sl {
			if s == "redis" {
				has = true
			}
		}
	}
	if !has {
		return "lacks store redis"
	}
	return ""
}

// runInterop runs one case once. Returns "" on pass else a failure text.
func runInterop(a, b *shim, c testCase, redis string, redisDB int, swap bool) string {
	shims := map[string]*shim{"a": a, "b": b}
	// Runner-side flush ONCE, then both shims join the db without flushing.
	if err := flushRedisDB(redis, redisDB); err != nil {
		return fmt.Sprintf("setup: runner FLUSHDB failed: %v", err)
	}
	for _, n := range []string{"a", "b"} {
		d := shims[n]
		if r, err := d.call("reset", nil); err != nil || !r.OK {
			return fmt.Sprintf("setup (%s): reset failed: %v %s", n, err, compact(r))
		}
		if r, err := d.call("profile.set", map[string]any{"profile": c.Profile}); err != nil || !r.OK {
			return fmt.Sprintf("setup (%s): profile.set failed: %v %s", n, err, compact(r))
		}
		p := map[string]any{"kind": "redis", "addr": redis, "db": redisDB, "flush": false}
		if r, err := d.call("store.use", p); err != nil || !r.OK {
			return fmt.Sprintf("setup (%s): store.use failed: %v %s", n, err, compact(r))
		}
	}
	for i, step := range c.Steps {
		targets, err := route(step, swap)
		if err != nil {
			return fmt.Sprintf("step %d: %v", i+1, err)
		}
		for _, t := range targets {
			if why := execStep(shims[t], i, step, "["+t+"] "); why != "" {
				return why
			}
		}
	}
	return ""
}

// runInteropCommand implements `fk-tck interop`. Returns the exit code.
func runInteropCommand(args []string) int {
	fs := newFlagSet("interop")
	cmdA := fs.String("shim-a", "", "command that starts shim a")
	cmdB := fs.String("shim-b", "", "command that starts shim b")
	redis := fs.String("redis", "", "host:port of the shared Redis (required)")
	redisDB := fs.Int("redis-db", 15, "Redis db index (flushed by the runner at each case start)")
	casesDir := fs.String("cases", defaultCases(), "cases root; reads <dir>/interop/*.json")
	both := fs.Bool("both-directions", false, "run each case twice, with a and b swapped")
	verbose := fs.Bool("v", false, "print descriptions of failing cases")
	fs.Parse(args)
	if *cmdA == "" || *cmdB == "" || *redis == "" {
		fmt.Fprintln(os.Stderr, "usage: fk-tck interop --shim-a \"<cmd>\" --shim-b \"<cmd>\" --redis <addr> [--redis-db n] [--cases dir] [--both-directions]")
		return 3
	}
	cases, err := loadCases(filepath.Join(*casesDir, "interop"), false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fk-tck:", err)
		return 3
	}
	var shimsUp []*shim
	defer func() {
		for _, s := range shimsUp {
			s.close()
		}
	}()
	hellos := map[string]map[string]any{}
	shims := map[string]*shim{}
	for n, cmd := range map[string]string{"a": *cmdA, "b": *cmdB} {
		d, err := startShim(cmd)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fk-tck: cannot start shim %s: %v\n", n, err)
			return 3
		}
		shimsUp = append(shimsUp, d)
		hr, err := d.call("hello", nil)
		if err != nil || !hr.OK {
			fmt.Fprintf(os.Stderr, "fk-tck: hello (%s) failed: %v %s\n", n, err, compact(hr))
			return 3
		}
		h, _ := hr.Result.(map[string]any)
		hellos[n] = h
		shims[n] = d
		fmt.Printf("shim %s: %v %v (protocol %v)\n", n, h["implementation"], h["version"], h["protocol"])
	}
	dirs := []bool{false}
	if *both {
		dirs = append(dirs, true)
	}
	pass, fail, skip := 0, 0, 0
	for _, c := range cases {
		id := fmt.Sprintf("%s#%s", c.file, c.Name)
		if why := firstNonEmpty(interopAvailable(hellos["a"], c), interopAvailable(hellos["b"], c)); why != "" {
			skip++
			fmt.Printf("SKIP %s (%s)\n", id, why)
			continue
		}
		for _, swap := range dirs {
			dir := "a->b"
			if swap {
				dir = "b->a"
			}
			x, y := shims["a"], shims["b"]
			if why := runInterop(x, y, c, *redis, *redisDB, swap); why != "" {
				fail++
				fmt.Printf("FAIL %s [%s]\n    %s\n", id, dir, why)
				if *verbose {
					fmt.Printf("    case: %s\n", c.Description)
				}
			} else {
				pass++
				fmt.Printf("PASS %s [%s]\n", id, dir)
			}
		}
	}
	fmt.Printf("\nSUMMARY: %d passed, %d failed, %d skipped (runs; %d cases, directions: %s)\n",
		pass, fail, skip, len(cases), strings.Join(dirNames(*both), ", "))
	if fail > 0 {
		return 1
	}
	return 0
}

func dirNames(both bool) []string {
	if both {
		return []string{"a->b", "b->a"}
	}
	return []string{"a->b"}
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}
