# Joss Language Architecture

[Index](README.md) · Before: [status](ESTADO_IMPLEMENTACION.md) · After: [contributing](CONTRIBUIR.md)

## Real pipeline

```text
fuentes .joss
  → lexer (`pkg/parser/lexer.go`)
  → parser Pratt (`pkg/parser`)
  → AST (`pkg/parser/ast*.go`)
  → análisis semántico (`pkg/analyzer`)
    (collectDeclarations → projectScope → validateNominalContracts → analyzeSourceBodies)
  → diagnósticos (`pkg/diagnostics`)
  → PreparedProgram (Canónico)
  → Joss Native IR (`pkg/ir`) + Verificador de Dominancia SSA
  ┌───────────────────────┼──────────────────────────┐
  ▼                       ▼                          ▼
`joss run`             `joss server/program`     `joss build`
Joss Native JIT        Joss Native HTTP/GUI      Joss Native AOT
(AMD64 / ARM64)        (`std/http` + extern OS)  (Código Máquina / LLVM opcional)
```

```mermaid
flowchart TD
    S["Fuente .joss"] --> L["Lexer"]
    L --> T["Tokens"]
    T --> P["Parser Pratt"]
    P --> A["AST"]
    A --> N["Analyzer"]
    N --> D["Diagnósticos"]
    N -->|sin errores| PP["PreparedProgram"]
    PP --> IR["LowerAndVerify: Joss Native IR (SSA/3AC)"]
    IR --> V["IR Verifier (Dominancia SSA)"]
    V --> JIT["Joss Native JIT (AMD64 / ARM64)"]
    V --> NB["Native Backend (`pkg/backend/native` · `pkg/backend/llvm` opcional)"]
    NB --> EXE["Ejecutable Nativo Standalone (100% Joss puro, 0 Rust, 0 C11)"]
```

All user execution and compilation commands (`joss run`, `joss server start`, `joss program start`, `joss build`, `joss test`, `joss eval`, `joss repl`, and `joss emit-ir`) operate **100% on Joss Native (`BackendNative` x86_64 and AArch64)** with **zero Rust and zero C11 runtime in core** (enforced by `TestArchitecture_ZeroRustAndZeroCInCore` and `TestArchitecture_ZeroGoRuntimeEngineOrLegacyRunner`).

The complete runtime lives in **pure Joss (`std/*.joss`)** backed by declarative `extern` bindings to OS DLLs and syscalls (`kernel32.dll`, `ws2_32.dll`, `bcrypt.dll`, `winsqlite3.dll`, `libc`, `libsqlite3`):
- `std/sys/os.joss`, `std/mem/arena.joss`, `std/mem/gc.joss`: per-request Arena allocator, Mini-GC, and OS primitives.
- `std/net/socket_native.joss`, `std/http/server.joss`, `std/http/runtime_helpers.joss`, `std/http/client_host.joss`: concurrent HTTP/TCP server, WebSockets, sessions, rate-limiting, and HTTP client in pure Joss.
- `std/auth/crypto_host.joss`: SHA-256, PBKDF2, HMAC, MD5, JWT, and TOTP in pure Joss, with direct OS CSPRNG (`BCryptGenRandom` / `getrandom`).
- `std/database/db_native.joss`, `std/database/blueprint.joss`, `std/database/model_native.joss`, `std/database/grandb.joss`: native SQLite via FFI, Schema DDL, and Model ORM.
- `std/date/datetime.joss`, `std/json/decoder.joss`, `std/system/io_streams.joss`, `std/system/cron_host.joss`, `std/system/cron_scheduler.joss`: dates, JSON, file streams, and Cron tasks in pure Joss.
- **Optional LLVM bridge (`pkg/backend/llvm`)**: activated only when the project explicitly declares `llvm: true` and its external libraries in `joss.yaml` (`libraries: [...]`), emitting self-contained LLVM IR over `libc` with zero Joss `.c` files.

