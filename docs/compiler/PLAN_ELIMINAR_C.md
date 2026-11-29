# Plan Maestro Joss-First: eliminar `runtime/native/`

Este documento define la migración desde el runtime C restante hacia una
arquitectura formada exclusivamente por Joss, Go y los exports Rust que ya
existen. El código y los tests ejecutados son la fuente de verdad.

## 1. Resultado final

```text
Fuente Joss
  → parser/analyzer Go
  → PreparedProgram → Joss Native IR
  → LLVM o código máquina
  → std/ escrita en Joss
  → primitivas de SO ya disponibles en Rust o ABI del sistema
```

Al terminar:

- `runtime/native/` no existe ni se compila.
- La semántica y la biblioteca estándar viven en `std/`.
- Go analiza, verifica, optimiza y compila; no entra al ejecutable.
- Rust no define semántica. Sólo ofrece primitivas existentes de SO, sockets,
  crypto, concurrencia, KV y helpers SQL.
- No se modifica `runtime/rust/`; sólo se consumen sus exports actuales.
- Las llamadas inevitables a libc/SO se emiten desde Joss, LLVM o Rust; no
  constituyen un runtime C propio.
- Todos los modos de ejecución conservan una sola semántica.

## 2. Principios

### Joss primero

Cada función C se clasifica en este orden:

1. Semántica o algoritmo → `std/*.joss`.
2. Representación de valores → Joss, validada por IR.
3. Primitiva de máquina → instrucción IR, intrinsic o `extern` del sistema.
4. Operación privilegiada de SO → export Rust ya existente.
5. Export inexistente → mejorar Joss/IR para expresarlo; no crear otro wrapper
   C ni ampliar Rust mientras rija la prohibición actual.

### Rust es plataforma, no el nuevo runtime

No se trasladan a Rust arrays, maps, strings, objetos, fechas, JSON, router,
ORM, sesiones, caché, serialización ni reglas del lenguaje.

### C se elimina por símbolos

Una wave termina cuando todos los call-sites enlazan al owner Joss, LLVM,
x86_64 y AArch64 lo aceptan, el símbolo C desaparece de tablas y declaraciones,
y pasan pruebas nativas reales. No cuenta conservar dos implementaciones bajo
`#ifdef`.

## 3. Estado inicial

Quedan aproximadamente 15,132 líneas C:

| Dominio | Archivos | Líneas aprox. |
| --- | --- | ---: |
| DB y wire | `joss_db_rt.c`, `joss_db_wire.inc` | 3,861 |
| Core de valores | `joss_rt.c` | 2,102 |
| HTTP | `joss_web_rt.c` | 2,055 |
| Built-ins | `joss_builtins_rt.inc` | 1,824 |
| Sesiones/JSON/multipart | `joss_session_rt.inc` | 1,256 |
| GUI | `joss_gui_rt.c` | 882 |
| Servicios/WS/cron | varios `.inc` | 1,265 |
| Concurrencia/crypto | módulos C y `.inc` | 1,057 |

La memoria ya es Joss-first:

- `std/mem/arena.joss`: arena y `JossOwnedScope`;
- `std/mem/gc.joss`: allocate, roots, mark, trace y sweep;
- `std/mem/buffer.joss`: buffers y builders;
- `std/mem/raw.joss`: política general del heap;
- `pkg/analyzer/ownership.go`: movimientos, préstamos y escapes.

C conserva puente ABI, TLS, captura de pila/registros y cinco primitivas libc
de bootstrap. Desaparecen en las primeras fases.

## 4. Bootstrap sin C

Para romper el ciclo «Joss necesita runtime para ejecutar el runtime» se crea
un perfil **bootstrap allocation-free**:

1. El compilador marca funciones `__joss_bootstrap_*`.
2. Sólo admiten enteros, punteros raw, branches, loads/stores, intrinsics y
   `extern` autorizados.
3. El verificador rechaza arrays, maps, strings gestionados, closures o
   asignación recursiva dentro del bootstrap.
4. LLVM, x86_64 y AArch64 emiten estas funciones antes de inicializar `std/`.
5. El prólogo llama directamente a owners Joss; ya no registra callbacks C.

