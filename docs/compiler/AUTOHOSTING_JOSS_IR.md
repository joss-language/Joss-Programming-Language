# IR y backend autoalojados en Joss

<!-- joss-check: El ejemplo requiere la biblioteca estándar embebida y el runtime de Joss. -->

Esta fase inicia el autoalojamiento del compilador sin cambiar la selección automática de backend de `joss`. El usuario no necesita indicar un backend.

## Componentes actuales

- `std/compiler/ir.joss` define `IRInstruction`, `IRBlock`, `IRFunction` e `IRProgram`.
- `std/compiler/verifier.joss` valida que el programa tenga funciones, bloques y terminadores,
  y ahora comprueba el CFG completo: etiquetas únicas, destinos de `jump`/`branch`,
  alcanzabilidad, valores enteros y dominancia de cada temporal SSA antes de su uso. Una definición
  que solo existe en una rama no puede consumirse después de un merge.
- `std/compiler/executor.joss` ejecuta el subconjunto aritmético y recorre
  `return`, `jump` y `branch` como oráculo semántico portable, separado de la
  emisión nativa.
- `NativeCodegen` consume la cadena SSA directamente; `IRExecutor` queda como
  oráculo portable para validar la misma semántica y no como backend oculto.
- Los emisores nativos recorren `jump` y `branch`, incluyendo condiciones SSA
  simples, y parchean saltos relativos en x86_64/AArch64 durante el lowering de
  CFG. Los ciclos no acotados siguen rechazándose explícitamente.
- `std/compiler/token.joss` y `std/compiler/lexer.joss` contienen el lexer escrito en Joss,
  con comentarios (`#`, `//`, `/* ... */`), strings escapados (`"..."` y `'...'`), números enteros/float/decimal (`m`/`M`),
  regla `afterDollar` (`$default`), palabras eliminadas como `illegal`, y tablas de keywords y símbolos
  verificadas 1:1 contra `pkg/parser/token.go` (`TestSelfHostedLexerMatchesCanonicalTokenTables`). No incluye operadores inexistentes en Joss (`~`, `^`) ni keywords ajenas (`unsafe`).
- `std/compiler/frontend.joss` convierte una fuente en un `IRProgram` bootstrap.
- Los errores sintácticos del parser se propagan al driver y producen una imagen vacía, nunca un ejecutable que oculte un retorno cero.
- `std/compiler/parser.joss` reconoce una expresión Pratt entera con precedencia
  de suma, resta, multiplicación, división y módulo, además de paréntesis.
  También reconoce el signo unario negativo y los booleanos (`true`/`false`)
  como `1/0` en el IR bootstrap. Propaga el resultado al terminador del bloque y recoge declaraciones locales
  enteras y booleanas simples para resolver `return $x + N` durante el bootstrap.
  El tipo escalar de retorno se conserva: un `return` booleano produce una función
  IR `bool` (representada en el ABI nativo como `0/1`, sin perder el contrato semántico).
  Las comparaciones escalares (`==`, `!=`, `<`, `<=`, `>` y `>=`) también bajan a
  operaciones SSA y se emiten en x86_64 y AArch64 como resultados booleanos.
  La negación lógica `!` se representa como una operación unaria `not` con la
  misma semántica booleana y emisión nativa en ambas arquitecturas.
  El ternario escalar `cond ? a : b` se baja como `select` SSA de tres operandos,
  con selección condicional emitida directamente en x86_64 y AArch64.
  Las declaraciones escalares pueden inicializarse con expresiones; sus temporales
  SSA se conservan al usarse después (`int $x = 2 + 3; return $x * 4`).
  Las reasignaciones posteriores de una variable declarada actualizan el binding
  SSA y sus usos posteriores (`$x = $x + 3`).
  El frontend conserva la distinción `int`/`bool` y rechaza inicializaciones o
  reasignaciones escalares incompatibles antes de generar el IR.
  Los desplazamientos enteros `<<` y `>>` se normalizan en el frontend y bajan a
  `shl`/`shr`, con emisión nativa para x86_64 y AArch64.
  Las operaciones bit a bit `&`, `^` y `|` siguen la precedencia canónica y bajan a
  `bit_and`/`bit_xor`/`bit_or` en ambas arquitecturas.
  La negación bitwise `~` se representa como `bit_not` unario con resultado entero
  de complemento a dos.
  En el subconjunto escalar puro, `&&` y `||` bajan a `logic_and`/`logic_or`;
  el cortocircuito observable se reservará para el lowering de control de flujo,
  cuando el frontend autoalojado admita llamadas y efectos laterales.
  Las declaraciones `var $x = ...` y `const $x = ...` infieren el tipo escalar (`int`/`bool`)
  y `const` registra bindings inmutables cuya reasignación se rechaza durante el análisis autoalojado.
  Los condicionales de bloque canónicos de Joss `(cond) ? { return a } : { return b }` (y su forma encadenada)
  se bajan al mismo `select` SSA que el ternario `cond ? a : b`.
  La precedencia Pratt sigue exactamente `pkg/parser/parser.go` (`PRODUCT > SUM > SHIFT > LESSGREATER > EQUALS > LOGICAL_AND > LOGICAL_OR`).
  `if`/`else`/`elif`/`switch`, `while`/`do`/`foreach`/`for`, llamadas a funciones, literales `float`/`decimal`,
  prefijo `+` y operadores bitwise no presentes en la sintaxis (`&`, `^`, `|`, `~`) se rechazan explícitamente.