The native path centralizes lowering and verification in `ir.LowerAndVerify`.
`joss run`, `joss build`, and `joss emit-ir` use that same
input and preserve whether an error occurred during lowering or verification.
JIT and AOT share x86_64 instruction emission; they differ only in publishing
code to memory or an executable container. The in-memory JIT also has an ARM64
Unix path with relocations and RX code pages separated from RW data pages.
Windows ARM64 has `emit-only` AOT support for memory, console output, files,
and process termination through Win32 imports (`VirtualAlloc`, `WriteFile`,
`CreateFileA`, and `ExitProcess`), but JIT fails with `JOSS-NATIVE-001` until
in-memory IAT resolution exists. POSIX primitives without a Windows adapter,
including `__joss_syscall`, fail before PE emission, so a Windows binary never
embeds Unix syscalls.

The server socket ABI covers Windows AMD64/ARM64, Linux/Android AMD64, macOS
AMD64, and Linux, Android, and macOS ARM64. macOS AMD64/ARM64 emit native BSD/Darwin
syscalls, the native `sockaddr_in` layout, and CSPRNG via `arc4random_buf`. On Windows ARM64, `listen`, `accept`, `recv`,
`send`, `close`, name resolution, and `connect` use Winsock. For secure outbound
connections (`https://`), `Socket::tls` dynamically loads the available runtime TLS
provider (`LoadLibraryA`/`GetProcAddress` on Windows, `dlopen`/`dlsym` on Linux,
Android, and macOS) with certificate and SNI verification, failing explicitly when no
TLS adapter is present without breaking plain HTTP binary startup.
`joss server` keeps the Go HTTP backend across supervised restarts. `--native`
forces the Joss server and exits with a diagnostic when JIT lacks a required
capability.

Lowering prunes unreachable IR functions in console and web projects. The roots
are `main` and, when present, `__joss_http_dispatch`; view and asset helpers are
kept only when reachable from those roots. A pure operation such as
`GranDB::toSql` therefore does not pull in DB queries from unrelated methods.
`json_decode` and `JSON::parse/decode` use the canonical parser in
`std/json/decoder.joss` and lower to shared Joss calls used by the interpreter,
JIT, and AOT when the argument has the static type `string`. AMD64 and ARM64
emitters compile the parser; homogeneous string maps use typed helpers.
Heterogeneous dynamic maps still lose their type tags in native IR/backend, so
`mixed` arguments and reading a string from a JSON object do not yet have full
JIT/AOT parity and remain pending.
Strict equality policy lives in `std/mem/value_semantics.joss`: `===` and `!==`
compare type and value without coercion, including recursive collections. The
native runtimes expose only the `__joss_value_kind` representation primitive;
they do not duplicate semantic policy.
The emitters also no longer fabricate empty adapters for missing `Router`,
`Schema`, `Plugin`, `GranDB`, or `HttpServer` methods. Every call must have a
Joss implementation or a real native primitive; otherwise compilation fails
with `JOSS-NATIVE-001`.

Common lowering binds service and built-in calls to their Joss functions
`__joss_host_<Clase>_<metodo>` and `__joss_builtin_<nombre>` when their
signatures are compatible. It can fill optional arguments, box scalars for
`mixed` parameters, and adapt a typed array to `array` while preserving
its representation. The instance receiver becomes the first argument.
The `Request` facade reads the request context directly. JIT and AOT
emitters consume the same IR call.

`semanticanalyzer.LoadProject` preserves each file as an `analyzer.SourceUnit` (including `main.joss`, `routes.joss`, `api.joss`, and all `.joss` files under `app/`); it does not concatenate ASTs and lose their origin. First it registers global declarations of functions, classes, interfaces, and enums, then validates nominal contracts, and finally analyzes each method with an independent lexical scope. Native classes come from `Runtime.RegisterNativeClasses`; plugins contribute their JP v2 symbol indices.

## Responsibilities