Primitivas mínimas nuevas de IR/backend:

- `raw_alloc`, `raw_resize`, `raw_free`, `raw_zero`, `raw_copy`;
- load/store raw de 8, 16, 32 y 64 bits;
- frame/stack address y TLS get/set;
- atomics y CAS;
- unwind o setjmp/longjmp equivalente;
- llamadas `extern` con ABI por plataforma.

Son capacidades de máquina, no semántica duplicada.

## 5. Fases

### Fase 0 — Inventario y contrato cero C

- Generar manifiesto de símbolos definidos/consumidos en `runtime/native/`.
- Clasificar cada símbolo: `Joss`, `IR intrinsic`, `extern sistema`, `Rust
  existente` o `retirar`.
- Impedir en tests que aparezcan símbolos C nuevos.
- Medir líneas, símbolos y módulos compilados por wave.

**Salida:** ningún símbolo sin owner futuro.

### Fase 1 — Bootstrap y ABI del compilador

- Añadir primitivas raw/TLS/stack/atomic a los tres backends.
- Someter `std/sys/os.joss` y `std/mem/*` al perfil bootstrap.
- Sustituir setters C por referencias directas a funciones Joss emitidas.
- Eliminar registro de políticas y bootstrap de `joss_rt.c`.

**Puerta:** memoria, arena, buffers y GC funcionan sin compilar esas secciones
de `joss_rt.c`.

### Fase 2 — Valores y colecciones en Joss

Migrar boxing/tags, strings, bytes, arrays, maps, hashing, tombstones, objetos
nominales, closures, conversión, truthiness y comparación hacia:

- `std/mem/value.joss`;
- `std/mem/array.joss`;
- `std/mem/map.joss`;
- `std/mem/object.joss`;
- `std/mem/closure.joss`.

Go mantiene un descriptor único de layouts consumido por IR y Joss; no replica
algoritmos.

**Puerta:** paridad LLVM/x86_64/AArch64, ciclos recolectados y cero
implementación de valores en C.

### Fase 3 — Excepciones, trazas e I/O base

- Migrar `throw`, `try`, frames lógicos y formato de stack trace.
- Migrar impresión, conversiones escalares y filesystem/path helpers.
- Completar diagnósticos `Memory::*` en Joss.
- Dejar unwind y frame addresses como primitivas backend.

**Puerta:** eliminar `joss_rt.c`, `joss_memory_rt.inc` y `joss_raii.h`.

### Fase 4 — Built-ins, fechas, procesos y Schema

- `DateTime`/`DateInterval` → `std/date/`.
- `Blueprint`/`Schema` → `std/database/schema.joss`.
- Strings, URL, HTML, TOON y Sitemap → módulos `std/`.
- `Process`/`System::Run` → Joss sobre ABI de SO o Rust existente.
- RSA/crypto → wrappers Joss sobre exports Rust existentes.

**Puerta:** eliminar `joss_builtins_rt.inc`.

### Fase 5 — HTTP y routing

Migrar parser incremental, `Request`, headers, cookies, body, router,
`Response`, streaming, middleware, contexto por conexión, cliente HTTP, caché
y rate limiting a `std/http/`. Sockets, timeout y TLS usan Rust existente.

**Puerta:** JosSecurity sirve sus 236 rutas sin `joss_web_rt.c`.

### Fase 6 — JSON, sesiones, multipart y WebSocket

- JSON → `std/json/`.
- Multipart → `std/http/multipart.joss`.
- Sesiones/flash y backends memory/file/redis → `std/http/session.joss`.
- Framing y hub WebSocket → `std/websocket/`.

**Puerta:** TTL/LRU, overwrite, binarios y concurrencia pasan sin
`joss_session_rt.inc` ni `joss_ws_rt.inc`.

### Fase 7 — Base de datos Joss-first

Orden: wire común → SQLite → PostgreSQL → MySQL/MariaDB → SQL Server/ODBC.

