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

## Inventario de retirada de `pkg/` en `native-full`

La CLI de producción baja `PreparedProgram` con `pkg/ir` y emite mediante `pkg/backend/native`. Las implementaciones de `std/compiler` se ejecutan como programas Joss y tienen pruebas de paridad para el subconjunto de arranque. La cobertura del subconjunto y el uso desde un comando de producción se verifican por separado.

| Área | Implementación en Joss | Trabajo previo a retirar Go |
| --- | --- | --- |
| Versión | `std/cli/version.joss` define los datos que leen la CLI, JIT/AOT, SDK y distribución. | `pkg/version` retirado. El compilador de arranque lee las declaraciones con su parser. |
| VFS y empaquetado AOT | El lowering sintetiza el resolutor que usa `std/http`. `std/storage/vfs.joss` ofrece una colección en memoria. | Retirados `pkg/vfs`, el puente AOT Go/CGO y `build_micromodules.sh`. El VFS Joss tiene una API propia. |
| Manifiestos | `std/compiler/manifest.joss` produce manifiestos para el compilador Joss. | `pkg/buildmanifest` retirado junto con su único productor, el empaquetador antiguo. Si la CLI necesita exportar su grafo, definir el contrato de campos, orden, hash y capacidades en Joss y probar la salida del comando real. |
| Formato, correcciones y lint | `std/compiler/{formatter,fixer,linter}.joss` implementan un subconjunto. | `pkg/{formatter,fixer,linter}` siguen en `format`, `fix`, `lint` y `check`. Falta conservar trivia, whitespace y diagnósticos de proyectos completos, y verificar idempotencia y paridad de resultados en la CLI. |
| Pruebas, plantillas e i18n | `pkg/tester/tests/native_prelude.joss` define las aserciones que usa `joss test`. `std/cli/tester.joss` resume resultados. Hay cobertura parcial de vistas y de idioma en `std`. | `pkg/tester` descubre y ejecuta suites. `pkg/template` genera proyectos y `pkg/viewtemplate` sigue en compilación y recarga. `pkg/i18n` carga ARB e interpola mensajes. Portar un consumidor a la vez con sus pruebas de paridad. |
| Servicios, memoria y SDK | HTTP, WebSocket, JSON, caché, SMTP, fecha y gran parte de auth y ORM ejecutan código de `std` en la ruta nativa. `std/mem` implementa arenas y GC. | `pkg/core` aún publica firmas, integra entorno y base de datos, y ejecuta el SDK móvil. `pkg/runtime` sostiene ese evaluador. Las primitivas de memoria del backend y los contratos del SDK móvil deben tener reemplazo con pruebas de ciclo de vida, cancelación y ABI. |
| Criptografía y bases de datos | La política JWT, TOTP y bcrypt vive en `std/auth`. GranDB y Model viven en `std/database`. | `pkg/crypto` sigue en la CLI para `env.enc` y RSA. SQLite usa el ABI de SQLite; la orquestación de esquema y migraciones y la paridad entre motores siguen pendientes de validar en las rutas de producción. |
| Frontend | El lexer Joss tiene paridad de tablas. Parser, tipos, diagnósticos y análisis ya tienen implementaciones de arranque. | `pkg/{parser,typesystem,diagnostics,analyzer}` siguen activos. Portar carga de fuentes e imports por ruta, resolución entre archivos y verificación de semántica y diagnósticos sobre proyectos completos. |
| IR, generación y JIT | Joss genera y verifica IR y emite PE, ELF y Mach-O para el subconjunto de arranque. | `pkg/ir`, `pkg/backend/native` y `pkg/jit` ejecutan la ruta de producción. Portar el ABI de valores compuestos, llamadas, relocalizaciones, imports, runtime y memoria ejecutable conservando x86_64 y AArch64. |
| Plugins y paquetes | `std` ofrece servicios que pueden llamar a plugins; el catálogo Joss contiene metadata inicial. | `pkg/{bytecode,plugincompiler,pluginpkg,pluginruntime}` siguen leyendo, produciendo o ejecutando plugins existentes. Conservar carga, firma, despacho y compatibilidad de `.jp` antes de retirar esos paquetes. |

### Orden de trabajo

1. Para tooling, ejecutar las implementaciones Joss y Go sobre el mismo corpus. Cambiar el comando de producción cuando coincidan la salida, los diagnósticos y el código de salida. Las pruebas de `std/compiler` por sí solas no ejercitan esos comandos.
2. Para `pkg/core`, separar las firmas que consume el compilador de los handlers del evaluador. Mantener el SDK móvil y el oráculo diferencial hasta que sus sustitutos cubran los mismos contratos.
3. Lograr un bootstrap real en un destino. El binario generado de Stage 1 debe compilar el código fuente de su propio compilador. Después, Stage 2 debe hacer lo mismo y producir un binario idéntico al de Stage 3. Las pruebas actuales recompilan la misma entrada de ejemplo dentro de un único proceso.
4. Compilar y ejecutar TutorialWeb, JosSecurity y EMusic con el compilador reconstruido. Verificar ejecución en Windows, Linux y macOS ARM64, además de compilación cruzada para los destinos soportados. Retirar cada paquete Go cuando sus consumidores hayan cambiado de ruta y las pruebas del producto estén en verde.
