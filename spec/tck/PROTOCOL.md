# FK TCK — shim protocol and case format (fk-tck/1)

The Technology Compatibility Kit (TCK) tests an implementation of
[FK-SPEC 2.0](../fk-spec-2.md) without linking it. Each implementation ships a
small executable, the **conformance shim**. A shim is a small test-only program
wrapping one Fragmented Keys implementation so the language-neutral runner can
drive it; it is not a database driver. The **runner** (`runner/`) spawns it, writes
one JSON request per line to its stdin and reads one JSON response per line from
its stdout. Stderr is free for logs. The runner never imports an implementation.

## 1. Transport

* UTF-8, one JSON object per line (JSON Lines), `\n` terminated, no embedded raw newlines.
* Strictly request/response, one outstanding request at a time. The response `id` MUST equal the request `id`.
* Request: `{"id":<int>,"op":"<name>", ...params}`
* Success: `{"id":<int>,"ok":true,"result":<json>}`
* Failure: `{"id":<int>,"ok":false,"error":{"code":"<code>","message":"<text>"}}`
* **Versions are always JSON strings** (base-10, `"302400000000"`) in results, so no language loses precision. Params that carry a version (`version` on `tag.constant`) MAY be a JSON integer or a string; floats and non-canonical text are `invalid_input`.
* The shim exits cleanly on `bye` (reply first) or on stdin EOF.

## 2. Error codes

| Code | Meaning |
|---|---|
| `unsupported` | Op, profile, level or store kind not implemented by this shim or not valid in the current profile. |
| `bad_request` | Malformed request, unknown parameter shape, a ring/tag spec that cannot be resolved (spec 11.5). |
| `unknown_ref` | A `ref`, `tag`, `key`, `ring` or handler name was never defined. |
| `invalid_input` | Free text not UTF-8, empty key/tag name, bad version text or out of int64 range, duplicate ring tag names. |
| `conflict` | De-duplication found one identity with differing kind or constant version (spec 6.3). |
| `backend_unavailable` | A handler is unreachable (spec 14.1). |
| `not_integer` | Handler `incr` on a value that is not a canonical int64 (spec 13.1). |
| `overflow` | Tag increment past int64 max (spec 13.4). |
| `internal` | Shim defect. Always a failure. |

Cases assert errors with `expect_error` (section 6).

## 3. Operations

`ref`s are shim-side names the case chooses. A `ref` redefinition replaces the old object. `reset` clears them all.

### 3.1 Session

| Op | Params | Result | Notes |
|---|---|---|---|
| `hello` | none | `{"implementation":str,"version":str,"protocol":"fk-tck/1","profiles":{"fk2":["core","storage","metadata"],"fk1":["core"]},"stores":["memory","redis"]}` | `profiles` maps each supported profile to the levels it passes. `stores` lists supported store kinds (`memory`, `redis`). |
| `reset` | none | `null` | Forget all refs, rings, stores, faults and stats. Clock returns to the system clock; global prefix `""`; epoch `1`; version TTL policy back to the default (21 days, no per-kind entries); profile `fk2`; the handler `default` is a fresh empty memory store. |
| `profile.set` | `profile`: `"fk1"` or `"fk2"` | `null` | Selects the derivation profile for subsequent ops. The runner sends it before every case. |
| `clock.set` | `ms`: integer Unix ms, or `iso`: RFC 3339 string | `null` | The shim MUST use this clock for every seed, `stored_at` and memory-store TTL expiry. Fractions below 1 ms are floored. May be set repeatedly (advance or go back). |
| `config.set` | `prefix?`: string, `epoch?`: integer, `version_ttl_default?`: seconds (integer) or `"none"`, `version_ttl_kinds?`: object mapping tag name (kind) to seconds or `"none"` | `null` | Process defaults of spec 4.3, 12.2 and 13.8. Prefix and epoch affect only tags/keys built afterwards. `version_ttl_kinds` replaces the whole table. |
| `bye` | none | `null` | Shim exits. |

### 3.2 Stores (Storage level)

| Op | Params | Result |
|---|---|---|
| `store.use` | `kind`: `"memory"` or `"redis"`, `name?`: handler name (default `"default"`), for redis `addr`, `db`, `flush?`: boolean (default `true`) | `null`. Defines (replaces) a handler. A memory handler honours TTLs against the shim clock; a redis handler uses the server's clock and FLUSHES the given `db` when defined unless `flush` is `false` (use a dedicated index). `flush: false` joins the db without clearing it; it exists so two shims can share one db (section 9). `flush` MUST be a boolean (`bad_request` otherwise); it is ignored for memory handlers. `name` is also the handler's group name. |
| `store.set` | `key`, `value`, `ttl_s?`, `handler?` | `null` (handler `set`) |
| `store.get` | `key`, `handler?` | string or `null` |
| `store.get_multi` | `keys`: [str], `handler?` | object of found keys only |
| `store.set_nx` | `key`, `value`, `ttl_s?`, `handler?` | boolean: whether it wrote |
| `store.incr` | `key`, `ttl_s?` (seconds or `"none"`), `handler?` | new value as a string; error `not_integer` per spec 13.1. `ttl_s` absent keeps the TTL. |
| `store.raw_get` | `key`, `handler?` | string or `null`. Test inspection: bypasses faults and is not counted in stats. |
| `store.raw_set` | `key`, `value`, `handler?` | `null`. Plants a value (e.g. legacy floats). Bypasses faults, not counted. |
| `store.raw_ttl` | `key`, `handler?` | Remaining TTL in milliseconds, or `null` if the key is absent or has no TTL. Test inspection: not counted. On Redis it is `PTTL` and so follows the server's clock; cases use `{"$range":[lo,hi]}` there. |
| `store.stats` | `handler?` | `{"get":n,"set":n,"set_nx":n,"incr":n,"get_multi":n,"set_multi":n}` calls on that handler since `reset` or `store.stats_reset` |
| `store.stats_reset` | `handler?` (omitted: all) | `null` |
| `store.fault` | `handler?`, `down`: boolean | `null`. While `down`, every non-raw handler call fails with `backend_unavailable`. Memory stores only. |

