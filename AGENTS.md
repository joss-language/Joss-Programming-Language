# Joss · Reglas para agentes y desarrolladores

## 1. Antes de editar

- Los agentes trabajan directamente en `main`. No crees ni uses ramas secundarias para desarrollar cambios. Reserva `build/` para artefactos descartables y mantén las copias de trabajo fuera de esa carpeta.
- Revisa el estado y los diffs de Git, incluidos los cambios preparados. Preserva trabajo ajeno.
- Lee `docs/ARQUITECTURA.md`, `docs/SISTEMA_TIPOS.md`, `docs/DIAGNOSTICOS.md`, `docs/DOCUMENTATION_AUDIT.md` y las pruebas del subsistema. Verifica parser, tipos, analizador y core. El código y las pruebas ejecutadas determinan el comportamiento real.
- Para la migración, lee **Continuidad**, la fase activa y **Validación transversal** de [planes/PLAN_MAESTRO.md](planes/PLAN_MAESTRO.md). Actualiza el relevo con evidencia, bloqueos y siguiente paso. Distingue diseño previsto de soporte comprobado.

## 2. Arquitectura

- Dependencias: `parser / typesystem / diagnostics → analyzer → ir → backend/native`. Analyzer nunca importa core. El backend nunca importa os/exec. Procesos en cmd/joss.
- Mantén `collectDeclarations → projectScope → validateNominalContracts → analyzeSourceBodies`. Reutiliza el mismo `PreparedProgram` inmutable. El lowering consume tipos y llamadas resueltos. Verifica IR y dominancia SSA antes de emitir.
- Go construye el CLI de arranque. Core es catálogo y oráculo de pruebas. El CLI nunca ejecuta apps en el intérprete Go. `JOSSBC2Z` solo para plugins .jp. No restaurar pkg/server, cmd/runner, legacy_build.go ni go-webview2.

## 3. Fuentes canónicas

- Léxico en `pkg/parser/token.go`. Reutiliza KeywordNames y SymbolDefinitions. Formatter conserva trivia. Tipos, IsNumeric, PrimitiveMethod y compatibilidad solo en pkg/typesystem.
- Built-ins en `pkg/core/builtins.go` con nombre, dominio, retorno y handler alcanzable. Clases en RegisterNativeClasses y native_signatures.go. Inspección con GetNativeClassMethods. Plugins mediante pluginpkg.SymbolIndex.
- En core, binding y referencias en call_arguments.go, frames en call_method.go e invocables en callable_dispatch.go. evaluator_infix.go coordina orden y cortocircuito. Mantén una sola ruta para llamadas y pipeline. La compatibilidad delega.
- Regenera languageCatalog.json y CATALOGO_NATIVO.md con `go run ./tools/cataloggen` y `go run ./tools/docgen`. Nunca los edites a mano.

## 4. Semántica que se debe preservar

- Declara antes de asignar. `var` fija el tipo inferido, null pospone inferencia, `mixed` permite dinamismo explícito y `const` protege variables y propiedades. `T?` equivale a `T|null`. Sin modo dinámico global ni aliases retirados.
- Parámetros siempre tipados. Valida retornos en análisis y ejecución. Exige retorno o throw en todas las rutas demostrables cuando corresponda. `void` termina sin valor. Conserva firmas de closures y diagnósticos de transición. `joss fix` respeta strings y comentarios.
- Visibilidad explícita en clases, funciones, propiedades y métodos. static no la concede. Init y closures sin modificador. Genéricos y records nominales.
- Frames aislados. Funciones nombradas solo ven parámetros, locales, $this y bindings del host. Closures capturan entorno léxico. Respeta Runtime.MaxCallDepth. `ref` solo admite variables mutables, invariantes y temporales. Sin defaults, campos, índices, escape, paso nativo ni async.
- Precedencia en parser.go. Si cambia, prueba la tabla completa. `??` solo maneja null. Son falsos null, false, cero y strings, arrays y mapas vacíos. `"0"` es verdadero.
- Única promoción numérica implícita entre tipos distintos: int → decimal. Protege precisión con JOSS-ARITH-003. `sum` conserva decimal, comprueba overflow y rechaza mezclas float/decimal o promoción inexacta a float.

