# Plan en modo subagentes: `go`, propiedad/préstamo estilo Rust y `unsafe` verificado

> **Estado:** Completado  
> **Coordinación:** `main` (sin ramas secundarias según `AGENTS.md`)  
> **Tiempo estimado en modo subagentes:** ~5–9 horas efectivas (1 día enfocado)  
> **Dependencias críticas:** No modificar `std/compiler/native/` (hash `JOSS-SEED-002`) y no ejecutar compilaciones/tests pesados en paralelo entre subagentes.

## Objetivo

1. **Integrar `go myFunction()`** en ambos modos:
   - *Fire-and-forget:* `go myFunc($arg)` o `go { ... }` (si lanza excepción no capturada, registra `[JOSS-TASK-ERR]` en `stderr` sin tumbar el servidor).
   - *Handle capturable:* `var $task = go myFunc($arg)` (devuelve un `Future` compatible con `await`, `wait()` y cancelación).
2. **Endurecer propiedad y préstamo estilo Rust** sobre [ownership.go](../pkg/analyzer/ownership.go) (959 líneas existentes) y `manual_memory.go`.
3. **Implementar `unsafe` verificado (*Checked `unsafe`*)** manteniendo el borrow checker, verificación de `null`/alineación y prohibición de escape de punteros crudos `*T` activos incluso dentro de bloques `unsafe`.

---

## Arquitectura de paralelización (Subagentes)

```mermaid
flowchart TD
    C["Coordinador (main)"]
    subgraph F1["Fase 1: go myFunction() (~45-90 min)"]
        A1["Subagente 1A: Parser & Token<br/>(token.go, parser.go, parser_expressions.go)"]
        A2["Subagente 1B: Runtime Future<br/>(std/mem/future_start.joss, future_control.joss)"]
        A3["Subagente 1C: Docs & Tests<br/>(docs/SINTAXIS, GRAMATICA, DIAGNOSTICOS, tests)"]
    end
    subgraph F2["Fase 2: Propiedad y Préstamo (~2-4 h)"]
        B1["Subagente 2A: Auditoría std/ y ejemplos<br/>(solo lectura)"]
        B2["Coordinador / Subagente 2B: Núcleo ownership.go<br/>(secuencial, sin colisiones)"]
        B3["Subagente 2C: Suites analyzer + differential<br/>y traducciones es/en/pt"]
    end
    subgraph F3["Fase 3: Checked unsafe (~2-4 h)"]
        D1["Subagente 3A: Reglas estáticas unsafe<br/>(manual_memory.go, no-escape)"]
        D2["Subagente 3B: Guardas null/alineación<br/>(pkg/ir, lowering)"]
        D3["Subagente 3C: Tests nativos + auditoría<br/>de std/mem y std/net"]
    end
    C --> F1 --> F2 --> F3
```

### Reglas de exclusividad de archivos (cero conflictos)
- **Secuenciales (un solo dueño a la vez):** `pkg/analyzer/ownership.go`, `pkg/parser/parser.go`, `pkg/ir/lower.go`, `std/net/socket_object.joss`.
- **Prohibidos:** `std/compiler/native/**` (hash fijado `JOSS-SEED-002`).
- **Validaciones pesadas (`go test -race`, `tests/native`, `std`):** solo las ejecuta el **coordinador** al cierre de cada fase para no saturar CPU/RAM.

---

## Fase 1 — `go myFunction()` (fire-and-forget + handle capturable)

### Asignación de subagentes
| Subagente | Archivos que posee | Entregable exacto |
| --- | --- | --- |
| **1A — Parser** | `pkg/parser/token.go`, `pkg/parser/parser.go`, `pkg/parser/parser_expressions.go` | Token `GO = "GO"`, `"go": GO` en `KeywordNames`, `parseGoExpression()` siguiendo el desugaring exacto de `parseAsyncExpression()` (soporta `go fn(...)`, `go $obj->m(...)`, `go Class::m(...)`, `go { ... }`, y `var $t = go fn(...)`). |
| **1B — Runtime `Future`** | `std/mem/future_start.joss`, `std/mem/future_control.joss` | Manejo limpio de `Future` descartado (*detached*): log `[JOSS-TASK-ERR]` en `stderr` si hay excepción no capturada y liberación garantizada del frame al terminar. |
| **1C — Análisis y pruebas** | `pkg/analyzer/ownership.go` (tras 1A), `tests/native/concurrency_and_autodp_test.go`, `docs/SINTAXIS.md`, `docs/GRAMATICA.md`, `docs/DIAGNOSTICOS.md` | Diagnóstico `JOSS-MEM-SEND-001` (rechaza capturar `ref`, `loanSource` o `*T` crudo en `go`), transferencia `move` para `own<T>`, pruebas `TestNative_GoKeywordFireAndForgetAndHandle` y docs `es`/`en`/`pt`. |

### Puerta de salida Fase 1
```bash
go test -race ./pkg/parser ./pkg/typesystem ./pkg/analyzer ./pkg/core
go test ./tests/native -run "TestNative_GoKeyword|TestNative_Async" -v
go test ./tests/architecture
```

---

## Fase 2 — Propiedad y préstamo estilo Rust (`ownership.go`)