- `std/compiler/frontend.joss` conserva las operaciones anidadas como una
  secuencia SSA (`%t0`, `%t1`, ...); el terminador devuelve la última temporal
  y los emisores x86_64/AArch64 la evalúan mediante el mismo `IRExecutor`.
- `std/compiler/native.joss` emite una imagen x86_64 mínima directamente como
  bytes desde la cadena SSA: carga operandos, conserva resultados intermedios
  con la pila y materializa `add`, `sub`, `mul`, `div` y `mod`, sin convertir
  primero el programa en una constante mediante el ejecutor. También emite la
  forma equivalente AArch64 para aritmética entera (`mov`, `add`, `sub`, `mul`,
  `sdiv` y `msub`) con inmediatos representables en 16 bits. Las pruebas
  verifican las firmas exactas de ambas secuencias, no solo su tamaño.
- `std/compiler/runtime.joss` adapta el buffer canónico `std/mem/bytes.joss` y
  centraliza truthiness y parches little-endian usados por las fases del
  compilador. `BinaryWriter` conserva su API histórica, pero ya no mantiene
  una segunda implementación de almacenamiento de bytes.
- `NativeCodegen::emitPE` conecta el texto x86_64 generado desde SSA con
  `PEContainer`, que construye un layout PE32+ y selecciona la máquina
  x86_64/AArch64 desde Joss; la forma legacy con un entero inmediato se
  conserva solo como API de compatibilidad del contenedor.