## 5. Cambios del lenguaje

- Define invariantes y casos límite. Todo cambio semántico exige pruebas unitarias, de análisis y ejecución. Para sintaxis cubre tokens, lexer, Pratt, AST, casos positivos y negativos, GRAMATICA.md y SINTAXIS.md.
- Para tipos cubre Kind, nombre, Assignable, MergeInference, CoerceString, inferencia, runtime y catálogo.
- Usa `diagnostics.Diagnostic` con código estable JOSS-..., severidad, archivo, rango, explicación y sugerencia. Documenta el caso inválido y su vecino válido en DIAGNOSTICOS.md.
- Cada funcionalidad requiere lowering, verificación y emisión nativa. Amplía `tests/native/differential_test.go`. Compara stdout y stderr byte a byte y código de salida de `joss run` con el ejecutable real de `joss build`.

## 6. Documentación

- Actualiza docs/ al cambiar sintaxis, funcionalidad, API o comportamiento. Ejemplos completos de docs/*.md y README.md requieren `<!-- joss-run: ["salida"] -->`, `<!-- joss-check: contexto -->` o `<!-- joss-error: JOSS-CODIGO -->`.
- Actualiza traducciones en docs/en y docs/pt. Tras revisarlas ejecuta `go run ./tools/docsi18n --accept-current` y sincroniza con `go run ./tools/docsi18n --sync`.
- El espejo `ejemplos/Joss-Red-JosSecurity/assets/docs/` debe coincidir byte a byte. Una entrada por página en data-page del menú y $titles de DocsController. Enlaza cada página en docs/README.md sin enlaces rotos.

## 7. Validación obligatoria

Ejecuta desde la raíz antes de cerrar. Aplica gofmt solo a archivos Go modificados. Espera a que Go termine antes de npm ci. Revisa el diff e informa pruebas fallidas u omitidas.

```bash
gofmt -w <archivos-go-modificados>
go run ./tools/cataloggen --check
go run ./tools/docgen --check
go vet ./...
go test ./...
go test -race ./pkg/parser ./pkg/typesystem ./pkg/analyzer ./pkg/core
go build ./...
go test ./pkg/core -run TestDocumentation -v
go run ./tools/docsi18n --check
go test ./pkg/backend/native ./std ./tests/architecture ./tests/native
cd vscode-joss
npm ci
npm run compile
cd ..
```

## 8. Internacionalización de la CLI

Los 30 intl_*.arb comparten claves y metadata @key con placeholders. Solo prosa traducible. Formatea comandos, flags y rutas con cliUsageLabel y prompts fuera del ARB. Acepta s, si, y, yes. Nunca traduzcas códigos JOSS-... o claves de joss.yaml. Excluye locales de las apps con noembedlocales.

## 9. Paridad y autonomía

- Misma semántica nativa en run, server, program, build, test, eval y repl. Prohibido JOSS-NATIVE-001 en el núcleo. Comprueba JIT y AOT en x86-64 y AArch64. Distingue compilación cruzada de ejecución real.
- `joss build` produce un único binario autónomo en build/ salvo -o, sin runtime Go, DLL complementarias distribuidas ni toolchain externo. Conserva --target y atajos para Linux, Windows, macOS y Android ARM64.

## 10. Contratos de arquitectura

Mantén todas las pruebas de `tests/architecture/architecture_contract_test.go`. No debilites verificaciones ni introduzcas implementaciones alternativas. Usa `parser.IsTestSourceFile()` para excluir archivos de prueba del análisis estricto de proyecto.

## 11. Memoria, web y datos

- Centraliza arenas, JossOwnedScope y Mini-GC en std/mem. Conserva raíces y aísla memoria por petición. Distingue Memory::gcStats de Memory::rss.
- Cada campo Runtime declara dueño, duración, Fork y Free. Mantén CAS contra doble liberación. DB compartida no se cierra en Free. Fork propaga contexto. Future posee un hijo cancelable. Free no conserva tareas ni datos de petición. PluginRegistry y NativeDriverDefinition se descargan con el último dueño.
- Registra limpieza HTTP tras Fork. Sesiones memory, file o redis, con error para otras. WebSocket exige aislamiento por conexión, onMessage, onClose y limpieza idempotente. Directivas solo en pkg/viewtemplate con columnas Unicode por runas.
- Model usa metadata AST inmutable en classMetadataCache. SQL con bindings, identificadores y operadores validados. Exige filtros para update/delete. Dialectos en databaseDialect. Conserva get/set{Studly}Attribute. La hidratación no ejecuta mutators.
- Aísla SDK pesados con tags complementarios `no<servicio>` y `nodb` para BD. La variante ligera falla explícitamente. Registra alcance y requisitos en reachability.go y capability_gaps.go. Importa en AOT solo lo alcanzable.

## 12. Desarrollo nativo

### 12.1 Backend y ABI

Respeta la misma firma extern en JIT y AOT. Solo las primitivas físicas, ISA, ABI y SO justifican diferencias por destino. Según el plan, 3.5 minimiza el emisor, 5.1 migra la infraestructura y 5.2 demuestra independencia. En 6 se elimina toda emisión manual, incluidos machine_code_*, auxiliares y ASM heredado. En 7 se completa el autoalojamiento.

### 12.2 Una implementación en Joss

Implementa en Joss toda lógica que pueda expresarse en el lenguaje. HTTP en std/http, WebSocket en std/websocket, TCP en std/net, datos en std/database y criptografía en std/auth. Una mejora debe llegar a ambas CPU sin duplicar políticas en Go, IR o ASM. Prueba el mismo contrato en todos los destinos. Prohibidos nuevos hashes débiles, RNG no criptográfico para secretos y claves hardcodeadas.

### 12.3 Auto-DP

Solo memoiza recursión pura. Excluye efectos secundarios, E/S, mutación global y llamadas impuras. Política de memoria en std/compiler/autodp.joss.

### 12.4 Reglas de Seguridad y Cero Stubs Silenciosos
- **Cero stubs silenciosos**: Si una instrucción IR o capacidad nativa no está soportada, el compilador o runtime debe fallar explícitamente con un error claro; nunca devolver `0`, `null` o `""` silenciosamente fingiendo éxito.
- **Secretos y rutas**: Si existe `env.joss` o `.env`, el build debe cifrar y empaquetar `env.enc`. Exige `JOSS_ENV_KEY` o `JOSS_MASTER_KEY` externas al compilar y al arrancar. Nunca incluyas la clave ni la configuración en claro. Mantén `TestPhase0_NoBuildTimeEnvSecretEmbedding` y `TestNative_EncryptedEnvironmentStartup`. Toda resolución de rutas estáticas HTTP debe validar contra *path traversal* (`std/http/server.joss`) y respetar `TRUST_PROXY` para `X-Forwarded-For`.
- **Suites nativas de regresión obligatorias** (en `tests/native/`):
  - `phase0_security_and_mixed_test.go` (seguridad y valores dinámicos).
  - `memory_leak_guard_test.go` (API `Memory::*` y guardia automática de crecimiento de memoria).
  - `tutorial_web_probe_test.go` (app web MVC real compilada a ELF y servida en vivo).
  - `concurrency_and_autodp_test.go` (`async`/`await` paralelo, canales y `Auto-DP`).
  - `grandb_and_crypto_native_test.go` (CRUD real SQLite3 en disco y PBKDF2/SHA-256).
  - `native_vs_go_benchmark_test.go` (paridad y rendimiento Nativo vs Go).