| Package | Responsibility |
|---|---|
| `pkg/parser` | Tokens, lexer, precedences, parser, and AST nodes. |
| `pkg/typesystem` | Canonical names, inference, explicit coercion, primitive methods, and assignment compatibility. |
| `pkg/analyzer` | Source units, scopes, symbols, expression inference, signatures, reachable flow, and `PreparedProgram` generation. Never imports `pkg/core`. |
| `pkg/diagnostics` | Common model: code, severity, message, file, range, explanation, and suggestion. |
| `pkg/core` | Adaptation of real catalogs to the analyzer, interpreter (`ExecutePrepared`), and built-in primitives. |
| `pkg/runtime/errors` | Structured runtime error and Joss stack frames, with no framework dependencies. |
| `pkg/runtime/value` | Evaluator-independent value semantics, including Unicode indexing. |
| `pkg/runtime/plan`, `pkg/runtime/frame` | Callable plans, slots, and tagged representation used to accelerate local resolution; they do not form portable bytecode. |
| `pkg/pluginruntime`, `pkg/pluginpkg` | Isolated loading, verification, and symbol resolution for JP v2 plugins. |
| `pkg/bytecode` | Compressed AST serialization (`JOSSBC2Z` format exclusively for `.jp` plugins, never for AOT native binaries). |
| `pkg/ir` | Canonical Joss Native IR: CFG, basic blocks, typed SSA/3AC instructions, lowerer from `PreparedProgram`, and verifier. |
| `pkg/backend/native` | Native compilation backend: real machine-code generator and LLVM emission for standalone executables. |
| `cmd/joss` | CLI, project analysis, execution (`run`), server (`server start`), native compilation (`build`) with selective pruning (`no<driver>`), and tools. |
| `vscode-joss` | LSP/editor. Consumes the generated core catalog. |

## Sources of truth

- Keywords and symbols: `pkg/parser/token.go`; `parser.KeywordNames()` and `parser.SymbolDefinitions()` are the projections for the lexer, formatter, and generators.
- Types and compatibility: `pkg/typesystem`, including semantic classifications such as `Type.IsNumeric()`.
- Primitive methods: name and return type in `pkg/typesystem/primitive_methods.go`. `pkg/analyzer` projects that metadata and `pkg/core/primitives.go` keeps only the runtime implementation. Every definition must be covered by `TestPrimitiveMethodCatalogHasRuntimeImplementations`.
- Global built-ins: `pkg/core/builtins.go` declares name, dispatcher domain, and return type in a single place. The runtime dispatches directly through that descriptor and rejects names outside the catalog.
- Native classes/methods: calls to `registerNative` inside `Runtime.RegisterNativeClasses()`; their return types are typed in `pkg/core/native_signatures.go`.
- Plugin symbols: `pluginpkg.SymbolIndex` embedded in each `.jp`.
- Diagnostics: `pkg/diagnostics.Diagnostic` and codes emitted by `pkg/analyzer`.
- VS Code catalog: `vscode-joss/src/server/generated/languageCatalog.json`, generated via `go run ./tools/cataloggen`.
- Native documentation catalog: `docs/CATALOGO_NATIVO.md`, generated via `go run ./tools/docgen`.

CI runs `go run ./tools/cataloggen --check` and `go run ./tools/docgen --check`; manually editing generated catalogs is invalid.

## Scopes and symbols

- Every function, method, `Init`, and closure has its own scope.
- Parameters belong solely to their callable.
- Control blocks use the callable's scope to reflect the current runtime.
- The `foreach` binding can be reused in another loop; the runtime treats it as assignment.
- Top-level classes and functions are resolved at the project level.
- If a Joss-declared class shares a name with a native handler, its unshadowed native contracts remain visible to the analyzer; static methods with source bodies execute from Joss, while methods without a source implementation retain the native fallback. Joss static properties initialize once per root runtime, are shared by its request forks, and are cleared when the owning runtime is freed.
- Native globals and plugin symbols are injected via `analyzer.Environment`.
- A named function does not inherit caller source variables or top-level variables: it receives parameters, locals, `this`, and host/plugin bindings. A closure does capture lexically.
- Parameters require an explicit type; `mixed` is never introduced silently.
- A `ref` parameter receives a temporary alias to the caller's mutable binding. Both analyzer and runtime require bilateral marking, an l-value, non-constness, and an strictly invariant type.
- Visibility has no default: parser, analyzer, and runtime preserve and validate `public`, `private`, and `protected`.