GranDB, bindings, dialectos, serialización de filas y validación viven en
`std/database/`. Una librería cliente se declara mediante `extern` directo de
Joss; no se crea wrapper C. Una capacidad ausente falla durante el build.

**Puerta:** cuatro motores reales en verde y eliminación de
`joss_db_rt.c`/`joss_db_wire.inc`.

### Fase 8 — Concurrencia, crypto, cron y servicios

- Coordinación de async/canales en Joss sobre exports Rust existentes.
- Hash/HMAC/bcrypt/random/JWT mediante wrappers Joss a crypto Rust existente.
- Scheduler cron y callbacks en Joss.
- AI, Notify, SMTP, IndexNow y storage permanecen en `std/`.

**Puerta:** eliminar módulos C de concurrencia, crypto, cron y servicios.

### Fase 9 — GUI sin C

API y estado viven en `std/gui/`:

- Windows: extern Win32/COM desde Joss.
- macOS: extern Objective-C runtime/Cocoa.
- Linux: extern `dlopen`/GTK/WebKit.
- Headless: implementación Joss determinista.

El puente Rust actual puede servir de fallback de estado, no de owner GUI.

**Puerta:** lifecycle/eventos con paridad y eliminación de `joss_gui_rt.c`.

### Fase 10 — Retirada física del toolchain C

- Quitar `runtime/native/` del build.
- Eliminar caché de objetos C, defines y detección de Zig/Clang del runtime.
- Sustituir `joss_rt_test.c` por tests `.joss` nativos.
- Retirar `JOSS_HAS_RUST_RT`, `#ifdef` y declaraciones C obsoletas.
- Hacer fallar CI si reaparece `.c`, `.h` o `.inc` en el runtime Joss.

**Puerta:** `joss build` no ejecuta compilador C ni enlaza objetos C propios.

## 6. Reglas por wave

Cada wave incluye obligatoriamente:

1. owner Joss formateado;
2. lowering común y casts explícitos;
3. verificación IR;
4. LLVM, x86_64 y AArch64;
5. prueba positiva, negativa y diferencial;
6. prueba de ownership/memoria si retiene valores;
7. eliminación real del símbolo C;
8. documentación e i18n;
9. build y servidor JosSecurity;
10. `git status --short runtime/rust` vacío.

No se inicia otra wave dejando un fallback C funcional de la misma capacidad.

## 7. Camino crítico

```text
bootstrap IR
  → valores/colecciones
  → excepciones e I/O
  → built-ins
  → HTTP
  → JSON/sesiones/WS
  → DB
  → concurrencia/crypto/servicios
  → GUI
  → borrar toolchain C
```

DB y GUI no deben adelantarse al core: crearían wrappers temporales y trabajo
duplicado.

## 8. Verificación

Por wave:

```powershell
gofmt -l pkg tests cmd
go build ./...
go vet ./...
go test ./...
go test -race ./pkg/parser ./pkg/typesystem ./pkg/analyzer ./pkg/core
go run ./tools/cataloggen --check
go run ./tools/docgen --check
go run ./tools/docsi18n --check
go test ./pkg/core -run TestDocumentation -v
```

Además: formatter Joss, diferenciales multi-arquitectura, pruebas de fugas y
escapes, `joss build` y `joss server start` en JosSecurity.

Puerta final:

```powershell
if (Test-Path runtime/native) { throw "runtime/native todavía existe" }
git grep -n "JOSS_HAS_RUST_RT"
git grep -n "runtime/native"
git status --short runtime/rust
```

Los `git grep` deben quedar sin referencias productivas y Rust sin cambios.

## 9. Definición de terminado

- Cero código fuente y objetos C propios de Joss.
- Cero fallback C.
- Semántica y servicios implementados una vez en Joss.
- Rust limitado a primitivas existentes y sin cambios.
- Go ausente del runtime producido.
- Paridad LLVM/x86_64/AArch64.
- Suites, race, documentación y aplicaciones reales en verde.
- Memoria estable bajo carga, ciclos, sesiones, caché, HTTP y DB.
- Binario autónomo generado desde Joss + backend + Rust existente + librerías
  del sistema seleccionadas.
