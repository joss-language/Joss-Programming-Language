# Plan para cerrar la fase 5.2

Este plan busca demostrar que el backend nativo escrito en Joss puede compilar y ejecutar el producto sin depender funcionalmente del emisor manual de Go. La fase 6 solo comenzará después de superar esta puerta con evidencia reproducible de JIT, AOT, ABI, runtime y destinos soportados.

## En alcance

- Eliminar la dependencia funcional de `MachineCodeBuilder` y `ARM64Builder` del backend Joss, incluidas las semillas y herramientas de bootstrap.
- Reducir el código máquina a la capa física mínima: codificación declarativa de ISA, contratos ABI, carga/publicación de imágenes, W^X, sincronización de caché y primitivas de plataforma estrictamente necesarias.
- Mantener en Joss Native puro el runtime, algoritmos, memoria administrada, colecciones, concurrencia, servicios, formatos, linker, optimización y políticas comunes.
- Completar las capacidades avanzadas que todavía dependen del emisor heredado: concurrencia, futures, canales, scheduler, safepoints, GC, cancelación, sockets, HTTP, WebSocket, ABI e imágenes nativas.
- Unificar JIT y AOT mediante una misma `NativeImage` y conservar W^X, raíces, limpieza y errores explícitos.
- Añadir una construcción de independencia que excluya físicamente emisores heredados y pruebe todos los comandos requeridos.
- Actualizar la matriz de migración y el relevo con evidencia, bloqueos y destinos realmente ejecutados.

## Hallazgos iniciales

- `SelectCodeEmitter` ya selecciona `NewJossNativeBackend`.
- `EmitBackendSeedPayload` todavía llama a `NewMachineCodeBuilder` y `NewARM64Builder`; esta es la dependencia funcional crítica.
- Permanecen `machine_code_x86_64.go`, `machine_code_aarch64.go` y auxiliares que reciben esos builders.
- Los puentes ASM de `pkg/jit` fueron retirados en el estado actual, pero la independencia completa aún no está demostrada.
- `TestPhase52a_SpaceshipAndFieldLayoutParity` y `TestJossSeedLeafJITAndAOT` fallan en la ejecución local actual.
- La matriz generada y el plan histórico no reflejan todavía una fase 5.2 cerrada.

## Decisiones acordadas

- El trabajo seguirá un desarrollo en espiral: analizar, diseñar, codificar, probar y cerrar cada subfase antes de iniciar la siguiente.
- No se avanzará a la fase 6 mientras exista una dependencia funcional o una prueba de 5.2 sin resolver.
- La semilla de bootstrap será reproducible y se generará exclusivamente mediante el backend Joss. No se aceptará regenerarla con `MachineCodeBuilder`, `ARM64Builder` ni un traslado equivalente de emisión manual.
- No se conservarán las semillas actuales `seed_backend_*_generated.go` como entrada de bootstrap para el cierre de 5.2.
- Se permite un compilador Joss externo previamente verificado, identificado por versión, hash y comando, solo para producir la primera semilla. No formará parte del repositorio, del producto ni de la ejecución normal.

## Diseño inicial propuesto

- El backend Joss compilado por una semilla verificada producirá la siguiente semilla Joss mediante el protocolo JBC1.
- `tools/backendseed` validará la fuente, la semilla de entrada, el hash y el resultado, pero no contendrá rutas de emisión física heredadas.
- El adaptador Go conservará únicamente la integración de proceso, memoria ejecutable, carga de imagen y recursos del host permitidos por 5.2.
- La construcción de independencia eliminará físicamente los emisores heredados durante la compilación y ejecutará el CLI usando solo la imagen Joss integrada.

## Bloqueo de bootstrap

La decisión de eliminar también las semillas actuales deja un ciclo de arranque abierto. Se resolverá con un compilador Joss externo verificado que produzca una primera semilla, y después se comprobará que el backend Joss puede regenerarse a sí mismo sin volver a usar ese compilador ni los emisores heredados.

## Secuencia propuesta

1. **Inventario y contratos:** enumerar cada consumidor heredado, clasificarlo como física mínima o lógica migrable, y fijar pruebas de referencia para JIT, AOT, ABI, GC, concurrencia, sockets, HTTP, WebSocket e imágenes.
2. **Bootstrap reproducible:** registrar el compilador externo, generar la primera semilla Joss, conservar solo metadatos de versión/hash y demostrar una segunda generación idéntica desde el backend Joss.
3. **Backend Joss completo:** trasladar selector, encoder, ABI, linker, formatos, runtime avanzado y auxiliares de plataforma; cada familia se valida en ambas CPU y en JIT/AOT antes de continuar.
4. **Desacoplamiento:** eliminar llamadas de `seed_export.go` y `tools/backendseed` a los builders antiguos. La semilla se producirá por JBC1 desde el backend Joss y las capacidades no soportadas fallarán explícitamente.
5. **Imagen única:** hacer que JIT y AOT consuman la misma `NativeImage`, con W^X, reubicaciones, imports, raíces, excepciones, cancelación y liberación verificadas.
6. **Construcción de independencia:** compilar en un árbol limpio sin `machine_code_*`, auxiliares heredados ni semillas actuales; ejecutar todos los comandos y suites de 5.2, separando compilación cruzada de ejecución real.
7. **Puerta de cierre:** regenerar inventario y matriz, actualizar `PLAN_MAESTRO.md`, revisar el diff y solo entonces proponer la fase 6.