## Build and execution

The emitters in this version cover AMD64 and ARM64. Architecture selection cannot fall back to AMD64 by default: unknown targets and 32-bit ARM are rejected explicitly because no emitter is implemented for them.

The canonical target registry distinguishes four states: `unsupported`,
`emit-only`, `core-verified`, and `stdlib-verified`. Emitting a PE, ELF, or
Mach-O header proves only `emit-only`; verified states require executing the
generated binary on real hardware with the same OS/architecture combination.
`joss targets` projects this registry for people and `joss targets --json` for
CI. `arm69`/`aarch64` normalize to `arm64`, while `amd69`/`x86_64` normalize to
`amd64`, without introducing new architectures.

Development mode interprets the `PreparedProgram` (`Runtime.ExecutePrepared`). Each callable invocation creates an independent lexical frame; there is no dynamic scope between caller and callee. This prevents a recursive call from reading or overwriting caller locals. The runtime limits depth to 1024 frames by default, and closures write only to their captured environment. Annotated return types are validated in both analyzer and runtime, and the analyzer requires provably exhaustive termination.

Before executing a callable, `pkg/runtime/plan` may assign slots to parameters
and locals. `frame_runtime.go` uses those slots and keeps a fallback for bindings
that do not fit the plan. Class metadata, accesses, and scopes are cached; any
semantic change must compare the fast path against the general path. Loop
controls scan for direct jumps in the planned AST and currently do not traverse every
ternary/match, a limitation recorded in the audit.

Safe references do not expose Go pointers: `core.VariableReference` preserves the value/type/constness binding during a call and the evaluator dereferences automatically. A reference is not a storable Joss value and cannot cross async/plugin boundaries.

Raw `*T` pointers belong exclusively to the native pipeline and require an
`unsafe` block. IR represents them with `LoadInst`, `StoreInst`, and `CastInst`;
the optimizer may only remove or forward stores whose destination is a known
`AllocaInst`. External memory, arena chunks, and mini-GC headers always retain
their side effects.

The effective native-memory policy lives in `std/mem/`: `arena.joss` creates,
grows, measures, resets, and destroys arenas and `JossOwnedScope`; `gc.joss`
allocates, discovers roots, marks, traces, and sweeps the Mini-GC;
`buffer.joss` controls creation, copy-on-resize, and destruction of
`ByteBuffer`/`StringBuilder`; and `raw.joss` governs heap allocation, zeroing,
resizing, and release for every native module. The LLVM prologue registers
these callbacks before user code runs. C retains only the ABI bridge, TLS
state, physical register/stack-boundary capture, and five encapsulated libc
bootstrap calls; it contains no arena allocator, permanent slabs, or second
mark-and-sweep implementation. Existing `malloc/calloc/realloc/free` calls in
DB, HTTP, sessions, WebSocket, GUI, and concurrency are redirected to the Joss
policy. Growing request-scoped array and map buffers are copied into the arena
and keep no parallel allocation list.

`std/system/cache.joss` also controls the complete Cache lifecycle: TTL,
concurrent exclusion, deep cloning, and one `JossOwnedScope` per snapshot.
Overwriting, expiring, forgetting, or flushing an entry destroys its scope;
`Cache::get` clones the value into the caller's active arena or Mini-GC. The
former `fn_Cache_*` functions and their global tables were removed from C.