### 3.3 Tags

Creating ops return `{"rendered": <rendered tag name>}`: under FK/2 the spec 4.4 rendering (`enc(name)_enc(instance)enc(prefix)`), under FK/1 `name_instanceprefix` raw.

| Op | Params | Notes |
|---|---|---|
| `tag.standard` | `ref`, `name`, `instance`, `prefix?`, `handler?`, `version_text?` | `version_text` (FK/1 only) pins the version's spelling and bypasses storage. |
| `tag.constant` | `ref`, `name`, `instance`, `prefix?`, `version?`, `version_text?` | Default version 1 (FK/2). FK/1 requires `version_text`. |
| `tag.epoch` | `ref`, `version?`, `prefix?` | An explicit constant tag `epoch`/`global` at `version` (default: the `config.set` epoch, initially 1). Every FK/2 key already carries an implicit epoch tag (spec 12.1); listing this tag in a key replaces it. FK/2 only. |
| `tag.version` | `tag` | Version string. Standard: spec 13.3 (reads; seeds if absent). |
| `tag.increment` | `tag`, `ttl?` (seconds or `"none"`) | New version string (spec 13.4). `ttl` overrides the policy TTL for this write (13.8). Constant: current version, no change. |
| `tag.reset` | `tag`, `ttl?` | New version string (spec 13.7). Constant: no change. |
| `tag.seed` | `tag`, `plant?`: string | Runs only the seeding step of 13.3 (`set_nx` seed, then read back) and returns the resulting version. If `plant` is given, the shim MUST first write `plant` to the version key (a `store.raw_set`) immediately before the `set_nx`, simulating a concurrent seeder that won the race. |
| `tag.increment_parallel` | `tag`, `workers`, `times` | Runs `workers` concurrent callers each calling `increment` `times` times. Result `null`. |
| `tag.version_parallel` | `tag`, `workers` | Runs `workers` concurrent first-time resolutions. Result `{"distinct":n}`, the number of distinct versions returned. |

### 3.4 Keys and rings

| Op | Params | Result |
|---|---|---|
| `key.new` | `ref`, `name`, `group?` (default `""`), `tags`: [tag refs] | `{}`. Under FK/2 validation (non-empty name, `conflict`) runs at `key.raw`, `key.digest` and `key.vtags` time, not at `key.new`. |
| `key.raw` | `key` | The composite string (resolving versions from storage for standard tags). |
| `key.digest` | `key` | The 32-hex digest. |
| `key.vtags` | `key` | `{"vtags":[...],"surrogate_keys":[...]}` in canonical order, one per distinct tag. FK/2 only. |
| `ring.define` | `ring`, `name`, `defaults?`: `{prefix?,handler?}`, `tags`: [`{name,kind?,instance?,version?,prefix?,handler?}`] | `{}`. Duplicate tag names: `invalid_input`. |
| `ring.key` | `ref`, `ring`, `group?`, `instances?`: `{tagName: instance}` | `{}`. Defines key `ref` (spec 11). Instance problems: `bad_request`. |

### 3.5 Metadata (Metadata level)

| Op | Params | Result |
|---|---|---|
| `meta.put` | `key`, `value`, `ttl_s?`, `origin_request_id`, `handler?` | `{"digest":str}`. Resolves the key, then writes value at the digest and the sidecar at `<digest>:meta` with one `set_multi` and the same TTL. |
| `meta.get` | `keys`: [key refs], `handler?` | Array, one element per key: `{"value": str\|null, "meta": object\|null}`. Uses exactly one `get_multi` for all values and sidecars (spec 16.4) and applies 16.5. |

## 4. Case files

A file under `cases/<dir>/*.json` holds **either one case object or an array of
case objects**. Directory names group cases (`core`, `storage`, `metadata`,
`legacy-fk1`); they carry no semantics, the `level` and `profile` fields do.

