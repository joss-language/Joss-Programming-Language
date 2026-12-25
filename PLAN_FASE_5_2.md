# Plan para cerrar la fase 5.2

Este plan busca demostrar que el backend nativo escrito en Joss puede compilar y ejecutar el producto sin depender funcionalmente del emisor manual de Go. La fase 6 solo comenzará después de superar esta puerta con evidencia reproducible de JIT, AOT, ABI, runtime y destinos soportados.

## Candidata v3.6.8.7-beta.1 del 24 de diciembre de 2026

### Cierre verificado de la validación de escritorio en `74200934`

La exportación limpia de independencia en Windows AMD64 terminó correctamente con `go run ./tools/nativeindependence -suites`. La herramienta verificó 1497 operaciones, 372 paquetes y retiró el árbol fuente, las semillas y la caché antes de ejecutar el CLI aislado. Pasaron las suites de backend declarativo, ABI, JIT/AOT, memoria, concurrencia, cancelación, generadores, HTTP, WebSocket, SQLite real, autenticación, criptografía, plugins, tutorial web y JosSecurity. También pasaron los ocho comandos aislados `run`, `build`, `server`, `program`, `test`, `eval`, `repl` y `emit-ir`, con salida `42` en los casos de consola y sin código de salida distinto de cero.

El commit `742009345a694227f7b6a3f16ecc6e202466f550` tiene el gate de fase 5.2, el CI general y Memory Safety en verde en GitHub. La matriz cubrió Linux AMD64, Linux ARM64, Windows AMD64, Windows ARM64, macOS AMD64 y macOS ARM64. El smoke de Android ARM64 produjo el ELF estático esperado bajo Linux. Android físico queda como validación posterior y no se presenta como evidencia de escritorio.

### Validación física Android ARM64

El 25 de diciembre de 2026 se ejecutó la batería Android en un dispositivo físico `24117RN76L`, ABI `arm64-v8a`, API 37, sin emulador. Las ocho imágenes AOT estáticas producidas por `joss build --target android-arm64` pasaron `limits`, `systems`, `timer`, `bytes`, `truncation`, `transfer`, `growth` y `buffer`, con las salidas esperadas y código de salida cero. Los SHA-256 locales y remotos coincidieron para cada imagen. El directorio temporal `/data/local/tmp/joss-phase52` fue eliminado después de la prueba.

### Resultados de 52b922c5 y correcciones