`joss build` always compiles through the native AOT path (`PreparedProgram → Joss Native IR → ir.VerifyProgram → Native Backend / LLVM -O3`), generating real self-contained native executables (PE `.exe`, ELF, Mach-O) in `build/` without serializing the AST or embedding a Go runtime:
- **Exact decimal**. The IR preserves the integer coefficient and base-ten scale. JIT and AOT share the arithmetic in `std/math/decimal.joss` and pass the value as a tagged reference. Conversion to `float` is explicit.
- **Pure CLI programs**: Compiled to pure machine code / LLVM `-O3` (~14 KB - 32 KB) with no companion DLLs.
- **Applications with web/DB/GUI services**: Selectively link the C11 modules in `runtime/native/` required by the program and seal the encrypted VFS/configuration with AES-256 (`env.enc`).

A global runtime symbol without an implementation for the target stops compilation with an unresolved-symbol error. The CLI performs AOT capability validation before preparing CSS or querying external data, so an incomplete target fails before those side effects. Transitional pass-through adapters are reserved for the `Router`, `Schema`, `Plugin`, `GranDB`, and `HttpServer` method families; they do not stand in for Standard Library functions and do not prove functional parity for those services. `Auth`, `SEO`, and `Turnstile` placeholders no longer hide missing logic: these calls require a Joss implementation and fail with `JOSS-NATIVE-001` when one is absent. AOT parity for `strpos`, `substr`, `urldecode`, and other primitives must be checked separately on AMD64 and ARM64 before an HTTP flow is considered complete.

The native primitives `Socket::listen`, `Socket::accept`, `Socket::receive`, `Socket::send`, `Socket::close`, and `Socket::tcp` are checked against their ABI. `Socket::tcp` delegates only resolution (`getaddrinfo`) and `connect` to the system: Winsock on Windows, libc plus a syscall on Linux/Android, and libSystem plus a syscall on macOS; HTTP/TLS remains in Joss. In JIT mode, HostBridge callbacks remain limited to Windows AMD64; programs without callbacks can use native socket primitives on supported targets.

AMD64 `extern` calls classify integer/pointer and `float` arguments independently under SysV, use RDI–R9 and XMM0–XMM7, spill overflow arguments to the stack in source order, and preserve 16-byte alignment. AAPCS64 applies the same independent classification to X0–X7 and D0–D7, including floating return in D0 and aligned overflow spills. On Mach-O, the ISA backend calls through non-lazy GOT slots in `__DATA` and emits `__LINKEDIT` plus `dyld` bind metadata; adding only `LC_LOAD_DYLIB` is not treated as valid linking.

Every emitted Mach-O includes integrated ad-hoc signing (`LC_CODE_SIGNATURE`, SuperBlob, and a SHA-256 CodeDirectory over 4 KiB pages). On ARM64, code, rodata, data, and GOT addresses use PC-relative `ADRP+ADD`, not absolute addresses that conflict with PIE and ASLR. These format properties do not promote a target to verified without execution on real macOS hardware.

Likewise, JPBC only defines plugin execution. When documenting
“compilation”, state which of the representations is being used.

In JIT and AOT, a console program can query resident memory with `Memory::rss()` and request a collection with `Memory::trim()`. If the system cannot report RSS, `Memory::rss()` returns `0`. Growth diagnostics compare RSS when both samples are available and continue to measure the managed heap separately.

`Memory::gcStats()` reports the last measured pause, cumulative pause time, and longest pause in `last_pause_ns`, `total_pause_ns`, and `max_pause_ns`. A monotonic clock measures each completed collection from the point where the collector can read roots through sweeping and sampling memory pressure. The counters start at zero and skip unavailable clock samples.

The policy written in Joss adjusts the threshold using the live set, reclaimed bytes, collection time, and the allocation rate between pauses. `bytes_since_collection` and `mutator_interval_ns` expose the latest rate sample. `system_headroom_bytes` reports estimated headroom on Windows and Linux. On macOS, `-3` indicates normal pressure and `-2` indicates elevated pressure. `-1` indicates that no sample is available yet. The runtime queries the operating system during collection and uses the page size as the minimum allocation budget.