```json
{
  "name": "unique-within-file",
  "level": "core | storage | metadata",
  "profile": "fk1 | fk2",
  "requires": ["memory"],
  "description": "what MUST holds, citing the spec section",
  "steps": [
    {"op": "tag.constant", "ref": "t", "name": "user", "instance": "42"},
    {"op": "key.new", "ref": "k", "name": "k", "tags": ["t"]},
    {"op": "key.raw", "key": "k", "expect": "fk2:k_:tuser_42:v1"}
  ]
}
```

* `requires` (optional): store kinds the case needs. `["memory"]` marks cases that use fault injection, clock-driven expiry or exact TTL values; they always run on the memory store. `["redis"]` marks cases that only make sense on a real server; they run only when the runner is given `--redis`. Skipped if the shim's `hello.stores` lacks one.
* `comment` on a step is ignored by the runner and never sent.

## 5. How the runner executes a case

1. Skip (counted, not failed) unless the shim declares the case's `profile` with the case's `level` in `hello.profiles`, and any `requires` are available, and the case's level is within `--level` (levels are cumulative: `core` < `storage` < `metadata`) and its profile within `--profile`.
2. Send `reset`, then `profile.set`. If `--redis ADDR` was given and the case does not `require` memory, send `store.use {"kind":"redis","addr":ADDR,"db":N}` (`--redis-db N`, default 15), so every case without a `memory` requirement runs against Redis too.
3. Send each step with the keys `expect`, `expect_error` and `comment` removed. Stop at the first failing step.

## 6. Expectations

A step may carry one of:

* `expect`: the step MUST succeed and its `result` MUST match.
* `expect_error`: a string error code. The step MUST fail with that code.
* neither: the step MUST succeed; the result is ignored.

**Matching.** `expect` is compared to `result` by exact JSON equality: same
types; strings byte-identical; numbers equal as numbers; arrays same length and
order; objects the same set of keys (no extras, no missing). Two wildcard forms
can appear anywhere in `expect`, as an object with exactly one key:

* `{"$any": true}`: matches any value, including `null`.
* `{"$regex": "<RE2 pattern>"}`: the actual value MUST be a string and the pattern MUST match somewhere in it (anchor with `^...$` for a full match).
* `{"$range": [lo, hi]}`: the actual value MUST be a number with `lo <= v <= hi`.

There is no escape for a literal object whose only key is `$any`, `$regex` or `$range`.

## 7. Coverage and non-coverage

The cases cover every MUST of FK-SPEC 2.0 except these, which are normative
but not testable via this protocol:

* 14.2 caller fail-open behaviour (compute, do not cache, report bypass). Only 14.1/14.3 are tested (via `store.fault`).
* 13.8 eviction policy (TTL values are tested, memory-pressure eviction is not); 13.9 opt-in local caches (must be disabled).
* 15.4 non-atomic backends: the concurrency cases give evidence, not proof.
* 18.x operational recommendations (NTP, eviction exemption).

## 8. Versioning

The protocol id is `fk-tck/1`. Additive ops and fields do not change it; a
changed meaning does. A shim reports the protocol it implements in `hello`.

## 9. Interop cases (cross-implementation)

Interop cases check that two implementations sharing one Redis db agree: same
keys and digests, same version keys, same sidecars. They run with
`fk-tck interop`, not `fk-tck run` (`run` ignores `cases/interop/`).

```
fk-tck interop --shim-a "<cmd>" --shim-b "<cmd>" --redis <addr> [--redis-db n] [--cases dir] [--both-directions] [-v]
```

`--cases` is the cases root; interop reads `<dir>/interop/*.json`. The case file
format is section 4 (same `name`, `level`, `profile`, `description`; `requires`
should list `redis`), except that **every step carries `"shim": "a" | "b" | "both"`**.
`both` sends the step to shim a then shim b (for example `clock.set`); `expect`
is then checked against each reply. The `shim` key is never sent.

Execution of one case:

1. **The runner flushes the Redis db itself, once**, with a raw RESP `SELECT` + `FLUSHDB` (a small stdlib client in the runner). Shims never coordinate the flush.
2. To each shim, in order a then b: `reset`, `profile.set`, then `store.use {"kind":"redis","addr":ADDR,"db":N,"flush":false}`. This is the whole setup; everything else is explicit steps.
3. Each step is routed to its shim and checked as in section 6. Stop at the first failure.

**Clocks are per shim.** `clock.set` affects only the shim that receives it, so
a case can give A and B different times (seed adoption, `stored_at` provenance).
Use `shim: "both"` to set the same time on both. Redis TTLs follow the server clock
(use `$range`).

**Refs are per shim.** A ref defined on A does not exist on B; each shim builds its
own tags, keys and rings, and the case compares what they derive and store. The
runner has no variables, so cross-shim values (digests, versions) are literals in
`expect`.

**Directions.** `--both-directions` runs each case twice, the second time with
`a` and `b` exchanged (a step marked `a` goes to shim b, and the reverse); `both` is
unchanged. Cases must therefore be symmetric in what they require of each side.
Output is `PASS|FAIL <file>#<case> [a->b|b->a]`. A case is skipped unless both
shims declare its `profile`/`level` in `hello` and the `redis` store. Exit status
is 1 if any run fails, 3 on usage errors.
