# FK-SPEC 2.0 — Fragmented Keys, version 2 (profile FK/2)

```
Status:        Draft (normative once merged to main)
Spec version:  2.0.0-draft.3
Date:          2026-12-18
Supersedes:    spec/ALGORITHM.md and spec/CONFORMANCE.md as the normative
               text. FK/1 is retained, frozen, as Appendix B.
Conformance:   spec/tck/ (language-neutral test suite, shim protocol, runner)
```

## Abstract

Fragmented Keys derives cache keys from a key name, a group id and a set of
independently versioned *tags*. Bumping one tag's version changes every key
that includes it, so invalidation needs no bulk delete and no tombstones. This
document specifies, byte for byte, how a key is derived (profile **FK/2**),
how tag versions are stored, seeded and incremented, how optional per-entry
metadata is stored beside a value, and how an implementation proves
conformance. It also freezes today's behaviour as the legacy profile **FK/1**.

FK/1 left the algorithm under-specified (float spelling, tag order, hex
casing, field encoding). Independent ports disagreed silently, and the failure
mode is a lower hit rate, not an error. FK/2 removes every degree of freedom
that reaches the hashed string.

## Table of contents

1. Introduction
2. Conventions and terminology
3. Profiles
4. Tag model
5. Versions
6. Canonical order and de-duplication
7. Text encoding
8. Composite string
9. Digest
10. Identity rendering (vtags, surrogate keys)
11. Key rings
12. Epoch tag
13. Storage
14. Failure behaviour
15. Concurrency
16. Metadata sidecar
17. Conformance levels
18. Security considerations
19. Migration from FK/1
20. References
21. Change log of this spec
- Appendix A — Collected ABNF
- Appendix B — Legacy profile FK/1
- Appendix C — Worked examples

## 1. Introduction

### 1.1 Goals

1. Every conforming implementation, in any language, derives the **same
   digest** for the same logical key and the same stored tag versions.
2. Invalidation is a single atomic increment of a stored integer.
3. Nothing in the hashed string depends on a language's float formatting,
   map iteration order, locale or argument order.
4. Conformance is *demonstrated*, by running a shared case suite against a
   shim, never asserted.

### 1.2 Non-goals

Eviction policy, serialisation of cached values, compression, access control,
and CDN purging. A cache value is an opaque octet string to this standard.

## 2. Conventions and terminology

The key words **MUST**, **MUST NOT**, **REQUIRED**, **SHALL**, **SHALL NOT**,
**SHOULD**, **SHOULD NOT**, **RECOMMENDED**, **NOT RECOMMENDED**, **MAY**, and
**OPTIONAL** are to be interpreted as described in BCP 14 [RFC2119] [RFC8174]
when, and only when, they appear in all capitals. Grammars use ABNF [RFC5234].
"Octets" means 8-bit bytes; all text is UTF-8 [RFC3629].

| Term | Meaning |
|---|---|
| **tag** | A dimension of invalidation. Identified by the triple `(name, instance, prefix)`. |
| **name** | Tag name, non-empty free text (e.g. `user`). |
| **instance** | Free text selecting one member of the dimension (e.g. `42`). MAY be empty. |
| **prefix** | Free text namespace appended to the rendered tag (e.g. `GNP`). MAY be empty. |
| **standard tag** | A tag whose version is stored in a handler and may be bumped. |
| **constant tag** | A tag with a fixed version that never touches storage. |
| **version** | A signed 64-bit integer attached to a tag at a point in time. |
| **key** | A key name, a group id and a set of tags. |
| **key name** | Non-empty free text naming the *kind* of cached value (e.g. `profile`). |
| **group id** | Free text partitioning one key name; MAY be empty. |
| **composite string** | The string hashed to form the digest (Section 8). |
| **digest** | MD5 of the composite string, lowercase hex (Section 9). The cache key. |
| **handler** | A storage backend client (memory, Redis, ...) with the contract of 13.1. |
| **shim** | A small test-only program wrapping one implementation so the language-neutral TCK runner can drive it. Not a database driver. |
| **handler group** | The set of tags served by the same handler. Identified by the handler's group name. |
| **key ring** | A named template that builds keys (Section 11). |
| **epoch tag** | A constant tag used to bust everything (Section 12). |
| **sidecar** | A small metadata entry stored next to a cached value (Section 16). |
| **profile** | A complete derivation rule set: `FK/1` or `FK/2`. |
| **free text** | Any of: key name, group id, tag name, instance, prefix. |

Implementations MUST accept free text only as well-formed UTF-8. A value that
is not (for example an unpaired surrogate) MUST be rejected with an error; it
MUST NOT be repaired or replaced. No Unicode normalisation is performed:
`U+00E9` and `U+0065 U+0301` are different texts.

## 3. Profiles

3.1 Two profiles exist.