### Automatic memoization of recursion

The IR shared by JIT and AOT can memoize global functions that accept one or two `int` parameters, return `int`, operate on local values and can make two recursive calls along one execution path. The check excludes access to global values, I/O and calls to other functions. Each invocation, including those running concurrently, has its own table and records results after computing them.

The policy in `std/compiler/autodp.joss` starts with a budget of one system page. It admits another page only after observing reuse and when the collector has headroom. If the sample fills without any hits, subsequent recursive calls stop consulting the table. Use `JOSS_DISABLE_AUTODP=1` to compare execution with the original recursion.

## Dependency rule

Language layers (`parser`, `typesystem`, `diagnostics`, `analyzer`) do not import `core`. `core` adapts its registries to the analyzer. This direction prevents the type checker from depending on server or database side effects.

The server keeps its HTTP adapters outside the interpreter: `request_data.go` translates `net/http` into the stable map consumed by Joss, and `rate_limiter.go` encapsulates rate-limiting state. `handler.go` remains an orchestrator and must not re-absorb these responsibilities.

## Internal evaluator boundaries

Calls maintain a single evaluated path. `call_arguments.go` transforms source expressions and applies positional/named/default/ref binding; `call_method.go` installs parameters and manages the frame, recursion, defers, and return contract; `callable_dispatch.go` adapts closures, bound methods, plugins, and Go functions to that path; `evaluator_call.go` only resolves a source call and the built-in domain. Historical public entry points delegate rather than reimplementing rules.

Infix operators are coordinated in `evaluator_infix.go` because observable order —coalescing, pipeline, short-circuit, entry, right-hand evaluation, and exit— must remain explicit. Their domain behaviors live in `evaluator_control.go`, `evaluator_pipeline.go`, `evaluator_numeric.go`, `evaluator_stream.go`, and `evaluator_update.go`. A new operator must not be added directly to the coordinator unless it affects evaluation order.

In the analyzer, `infer_nominal.go` extends `typesystem.Assignable` with project classes/interfaces; `infer_narrowing.go` creates scopes refined by `is` and null comparisons. These rules remain separate from the runtime: they share types and metadata, not execution or state.

## Third architecture phase — September 2026

The analyzer has an explicit semantic pipeline: declaration collection, project scope, nominal contracts, bodies/callables, and diagnostics. Responsibilities are split across files in the same package to preserve encapsulation and avoid artificial public APIs. `call_resolution.go` and `member_resolution.go` project functions, methods, natives, primitives, and plugins into the semantic signature of `Callable`; execution remains in `core`.

Before changing infrastructure, characterizations were added for runtime (fork/reset/reuse), HTTP (503, CORS, sessions, CSRF, and response), and publishing (ZIP, traversal, lockfile, and registry). These tests already found and fixed a real residual-state bug in `Runtime.Free`. The handler and CLI remain large coordinators: further extraction is conditioned on completing WebSocket, response mapping, and additional registry cases.

Negative rules hold: analyzer does not import core, parser knows nothing of runtime, server does not redefine semantics, formatter does not discard trivia to reuse the lexer, and VM does not define published semantics. `@json` and `NativeMethodDefinition` remain P1 debt items until a maintainable shared representation is in place.

## Fourth architecture phase — September 2026

Runtime lifecycle lives in `runtime_lifecycle.go`: construction, pool, acquisition, host bindings, and reset. `Runtime.Free` clears all per-request/per-execution state and caches; it does not close `DB`, because the SQL pool is a shared external resource owned by the application. `Fork` copies mutable maps, resets cursors/caches, and shares only immutable AST/plans/configuration, plugin registry, and external resources. Concurrent and isolation tests protect these rules.

`MainHandler` acquires the fork and immediately registers a single cleanup. Result adaptation resides in `response_writer.go`; request decoding continues in `request_data.go`, rate limiting in `rate_limiter.go`, and session/CSRF remains in the handler until its backends are completed. The published boundary recognizes string, JSON, RAW, FILE, STREAM, and REDIRECT; other values fall through to the file/404 fallback.