### Asignación de subagentes
| Subagente | Archivos que posee | Entregable exacto |
| --- | --- | --- |
| **2A — Auditoría (read-only)** | `std/**`, `ejemplos/Joss-Red-JosSecurity/**` | Lista exacta de sitios que podrían romper con no-escape de préstamos, `movedFields` y mutación durante préstamo compartido. |
| **2B — Núcleo (secuencial)** | `pkg/analyzer/ownership.go` | 1) No-escape en `return` (`JOSS-MEM-LIFE-001`); 2) `movedFields map[string]int` en `memVarState`; 3) bloqueo de escritura/`move` con `sharedLoanSource` activo; 4) verificación de drop/RAII en `return`/`throw`/`break`/`continue`; 5) diagnósticos con `movedLine` y sugerencia. |
| **2C — Tests y docs** | `pkg/analyzer/*_test.go`, `tests/native/differential_test.go`, `docs/DIAGNOSTICOS.md` (`es`/`en`/`pt`) | `TestAnalyzer_OwnershipFieldMovesAndLifetimeEscape`, ejemplos con `<!-- joss-error: JOSS-MEM-LIFE-001 -->` y su vecino válido. |

> **Mitigación de riesgo:** Activar nuevas reglas primero como `warning` si la auditoría de 2A detecta deuda real en `std/`, corregir los sitios legítimos, y luego promover a `error`.

### Puerta de salida Fase 2
```bash
go test -race ./pkg/analyzer ./pkg/core
go test ./std -run TestStdlib_OfficialLinterAndChecker
go test ./tests/architecture
```

---

## Fase 3 — `unsafe` verificado (*Checked `unsafe`*)

### Asignación de subagentes
| Subagente | Archivos que posee | Entregable exacto |
| --- | --- | --- |
| **3A — Estática `unsafe`** | `pkg/analyzer/manual_memory.go`, `pkg/analyzer/ownership.go` | Mantener borrow checker activo dentro de `unsafe { ... }` (sin *use-after-move*, *double-free* ni préstamos colgantes). Prohibir escape de `*T` fuera de la función, hacia globales, closures o `go` (`JOSS-MEM-UNSAFE-001`). |
| **3B — Guardas en IR/lowering** | `pkg/ir/lower_pointer.go` | Emitir verificación de `ptr != 0` y alineación en desreferencias explícitas no-triviales con panic claro en vez de *segfault*. |
| **3C — Pruebas y verificación** | `tests/native/`, `docs/DIAGNOSTICOS.md` (`es`/`en`/`pt`) | `TestAnalyzer_CheckedUnsafeKeepsBorrowRules`, pruebas nativas de panic controlado en puntero nulo/desalineado, verificación de `std/mem/` y `std/net/`. |

### Puerta de salida Fase 3 (Validación final)
```bash
go run ./tools/nativeinventory
go run ./tools/nativeinventory --matrix
go vet ./...
go test -race ./pkg/parser ./pkg/typesystem ./pkg/analyzer ./pkg/core
go test ./pkg/backend/native ./std ./tests/architecture ./tests/native
go test ./pkg/core -run TestDocumentation -v
go run ./tools/docsi18n --check
```

---

## Prompt de arranque sugerido (para futura sesión)

> Lee `AGENTS.md` y `planes/PLAN_OWNERSHIP_UNSAFE_GO.md`. Ejecuta la **Fase 1 (`go myFunction()`)** en `main` usando subagentes paralelos siguiendo estrictamente la tabla de exclusividad de archivos. No toques `std/compiler/native/`. Corre la puerta de salida antes de pasar a la Fase 2.

---

## Resumen de implementación (3 fases completadas)

- **Fase 1 (`go` y seguridad de envío):** Implementación de la palabra clave `go` (modos *fire-and-forget* y handle capturable `Future`), gestión limpia de tareas descartadas en `std/mem/future_start.joss` y `std/mem/future_control.joss`, y diagnóstico `JOSS-MEM-SEND-001` contra captura de `ref`, préstamos o vistas activas, punteros crudos `*T` y `own<T>` sin `move`.
- **Fase 2 (Propiedad, préstamos y RAII):** Endurecimiento de `pkg/analyzer/ownership.go` con no-escape de préstamos y vistas (`JOSS-MEM-LIFE-001`), seguimiento de movimientos parciales por campo (`movedFields`), bloqueo de mutación/transferencia bajo préstamo de lectura activo (`sharedLoanSource`) y verificación de liberación RAII en salidas tempranas (`return`, `throw`, `break`, `continue`).
- **Fase 3 (`unsafe` verificado):** Mantenimiento de reglas de propiedad/préstamo y detección de escape de punteros crudos `*T` (`JOSS-MEM-UNSAFE-001`) en `pkg/analyzer/manual_memory.go` y `pkg/analyzer/ownership.go`, refinamiento de nulabilidad no-nula (`pointerNullability` / `refinePointerNullability`), separación de guardas IR `null_pointer_deref` y `unaligned_pointer_deref` en `pkg/ir/lower_pointer.go` (`JOSS-MEM-011`), pruebas en `pkg/analyzer/ownership_test.go` (`TestAnalyzer_CheckedUnsafeKeepsBorrowRules`) y `tests/native/checked_unsafe_test.go` (`TestNative_CheckedUnsafeSafeLoadStoreAndNullPanic`, `TestNative_CheckedUnsafeUnalignedPointerPanic`, `TestNative_StdMemAndNetContracts`), y documentación `es`/`en`/`pt` en `DIAGNOSTICOS.md`.
- **Restricciones y cierre:** `std/compiler/native/**` no fue modificado (`JOSS-SEED-002` preservado). El cierre total en CI de GitHub queda pendiente hasta la verificación del push.

