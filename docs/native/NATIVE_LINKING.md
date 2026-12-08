# Enlazado selectivo de Joss Native

El compilador calcula la alcanzabilidad desde `PreparedProgram` y baja las funciones y servicios necesarios a IR. El backend emite código máquina y registra los imports de plataforma que usa el programa.

Los servicios escritos en Joss se incorporan como funciones nativas. Los archivos estáticos que se empaquetan se resuelven mediante `__joss_get_embedded_asset`, generado en `pkg/ir/lower_views.go` y llamado desde `std/http/server.joss`.

El empaquetador antiguo de AST y VFS cifrado se retiró. Los formatos de bytecode que usan los plugins `.jp` siguen formando parte de la compatibilidad de plugins.

## Dependencias del CLI y del código generado

El CLI de arranque se construye con `CGO_ENABLED=0`. El cargador de drivers C ABI v1 del runtime de referencia se habilita explícitamente con el tag Go `joss_legacy_cabi`. En Linux el CLI predeterminado usa enlazado estático. El JIT de Unix todavía usa puentes `.s` en `pkg/jit` para llamar al código generado y gestionar la caché de instrucciones en ARM64.

| Ruta ejecutada | Dependencia del código generado |
| --- | --- |
| Memoria cruda interna | Primitivas del backend. La prueba de memoria comprueba que el ELF de ambos destinos Linux carece de bibliotecas dinámicas y de intérprete ELF. |
| Borrado de archivos mediante `unlink` | Llamadas al kernel en Unix y API de archivos en Windows. |
| Streams | Primitivas de archivos del kernel en Unix y API de archivos en Windows. Las escrituras no se acumulan en buffers del runtime. |
| Procesos de `std/sys` | Creación y espera mediante llamadas al kernel en Unix y API de procesos en Windows. Un comando todavía puede ejecutar un shell y los programas que solicite la aplicación. |
| GranDB con SQLite | Biblioteca SQLite del destino. |
| HTTPS y WebSocket seguro | OpenSSL cargado en ejecución por el adaptador TLS de cada backend. |
| Firma RSA en Windows | `ucrtbase.dll`, `crypt32.dll` y `advapi32.dll`. |
| Arranque macOS y Windows | El emisor Mach-O declara `libSystem`. El emisor PE usa imports de Windows. |

La inspección del binario permite detectar imports declarados. Las cargas diferidas de TLS y los procesos externos requieren ejecutar la ruta correspondiente para comprobar qué ocurre durante la ejecución.

El cliente HTTP nativo emite un solo encabezado `Host`. Si `Http::request` recibe uno explícito, conserva su valor y usa la URL para abrir la conexión. Esto mantiene la autoridad esperada por servicios que validan solicitudes firmadas, como OCI.

El CLI ejecuta las migraciones nativas con la configuración efectiva de la conexión. Verifica las tablas creadas por `up()`. En SQLite, `Schema::table` agrega claves foráneas reconstruyendo la tabla en una sola transacción, conserva los datos, índices, triggers y la secuencia de autoincremento, y valida las claves antes de confirmar. Si la validación falla, deshace la reconstrucción y la migración queda pendiente. La operación conserva el ajuste previo de `PRAGMA foreign_keys`. El driver solicita una conexión serializada con `SQLITE_OPEN_FULLMUTEX` para proteger el cambio de pragmas y la reconstrucción en todas las plataformas. [Procedimiento de ALTER TABLE en SQLite](https://www.sqlite.org/lang_altertable.html#making_other_kinds_of_table_schema_changes) [Opciones de apertura de SQLite](https://www.sqlite.org/c3ref/open.html)

Durante el arranque, el CLI comprueba las tablas internas y los roles iniciales antes de ejecutar el bootstrap. Un esquema completo reutiliza las tablas existentes y pasa directamente a comprobar las migraciones de la aplicación. El bootstrap del esquema interno usa los módulos estándar de Joss. Los plugins del proyecto se cargan al analizar su código, incluidas las migraciones pendientes.

En el primer arranque con recarga activa, el proceso que compila la aplicación escribe los fragmentos de vista que usará el servidor. El supervisor calcula las huellas de las vistas para distinguir cambios de HTML estático de cambios que requieren recompilar.

`joss server start` escucha en `127.0.0.1` con y sin recarga. Para pruebas desde otro equipo, pasa `--host 0.0.0.0` o una IPv4 concreta. El supervisor usa eventos del sistema de archivos y vuelve a enumerar los directorios cuando pierde eventos. En producción Windows, configura `HOST=127.0.0.1` y usa un proxy o servicio de entrada con una ruta de instalación estable. Windows puede pedir autorización para una escucha accesible desde la red. [Reglas de entrada de Windows](https://learn.microsoft.com/en-us/windows/security/operating-system-security/network-security/windows-firewall/configure-with-command-line)

Los mapas nativos x86-64 reservan los grupos de buckets al insertar en ellos. Las arenas del servidor solicitan páginas según el tamaño de la asignación y conservan como máximo una página reutilizable al terminar la petición. `Memory::gcStats()` incluye `bytes_allocated` y `bytes_reclaimed`, acumulados del heap gestionado. El objetivo de la próxima recolección se ajusta según el espacio que recuperó la anterior. Si se han iniciado hilos mediante `async`, el recolector de una sola pila se suspende hasta que el runtime pueda publicar las raíces de todos los hilos.
