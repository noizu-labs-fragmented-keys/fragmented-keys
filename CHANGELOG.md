# Changelog

## 2026-12-18
- tck: cross-implementation interop mode (`fk-tck interop`, `cases/interop/`, PROTOCOL.md section 9) and optional `flush` on `store.use` (default `true`); refshim implements `flush`. Go and Python verified interoperable on a shared Redis.
- spec: FK-SPEC 2.0 draft (`spec/fk-spec-2.md`, profile FK/2), TCK shim protocol, language-neutral cases (core/storage/metadata/legacy-fk1, plus Redis-only cases), Go runner (`spec/tck/runner`) and reference conformance shim (`spec/tck/refshim`); FK/1 frozen as Appendix B. PR #2 (`feature/fk-spec-2`).
- spec: owner-review amendments (draft.2, draft.3): `_` always separates instance and prefix; implicit epoch tag on every key; version-key TTL policy (21-day default, per-kind table, on-increment override); "driver" renamed "conformance shim"; Redis-backed cases with a stdlib RESP client in the shim.
- spec: draft.3: implicit epoch read at resolution time (not at key build); optional TTL on increment/reset is public API (Storage).