| Profile | Status | Marker | Versions | Tag order | Encoding |
|---|---|---|---|---|---|
| `FK/1` | Legacy, frozen (Appendix B) | none | decimal float text, spelling by CPython `repr` | insertion order | none |
| `FK/2` | Current (this document) | `fk2:` | signed int64, base-10 | canonical sort + dedupe | percent-encoding of `%`, `_`, `:` |

3.2 A deployment MUST use exactly one profile per keyspace at a time.

3.3 Because the FK/2 composite string begins with `fk2:` and an FK/1 composite
string never does (an FK/1 string begins with an arbitrary key name, which can
be `fk2:...`; see 19.3 for the residual case), FK/1 and FK/2 digests do not
collide in practice. 19.3 states the exact condition.

3.4 Everything below Section 3 and outside Appendix B describes **FK/2**.

## 4. Tag model

4.1 A tag is the triple `(name, instance, prefix)`, plus a kind (standard or
constant) and, for a constant tag, a version.

4.2 `name` MUST be non-empty. `instance` and `prefix` MAY be empty.

4.3 **Prefix resolution.** An implementation MAY offer a process-wide default
prefix (default: empty). A tag's prefix MUST be resolved **once, at tag
construction**: its explicit prefix if one is given, else the key ring's
default prefix (11.3) if built by a ring, else the process default. A later
change of the default MUST NOT rename an existing tag.

4.4 **Rendered tag name.** The rendered tag name is

```
rendered(tag) = enc(name) "_" enc(instance) "_" enc(prefix)
```

where `enc` is the percent-encoding of Section 7. Both `_` separators are
ALWAYS present, even when the instance or the prefix is empty
(`user_42_`, `epoch_global_`, `t__`). Because `enc` removes every other `_`,
a rendered tag name contains exactly two `_` and the three components can
always be recovered: distinct triples `(name, instance, prefix)` render
distinctly.

4.5 **Injectivity.** `enc` is injective (7.3) and the separators are fixed, so
the map from `(name, instance, prefix)` to the rendered name is injective.
Two tags share a stored version counter if and only if they are the same tag.

4.6 **Constant tags.** A constant tag's version is given at construction as a
base-10 integer; if omitted it is `1`. `increment` and `reset` on a constant
tag MUST succeed and MUST change nothing. A constant tag MUST NOT read or write
storage and MUST NOT take part in bulk version fetches (13.6).

4.7 **Standard tags** obtain their version from a handler (Section 13).

## 5. Versions

5.1 A version is a signed 64-bit integer (range
`-9223372036854775808 .. 9223372036854775807`).

5.2 **Rendering.** A version MUST be rendered in base-10 ASCII with no sign for
non-negative values, a single leading `-` for negative values, no `+`, no
leading zeros (other than the value `0` itself), no decimal point, no
exponent and no digit grouping. Grammar:

```
version = "0" / ( %x31-39 *DIGIT ) / ( "-" %x31-39 *DIGIT )
```

and the value MUST fit in int64.

