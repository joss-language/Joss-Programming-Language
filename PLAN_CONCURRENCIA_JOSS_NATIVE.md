# Concurrencia automática en Joss Native

Una petición rápida debe poder avanzar mientras otras esperan datos o temporizadores. Quien programa en Joss debe conseguirlo con las rutas habituales, sin calcular el número de trabajadores.

## Relevo para un chat nuevo

- **Estado.** Plan detallado para revisión. Las decisiones de producto están recogidas abajo. Las diez fases de esta iniciativa siguen pendientes. La versión publicada ya incluye avances que deben conservarse y medirse antes de modificar el código.
- **Repositorio.** [Joss Programming Language](https://github.com/joss-language/Joss-Programming-Language), carpeta local `C:\Users\joss\Documents\proyectos\Joss-language`. Trabajar directamente en `main`. Revisar el estado actual antes de asumir que coincide con la referencia.
- **Referencia histórica.** [Joss v3.6.8.6](https://github.com/joss-language/Joss-Programming-Language/releases/tag/v3.6.8.6), commit `a1d71211145969b3cd2ff1abdcbbe4c1dd525e01`. Para reproducir comparaciones usar el commit exacto, ya que la etiqueta se ha reutilizado.
- **Plan compartido.** [Concurrencia automática en Joss Native](https://chatgpt.com/space/page_53df88bba6448191ac6d733c123d267c). Este archivo contiene el plan completo para poder continuar sin acceso a la conversación.
- **Alcance del relevo.** Esta numeración pertenece a la iniciativa de concurrencia. No retomar automáticamente otras fases de migración de `PLAN_MAESTRO.md`. No mover etiquetas, publicar, desplegar ni subir cambios de EMusic o Joss Red como parte de este relevo.

### Mensaje para iniciar la implementación cuando el usuario lo decida

> Lee AGENTS.md y PLAN_CONCURRENCIA_JOSS_NATIVE.md completos. Apruebo el plan de concurrencia y te pido iniciar la fase 1 en main. Comprueba primero qué existe en el repositorio, preserva los cambios ajenos y reproduce la referencia. Continúa autónomamente en orden, sin avanzar de fase hasta verificar las subfases y registrar la evidencia. Distingue lo probado de lo pendiente. Si falta hardware o un servicio, identifica el bloqueo sin marcarlo como superado. No publiques ni despliegues.

El texto anterior es una plantilla para que el usuario la envíe cuando quiera comenzar. Leer este archivo por sí solo no autoriza la implementación.

### Punto de partida técnico

- La versión de referencia ya incluye tareas ligeras `async`, `await`, canales, temporizadores y un planificador nativo. Las conexiones inactivas HTTP y WebSocket se vigilan en una tabla que crece bajo demanda. GranDB abre conexiones bajo demanda por petición o evento. Verificar estas propiedades antes de cambiarlas.
- El receptor entrega trabajo a un canal cuyo tamaño y número de consumidores están ligados a la capacidad de CPU. Un consumidor que espera puede liberar el hilo y seguir ocupando su plaza. Revisar `std/http/runtime_helpers.joss` en `__joss_http_serve_concurrent`, especialmente `send($pending, $nextPeer)`. Aumentar una constante no demuestra que se resolvió el bloqueo.
- `WebSocket::publish` escribe en serie. Revisar también el envío de mensajes pendientes al suscribirse y la exclusión global para sesiones de archivo. Las esperas de red saliente, Redis y los controladores de datos requieren mediciones separadas.
- Preservar el modo secuencial explícito `JOSS_HTTP_SERIAL=1` para diagnóstico. Verificar el comportamiento concurrente por defecto sin cuotas configuradas, además de las políticas explícitas de cada proyecto. Los recursos físicos, la seguridad y el orden de operaciones dependientes condicionan la capacidad.

### Resultados históricos para reproducir

En Windows AMD64 se lanzó una petición rápida 200 ms después de iniciar peticiones que ejecutaban `usleep(1500000)`. Las cifras son mediciones individuales y no constituyen una referencia p95.

| Esperas activas | Primera medición de la ruta rápida | Repetición |
|---:|---:|---:|
| 0 | 41 ms | 78 ms |
| 1 | 19 ms | 20 ms |
| 8 | 1.379 ms | 1.383 ms |
| 16 | 3.111 ms | 4.042 ms |

Fuera del servidor, 16 tareas con esperas de 1,5 s terminaron en 3,65 s en la primera ejecución y en 1,76 y 1,71 s al repetir. Medir tanto el arranque como el estado estable.

Windows y Linux completaron 1.000 solicitudes HTTP con 1.000 WebSockets abiertos y 2.200 en tandas de 400 con 2.200 WebSockets. En pruebas previas, una ráfaga simultánea de 2.200 solicitudes tuvo fallos. Una comprobación posterior al cierre masivo en Linux excedió cuatro segundos y pasó al repetir en disco local. Repetir ambos escenarios con registros, almacenamiento y carga del generador controlados.

### Registro que debe mantenerse durante la implementación

| Fase y subfase | Commit y entorno | Prueba y carga | Esperado | Observado y evidencia | Estado y siguiente paso |
|---|---|---|---|---|---|
| 1.1 | Por registrar | Establecer la referencia | Medición reproducible | Pendiente | Sin iniciar |

## Alcance

- Atender HTTP y WebSocket con tareas ligeras y aprovechar los núcleos disponibles sin imponer un cupo fijo de clientes.

- Revisar las esperas en TCP, HTTP saliente, Redis, GranDB, sesiones y archivos. Preservar el orden por conexión y el aislamiento de cada petición y transacción.

- Mantener las protecciones de seguridad y medir CPU, memoria, pausas del GC y recursos liberados tras desconexiones.

## Compatibilidad y tareas asíncronas

**Concurrencia interna automática.** Los proyectos existentes conservarán sus llamadas, resultados y manejo de errores. Cuando una operación espere, otras tareas independientes podrán avanzar.

**Variantes `Async` opcionales.** El programador podrá iniciar operaciones independientes y consultar el resultado de cada tarea con `await`. Las llamadas que dependen de un resultado anterior conservarán su orden.

## WebSockets con clientes lentos

**Desconexión automática configurable.** Si un suscriptor deja de leer y acumula mensajes, Joss debe poder desconectarlo sin retrasar a los demás. Cada proyecto podrá ajustar la política. El diagnóstico debe explicar por qué se cerró la conexión.

**Criterio adaptativo.** Joss ajustará la tolerancia según la memoria disponible, los bytes pendientes por conexión y el tiempo sin avance de las escrituras. Una pausa breve debe permitir la recuperación. La inactividad sin datos pendientes no activa esta política.

**Resultado de la publicación.** `WebSocket::publish` conservará el [contrato actual](https://github.com/joss-language/Joss-Programming-Language/blob/a1d71211/std/websocket/runtime.joss#L326-L346). Con suscriptores contará las escrituras exitosas una vez terminadas. Sin suscriptores guardará el mensaje pendiente y devolverá `1`. `await(WebSocket::publishAsync(...))` dará el mismo resultado. Cada conexión conservará el orden de sus mensajes.

## Protección ante la saturación

**Admisión adaptativa automática.** Joss reducirá temporalmente la entrada de trabajo cuando detecte presión sobre los recursos. Si resulta necesario rechazar una petición HTTP, responderá con `503` cuando sea posible. Al bajar la presión recuperará la capacidad automáticamente.

**Señales y diagnóstico.** Evaluar CPU, memoria disponible, pausas del GC, conexiones, descriptores, tareas pendientes y tiempos de espera de servicios externos. Registrar qué recurso motivó cada ajuste y cuándo se recuperó el servicio.

**Propuesta de aislamiento.** Si una dependencia se satura, limitar primero el trabajo que depende de ella. Comprobar que una ruta independiente conserve su capacidad de respuesta mientras el servidor tenga recursos.

## Evidencia inicial

En Windows AMD64 con v3.6.8.6, una ruta rápida pasó de 41 ms sin carga a 1,38 s con ocho esperas y 3,11 s con dieciséis. Las esperas duraban 1,5 s. El [servidor actual](https://github.com/joss-language/Joss-Programming-Language/blob/a1d71211/std/http/runtime_helpers.joss#L314-L340) vincula el número de consumidores a la CPU. Falta medir dependencias externas lentas.

## Escalabilidad y validación

**Capacidad según los recursos disponibles.** Aumentar la carga por etapas hasta identificar el primer recurso que limita el rendimiento. Distinguir límites del servidor, del sistema operativo o contenedor, de una dependencia y del generador de carga. Investigar cualquier estancamiento de Joss con recursos libres.

**Medición propuesta.** Separar conexiones abiertas, peticiones activas y respuestas correctas por segundo. Medir latencias, errores, rechazos y recuperación tras retirar la carga. Repetir en el mismo equipo con 8 y 16 esperas de 1,5 segundos y con una dependencia lenta.

**Criterio de aceptación para rutas independientes.** Mientras haya recursos disponibles, el percentil 95 (p95) de la latencia de una ruta rápida con otras peticiones en espera no debe superar el doble de su p95 de referencia en el mismo equipo. Si la referencia es de 40 ms, el máximo es de 80 ms. Medir también errores y rechazos para detectar mejoras aparentes por pérdida de solicitudes.

## Plan maestro de integración

**Propuesta para aprobación.** Trabajar en `main` y cerrar las fases en orden. Cada fase depende del cierre anterior. Las dependencias técnicas adicionales se indican en cada apartado. Las rutas señalan dónde revisar y ampliar el código existente. El plan no da ninguna fase por superada.

**Regla de avance.** Registrar por subfase el commit, plataforma y arquitectura, modo de ejecución, escenario, resultado esperado y observado, y enlace al registro. Un fallo, una prueba omitida o un resultado sin confirmar deja abierta la subfase. Corregir la causa, repetir la prueba y ejecutar las regresiones afectadas antes de avanzar. Si aparece una regresión posterior, reabrir la fase responsable.

**Arquitectura común.** Mantener las decisiones de concurrencia en Joss Native dentro de `std`. Reservar el backend para primitivas de CPU, ABI y sistema operativo. Conservar la semántica en JIT y AOT. Desde la primera fase verificar cancelación, propiedad de la memoria, aislamiento, seguridad y cierre de recursos. La fase 7 amplía estas pruebas bajo presión.

**Caso que guía la integración.** Ocho peticiones esperan 1,5 s. Llega una novena a `/ready`. La espera de las ocho debe liberar capacidad para ejecutar la novena. Al completarse cada espera se reanuda únicamente su tarea, con su sesión y transacción originales. Si el cliente se desconecta, se cancela el trabajo asociado y se liberan sus recursos una sola vez.

### 1. Diagnóstico y pruebas reproducibles

**1.1 · Establecer la referencia.** Usar `a1d71211` y registrar CPU disponible, memoria, límites del contenedor, descriptores, sistema, compilación y generador. Medir `/ready` tras el calentamiento y repetir con 1, 8 y 16 esperas de 1,5 s. Separar temporizadores, sockets lentos, consultas y trabajo intensivo de CPU.

**1.2 · Medir las esperas.** Separar tiempo hasta el despacho, tiempo de ejecución, E/S, pausas del GC y espera de dependencias. Registrar tareas listas, suspendidas y activas, memoria, conexiones y errores. Medir el coste de los diagnósticos y excluir secretos y cuerpos de las peticiones.

**1.3 · Verificar.** Propuesta de medición con tres repeticiones y al menos 1.000 respuestas rápidas por condición, misma tasa de solicitudes y equipo. Guardar p50, p95, p99 y errores por repetición. Demostrar que la prueba detecta el bloqueo actual y diferenciarlo de una saturación del generador. Esta fase valida la detección. La corrección HTTP se exige en la fase 4.

**Archivos** · `std/system/cpu.joss`, `std/mem/diagnostics.joss`, `tests/native/http_worker_isolation_test.go`, `tests/native/native_vs_go_benchmark_test.go`.

### 2. Tareas ligeras y planificador

**2.1 · Revisar lo existente.** Usar las mediciones de la fase 1 para distinguir la cantidad de tareas concurrentes de los hilos que ejecutan instrucciones. Auditar creación, suspensión, reanudación, excepciones, temporizadores, canales y cancelación. Medir el coste de la pila de 64 KiB por tarea en la versión de referencia.

**2.2 · Asegurar progreso.** Reutilizar el planificador actual. Evitar que una espera ocupe un hilo disponible para otras tareas. Verificar reparto justo entre tareas listas y puntos seguros para ceder la ejecución en cálculos largos. Evitar trabajo duplicado al coincidir una señal, un plazo vencido y una cancelación.

**2.3 · Verificar.** Ejecutar más tareas que núcleos con temporizadores, canales, `async` anidados y varios consumidores de un mismo resultado. Exigir una sola finalización por tarea, progreso de las tareas cortas, resultados correctos y recuperación tras fallos al crear trabajadores.

**Archivos** · `std/system/scheduler.joss`, `std/system/channel.joss`, `std/mem/scheduler_queue.joss`, `std/mem/scheduler_events.joss`, `std/date/task_timer.joss`, `pkg/backend/native/native_scheduler.go`, `tests/native/scheduler_mn_test.go`, `tests/native/concurrency_and_autodp_test.go`.

### 3. Red y esperas de entrada y salida

**3.1 · Seguir cada operación.** Trazar resolución de nombres, conexión, aceptación, lectura, escritura y TLS hasta la espera del sistema. Comprobar si libera el hilo para otra tarea. Publicar las raíces del GC durante una espera solo demuestra que la memoria queda protegida.

**3.2 · Integrar con la fase 2.** Suspender la tarea hasta que haya datos, espacio de escritura, cancelación o vencimiento. Aislar operaciones que solo dispongan de una interfaz bloqueante. Conservar bytes parciales y evitar que un evento tardío despierte una conexión nueva que reutilizó el descriptor.

**3.3 · Verificar.** Usar pares locales lentos, conexiones rechazadas, cierres parciales y escrituras detenidas. Comprobar que una operación independiente avanza, que no hay sondeo continuo en reposo y que cada descriptor se libera exactamente una vez.

**Archivos** · `std/net/socket_accept.joss`, `std/net/socket_connect.joss`, `std/net/socket_transfer.joss`, `std/net/socket_poll.joss`, `std/sys/readiness.*.joss`, `pkg/backend/native/native_*_socket_cancel.go`, `tests/native/socket_poll_policy_test.go`.

### 4. HTTP y WebSocket

**4.1 · Desacoplar la recepción.** Mantener las conexiones inactivas en espera de actividad. Crear una tarea ligera cuando haya trabajo listo. Evitar que el receptor se detenga al enviar trabajo a un canal lleno o que una petición suspendida reserve un consumidor hasta terminar.

**4.2 · Aislar cada conexión.** Conservar el orden de mensajes y las escrituras por conexión. Evitar E/S bajo el bloqueo global de suscriptores. Permitir progreso independiente entre clientes. Aplicar la desconexión adaptativa, mantener el contrato de `publish` y ejecutar `onClose` una vez. La fase 8 integra la presión global.

**4.3 · Verificar.** Exigir p95 ≤ 2 veces la referencia en las pruebas de espera de la fase 1 con recursos libres, sin perder solicitudes ni ocultar errores. Mezclar HTTP, tramas fragmentadas, clientes inactivos, un suscriptor lento y cierres masivos. Verificar orden, aislamiento, recuperación, CSRF, escape de HTML, rutas estáticas, `TRUST_PROXY` y cuotas explícitas del proyecto.

**Archivos** · `std/http/runtime_helpers.joss`, `std/http/server.joss`, `std/websocket/runtime.joss`, `tests/native/http_dispatch_owner_test.go`, `tests/native/http_concurrent_middleware_test.go`, `tests/native/phase0_security_and_mixed_test.go`.

### 5. GranDB, Redis y servicios externos

**5.1 · Aislar dependencias.** Aplicar las esperas de red de la fase 3 a HTTP saliente, Redis y transportes de GranDB. Medir apertura y reutilización de conexiones. Evaluar la reutilización solo cuando el estado de sesión pueda restablecerse sin mezclar usuarios.

**5.2 · Proteger los datos.** Mantener cada transacción en su conexión hasta confirmar o revertir. Descartar conexiones con estado dudoso. Distinguir los bloqueos propios de SQLite de las esperas del lenguaje. Evitar reintentos automáticos de escrituras cuyo resultado sea incierto.

**5.3 · Verificar.** Probar SQLite en disco, MySQL, PostgreSQL, SQL Server, Redis y HTTP con servicios de prueba controlados. Inyectar demora, desconexión y agotamiento de conexiones. Verificar lecturas sin datos ajenos, reversión, ausencia de escrituras duplicadas y p95 de la ruta independiente. Identificar por separado cada motor sin ejecutar.

**Archivos** · `std/database/db_native.joss`, `std/database/transport.joss`, `std/database/{mysql,postgres,sqlserver}_native.joss`, `std/database/sqlite_ffi.joss`, `std/system/redis_host.joss`, `std/http/client_host.joss`, `tests/native/grandb_and_crypto_native_test.go`.

### 6. Archivos, sesiones y operaciones del sistema

**6.1 · Aislar esperas de disco.** Revisar archivos, flujos, ZIP y tareas programadas. Aplicar el mecanismo de suspensión de la fase 2 o aislar la operación bloqueante. Controlar cancelación, escrituras parciales y limpieza de temporales.

**6.2 · Reducir bloqueos compartidos.** Coordinar las operaciones que modifican el mismo recurso. Permitir que sesiones independientes avancen en paralelo. Cuando `SESSION_FILE` concentre varias sesiones en un archivo, conservar la exclusión necesaria para que una escritura no elimine otra.

**6.3 · Verificar.** Simular disco lento, errores, cierres y actualizaciones simultáneas de una sesión y de sesiones distintas. Comparar memoria, archivos y Redis. Comprobar persistencia, cookies, CSRF, ausencia de datos cruzados y p95 de las rutas independientes.

**Archivos** · `std/system/io_streams.joss`, `std/system/cron_scheduler.joss`, `std/http/runtime_helpers.joss`, `std/http/session_host.joss`, `pkg/backend/native/file_stream*.go`, `tests/native/session_auth_parity_test.go`, `tests/native/file_stream_*test.go`.

### 7. Memoria, punteros y recolección de basura

**7.1 · Revisar la propiedad.** Documentar quién crea, conserva y libera cada tarea, pila, arena de petición, captura, búfer, descriptor y conexión. Proteger las raíces de las tareas suspendidas. Evitar que una tarea conserve referencias a una arena ya reiniciada.

**7.2 · Probar fallos simultáneos.** Forzar recolección durante esperas, errores, cancelaciones y cierres. Comprobar que la liberación repetida sea segura y que ninguna tarea acceda a datos liberados. Informar el origen de recursos retenidos sin exponer datos privados.

**7.3 · Verificar.** Repetir ciclos de carga y reposo. Comparar RSS, objetos vivos, arenas, tareas, hilos y descriptores. Exigir que los recursos activos vuelvan a su referencia y que la memoria reutilizable se estabilice. Investigar crecimiento sostenido antes del cierre.

**Archivos** · `std/mem/`, `pkg/backend/native/native_thread_context.go`, `pkg/backend/native/native_gc_safepoints.go`, `tests/native/memory_leak_guard_test.go`, `tests/native/concurrency_and_autodp_test.go`, `tests/native/differential_test.go`.

### 8. Protección adaptativa y recuperación

**8.1 · Detectar presión real.** Combinar las señales de las fases 1 y 7 con los recursos asignados al proceso y al contenedor. Distinguir un pico breve de presión sostenida. Vigilar bytes pendientes, tiempo sin avance y coste de crear tareas adicionales.

**8.2 · Actuar y recuperarse.** Proteger el trabajo en curso, reducir admisión y aplicar `503` cuando proceda. Diferenciarlo de `429` por una política explícita de la aplicación. Restablecer capacidad gradualmente para evitar cambios continuos de estado. Conservar las protecciones de seguridad y documentar el papel del proxy frente a saturación de red.

**8.3 · Verificar.** Agotar por separado CPU, memoria, descriptores y conexiones de una dependencia en un entorno aislado. Comprobar diagnósticos, respuestas, desconexiones justificadas, recuperación sin reinicio y ausencia de rechazo persistente al retirar la presión.

**Archivos** · `std/system/cpu.joss`, `std/mem/diagnostics.joss`, `std/http/runtime_helpers.joss`, `std/http/ratelimit.joss`, `std/websocket/runtime.joss`, `tests/native/memory_leak_guard_test.go`.

### 9. Variantes Async y compatibilidad

**9.1 · Inventariar las API.** Clasificar las operaciones de red, datos y archivos según puedan ejecutarse independientemente o requieran orden. Definir por función los tipos, resultados, errores, cancelación y duración de capturas. Empezar por `WebSocket::publishAsync`. Evitar duplicar la implementación de cada operación.

**9.2 · Integrar el lenguaje y las herramientas.** Reutilizar `async`, `await` y el tipo de tarea existente. Validar las firmas en el analizador, el catálogo, la representación intermedia y ambos destinos nativos. Mantener las restricciones de `ref`. Regenerar catálogos y actualizar documentación en español, inglés y portugués y su espejo.

**9.3 · Verificar.** Comparar el resultado de la llamada habitual con el resultado esperado mediante `await`, incluidos errores y cancelación. Verificar `check`, `run`, `server`, `program`, `build`, `test`, `eval` y `repl` según corresponda. Comparar salida estándar, errores y código de salida de `run` y del ejecutable compilado en casos deterministas.

**Archivos** · `pkg/core/builtins.go`, `pkg/core/native_signatures.go`, `pkg/typesystem/`, `pkg/analyzer/`, `pkg/ir/`, `pkg/backend/native/`, `std/`, `tests/native/differential_test.go`, `tools/cataloggen`, `tools/docgen`, `docs/`.

### 10. Estrés, estabilidad y validación multiplataforma

**10.1 · Aumentar la carga.** Separar ráfagas simultáneas, carga sostenida, conexiones inactivas y tráfico mixto. Repetir 1.000 HTTP con 1.000 WebSockets abiertos y comparar 2.200 solicitudes simultáneas con tandas de 400. Escalar mientras el entorno lo permita. Documentar el primer recurso limitante y los fallos por categoría.

**10.2 · Probar estabilidad.** Propuesta de 24 horas con ciclos de carga, reposo, dependencias lentas y reconexiones. Comparar la primera y última hora. Verificar también una copia aislada de EMusic y Joss Red con datos de prueba, sin modificar producción.

**10.3 · Verificar plataformas.** Registrar por separado Windows, Linux y macOS en AMD64 y ARM64, en JIT y AOT donde corresponda. Distinguir compilación cruzada, emulación y ejecución en hardware real. Para Android ARM64 registrar la compilación y la prueba en dispositivo por separado. Las combinaciones sin ejecutar quedan pendientes.

**10.4 · Cerrar.** Exigir el criterio p95 antes de saturación, resultados correctos, orden, aislamiento, estabilidad y recuperación. Adjuntar la matriz de evidencias y las limitaciones medidas. Si falla una combinación, registrar la causa, corregir y repetir el escenario. La publicación de una versión requiere una petición posterior.

**Archivos** · `tests/native/`, `tests/architecture/`, `.github/workflows/ci.yml`, `.github/workflows/memory-safety-ci.yml`, `docs/` y `PLAN_MAESTRO.md` para el relevo de implementación.

## Verificación obligatoria en el repositorio

En cada fase ejecutar sus pruebas específicas y las regresiones afectadas. Antes del cierre completo aplicar las reglas de `AGENTS.md` y revisar los cambios preparados y sin preparar. Formatear únicamente los archivos Go modificados. Verificar la documentación con `go run ./tools/docsi18n --check` después de revisar y sincronizar traducciones.

```bash
go run ./tools/cataloggen --check
go run ./tools/docgen --check
go vet ./...
go test ./...
go test -race ./pkg/parser ./pkg/typesystem ./pkg/analyzer ./pkg/core
go build ./...
go test ./pkg/core -run TestDocumentation -v
go run ./tools/docsi18n --check
go test ./pkg/backend/native ./std ./tests/architecture ./tests/native
```

Cuando terminen los procesos de Go, ejecutar `npm ci` y `npm run compile` en `vscode-joss`. Incluir las suites de seguridad, memoria, MVC en vivo, concurrencia y Auto-DP, GranDB, criptografía y rendimiento nativo frente a Go. El detector de carreras de Go cubre el código Go. Las tareas nativas requieren sus propias pruebas de intercalado y ciclo de vida.