`NativeMethodDefinition` is semantic metadata, not runtime reflection. It publishes only reliable name, return type, and parameters, distinguishing unknown arity. Stack, Queue, and Math are the initial migration; other classes use the legacy adapter. All of them ultimately project to `analyzer.Callable` and generated catalogs.

`pkg/viewtemplate` owns the minimal shared directive syntax. The scanner recognizes ranges, quotes, and nested parentheses; runtime and linter share `@json` interpretation. Rendering, file access, and lint policies remain in their respective domains.

Authority is explicitly divided: syntax truth in parser, type truth in typesystem/analyzer, runtime truth in Interpreter/core, and tooling as a projection. The VM participates only in a declared differential corpus for supported features; it never defines published semantics.

## Fifth architecture phase — September 2026

The fifth phase consolidates ownership, safe concurrency, session contracts, and the lifecycle of plugins and WebSockets:

- **Plugin and Native Driver Ownership**: The plugin registry shares catalogs and ASTs treated as immutable; each `Runtime` implements `PluginAwareHost` and keeps AST engines and namespaces bound to its execution. Dynamic drivers use reference-counted ownership: the loading runtime owns the handle, each `Fork()` retains it, and each `Free()` releases it. The last owner executes `FreeLibrary`/`dlclose`; `Unload()` rejects explicit unloading while borrowers exist and serializes against active calls.
- **Session and Flash Response Contracts**: `memory`, `file`, and `redis` are the only accepted backends; an unknown name fails explicitly. Each request receives a snapshot that recursively clones JSON maps and slices to prevent aliasing before `saveSession`. Any failure persisting flash data cancels `Location` and produces HTTP 500.
- **WebSocket Isolation and Callbacks**: The connection currently executes `onMessage` and `onClose`; the handler receives the socket followed by positional route parameters. `onConnect`, `onError`, and a `$params` variable are not yet part of the implemented contract. The server provides a forked runtime per request, while tests protect cleanup, panic isolation, and concurrent messaging.
- **Runtime Pool Defense**: `Runtime.Free()` uses `atomic.Bool.CompareAndSwap` so only one caller can clean up and return an instance to `sync.Pool`. Global asset initialization is serialized independently so concurrent acquisitions do not write the singleton simultaneously.
- **Native Metadata Expansion**: Nine classes use `NativeMethodDefinition` (`Stack`, `Queue`, `Math`, `JSON`, `Markdown`, `UUID`, `Lang`, `Console`, `Zip`). Text operations are exposed as global functions; native metadata publishes names and return types for the remaining classes.
- **Rune-Aware Positioning in View Templates**: The directive scanner and linter (`pkg/viewtemplate`) computes exact columns by counting UTF-8 runes, guaranteeing absolute consistency in diagnostics against multibyte characters.

## Sixth architecture phase — Joss Native + `extern` and optional LLVM bridge

- **Joss Native as default engine (zero CLI flags)**: `joss run`, `joss server`, `joss program`, and `joss build` compile by default using the native backend (`x86_64` and `AArch64`) with a linear-scan register allocator (`pkg/backend/native/regalloc.go`), redundant boxing elimination (`pkg/ir/optimizer.go`), `__joss_syscall` intrinsic, and direct `extern` dynamic import from OS DLLs/SOs (`std/sys/win32.joss`, `std/sys/linux.joss`, `std/net/socket_native.joss`) without unnecessarily linking Rust or C.
- **Automatic LLVM bridge under explicit manifest (`joss.yaml`)**: Auto-imports remain exclusive to the Joss language. When a project uses `extern` against third-party external libraries, the automatic selector activates the LLVM bridge only if `llvm: true` and each library are declared in `joss.yaml`; otherwise it aborts with `JOSS-LLVM-001` or `JOSS-EXTERN-001`. Under LLVM, `libjoss_rt_rs.a` is linked strictly on demand.