5.3 **The FK epoch.** `FK_EPOCH_MS = 1767225600000`, the Unix time in
milliseconds of `2026-01-01T00:00:00Z`. It is a fixed constant of this
standard. It MUST NOT be derived from the current year or any configuration.
(A base that reset each 1 January would make new-year seeds smaller than
December's and could resurrect stale entries.)

5.4 **Seed.** Given `now_ms`, the wall clock as whole Unix milliseconds (any
sub-millisecond part is discarded by flooring),

```
seed(now_ms) = (now_ms - FK_EPOCH_MS) * 10
```

The result is signed: before the FK epoch it is negative. At present a seed has
12 digits.

5.5 **Uniqueness argument and its limit.** The design goal is that a tag's
version *never repeats*, because a repeated version would make a stale entry,
cached under that value before, reachable again. Version keys carry a TTL
(13.8), so expiry followed by a re-seed is a *normal* event, not an
exceptional one. Versions grow in two ways: a seed from the clock
(13.3, and `reset` in 13.7) and `+1` per bump (13.4).

Let a tag be seeded at clock reading `t0` (ms) with value `S0 = 10(t0 - E)`
and bumped `n` times before its key expires; its highest version is `S0 + n`.
A later re-seed at clock reading `t1` stores `S1 = 10(t1 - E)`. Then
`S1 > S0 + n` exactly when `10(t1 - t0) > n`. Hence:

> A re-seed is unique if and only if fewer than 10 increments per millisecond
> occurred on average since the previous seed, **and** the clock has not gone
> backwards by more than the gap: with `g` the true time between the two seeds
> and `d` the net amount the seeding clock lost in between, the condition is
> `10(g - d) > n`, so a clock regression is harmless only while `d < g - n/10`
> (ms).

The guarantee therefore **fails only if** more than 10 bumps per millisecond
(10,000 per second) are sustained since the previous seed, or the clock moves
backwards (or two hosts disagree, see 18.4) by more than the gap.

Because `incr` refreshes the TTL (13.8), a tag that is written keeps its key;
the interval `t1 - t0` then spans the key's entire life plus its idle TTL.
Kinds that are bumped in dense bursts and then go quiet SHOULD be given long
TTLs, so that the gap `t1 - t0` is large compared with the burst size `n / 10`
milliseconds; short TTLs are appropriate only for kinds whose bump rate is far
below 10 per ms.

## 6. Canonical order and de-duplication

6.1 The order in which tags are supplied MUST NOT affect the result.

6.2 Before rendering, an implementation MUST sort the tags ascending by the
tuple `(name, instance, prefix)`, comparing each component as the **raw
(unencoded) UTF-8 octets** in unsigned byte-lexicographic order (a proper
prefix sorts first). The comparison is per component of the tuple, not on the
rendered string; the encoded form is NOT used for ordering. An implementation
whose native string order is not UTF-8 byte order (for example UTF-16 code
units in JavaScript or Java) MUST convert.

6.3 After sorting, tags with identical `(name, instance, prefix)` MUST be
collapsed to one. If the collapsed tags differ in kind, or are constants with
different versions, the implementation MUST fail with a `conflict` error.

6.4 The epoch tag (Section 12) takes no special position; it sorts like any tag, and it is part of the tag set that is sorted.

6.5 An ad-hoc key MAY maintain its tags in sorted order as they are added; the
observable result MUST equal sorting at resolution time.

## 7. Text encoding

7.1 Every free-text component (key name, group id, tag name, instance, prefix)
MUST be percent-encoded before the composite string is assembled, replacing
exactly these octets and no others:

| Octet | Replacement |
|---|---|
| `%` (0x25) | `%25` |
| `_` (0x5F) | `%5F` |
| `:` (0x3A) | `%3A` |

7.2 Hex digits MUST be uppercase. Every other octet, including all non-ASCII
UTF-8 octets, space and control characters, passes through unchanged.
Encoding is performed in a single pass over the input (an input `%5F` becomes
`%255F`, never `%5F`).

7.3 `%` is itself encoded, so the encoding is injective, and an encoded text
contains neither `_` nor `:`. Therefore the delimiters `_`, `:t` and `:v` of
Section 8 can never occur inside a component, and the composite string is
unambiguous.

## 8. Composite string

8.1 The composite string is built from a key name, a group id and the canonical
tag list (Section 6) with each tag's resolved version:

```
composite    = "fk2:" key-name "_" group-id *tag-field
tag-field    = ":t" tag-render ":v" version

key-name     = enc-text          ; non-empty
group-id     = enc-text          ; may be empty
tag-render   = enc-text "_" enc-text "_" enc-text
                                 ; enc(name) "_" enc(instance) "_" enc(prefix)
                                 ; name non-empty; both "_" always present

enc-text     = *( enc-char / pct-esc )
enc-char     = %x00-24 / %x26-39 / %x3B-5E / %x60-7F / UTF8-NONASCII
pct-esc      = %x25 ( %x32.35 / %x33.41 / %x35.46 )   ; %25  %3A  %5F
version      = "0" / ( %x31-39 *DIGIT ) / ( "-" %x31-39 *DIGIT )
UTF8-NONASCII = %xC2-DF UTF8-tail / %xE0-EF 2UTF8-tail / %xF0-F4 3UTF8-tail
```

(`UTF8-tail` = `%x80-BF`, per [RFC3629].) `enc-char` excludes `%`, `_` and `:`.

8.2 The composite string is a one-way derivation. It is hashed, never parsed.
The grammar is nevertheless unambiguous: `enc-text` contains no `_` or `:`,
so `tag-render` has exactly two `_` and the three components, and every field
boundary (`:t`, `:v`), can be recovered.

8.3 A key with no tags is valid: `fk2:` key-name `_` group-id.

8.4 Examples (Appendix C lists more):

```
fk2:profile_:tenv_prod_:v1:tepoch_global_:v1:tuser_42_:v302400000000
fk2:a%5Fb_c%3Ad:tepoch_global_:v1:tt_i_P:v1
```

The second example is key name `a_b`, group id `c:d`, one constant tag
`t`/`i` with prefix `P`; note the epoch tag (Section 12) in both.

## 9. Digest

9.1 The digest is the MD5 [RFC1321] of the UTF-8 octets of the composite
string, rendered as **32 lowercase hexadecimal characters**.

9.2 MD5 is used as a fast, ubiquitous, fixed-length key-derivation function.
It is **not** a security control and MUST NOT be relied on for integrity or
authentication (Section 18).

## 10. Identity rendering

10.1 **vtag.** The *vtag* of a resolved tag is
`tag ":" instance "@v" version`, using the **raw** (unencoded) tag name and
instance, and the version of 5.2. Example: `user:42@v302400000000`.

10.2 **Surrogate key.** The surrogate key of a tag is `tag ":" instance` (raw,
unencoded, no version). It is the stable purge handle for a tag.

10.3 An implementation MUST be able to enumerate the vtags and surrogate keys
of a resolved key, in canonical order (Section 6), one per distinct tag. The
prefix is not part of either form. Neither form is encoded: a consumer that
places them in an HTTP header or a URL is responsible for any escaping that
context needs.

## 11. Key rings

11.1 A *key ring* is a named template. It binds a key name, a list of **tag
specs**, and ring-level defaults. It builds keys when given a group id and the
instance values.

11.2 A tag spec has: `name` (REQUIRED), `kind` (`standard` or `constant`,
default `standard`), and OPTIONAL `instance` (fixed instance), `version`
(constants), `prefix`, `handler`. Tag names MUST be unique within a ring; a
ring violating this is rejected with `invalid_input`.

11.3 Ring-level defaults: `prefix`, `handler`.

11.4 **Option merge order**, highest priority first, for each of `prefix` and
`handler`: tag-spec value, then ring default, then process default, then the
built-in default (empty prefix; the handler named `default`). Resolution
happens when the key is built (4.3).

11.5 Instance resolution: a spec's fixed `instance`, else the instance value
supplied for that tag name when the key is built, else (constants only) the
empty string. A standard tag with no resolvable instance MUST fail with
`bad_request`.

11.6 A ring-built key carries the implicit epoch tag (Section 12) exactly like
an ad-hoc key. Its prefix is the ring's default prefix if set, else the
process default (4.3), and its version is the process epoch, both evaluated
**at resolution time** (12.2).
A tag spec that is itself the epoch tag (name `epoch`, instance `global`)
replaces the implicit one.

11.7 A key built by a ring MUST equal the key built ad hoc from the same
resolved tags: ring construction affects only how the tag list is assembled,
never the derivation.

## 12. Epoch tag

12.1 **Implicit epoch.** Every FK/2 key carries the epoch tag: the constant tag
with name `epoch` and instance `global`. These strings are part of the
cross-implementation contract and MUST NOT be changed (they match
`EpochTagName` / `EpochTagInstance` in `go/fragkeys/epoch.go` and the Django
cache utilities). The tag is added to every key automatically, including keys
with no other tags; there is no opt-in and no opt-out. If the key's tag list
already contains a tag with name `epoch` and instance `global` (for example one
pinned to read an older generation, or declared by a ring spec), that tag is
used and no implicit one is added.

12.2 **Version and prefix.** The version is the *process epoch*, taken from
configuration, default `1`. For the implicit epoch tag, version and prefix
(the ring's default prefix if the key was built by a ring, else the process
default prefix) are read **at resolution time**, that is, whenever the
composite string is computed, not when the key object is built. A long-lived
key object or ring template therefore observes an epoch bump: raising the epoch
changes every key's next resolution, which busts all of them at once. (An
explicit epoch tag, 12.1, keeps the version it was given.) This differs from
ordinary tags, whose prefix is fixed at construction (4.3).