- `ELFContainer` construye el layout ELF64 equivalente para x86_64 y AArch64, también sin imports dinámicos en esta fase.
- `MachOContainer` construye el header Mach-O 64 y comandos de carga iniciales para macOS AMD64/ARM64.
- `NativeCodegen::emitUnixText` genera entrypoints Linux con `exit` por syscall para x86_64 y AArch64 a partir del mismo emisor SSA; `emitELF` los inserta en ELF64.
- `NativeCodegen::emitDarwinText` genera las variantes de salida macOS desde SSA y `emitMachO` las inserta en Mach-O 64.
- `std/compiler/diagnostics.joss`, `std/compiler/ast.joss`, `std/compiler/typesystem.joss`, `std/compiler/analyzer.joss`, `std/compiler/lower.joss` y `std/compiler/project.joss` implementan el pipeline completo `Lexer -> Parser (ASTProgram) -> CompilerAnalyzer (PreparedProgram) -> IRLowerer -> IRVerifier`, compilación multi-archivo, `array<T>`, `map<K,V>`, `foreach`, `while` con `break`/`continue`, `match`, `static`/defaults, `null`/`??`, `try`/`catch`/`throw` y OOP (`class`/`Init`/`$this`/`new`).
- `std/compiler/regalloc.joss` y `std/compiler/cli.joss` proveen asignación de registros ABI y Linear Scan (`x86_64` `r8d..r11d` / `AArch64` `w9..w15`), optimizaciones `NativeOptimizer` (*constant folding* y *strength reduction*), bucles residentes en registros, I/O directo sin C/LLVM (`PEContainer::emitPrintAndExit` y `ELFContainer::emitPrintAndExit`), y verificación determinista `stage1 == stage2` (incluyendo ejecución nativa real de binarios PE32+ y validación de punto fijo SHA256).
- `std/compiler/runtime.joss` expone `NativeSyscallABI` y `NativeArena` para syscalls y asignación lineal sin runtime C11/Rust.
- **Blindaje de Memoria (Fase 12.5)**: `std/mem/gc.joss` (`JossGC` por defecto con pacer adaptativo estilo Go `GOGC=100` / `GOMEMLIMIT`, índice `O(1)`, trazado tri-color para grafos/ciclos y detector de tendencia de fuga), `std/mem/arena.joss` (`JossArena` opt-in estilo Rust con `ArenaHandle` generacional, `moveHandle()`, `withScope` RAII, contracción adaptativa y `promoteFromArena`), `std/mem/diagnostics.joss` (watchdog adaptativo por tendencia de RSS/post-pico y `assertZeroLeaks`) y regla estática `JOSS-MEM-006` en `pkg/analyzer/ownership.go`.
- **Heap Nativo, I/O de Archivos/`argv` y Bootstrap `stage1` (Fases 13–15)**: `PEContainer::emitHeapProgram` (`VirtualAlloc`/`VirtualFree`), `PEContainer::emitFileAndArgvProbe` (`GetCommandLineA`/`CreateFileA`/`WriteFile`/`CloseHandle`), equivalentes `ELFContainer` para `x86_64` y `AArch64`, y compilación nativa AOT real del compilador autoalojado (`TestCLI_Stage1SelfHostedCompilerAndStdlibNativeAOT`).
- Los lookups internos de `lexer.joss`, `parser.joss`, `verifier.joss`, `executor.joss` y `native.joss` usan mapas `O(1)` con escalamiento lineal verificado (`TestSelfHostCompilerBigOScaling`).
- `std/compiler/driver.joss` expone `SelfHostedCompiler::compile`, que elige ELF, PE o Mach-O y la arquitectura automáticamente desde Joss.
- `CompilerRuntime` centraliza la normalización de alias de destino (`amd64`/`x86_64` y `arm64`/`aarch64`); el driver la aplica antes de elegir formato y los emisores rechazan arquitecturas desconocidas, sin fallback silencioso a x86.
- El verificador exige terminadores exactos (`return`, `jump`, `branch`) y hace cumplir la aridad del retorno: las funciones escalares devuelven exactamente un valor y `void` no devuelve operandos.

Estos módulos se cargan desde el `embed` canónico de `std/std.go` y se ejecutan mediante el mismo runtime Joss que usa el resto de la biblioteca estándar.

## Ruta de migración

1. El lexer base ya está escrito en Joss y verificado 1:1 contra las definiciones
   canónicas de `pkg/parser/token.go`.
2. El parser Pratt y el lowering escalar ya cubren declaraciones (`int`, `bool`, `var`, `const`),
   reasignaciones, expresiones aritméticas/lógicas/comparación, ternarios y condicionales
   de bloque `(cond) ? { return ... } : { return ... }`. Las llamadas, colecciones y cuerpos generales siguen pendientes.
3. Extender el verificador con tipos, CFG y dominancia. La validación estructural
   de CFG, valores enteros y dominancia SSA ya está implementada en Joss; los
   layouts de valores compuestos quedan fuera de este bootstrap.
4. Los emisores x86_64/AArch64 y contenedores ELF, PE y Mach-O están completos
   para este subconjunto escalar; falta extenderlos a memoria, objetos y runtime.
5. Usar el compilador actual solo como bootstrap hasta que `stage1` compile de nuevo su propio código.

LLVM queda como integración opcional para desarrolladores; no existe un flag `--backend` en el CLI ni modo `external`, ya que la selección es automática con el backend nativo de Joss por defecto.