En la [validación aislada](https://github.com/josprox/Joss-Programming-Language/actions/runs/51673331332) de `52b922c5` pasaron los dos Linux, Windows ARM64 y macOS ARM64. Los seis equipos ejecutaron los ocho comandos, el tutorial y JosSecurity `ac78b82e`. La suite aislada de macOS Intel pasó, pero el mismo trabajo detectó un error en la comprobación previa del JIT. En Windows AMD64 falló una prueba de la suite aislada. [CI](https://github.com/josprox/Joss-Programming-Language/actions/runs/51673331198) y [Memory Safety](https://github.com/josprox/Joss-Programming-Language/actions/runs/51673331218) registraron los siguientes casos.

| Caso | Diagnóstico y verificación |
|---|---|
| Espera de un proceso en los dos macOS | Una interrupción durante la espera de la notificación podía terminar en `NativeEventError: wait failed`. El adaptador Darwin de Joss reintenta `poll` indefinido y `write` con EINTR. Una espera finita interrumpida devuelve el control al temporizador para recalcular el tiempo restante. Los fallos permanentes se propagan. Se inyectaron ambas clases de error en JIT y AOT. |
| Pila suspendida en Windows AMD64 | Al convertir la espera en una llamada Joss, el selector dejó de reconocer el marco que propagaba el temporizador. La sonda retenía 2 MiB en cuatro de cuatro ejecuciones. Con la corrección pasó cuatro veces en AOT y también en JIT. |
| 64 tareas suspendidas | El JIT de macOS Intel tardó 4,056 s con un presupuesto de 4 s. El selector Joss ahora lee la palabra ocupada y solo intenta el intercambio atómico cuando parece libre. El intercambio sigue siendo la única operación que otorga el bloqueo. En Windows AMD64, al alternar ambos binarios durante siete rondas, las medianas AOT fueron 244 ms (215–333) y 225 ms (211–258), con 234 y 172 ms de CPU respectivamente. Las primeras cinco ejecuciones por separado habían mostrado una diferencia mayor, sensible a la carga del equipo. Se mantiene el límite original. |
| Generadores | `std/system/generator.joss` suspende la producción entre peticiones, conserva claves y valores y coordina el cierre. Se probaron funciones, métodos, closures, expresiones, `defer`, corte anticipado, excepciones y 256 entregas con recolecciones intercaladas. Se impiden referencias que sobrevivan a la llamada. Las funciones declaradas por el proyecto tienen prioridad sobre las integradas, manteniendo la distinción de las declaraciones externas del SO. |
| Propiedades estáticas | La escritura de `Clase::$n++` y `Clase::$n--` vuelve a la propiedad de clase. La prueba JIT/AOT obtiene `8, 9, 9, 8`. |

**Avance de la matriz aislada** · El recuento agrupa los modos exigidos por cada prueba. Si falla un modo, falla el caso. En `52b922c5` hubo 575 aprobados de 576 comprobaciones obligatorias, contando JosSecurity y los ocho comandos por host. Los ocho casos nuevos por host llevan el total a 624. Para el aviso del 90 % se contabilizaron 575 de 624 (92,1 %). Las validaciones adicionales de CI y memoria también son obligatorias para el cierre.

### Compatibilidad de la candidata

El [primer ensayo de independencia](https://github.com/josprox/Joss-Programming-Language/actions/runs/51667390577) pasó en Linux y Windows, en AMD64 y ARM64, sobre `4b8adb93`. Ambos macOS quedaron pendientes. [Memory Safety](https://github.com/josprox/Joss-Programming-Language/actions/runs/51667390620) y [CI](https://github.com/josprox/Joss-Programming-Language/actions/runs/51667390630) detectaron fallos adicionales. El trabajo de core de macOS ARM64 se canceló por falta de ejecutor. Esta incidencia de capacidad se contabiliza aparte de los fallos de ejecución.

| Caso | Corrección y evidencia local |
|---|---|
| Pila ARM64 | La suma desplazada interpretaba el registro 31 como cero al rebasar los 4095 desplazamientos de ocho bytes. El codificador emplea la suma extendida con SP y conserva el registro con el argumento. En QEMU, el programa anterior terminó con señal 11. El nuevo devolvió `12340` y `12377` con 4130 argumentos en llamada directa y closure. En Ubuntu ARM64 físico coincidieron JIT y AOT. Pasaron las comparaciones con NaN y la prueba de direcciones de pila. |
| CLI Linux | En arranque se admite un CLI estático o el cargador glibc de la arquitectura y únicamente `libc.so.6`, `libdl.so.2` y `libpthread.so.0`. La aplicación de control debe ser un ELF estático sin intérprete. Pasó en Ubuntu AMD64 sin compiladores en PATH. |
| SQLite Linux | El adaptador Joss abre el proveedor al primer uso. Se verificó la ausencia de SQLite en DT_NEEDED, el diagnóstico al encontrar una biblioteca inválida, la copia de filas con rechazo de duplicados y la conservación de la configuración. La cancelación, reversión y posterior reutilización de conexión pasaron en Ubuntu AMD64 y ARM64. |
| Esperas y archivos | El hilo principal usa la espera de plataforma y las tareas usan su temporizador cancelable. En Ubuntu AMD64 pasaron el reintento tras fallar un trabajador, la cancelación de TCP y la publicación de raíces durante una lectura de FIFO bloqueada. |
| macOS | Las primitivas de archivos convierten el indicador de error de XNU en un resultado negativo. Las lecturas de errno usan cuatro bytes. Se exige abrir una ruta ausente, leer una existente y ejecutar la aplicación aislada también en Apple Silicon. Falta la verificación en los dos hosts macOS. |

El compilador externo verificado volvió a producir el mismo resultado que la autocompilación del backend. Se regeneraron las seis imágenes y se comprobó el manifiesto con `go run ./tools/backendseed --check`. La distribución preliminar y el cierre de 5.2 se validan por separado.

### Pruebas de aplicaciones

La distribución preliminar sirve para probar aplicaciones de escritorio y servidor. El paso a 6 sigue condicionado a la matriz completa. La aplicación privada de integración se valida con datos sintéticos y una base aislada. No publicar código, respuestas ni datos de sesión del proyecto privado en los registros de Actions.

| Caso | Resultado observado |
|---|---|
| Servidor Linux ARM64 de una CPU | Dos peticiones a la misma ruta sin `async`. Antes, la segunda agotaba el límite de cuatro segundos. Con dos tareas consumidoras y la misma capacidad del planificador, respondió mientras la primera seguía suspendida y publicó a los dos WebSockets del canal correcto. |
| Estado de petición | Al añadir entradas a un mapa del sitio global desde un controlador, la expansión del arreglo podía conservar almacenamiento liberado. En Ubuntu ARM64, cuatro caídas en doce repeticiones y la misma posición en `__joss_managed_array_push` en tres trazas. El contexto de cada petición hereda la configuración de inicio y conserva entradas, exclusiones y proveedores propios. Pasaron veinte repeticiones del ejecutable cruzado y la regresión JIT/AOT de 24 reinicios. |
| Aplicación real de prueba en Ubuntu ARM64 | El CLI nativo compiló la app en ocho segundos. Pasaron `run` y treinta ejecuciones del binario, con tres conexiones WebSocket, diez solicitudes HTTP concurrentes, paginación de dos usuarios, rechazo de versión obsoleta y nueva autenticación en una conexión. No se usaron servicios de producción. |
| Servicios y CLI | Las pruebas de paridad que apuntaban al backend retirado ahora ejercitan Joss Native. Se corrigieron el fin de archivo, los cursores compartidos, la lectura de respuestas SMTP, las fechas con zona, las opciones del build y los casos de PostgreSQL. Pasaron los siete primeros grupos de auditoría en Windows AMD64, las comprobaciones de inventario, el análisis de bucles sin cambiar la referencia, catálogo, documentación, traducciones, arquitectura y pruebas de carrera. |
| Mediciones de memoria | Con una reserva viva de 16 MiB, la diferencia respecto del SO fue de 8192 bytes en Windows y 4096 en Linux. Las lecturas enteras y la conversión a texto coincidieron. El ensayo de bloqueo terminó al hijo a los 60 s, con código de fallo y sin el marcador confidencial. |
| Exportación limpia de `6bb64173` | Linux AMD64 bajo WSL pasó 83 casos principales sin omisiones y los ocho comandos. Windows AMD64 pasó 83 de 84 en la corrida con carga simultánea. En la repetición aislada, el servidor volvió a cumplir el límite de ocho segundos. La matriz se amplió para exigir explícitamente el mismo controlador concurrente, ciclo de vida del sitemap, fechas, secretos, memoria, streams y autenticación. |

**Pendiente de cierre** · Repetir las exportaciones limpias con las seis pruebas de generadores y los cambios del planificador. Verificar CI, Memory Safety e independencia en cada host sobre el mismo commit. La ejecución Android se registra por separado.

## Validación del 24 de diciembre de 2026 (UTC)

| Caso | Causa y corrección | Evidencia local |
|---|---|---|
| JosSecurity `ac78b82e` | El acceso por byte repetía la medición de una cadena de 174.605 bytes. El lector JNB1 usa una vista y el compilador libera el ámbito al finalizar. | En el árbol aislado de Windows AMD64, seis compilaciones, inspección y HTTP local pasaron en 173,41 s. La compilación cruzada no acredita la ejecución en los otros cinco hosts. |
| WebSocket | El selector usa índices para parámetros y registros. La salida AOT omite la traza cuando solo se pide el ejecutable. | En la misma entrada de 6.301.704 bytes, la mediana de cuatro compilaciones del backend bajó de 3,98 a 3,33 s con idénticos bytes. La prueba real de conexiones y cierre pasó en ambos modos con el plazo original. |
| Memoria y sesiones | El destino indirecto y el entorno de captura se conservan durante el cambio de tarea. | Diez pasadas de `TestNative_CacheSnapshotSurvivesRequestReset` por host en Windows AMD64 y Ubuntu AMD64 bajo WSL. |
| Independencia | La exportación de arranque excluye las imágenes de entrada. La del producto admite la imagen de su host y una lista explícita de archivos del backend y del JIT. | Las seis imágenes y el manifiesto se reprodujeron byte a byte. El primer pase aislado de esta revisión en Windows AMD64 completó 77 pruebas principales, 182 con subpruebas, sin omisiones. Los ocho comandos funcionaron tras retirar fuentes, imágenes en disco y caché de Go. |
| Publicación JIT | Linux ARM64 usa la transición única de páginas anónimas privadas a RX. Darwin ARM64 exige el símbolo del sistema. | Cuatro pasadas de `./pkg/jit` por host en Windows AMD64, Linux AMD64 y Linux ARM64 bajo QEMU. Compilación cruzada de las pruebas para los otros tres hosts. |
| Android ARM64 | La espera síncrona requería el cargador de Bionic. Se trasladó la llamada física a `std/sys/timer.linux.joss`. | QEMU en Linux ejecutó los ocho ELF sin intérprete. Pasaron límites, sistemas, temporizador, bytes, truncamiento, transferencia, crecimiento y búfer. Pendiente la prueba en Android. |

### Fallos reproducidos después de la primera exportación

- **Linux ARM64**. La primera conexión de WebSocket terminaba en una señal de segmentación. Los argumentos de `ppoll` ocupaban los mismos espacios de pila que dos registros preservados. El selector Joss coloca directamente los argumentos en los registros de la ABI y valida que haya un número de llamada y hasta seis argumentos. Pasaron la prueba de registros por JIT y AOT en Linux AMD64 y ARM64 emulado y la de conexiones WebSocket en ARM64 emulado con QEMU en 2,19 s.
- **Peticiones y tareas**. Un resultado o una excepción de un `Future` podía apuntar a páginas de una petición ya liberada. El trabajador transfiere su propiedad al montón antes de reutilizar la arena. Una prueba adicional comprueba dos lectores, una petición posterior y la recolección. Al suspender una tarea, una palabra sin inicializar conservaba una cadena descartada de 2 MiB. El selector limpia los espacios reutilizados al entrar en la función, antes de guardar las variables vivas.
- **Pruebas por destino**. El tutorial HTTP reutilizaba el adaptador de sockets AMD64 al comprobar ARM64. Ahora prepara el proyecto por destino. La prueba de archivos de Windows comprueba también la dirección que recibe la operación de cursor. Pasaron los ocho casos dirigidos de memoria, archivos, WebSocket y tutorial en Windows AMD64 y Linux AMD64 bajo WSL. En ambos sistemas se conservó el límite original de ocho segundos para aceptar la primera conexión.

### Selección de registros y accesos a la pila

Sobre `de8533af`, el selector Joss lee los operandos que ya están en registros sin copiarlos a un temporal. Conserva la materialización para direcciones, literales, valores en la pila y argumentos que la ABI requiere en un registro concreto. En ARM64, mientras el marco sea fijo, los accesos que caben en el desplazamiento de la instrucción usan directamente el puntero de pila. Una llamada que ajusta la pila obliga a usar el puntero de marco. La prueba compara estas dos formas con direcciones equivalentes, sin introducir instrucciones en Go.

Se alternaron seis compilaciones por variante y modo con solicitudes JNB1 fijas del ejemplo WebSocket en Windows AMD64. La mediana del backend JIT bajó de 2,96 a 2,60 s. La AOT bajó de 3,24 a 2,72 s. El ELF de Linux ARM64 de la misma aplicación pasó de 1.515.920 a 1.270.160 bytes tras optimizar los accesos a la pila. Ambos ELF pasaron las pruebas de conexión bajo QEMU. Con las imágenes regeneradas, la suite de Windows completó `run` en 5,91 s y `build` en 6,00 s. Estas dos últimas duraciones incluyen la prueba del servidor.

### Reproducción desde la raíz

Usar la revisión fijada de JosSecurity en `ejemplos/Joss-Red-JosSecurity` y el ejecutable externo cuya identidad verifica `migration/native-reference.json`. En PowerShell, definir `$ref` con su ruta. El destino de `-out` debe ser nuevo. Para verificar únicamente el producto con su imagen declarada, omitir `-bootstrap-reference $ref`.

```powershell
go run ./tools/backendseed --check
go run ./tools/nativeinventory --check
go run ./tools/nativeinventory --matrix --check
go run ./tools/nativeindependence -bootstrap-reference $ref -suites -out "$env:TEMP\joss-52.exe"
go test -count=4 ./pkg/jit
go test -count=10 -timeout=5m ./tests/native -run '^TestNative_CacheSnapshotSurvivesRequestReset$'
go test -count=1 ./tests/native -run '^Test(SynchronousTimerStaticELF|TaskTimerTargetMatrix)$'
```

La CI general separa el paquete nativo con dos filtros complementarios sobre `^TestNative`. En Windows se enumeraron 225 pruebas con ese prefijo y otras 269. Los demás paquetes pasan completos. El registro identifica la última prueba iniciada y falla si termina con casos abiertos. La verificación de independencia rechaza las pruebas obligatorias omitidas o ausentes.

**Pendiente** · Validar los seis hosts de escritorio y los tres flujos en la misma revisión de `main`. Retirar al terminar la credencial temporal de lectura de JosSecurity y el secreto de Actions. La retirada física del resto del emisor inactivo pertenece a la fase 6.

## Historial del 23 de diciembre de 2026 (UTC)

En `4b8b0ab0`, [CI](https://github.com/josprox/Joss-Programming-Language/actions/runs/51227808534) pasó seis compilaciones cruzadas. El paquete `tests/native` registró 2700 s en macOS ARM64 y Linux AMD64. Se canceló la ejecución mientras Windows seguía en pruebas. El registro no identifica qué prueba quedó activa. [Independencia](https://github.com/josprox/Joss-Programming-Language/actions/runs/51227755565) y [Memory Safety](https://github.com/josprox/Joss-Programming-Language/actions/runs/51227813416) fallaron. Sigue abierta la fase 5.2.

En Windows AMD64, con un límite local de 60 s para cada ejecutable de las sondas de memoria, `TestNative_CacheSnapshotSurvivesRequestReset` agotó el plazo. También fallaron sesiones, recolección con arena activa, mapas dispersos y diagnóstico de memoria. Pasaron el rearme del watchdog y `go test ./tools/testperf -count=1`. El siguiente paso es aislar la operación bloqueada entre el guardado y la recuperación de la caché a través del reinicio de petición y repetir estas pruebas antes de volver a ejecutar la matriz. Falta verificar si la causa coincide en los runners.

### Avance local sobre 4b8b0ab0

#### Relevo tras d150e68f

**Última comprobación web**. Con el lector nuevo, el tutorial detectó `fn_fn_Model_registerClass`. El emisor recibía una etiqueta ya prefijada para una función declarada en IR. Tras resolver el nombre antes de la selección, pasó `TestNativeWebApp_TutorialWeb_LiveHTTP` en 61,57 s con compilación Windows AMD64 y ARM64 y ejecución AMD64. Pasaron `TestWireDirectCallNames`, `TestWireListenerLinksTransitiveOwners`, el aislamiento de closures y las cancelaciones de lectura y envío. WebSocket pasó en build y al compilar para Linux ARM64. En run agotó el plazo de 8 s. La corrida previa de JosSecurity agotó el límite de 12 min del grupo dentro de la llamada al backend. Repetir por separado con el nuevo lector.

En Windows AMD64 pasaron la cancelación de lectura, aceptación y envío TCP, el cierre de eventos y la prueba de archivos con E/S superpuesta. WebSocket pasó como ejecutable y por compilación cruzada Linux ARM64. En modo `run` superó el límite de arranque. JosSecurity alcanzó la compilación Windows AMD64 sin completar el primer destino en cinco minutos.

El lector JNB1 conserva una vista de bytes de la solicitud y copia solo las cadenas leídas. El adaptador del compilador externo anterior a JossByteView queda en `tools/backendseed/testdata/bootstrap.joss`. El compilador de referencia y la autocompilación Windows AMD64 coincidieron en `3579dce47f4ca1368cae7bc6483d7d5a70c084ff4a48f094bc9aaf2a9a221ad1`. Pasaron la generación de seis destinos, `backendseed --check`, `TestNativeWireReaderTruncatedStrings`, `TestPhase50_NegativeVerifierAndWireValidation` y las pruebas de decodificación JBC1. Sigue pendiente medir el arranque web con este lector.

Con el destino de las llamadas indirectas en la pila y el entorno de captura por trabajador, Windows AMD64 pasó `TestDifferential_WorkerNestedClosureIsolation`, lectura y envío TCP cancelables en ambos modos y WebSocket en AOT. WebSocket también compiló para Linux ARM64. En Windows, `run` superó el plazo de ocho segundos para abrir el puerto. La captura del error de Winsock se conserva al consultar TLS. Pasaron por separado la aceptación cancelable y la recolección durante la aceptación y la lectura.

En Ubuntu AMD64 bajo WSL pasaron el ciclo de vida de canales, la cuenta de tareas, la duración del temporizador y el envío TCP en ambos modos. Lectura y aceptación TCP pasaron en AOT. Repetir `run`, la espera compartida, la cancelación y la selección de canales sin regenerar en paralelo. El proceso enlazado que sobrevivía al CLI retenía la tubería de salida. Pasó `TestNativeChildExitsWithLauncher` tras asociar su vida al hilo lanzador en Linux.

En Windows AMD64 pasaron `TestDifferential_NativeChannelLifecycle`, `TestDifferential_ActiveTaskCount`, `TestDifferential_CancelWithoutWorker`, `TestDifferential_AwaitPreservesStrictResultTypes`, `TestDifferential_NativeFutureCancellation`, `TestNative_ConcurrentAwaitSharesFutureResult` y `TestTaskTimerLifetime`. La excepción del trabajador conserva su etiqueta original mediante una lectura `explicit * mixed`. Cada suscriptor comprueba su propia cancelación después de retirar el registro de espera.

JBC1 v2 devuelve los símbolos reales de texto de AOT. El lector conserva v1 y rechaza símbolos inválidos. Pasaron `TestDecodeJossBackendResponse*` y `TestTaskTimerTargetMatrix` para Windows, Linux y macOS en AMD64 y ARM64, además de Android ARM64. La matriz inspecciona la compilación. No ejecuta los siete binarios.

La revisión posterior del selector para esperas de E/S reprodujo el punto fijo Windows AMD64 `385784592fe3d755df817673351fb2fe5bf9870149cede9e9bc5a9d30f792034`. Pasó `TestWorkerSocketBindings` en los siete destinos. Falta ejecutar las pruebas TCP, verificar la recuperación del GC y repetir las suites de aislamiento y CI antes de avanzar. El límite de cuatro segundos de las 64 tareas se mantiene.

La traza de Windows AMD64 mostró que el primer guardado recibía un ámbito nulo y la lectura siguiente se detenía al adquirir el mutex. El selector pasaba la dirección del estado en lugar del tamaño de página o del ámbito solicitado. Además el mutex se asignaba en la arena de la petición. Se separaron las asignaciones del heap y la arena y se conectó el cierre de la petición con las funciones de Joss. La causa de los tiempos agotados de la ejecución remota anterior sigue sin traza concluyente.

| Prueba local | Evidencia | Alcance pendiente |
|---|---|---|
| Caché entre peticiones | Diez repeticiones consecutivas en Windows AMD64 y otras diez en Ubuntu WSL AMD64 | Repetir en el commit final y en ARM64 |
| Memoria | Pasaron en ambos hosts las seis pruebas iniciales, restauración de ámbito, liberación de bloques, reintento tras fallo de liberación, ciclos, contadores, raíces estáticas y transferencia de arenas compartidas | Falta publicación de raíces de workers |
| Formato y comparaciones | Windows AMD64 pasó pruebas JIT y AOT de salida de float y orden de elementos numéricos en mapas tipados. Pasó la suite de IR | Ampliar la ejecución al resto de la matriz |
| Reloj | System::now pasó en Windows AMD64 y Ubuntu WSL AMD64 en JIT y AOT y compiló para siete destinos | Comprobar en hardware los otros destinos |
| Plugins | Windows AMD64 ejecutó un paquete firmado en JIT y ejecutó el binario AOT sin el fuente ni el paquete original | Repetir en la matriz |
| Concurrencia | Pasaron las pruebas con detección de carreras de parser, tipos, analizador y core en Windows AMD64 | Validar por separado los workers del runtime nativo |
| Canales | En Windows y Ubuntu WSL AMD64 pasaron dos publicaciones entre peticiones con recolección, selección con búfer e identidad de etiquetas de clase en JIT y AOT | Quedan pendientes las esperas con tareas suspendidas |
| Contexto por hilo | En Windows AMD64 y Ubuntu WSL AMD64 pasaron la prueba de dos claves y la de un hilo real creado y esperado en JIT y AOT. El hilo secundario obtuvo su propia dirección de cancelación y conservó el contexto del principal | Conectar el arranque a la cola y comprobar la cancelación durante una tarea real |

La herramienta de independencia muestra el nombre de cada prueba al arrancar. Las pruebas de canales separan la publicación entre peticiones y la selección con búfer de la prueba integral con tareas suspendidas. Una prueba omitida o ausente impide certificar la suite.

La primera ejecución aislada de esta revisión falló en tareas paralelas, canales con tareas, WebSocket, tutorial HTTP y JosSecurity. Para reproducir JosSecurity, `-suites` descarga las dependencias de prueba desde las publicaciones de GitHub de joss-language en el árbol temporal. Comprueba el SHA-256 y la clave de firma de `joss.lock`, la firma Ed25519 y el nombre antes de escribir cada paquete. No se copian plugins locales. Las cuatro descargas se verificaron con `JOSS_TEST_FIXTURE_DOWNLOADS=1` y `go test ./tools/nativeindependence -count=1`. En la segunda ejecución aislada, en `d150e68f`, JosSecurity ya superó el análisis semántico. Su compilación se detuvo al enlazar la E/S cancelable, igual que HTTP y WebSocket. Pasaron las suites del backend y del arranque, se retiraron las fuentes y la caché y se ejecutaron las pruebas del CLI aislado.

Tras ese commit, Windows AMD64 y Ubuntu WSL AMD64 pasaron `TestNative_ParallelAsyncAwaitMatchesReference`, `TestDifferential_NativeChannelForeach`, `TestNativeWorkerPoolWakeAndShutdown`, `TestFutureLaunchRollback` y `TestSchedulerSubmissionProtocol`. La imagen Windows AMD64 reprodujo el hash `03b2033998a86a1ff988f3a50fdf45ec83224079fad3635549dd0a89f0f1fbc7`. En los dos hosts fallaron el ciclo de vida de canales, la selección concurrente y la reutilización de hilos con tareas dormidas al faltar `__joss_timer_enqueue`. Verificar la nueva cola de temporizadores y las raíces de tareas suspendidas antes de repetir la suite aislada.

En ese momento todavía faltaban la exportación sin imágenes de entrada y las pruebas aisladas. Los resultados posteriores figuran al inicio de este registro.

## Plan de recuperación de 5.2

**Objetivo** · Recuperar primero una petición completa con datos correctos y tiempo acotado. Después probar peticiones simultáneas y repetir el mismo contrato en todos los destinos. Esta lista ordena el trabajo pendiente. Los criterios de [5.2 del plan maestro](PLAN_MAESTRO.md) siguen vigentes.

Trabajar directamente en `main`. Implementar las reglas compartidas en Joss Native una sola vez. Reservar las diferencias por plataforma para ABI, ISA y servicios físicos del SO. Mantener intactos los cambios ajenos y las verificaciones existentes. Ante una capacidad ausente, emitir un diagnóstico explícito.

### 1. Identificar la operación que se detiene

- [x] Validar los cambios locales de `tools/testperf` y del límite por proceso en `tests/native/memory_leak_guard_test.go`. Simular un proceso detenido y comprobar que queda identificado, termina sin hijos pendientes y la prueba falla. Conservar la última operación y la traza sin registrar secretos.
- [x] Ejecutar primero en Windows AMD64, desde la raíz, y repetir en Linux. El límite de dos minutos incluye compilación y ejecución del paquete de prueba. La sonda tiene su propio límite de 60 s.

```powershell
go test ./tools/testperf -count=1
go test ./tests/native -run '^TestNative_CacheSnapshotSurvivesRequestReset$' -count=1 -v -timeout 2m
```

- [x] Marcar temporalmente entrada y salida de cada operación en `std/system/cache.joss` y `std/http/runtime_helpers.joss`. En la primera petición guardar un mapa con claves largas y cerrar la petición. En la segunda, reservar memoria para forzar reutilización, recuperar «original», borrar la clave y comprobar su ausencia. Comparar JIT y AOT.
- [x] Si se detiene antes de adquirir el mutex, comprobar inicialización, duración y desbloqueo. Si se detiene durante la copia, reducir a un escalar, una cadena y un mapa anidado. Si falla tras el reinicio, comprobar dueño de claves y valores y momento de liberación. Si solo falla en un modo, comparar IR verificado, llamadas y ABI. No atribuir los tiempos de CI a esta causa sin traza.

**Salida** · Reproducción mínima con fallo antes del arreglo, prueba permanente y diez repeticiones consecutivas correctas después. Retirar las trazas temporales. Las repeticiones se proponen para detectar intermitencias.

### 2. Estabilizar memoria y sesiones

- [x] Revisar en `std/mem` las raíces del GC, el aislamiento de arenas, la duración de los bloqueos y la destrucción única de cada copia. Comprobar que las sesiones conservan su contenido y expulsan la menos usada, que los mapas dispersos funcionan y que el GC espera al fin de la petición.
- [x] Comparar el RSS con la medición del SO y comprobar unidades, tipo de retorno y conversión a texto. Separar un fallo de medición de una fuga efectiva. Verificar el límite de crecimiento con solicitudes repetidas y el rearme de la alerta.

```powershell
go test ./tests/native -count=1 -v -timeout 10m -run '^TestNative_(CacheSnapshotSurvivesRequestReset|MemorySessionSnapshotsEvictLeastRecentlyUsed|MemoryCollectionWaitsForActiveArena|MemoryWatchdogRearmsAfterRecovery|SmallMapsUseSparseStorage|MemoryDiagnosticsAndLeakGuard)$'
```

**Salida** · Las seis pruebas pasan con sus aserciones originales. Repetir la suite completa de memoria y las pruebas de propietarios, transferencias y errores de reserva. Registrar cualquier fallo independiente por separado.

### 3. Completar concurrencia y servicios

- [ ] Resolver el contrato de `joss_worker_active_cpus`, `joss_task_cancel_address` y `joss_register_plugin_dispatcher` desde el análisis y el IR hasta la imagen final. Verificar llamadas, retornos, callbacks, raíces y duración de recursos. Probar canales, futures, select, tareas suspendidas, temporizadores, cancelación y reutilización de pilas.
- [x] Reducir el fallo de segmentación de `TestNativeHTTPTaskRequestContext` en macOS ARM64 a una petición. Comparar después dos peticiones solapadas con sesiones y transacciones distintas. Probar lectura parcial, desconexión, cancelación de sockets, callbacks de WebSocket y cierre repetido.
- [x] Preparar la aplicación privada JosSecurity con acceso de solo lectura y versión fijada en CI. Si falta acceso, registrar la integración pendiente. Ejecutar también plugins y el tutorial MVC real.

**Salida** · Las pruebas de paralelismo y aislamiento de 5.2 pasan. Cada petición devuelve sus propios datos y libera tareas, conexiones y memoria incluso al fallar. Sin bloqueos ni caídas del proceso.

### 4. Recuperar la paridad por plataforma

| Destino | Comprobación específica | Evidencia necesaria |
|---|---|---|
| Windows y Linux, AMD64 y ARM64 | Probar `System::now`, `__joss_local_utc_offset`, archivos, entorno cifrado, SQLite real y temporizadores | PE o ELF y ejecución JIT y AOT en cada host |
| macOS, AMD64 y ARM64 | Aislar el primer fallo AOT de SQLite y entorno/temporizador. Revisar imports, reubicaciones, entrada y ABI Mach-O | CRUD comprobado en disco, entorno y reloj correctos, misma salida JIT y AOT |
| Android ARM64 | Corregir la comparación del ELF estático en Linux ARM64. Verificar después en Android | Registrar por separado la prueba Linux y la ejecución Android AOT, además de JIT donde se permita |

**Salida** · Para cada caso registrar commit, SO, CPU, modo, comando, duración, salida estándar, errores, código de salida y efectos. Distinguir hardware, emulación y compilación cruzada. Mantener en la matriz los casos que ya pasaban.

### 5. Demostrar independencia y cerrar

- [x] Revisar desde el inicio la disponibilidad, versión, hash y comando del compilador Joss externo. Usarlo solo para arrancar. Regenerar la semilla con el backend Joss, comparar resultados reproducibles y retirar las semillas anteriores. Verificar la procedencia de cada artefacto.
- [x] Completar el inventario de IR, optimizador, excepciones, closures, generadores, servicios y auxiliares físicos. Comprobar una imagen común para JIT y AOT. Construir desde una exportación temporal limpia del mismo commit, sin emisores heredados, ASM manual, cachés previas ni binarios locales. Retirar la semilla de arranque antes de ejecutar el CLI.
- [x] Ejecutar todos los comandos y suites del criterio de cierre, incluida seguridad de claves y autenticación. Aplicar la validación completa de [AGENTS.md](AGENTS.md), con Go antes de npm. Avisar cuando exista una beta independiente reproducible. La beta por sí sola no acredita el cierre.
- [x] Revisar el diff y publicar en `main` tras la validación local. Identificar los flujos iniciados por el push antes de lanzar cualquiera manualmente. Usar `gh run watch ID --compact --exit-status --interval 60` para esperar cada resultado. Ante un fallo, guardar el registro, reproducir localmente y corregir antes de repetir. Evitar duplicar ejecuciones o ampliar tiempos para ocultar bloqueos.
- [x] Exigir CI general, Memory Safety e independencia aprobados para el mismo commit. Adjuntar la evidencia de destinos y casos fuera de CI a `PLAN_MAESTRO.md`. Si queda una prueba requerida omitida, una regresión, una semilla antigua o una dependencia funcional heredada, mantener 5.2 abierta.

**Seguimiento** · Registrar por cada bloque el caso fallido, causa comprobada, arreglo, prueba y enlace al resultado. Para el aviso del 90 % se propone contar los casos obligatorios aprobados sobre la matriz completa fijada al inicio, con una fila por caso, destino y modo aplicable. Los pendientes y omitidos no suman. Pasar a la fase 6 solo al cumplir todos los criterios.

## En alcance

- Eliminar la dependencia funcional de `MachineCodeBuilder` y `ARM64Builder` del backend Joss, incluidas las semillas y herramientas de bootstrap.
- Reducir el código máquina a la capa física mínima: codificación declarativa de ISA, contratos ABI, carga/publicación de imágenes, W^X, sincronización de caché y primitivas de plataforma estrictamente necesarias.
- Mantener en Joss Native puro el runtime, algoritmos, memoria administrada, colecciones, concurrencia, servicios, formatos, linker, optimización y políticas comunes.
- Completar las capacidades avanzadas que todavía dependen del emisor heredado: concurrencia, futures, canales, scheduler, safepoints, GC, cancelación, sockets, HTTP, WebSocket, ABI e imágenes nativas.
- Unificar JIT y AOT mediante una misma `NativeImage` y conservar W^X, raíces, limpieza y errores explícitos.
- Añadir una construcción de independencia que excluya físicamente emisores heredados y pruebe todos los comandos requeridos.
- Actualizar la matriz de migración y el relevo con evidencia, bloqueos y destinos realmente ejecutados.

## Hallazgos iniciales del diagnóstico, anteriores a la validación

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

## Arranque reproducible

El ciclo de arranque quedó resuelto para el host de referencia. `go run -tags jossbootstrap ./tools/backendseed --generate --compiler $ref` parte sin las imágenes anteriores, verifica el compilador externo y exige que el backend Joss vuelva a producir la misma imagen. Usar `--reproduce` en lugar de `--generate` para comparar sin escribir. Los registros del manifiesto vinculan cada imagen con el código fuente y su destino.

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

## Historial de implementación anterior al 24 de diciembre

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