12.3 It is an ordinary constant tag: it sorts canonically (6.4) and appears in
vtags and surrogate keys. With empty prefix its rendered name is
`epoch_global_`, and in the composite string it appears between tags such as
`env` and `user`, never forced first (unlike FK/1's convention of prepending it).

12.4 The process epoch MUST be identical across every runtime sharing a cache.

## 13. Storage

13.1 **Handler contract.** A handler exposes string keys and string values and
the following operations. All values are octet strings.

| Operation | Semantics |
|---|---|
| `group_name()` | Stable identifier. Tags whose handlers share a group name belong to one handler group. |
| `get(key)` | Value, or absent. |
| `set(key, value, ttl_s?)` | Unconditional write; replaces any TTL. `ttl_s` absent or null means no expiry. |
| `get_multi(keys)` | Map of the keys that exist; absent keys are omitted. One round trip. |
| `set_nx(key, value, ttl_s?)` | Write only if the key does not exist. Returns whether it wrote. Atomic. |
| `incr(key, ttl?)` | Atomically add 1 to the base-10 int64 stored at the key and return the new value. A missing key is treated as 0 (so the result is `1`). A value that is not a canonical int64, or an increment that would overflow, fails with `not_integer`. Atomic. `ttl` absent: the TTL is left unchanged; `ttl_s`: the TTL becomes that many seconds, in the same atomic step (a Redis `MULTI` of `INCR` and `PEXPIRE`); `none`: any TTL is removed. |
| `set_multi(entries)` | (Metadata level) Write several `(key, value, ttl_s?)` entries in one round trip. |

13.2 **Version storage key.** The stored version of a standard tag lives at

```
version-key = "fk2:v:" tag-render          ; same tag-render as 8.1
```

for example `fk2:v:user_42_`. The value is the version in the rendering of 5.2.

13.3 **Resolving one version** (used when a version is read singly or is found
missing/invalid in a bulk fetch):

1. `get(version-key)`. If present and a *valid version* (13.5): done.
2. If absent: `set_nx(version-key, seed(now), ttl)` then `get(version-key)` and
   return what was read. Seeding MUST use set-if-absent and MUST read back,
   so concurrent seeders converge on the single winning value.
3. If present but not a valid version: apply the legacy reader rule (13.5).

In every write above `ttl` is the effective version TTL of 13.8.

13.4 **Increment.** `increment(tag)` MUST be:

1. ensure seeded: `set_nx(version-key, seed(now), ttl)` (the result is ignored);
2. `incr(version-key, ttl)`; the result is the new version.

`ttl` is the effective version TTL of 13.8.

A bare `incr` on a missing key (which would yield `1`, a value far below any
seed and likely to repeat) is **forbidden** at the tag layer. If step 2 fails
with `not_integer`, read the value: if it is a valid version the cause was
overflow and the implementation MUST fail with `overflow` and MUST NOT wrap or
change the stored value; otherwise apply the legacy reader rule and repeat
step 2 once. `increment` on a constant tag is 4.6.

13.5 **Valid version and legacy reader rule.** A *valid version* is a string
matching `version` of 5.2 and fitting int64. Any other stored value (for
instance the FK/1 float `1748000000000.2002`, `1748000000000.0`, `007`, an
empty string, or `9223372036854775808`) MUST be treated as absent: the reader
MUST overwrite it with a fresh seed using a plain `set` (not `set_nx`) and then
read back and return the stored value. An implementation MUST NOT parse,
truncate or otherwise reinterpret such a value.

13.6 **Bulk fetch per handler group.** To resolve a key, an implementation
MUST group its standard tags by handler group (preserving canonical order
within and across groups) and issue exactly **one** `get_multi` per group,
containing the version keys of that group's tags. Constant tags MUST NOT be
included. Any tag found absent or invalid in the bulk result is then resolved
individually by 13.3. A key made only of constants issues no storage call.

13.7 **Reset.** `reset(tag)` on a standard tag first resolves the current
version `v` (13.3), then computes `s = seed(now)`. If `s > v` it stores `s`
with a plain `set` (and the effective TTL of 13.8); otherwise it performs `incr` (likewise). The version after `reset`
MUST be strictly greater than `v`. `reset` never lowers a version.

13.8 **Version TTL policy.** Cold tags must not live forever, so version keys
carry a TTL.

* **Default version TTL.** Generous: weeks, not days. The default is **21 days**
  (`1814400` s) and MUST be configurable. `none` (no TTL) is a legal setting.
* **Per-kind table.** A *kind* is a tag name (raw, unencoded). A table maps a
  kind to a TTL or to `none`, for example `zebra -> none`,
  `user.mustache -> 24m`. It MUST be cheap to consult: a static, in-process
  structure (implementations SHOULD allow it to be hard-coded or compiled in),
  never a lookup in the cache or a network call. **Lookup order:** the
  per-kind entry, then the default.
* **When it applies.** The effective TTL is applied when the version is
  written: on seed (`set_nx`, 13.3), on the legacy overwrite (13.5), on every
  increment (13.4) and on reset (13.7). Reads, single or bulk, MUST NOT extend
  it. A sliding-refresh mode that touches the TTL on read MAY exist but is not
  the default and is not specified here.
* **On-increment override.** `increment` and `reset` MAY carry an explicit TTL
  (seconds, or `none`); it replaces the effective TTL for that write only.
  Implementations MUST expose this optional TTL on `increment` and `reset` in
  their **public API**, not only in test tooling (conformance level: Storage).
* **Expiry is repair.** A version key lost to expiry (or eviction) is re-seeded
  (13.3). By 5.5 the new value exceeds every earlier one provided fewer than 10
  increments per millisecond occurred on average since the previous seed and
  the clock has not regressed by more than the gap. Loss therefore costs a cold
  cache for that tag, not correctness. Hot-write kinds SHOULD have long TTLs
  (5.5).
* **Planned extension (informative, not specified).** Exemptions per id or per
  id range (for example specific instances that never expire) are anticipated;
  the per-kind table is where they would attach. Implementations MUST NOT
  assume a format for them.

Deployments SHOULD size the cache so that TTL expiry, not memory-pressure
eviction, removes version keys. Eviction is tolerated for the same reason
expiry is: the tag is re-seeded.

13.9 **Resolution is fresh.** Resolving a key MUST consult the handler each
time. An implementation MAY offer an opt-in local version cache, but it is
outside this standard and MUST be disabled when running the TCK.

## 14. Failure behaviour

14.1 If a handler cannot be reached, resolving any key that needs it MUST fail
with `backend_unavailable`. An implementation MUST NOT return a digest computed
from a subset of the versions, and MUST NOT guess or default a missing version.

14.2 **Fail open.** A caller that wraps a cache SHOULD, on `backend_unavailable`,
compute the value itself, MUST NOT write it to the cache, and SHOULD report the
request as a bypass. It MUST NOT serve a cached value under a key whose
versions were only partially resolved.

14.3 `increment` and `reset` that fail MUST surface the error; they MUST NOT
report success.

14.4 The TCK tests 14.1 and 14.3 (fault injection on the memory store). 14.2
describes caller behaviour above the key layer and is not testable through the
shim protocol.

## 15. Concurrency

15.1 `increment` MUST be atomic with respect to concurrent increments: after
`n` completed increments from any number of callers, the version is `v0 + n`
(`v0` the version after seeding), and no two callers receive the same value.

15.2 A reader MUST NOT observe a torn version: a read returns a value that was
stored in full (the old or the new one).

15.3 Concurrent first-time seeders MUST converge: all callers return the same
version, which is the value that won `set_nx`.

15.4 Backends without atomic increment (file, in-memory, framework caches) MUST
provide it with a lock or compare-and-set; a read-then-write is non-conforming.

## 16. Metadata sidecar

(Conformance level **Metadata**.)

16.1 For a cached value stored under digest `D`, the sidecar is stored under
the key `D ":meta"` (the 32-hex digest, a colon, `meta`).

16.2 The sidecar value is one compact JSON [RFC8259] object (no whitespace
outside strings) whose members appear in exactly this order:

| Member | Type | Meaning |
|---|---|---|
| `stored_at` | string | Write time, RFC 3339 UTC, whole seconds (sub-second truncated, not rounded), suffix `Z`: `2026-12-17T00:00:00Z`. |
| `origin_request_id` | string | Identifier of the request that produced the value. |
| `ttl_s` | integer or `null` | The value's TTL in seconds; `null` if it has none. |

String escaping: `"` as `\"`, `\` as `\\`, control characters U+0000 to U+001F
as `\u00xx` (lowercase hex); everything else, including non-ASCII, is emitted
as raw UTF-8. Readers MUST accept any valid JSON object with these members.

16.3 The sidecar MUST have the same TTL as the value. The value and sidecar
MUST be written in one handler round trip (`set_multi`).

16.4 Reads MUST fetch the value and sidecar in the same `get_multi`.

16.5 A reader MUST tolerate: a value without a sidecar (metadata absent), a
sidecar that is not valid JSON or lacks members (metadata absent), and a
sidecar without a value (a miss: the sidecar is ignored). None is an error.

16.6 The value bytes are never modified; a reader that ignores sidecars sees
the same value.

## 17. Conformance levels

An implementation declares the highest level it satisfies and passes **every**
TCK case at that level and below, for each profile it declares.

| Level | Adds | Sections |
|---|---|---|
| **Core** | Tag model, version rendering, ordering, encoding, composite string, digest, key rings, epoch tag, vtag rendering. No storage. | 2, 4 to 12 (excluding stored versions) |
| **Storage** | Core + version storage, seeding, atomic increment, reset, legacy reader, handler contract, bulk fetch, failure behaviour, concurrency. | 13 to 15 |
| **Metadata** | Storage + sidecar. | 16 |

17.1 The legacy profile FK/1 has only the **Core** level and is
derivation-only (Appendix B). An implementation MAY declare FK/1 Core without
FK/2, or both.

17.2 Conformance claims MUST name the TCK version (the commit of `spec/tck`)
and the profile.

17.3 Statements not testable through the shim protocol (14.2; real-backend
timing) are still normative but are verified by review, not by the TCK.

## 18. Security considerations

18.1 **MD5.** MD5 is broken for collision resistance. Here it is a
fixed-length, universally available key-derivation step, not a security
primitive. An attacker who can choose key inputs can construct two logical keys
with the same digest. Implementations MUST NOT use a digest to authenticate
data, and caches holding data of differing trust MUST be separated by key
namespace or database, not by hoping digests differ.

18.2 **Key enumeration.** Version keys are readable by anyone with cache access
and reveal tag names, instances (often entity ids) and a clock-derived seed
(approximate creation time and bump counts). Do not put secrets or personal data
into tag names, instances or prefixes; treat the cache as not confidential
unless the transport and access controls make it so. Sidecars expose
`origin_request_id` and write times to anyone who can read the cache.

18.3 **Cache poisoning through unencoded input.** FK/1 concatenated free text
raw, so a user-controlled instance such as `x:v1:tadmin_1` could forge fields
and make one user's key equal another's. FK/2 percent-encodes `%`, `_` and `:`
in every component (Section 7), which removes forgery of delimiters. Callers
SHOULD still validate instance values; user input SHOULD NOT be allowed to
select the prefix.

18.4 **Clock skew.** Seeds come from the host wall clock. If host A's clock
leads true time by `d` ms and seeds a tag at true time `t0`, the version is
`10(t0 + d - E)`. Since expiry and re-seed are normal (13.8), after the key
expires a correct host re-seeding before `t0 + d` produces a value `<=` that
version, which breaks the uniqueness argument of 5.5 within a window of `d`. A clock that steps backwards has the
same effect. Deployments MUST run an NTP (or equivalent) discipline on every
host that can seed, SHOULD alarm on skew above a few hundred milliseconds, and
SHOULD give hot-write kinds long TTLs (5.5, 13.8) so the gap between seeds
dwarfs any plausible skew. The
`set_nx` rule limits the damage to the *first* seeder of a given tag.

18.5 **Denial of service.** Version-key churn is bounded by the number of live
tags; no unbounded key growth results from bumps (the key count is unchanged).
Stale entries expire by their own TTL, so memory is reclaimed only then.

18.6 **Overflow.** A tag bumped to the int64 maximum cannot be bumped further
(`overflow`, 13.4). Reaching it requires on the order of 9e18 bumps, or a
corrupted store; either way failing closed is intended.

## 19. Migration from FK/1

19.1 **Marker.** Every FK/2 composite string begins with `fk2:`; an FK/1
string begins with the key name. FK/1 and FK/2 digests therefore differ for
the same logical key, and neither profile reads the other's entries.

19.2 **Cutover is one global miss.** Switching a keyspace from FK/1 to FK/2
makes every key miss once and rebuild. No migration of stored values is
required or possible (the digest changes). FK/1 entries and FK/1 version keys
(stored under the bare rendered name, e.g. `User_42GNP`) are never read by an
FK/2 implementation and expire under their TTL; they MAY be deleted by an
operator.

19.3 **Residual collision.** An FK/1 key whose *key name* itself starts with
`fk2:` could produce a composite string equal to an FK/2 string. Deployments
MUST NOT use key names beginning with `fk2:` under FK/1.

19.4 **Legacy reader.** FK/2 version keys live under `fk2:v:`, which FK/1 never
writes, so an FK/2 reader does not meet FK/1 floats at its own keys in a clean
cutover. The legacy reader rule (13.5) is nevertheless REQUIRED, to make
resolution total: values left by an operator copying FK/1 versions, a
mis-aliased store, or corruption are treated as absent and re-seeded, which is
a harmless one-time invalidation of that tag.

19.5 **Dual running.** During a rolling deployment some processes use FK/1 and
some FK/2; they build disjoint keys and a stale FK/1 process keeps reading its
own entries. Invalidation done by an FK/2 process (a bump of `fk2:v:...`) does
**not** reach FK/1 readers. Run both only for as long as it takes to finish the
roll, or invalidate FK/1 keys by raising the FK/1 epoch tag.

19.6 **Ports that sorted** (Java, Swift) already used a canonical order; ports
that kept insertion order change it. Order of supply no longer matters under
FK/2, so call sites need no change.

## 20. References

* [RFC1321] Rivest, R., "The MD5 Message-Digest Algorithm", RFC 1321, 1992.
* [RFC2119] Bradner, S., "Key words for use in RFCs to Indicate Requirement Levels", BCP 14, RFC 2119, 1997.
* [RFC3629] Yergeau, F., "UTF-8, a transformation format of ISO 10646", STD 63, RFC 3629, 2003.
* [RFC3339] Klyne, G. and C. Newman, "Date and Time on the Internet: Timestamps", RFC 3339, 2002.
* [RFC5234] Crocker, D. and P. Overell, "Augmented BNF for Syntax Specifications: ABNF", STD 68, RFC 5234, 2008.
* [RFC8174] Leiba, B., "Ambiguity of Uppercase vs Lowercase in RFC 2119 Key Words", BCP 14, RFC 8174, 2017.
* [RFC8259] Bray, T., "The JavaScript Object Notation (JSON) Data Interchange Format", STD 90, RFC 8259, 2017.
* `spec/tck/PROTOCOL.md` — conformance shim protocol and case format.
* `go/fragkeys/*.go`, `go/testdata/golden_keys.json` — FK/1 reference behaviour and vectors.

## 21. Change log of this spec

| Version | Date | Change |
|---|---|---|
| 2.0.0-draft.3 | 2026-12-18 | Implicit epoch version and prefix are read at resolution time, not captured at key build (11.6, 12.2); the optional TTL on `increment` and `reset` is REQUIRED in the public API, Storage level (13.8). |
| 2.0.0-draft.2 | 2026-12-18 | Owner review: rendered tag name is `enc(tag)_enc(instance)_enc(prefix)` with both separators always present (instance/prefix ambiguity removed, 4.4/4.5); the epoch tag is implicit on every key, no ring opt-in (11.6, 12); version-key TTL policy replaces "SHOULD NOT expire": 21-day default, per-kind table, on-increment override, TTL on seed and increment, uniqueness argument re-derived for normal expiry (5.5, 13.8, 18.4); handler `incr` takes a TTL (13.1); "driver" renamed "conformance shim". |
| 2.0.0-draft.1 | 2026-12-18 | First FK/2 draft: int64 versions seeded from a fixed epoch, `SET NX` seeding, atomic increment, canonical order, percent-encoded composite string with `fk2:` marker, key-ring merge order, sidecar, conformance levels and TCK. FK/1 frozen as Appendix B. |

---

## Appendix A — Collected ABNF

```abnf
composite     = "fk2:" key-name "_" group-id *tag-field
tag-field     = ":t" tag-render ":v" version
tag-render    = enc-text "_" enc-text "_" enc-text   ; name "_" instance "_" prefix
version-key   = "fk2:v:" tag-render
sidecar-key   = digest ":meta"
digest        = 32HEXLC
HEXLC         = DIGIT / %x61-66                   ; 0-9 a-f

key-name      = enc-text                          ; non-empty
group-id      = enc-text
enc-text      = *( enc-char / pct-esc )
enc-char      = %x00-24 / %x26-39 / %x3B-5E / %x60-7F / UTF8-NONASCII
pct-esc       = %x25 ( %x32.35 / %x33.41 / %x35.46 )
version       = "0" / ( %x31-39 *DIGIT ) / ( "-" %x31-39 *DIGIT )   ; int64
UTF8-NONASCII = %xC2-DF UTF8-tail
              / %xE0-EF 2UTF8-tail
              / %xF0-F4 3UTF8-tail
UTF8-tail     = %x80-BF

vtag          = raw-tag ":" raw-instance "@v" version
surrogate-key = raw-tag ":" raw-instance
```

`key-name` and the name part of `tag-render` are additionally required to be
non-empty (a semantic constraint, not expressible without repeating the rule).
Rules `DIGIT` is from [RFC5234].

## Appendix B — Legacy profile FK/1

FK/1 is the behaviour of the family before FK/2 (Python reference
`fragmented-keys-py`, the Go port `go/fragkeys`, PHP, Elixir, TypeScript). It
is **frozen**: no behaviour here will change. The TCK cases under
`spec/tck/cases/legacy-fk1/` derive from `go/testdata/golden_keys.json`.

B.1 **Composite string.**

```
fk1-composite = key-name "_" group-id *fk1-tag-field
fk1-tag-field = ":t" tag-name "_" instance prefix ":v" fk1-version
```

* No profile marker. No encoding of any component; every component is used
  verbatim as UTF-8, including `_` and `:`.
* Tags appear in **insertion order** (the order supplied). Order is significant.
  No sorting, no de-duplication.
* The tag field is `tag-name` `_` `instance` `prefix`, with the prefix being the
  process-wide prefix resolved at tag construction (for the golden vectors,
  `GNP`).

B.2 **Version spelling.** `fk1-version` is the decimal text of an IEEE-754
double exactly as CPython `repr(float)` renders it: shortest round-trip digits,
always a `.0` for whole numbers below 1e16 (`1.0`, `1748000000000.0`),
exponent form from 1e16 (`1e+16`), drift preserved (`1748000000000.2002`).
The TCK supplies FK/1 versions as **text** (`version_text`) so a shim need not
format floats; the Go `pyfloat` package is the reference formatter.

B.3 **Versions and storage.** Standard tags store the float text under the bare
rendered name `tag-name "_" instance prefix`, seeded from the clock in
milliseconds as a float, bumped by `+0.1` with a read-then-write (not atomic;
concurrent bumps can collapse). Constant tags default to version `1.0`.

B.4 **Digest.** MD5 of the UTF-8 composite string, lowercase hex, 32 characters.

B.5 **Epoch.** The epoch is a constant tag `epoch` / `global`, conventionally
prepended first (`WithEpoch`), default `1.0`.

B.6 **Known defects** (the reasons FK/2 exists): ambiguous without encoding
(`a_b`/`c` and `a`/`b_c` both render `a_b_c`; a `:` in an instance forges
fields); order of supply changes the key; float spelling is language dependent;
the bump is not atomic; seeding is racy.

## Appendix C — Worked examples

Clock `2026-12-17T00:00:00Z` (`1797465600000` ms) gives
`seed = (1797465600000 - 1767225600000) * 10 = 302400000000`.

| Input | Composite string | Digest |
|---|---|---|
| key `profile`, no group; constant `env`/`prod` (v1); standard `user`/`42` at the seed; implicit epoch | `fk2:profile_:tenv_prod_:v1:tepoch_global_:v1:tuser_42_:v302400000000` | `25538f7461ea5b51602de97ce5d219ca` |
| tag `a_b`/instance `c` | `...:ta%5Fb_c_:v1` | distinct from tag `a`/instance `b_c`, which renders `...:ta_b%5Fc_:v1` |
| instance `x:y`, prefix `P` | `...:tt_x%3Ay_P:v1` | |
| key `bare`, no tags | `fk2:bare_:tepoch_global_:v1` | `560fbf7e3a936953720ed82f01edcac1` |

The TCK cases in `spec/tck/cases/` are the exhaustive list of worked examples.