Cada paso se cierra con evidencia antes de abrir el siguiente. Una prueba omitida, una dependencia heredada o una ruta de fallback mantiene 5.2 abierta.

## Criterio de cierre propuesto

No declarar 5.2 verificada hasta que una construcción limpia, sin los emisores heredados disponibles, ejecute `run`, `build`, `server`, `program`, `test`, `eval`, `repl` y `emit-ir`, además de las suites de tutoriales, plugins, JosSecurity, almacenamiento, autenticación y concurrencia, con paridad JIT/AOT y evidencia por destino.

## Estado de implementación

- `tools/backendseed` ya no selecciona `EmitBackendSeedPayload`; la regeneración oficial intenta usar exclusivamente `CompileJITWireImage` y JBC1.
- La prueba de hoja `TestJossSeedLeafJITAndAOT` fue adaptada al contrato `JossNativeBackend` y pasa en la ejecución local.
- El compilador externo verificado Joss v3.6.8.6 produjo el primer artefacto JBC1. La recompilación en Windows AMD64 coincidió byte a byte y se generaron las seis imágenes de escritorio. Falta comprobar el punto fijo en los otros cinco hosts.
- El enlazador incluye las dependencias transitivas del listener en el mismo ciclo que las colecciones administradas. El verificador exige una definición para cada llamada local. Las lecturas y escrituras TLS requieren la sesión OpenSSL del socket.
- Windows AMD64 superó el CRUD real de GranDB en disco y la prueba en memoria. El PE de ambas CPU importa SQLite desde `winsqlite3.dll`. La prueba de entorno comprueba en JIT y AOT que una segunda asignación no altera los bytes de la anterior.
- El host Windows AMD64 reprodujo la semilla `259017404c8c5795979d82f9b268d93a6761fac3b6cee6769cab7818faf62877`. Se verificaron las seis solicitudes de compilación y se generaron las seis imágenes. `TestPhase52WindowsChannelSignalBeforeWait` pasó en JIT y AOT con eventos de Windows. `TestChannelEventOwners` valida la selección del módulo para Windows, Linux, macOS y Android en IR.
- `TestPhase52UnixChannelSignalBeforeWait` pasó en JIT y AOT bajo Ubuntu WSL AMD64 y en Linux ARM64 real con glibc 2.43. El ejecutable de prueba ARM64 se compiló desde Windows y se verificó su SHA-256 antes de ejecutarlo. Se eliminaron los archivos remotos. Esta prueba cubre la señal previa y la segunda espera sobre el mismo evento. Quedan pendientes los demás contratos de concurrencia.
- Windows AMD64 pasó `go run ./tools/nativeindependence` con la nueva semilla. Tras borrar fuentes, semillas y caché, pasaron `run`, `build`, `server start --no-watch`, `program start`, `test`, `eval`, `repl` y `emit-ir`. El servidor creó SQLite (61 440 bytes) y ejecutó el programa de consola. Esta prueba no cubre tráfico HTTP ni WebSocket. Pasaron también `TestNativeBinaryStreams`, `TestDifferential_FileBytes` y `TestWindowsEnvironmentLeafIsolation`.
- En [Actions de aa7fbacb](https://github.com/joss-language/Joss-Programming-Language/actions/runs/51212326155) pasaron los eventos e importaciones en los seis hosts. Fallaron concurrencia y la suite limpia en los seis. También fallaron los casos de archivos o SQLite en Linux y macOS. La suite de memoria [registró fallos](https://github.com/joss-language/Joss-Programming-Language/actions/runs/51212326049) y falta configurar el acceso de lectura a JosSecurity.
- Tras ese diagnóstico se corrigieron el enlace de la autocompilación, la inclusión del ejemplo WebSocket y la conversión del identificador de archivo POSIX. Linux AMD64 bajo WSL leyó el reloj y recuperó los tres bytes escritos. Falta validar las correcciones en los seis hosts. El paso siguiente es resolver el contexto de cancelación por hilo y la publicación de tareas sin omitir la prueba paralela.
- La [segunda matriz](https://github.com/joss-language/Joss-Programming-Language/actions/runs/51216549360) mostró fallos en `joss_process_envp` y `joss_timer_wait`. Tras incorporar la lectura POSIX del entorno y la espera síncrona con `nanosleep`, el CLI Linux AMD64 bajo WSL ejecutó JIT y AOT con entorno UTF-8, valor predeterminado, temporizadores y dos roles en SQLite. Pasaron `TestPhase52EnvironmentAndTimer`, `TestDifferential_TimerUnits`, `TestNativeTimerAndMathTargets` y las suites de std, IR y backendseed en Windows AMD64. Las esperas cancelables siguen pendientes.
