# Arquitectura del lenguaje Joss

[Índice](README.md) · Antes: [estado](ESTADO_IMPLEMENTACION.md) · Después: [contribuir](CONTRIBUIR.md)

## Pipeline real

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
(AMD64 / ARM64)        (`std/http` + extern OS)  (AMD64 / ARM64)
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
    V --> NB["Native Backend (`pkg/backend/native`)"]
    NB --> EXE["PE / ELF / Mach-O"]
```

Todos los comandos de ejecución y compilación del usuario (`joss run`, `joss server start`, `joss program start`, `joss build`, `joss test`, `joss eval`, `joss repl` y `joss emit-ir`) operan **100% sobre Joss Native (`BackendNative` x86_64 y AArch64)** con **cero Rust y cero runtime C11 en el núcleo** (protegido por `TestArchitecture_ZeroRustAndZeroCInCore` y `TestArchitecture_ZeroGoRuntimeEngineOrLegacyRunner`).

La biblioteca estándar en **Joss (`std/*.joss`)** comparte lógica entre destinos y usa enlaces `extern` y adaptadores nativos para acceder al sistema operativo.

Los planes de `std/compiler/native/constants.joss` describen la carga de constantes en AMD64 y ARM64. `addresses.joss` define las direcciones absolutas y relativas a página en ARM64. El adaptador de arranque en Go todavía resuelve símbolos e importaciones para JIT y AOT.

En las llamadas internas, `std/compiler/native/frames.joss` fija el orden de los argumentos y reserva los registros de entrada y entorno de las funciones con capturas. El adaptador de Go valida el plan, coloca primero los argumentos de pila y después carga los registros. Ambas CPU comparten la asignación de parámetros a posiciones locales. Las llamadas externas conservan la ABI de cada plataforma.

En AMD64 y ARM64, `std/compiler/native/call_targets.joss` define las redirecciones de llamadas directas, integradas y del runtime. El adaptador comprueba si el programa incluye la función requerida. Si falta `__joss_dev_view_chunk`, el enlace falla explícitamente.

Las reglas de `std/compiler/native/call_targets.joss` seleccionan las conversiones de `intval`, `floatval` y `doubleval`. Las secuencias numéricas se definen en `arithmetic.joss`. Tras optimizar el IR, `values.joss` determina qué conversiones conservan la representación y qué etiqueta necesita cada valor. `std/mem/box.joss` reserva dos palabras administradas para la cabecera y el dato. El decimal conserva el puntero a sus partes con la etiqueta 10. `std/mem/value_words.joss` recupera el dato sin alterar las vistas de bytes.

El verificador rechaza receptores constantes de un `struct`, incluso a través de copias SSA o conversiones de palabra. Cuando el receptor no procede directamente de una reserva, `GuardStructAccesses` comprueba antes de cada lectura o escritura la dirección mínima, la alineación y que la estructura completa quepa en el intervalo de direcciones administradas. La propiedad y la duración del almacenamiento requieren comprobaciones independientes.

El optimizador solo elimina una comparación de límites si todas las rutas de entrada demuestran que el índice es válido y la longitud sigue vigente. Una escritura o llamada que pueda modificar la colección invalida la prueba, incluso mediante un alias. Si varias consultas miden el mismo valor de formas distintas, el compilador conserva las comparaciones. Por ejemplo, la longitud en bytes de un texto ordinario no demuestra que exista una cabecera binaria.

`std/mem/word_format.joss` convierte los valores a texto y escribe en la salida estándar o de errores. Ambos destinos usan los descriptores 1 y 2 respectivamente. Una escritura parcial continúa desde el primer byte pendiente. Si el sistema devuelve un error o deja de avanzar, Joss lanza `ConsoleWriteError`.

`std/mem/managed_object.joss` inicializa los objetos con el tamaño del descriptor verificado. Los campos dinámicos se buscan por nombre en una lista de nodos administrados. El mismo código deriva las operaciones de mapas a `managed_map.joss`. Una lectura de cadena sin valor devuelve la cadena vacía en ambas arquitecturas. El verificador sigue las referencias a buffers en variables locales cuando su dirección no escapa y todas las rutas coinciden en el valor almacenado.

En AMD64 y ARM64 las clases reservan dos palabras para el nombre de clase y la lista de campos dinámicos. El primer campo fijo comienza en el byte 16. Las estructuras y los entornos de closures conservan el primer campo en el byte 8. El verificador rechaza el uso comprobado de un buffer liberado. Dentro de un bloque `try` con manejador, los métodos comprobados de JossBuffer conservan la excepción capturable `JOSS-MEM-007`.

Cuando el receptor es `mixed`, el compilador aporta los desplazamientos verificados para el nombre solicitado. Joss selecciona el correspondiente al tipo real. La lectura y la escritura comparten el almacenamiento del acceso tipado. Un campo ausente en una estructura produce un error antes de acceder a los datos.

El descriptor también identifica campos enteros, flotantes y booleanos para conservar su representación al cruzar el límite de `mixed`. Una escritura escalar incompatible falla antes de modificar el campo. `std/system/exception.joss` implementa el mensaje y código de `Exception`, incluidos los valores por defecto, con métodos Joss ordinarios. El desenrollado de la pila aún depende del backend.

`std/mem/managed_string.joss` calcula longitudes en bytes, compara y concatena cadenas nativas. Una vista binaria conserva su longitud, incluidos los ceros internos. La copia usa palabras completas cuando ambas direcciones están alineadas y procesa los demás bytes individualmente. El propietario de la cadena resultante reserva espacio para el terminador.

Las dos CPU usan `std/mem/managed_string.joss` para construir una cadena de un octeto y consultar la longitud binaria. La consulta devuelve −1 para texto terminado en NUL. `std/mem/managed_leaf.joss` distingue el almacenamiento de la petición del gestionado por el recolector. Solo el segundo lleva una marca para evitar que se examinen bytes durante la recepción, la lectura de archivos y la carga del entorno. La cabecera de un archivo binario conserva su referencia al contenido y el recolector sigue examinándola. La capa TLS de `std/net/socket_object.joss` especifica la operación de conexión, lectura o escritura antes de entrar al adaptador de plataforma. En macOS, cada intento de envío TCP cancelable activa temporalmente `O_NONBLOCK` y restaura el estado anterior antes de esperar. Así, cuando se llena el búfer de envío, el bucle común puede atender la cancelación.

Las llamadas internas directas e indirectas comparten el plan de argumentos de `std/compiler/native/frames.joss`. El adaptador carga los valores y consume los pasos para registros vacíos y argumentos en pila. El verificador sigue el origen de los punteros a través de variables locales cuya dirección no escapa cuando todos los caminos de entrada coinciden.

El módulo `std/mem/managed_closure.joss` crea la representación de una función con capturas y recupera su entrada y su entorno. Las funciones sin capturas pueden tener una dirección de código sin alinear. El adaptador reserva una palabra temporal por llamada para recibir el entorno y la libera antes de colocar los argumentos.

Las llamadas indirectas y los trabajadores de `Future` usan el mismo plan de invocación de Joss. En ARM64, el ajuste de pila de llamadas grandes usa un registro temporal distinto de los que conservan la entrada y el entorno. En Windows se comprueba cada página antes de mover el puntero de pila.

Una función con capturas conserva sus variables en una estructura interna por instancia. El compilador ordena los nombres una vez y verifica los desplazamientos de los campos. Cada llamada lee directamente los valores y las asignaciones actualizan el entorno de esa instancia. Una variable de tipo `mixed` conserva su etiqueta dinámica.

El compilador distingue los parámetros y las declaraciones locales de las referencias al entorno exterior. Una declaración local entra en vigor después de evaluar su inicializador. Reutilizar el nombre de una variable de otra rama no obliga a capturarla.

En ambas arquitecturas, `references.joss` selecciona saltos y llamadas y `comparisons.joss` convierte los indicadores de comparación en resultados booleanos o enteros. Con dos valores `float` ordenables, `<=>` devuelve -1, 0 o 1 según el primero sea menor, igual o mayor que el segundo.

En ambas CPU, `arithmetic.joss` define las operaciones enteras, de bits y de punto flotante. La IR convierte la condición a booleano antes de aplicar `!`. Al plegar desplazamientos se usan los seis bits bajos del contador, igual que en ejecución. Si el inmediato no cabe, el adaptador usa el plan de registros. Una operación sin plan produce un error.

- `std/sys/os.joss`, `std/mem/arena.joss`, `std/mem/gc.joss`: asignador Arena per-request, Mini-GC y primitivas del sistema operativo.
- `std/net/socket_native.joss`, `std/http/server.joss`, `std/http/runtime_helpers.joss`, `std/http/client_host.joss` · Servidor HTTP/TCP, sesiones, límites de peticiones y cliente HTTP.
- `std/websocket/runtime.joss` · Cada conexión WebSocket usa su propio `JossTCPBufferedReader`. Conserva los bytes de la trama siguiente y reúne cabeceras o mensajes divididos entre lecturas TCP.
- `std/auth/crypto_host.joss`: SHA-256, PBKDF2, HMAC, MD5, JWT y TOTP en Joss puro, con CSPRNG directo del SO (`BCryptGenRandom` / `getrandom`).
- `std/database/db_native.joss`, `std/database/sqlite_ffi.joss`, `std/database/blueprint.joss`, `std/database/model_native.joss`, `std/database/grandb.joss`: despacho de conexiones, adaptador FFI de SQLite, Schema DDL y Model ORM.
- La cola de tareas y la decisión de despertar o iniciar un trabajador se definen en `std/mem/scheduler_queue.joss` y `std/system/scheduler.joss`. El compilador enlaza las mismas funciones cuando recibe IR directamente.
- Antes de cancelar, `std/mem/future_cancel.joss` busca el valor entre las asignaciones administradas y comprueba la marca de Future. En `std/mem/future_wait.joss`, cada tarea que espera conserva su registro hasta retirarlo de la lista. La finalización avisa a todas las tareas que siguen esperando. Al terminar, la tarea guarda el resultado o la excepción en el `Future` y suelta la referencia a la función y sus capturas. Las llamadas posteriores a `await` conservan el mismo resultado o vuelven a lanzar la excepción original. Cada llamada a `await` lee el estado después de la espera y copia el valor a su propia pila sin modificar el `Future`. El estado permite distinguir un cero devuelto de un cero lanzado como excepción. El planificador administra los hilos del grupo. Tanto `await` como el recolector pueden acceder al `Future` sin esperar a que termine el hilo que ejecutó la tarea.
- `std/mem/future_start.joss` reserva la tarea y revierte la reserva si falla el arranque. `std/mem/scheduler_submit.joss` coordina la publicación con la capacidad que calcula `std/system/worker_capacity.joss`. `await` recibe un valor `mixed` y comprueba que sea un `Future` administrado antes de leerlo. Si no lo es, devuelve `null`.
- Los módulos `file_open` y `process_events` de `std/sys` gestionan la apertura de archivos y la espera de procesos. En `std/net`, los módulos `socket_events` coordinan la espera y la cancelación. `std/http/route_dispatch.joss` elige la primera ruta compatible en orden de registro, incluidas las solicitudes de actualización a WebSocket.
- Sockets, archivos y procesos comparten el registro de eventos de cancelación en `std/mem/future_io.joss`. Los adaptadores del sistema conservan el bloqueo mientras se publica o retira el evento. Liberan el recurso después de retirarlo. Cuando el adaptador asíncrono de archivos está inactivo, las consultas de disponibilidad lo indican y las operaciones directas lanzan un error.
- En Linux y macOS, `std/net/socket_poll.joss` reintenta las esperas interrumpidas y da prioridad a la cancelación si el socket también está listo. El adaptador conserva los dos descriptores hasta que termina la espera.
- En Linux y macOS, las operaciones cancelables de lectura, envío, aceptación, conexión y TLS comparten los módulos `std/net/socket_*.joss`. Si una conexión no bloqueante queda pendiente, se espera al socket y se comprueban tanto el valor como la longitud de `SO_ERROR`. La aceptación, la conexión y TLS restauran los indicadores originales del descriptor antes de devolver el resultado.
- Windows, Linux y macOS comparten los reintentos de lectura y escritura TLS en `std/net/socket_tls.joss`. En Windows, el primer evento indica actividad de red y se restablece automáticamente. El segundo señala la cancelación. Si falla el registro o la espera, la operación devuelve un error.
- La salida nativa de `float` y su conversión con `strval` usan `std/math/float_format.joss`, también para valores `mixed`. Se trunca la fracción después de multiplicarla por 10 000 y se muestran cuatro cifras. A partir de una magnitud de 2⁶³ se reconstruye el entero representado en grupos de nueve cifras para evitar desbordar `int`.
- En esperas POSIX, `std/date/timer.joss` reanuda únicamente el tiempo pendiente de `sleep` y `usleep` tras una interrupción (`EINTR`). Los demás errores del sistema y los tiempos pendientes mayores que la solicitud producen un error explícito.
- En tareas asíncronas, `std/date/task_timer.joss` registra y libera el evento de espera de `sleep` y `usleep`, incluso si se cancela la tarea o falla el arranque del temporizador. `std/date/timer_queue.joss` mantiene los plazos en orden y conserva el orden de inserción en los empates. El hilo nativo solo necesita consultar la cabeza de la cola.
- `std/date/datetime.joss`, `std/json/decoder.joss`, `std/system/io_streams.joss`, `std/system/cron_host.joss`, `std/system/cron_scheduler.joss`: fechas, JSON, streams de archivos y tareas Cron en Joss puro.
- **Bibliotecas del sistema y de la aplicación** mediante `extern`, con llamadas generadas directamente por el backend nativo. Consulta el [ejemplo con una biblioteca C](CLI.md#extern).

La inicialización del esquema y el registro de migraciones de SQLite, MySQL, PostgreSQL y SQL Server en `joss server start` y `joss migrate` se ejecutan en Joss. El CLI localiza, analiza y compila los archivos de migración. SQLite aún delega el motor de almacenamiento a `sqlite3` y registra la cancelación con una primitiva del planificador. PostgreSQL usa SCRAM-SHA-256 y el protocolo extendido para consultas con un máximo de 65535 parámetros. Los ajustes de sesión que reporta el servidor se conservan durante la conexión, incluso después de terminar una petición HTTP. El controlador distingue los escapes de los literales SQL según `standard_conforming_strings` y mantiene los valores de los parámetros en el mensaje Bind. El controlador admite conexiones sin TLS cuando `DB_SSLMODE=disable` y usa ese modo por defecto en loopback. La ruta `DB_SSLMODE=verify-full` usa SSLRequest y valida el certificado antes del intercambio SCRAM. SASLprep sigue pendiente. PostgreSQL devuelve sus enteros como `int`, los valores `NUMERIC` finitos como `decimal` y los resultados `REAL` y `DOUBLE PRECISION` finitos como `float`. Conserva los nombres de valores no finitos como texto y los valores SQL nulos como `null`. Los parámetros binarios se transmiten como `BYTEA`. Los resultados `BYTEA` devuelven `JossBytes` tanto con `bytea_output=hex` como con `bytea_output=escape`.

El controlador MySQL de GranDB envía consultas con parámetros mediante `COM_STMT_PREPARE`, `COM_STMT_EXECUTE` y `COM_STMT_CLOSE`. Joss codifica los valores y decodifica los resultados binarios. La conexión queda reservada durante todo el intercambio. El controlador verifica la secuencia de paquetes de cada operación preparada, incluido el reinicio del contador después de 255. Los errores SQL informan el código del servidor y el SQLSTATE cuando está disponible. Si se interrumpe el intercambio, se cierra la conexión para evitar reutilizar un protocolo desincronizado o repetir una escritura. Las consultas sin parámetros siguen usando `COM_QUERY`. Las consultas preparadas preservan los bytes NUL en valores binarios y distinguen un `BLOB` vacío de `NULL`. La autenticación rápida con `caching_sha2_password` funciona para cuentas con una entrada de caché en MySQL. La autenticación completa sobre TCP sin TLS usa RSA-OAEP en Joss con el módulo público RSA-2048 configurado mediante `DB_MYSQL_RSA_MODULUS_FILE`. Si falta o no es válido, el controlador rechaza la conexión. Con `DB_SSLMODE=verify-full`, SSLRequest inicia TLS antes de enviar la respuesta de autenticación. En esa ruta, el servidor puede solicitar la contraseña completa dentro del canal autenticado.

Para SQL Server, GranDB usa TDS 7.4 sobre el socket de Joss. Las consultas con parámetros usan el RPC `sp_executesql`, con valores serializados por separado. Esta ruta admite conexiones al laboratorio en `127.0.0.1` con `DB_ENCRYPT=disable`. El arranque del esquema conserva los IDs de los roles del framework. El controlador lee `NVARCHAR(MAX)` y la parte ASCII de `VARCHAR(MAX)` sin el truncamiento predeterminado de 4 KiB del servidor. El RPC usa `NVARCHAR(MAX)` para parámetros Unicode de más de 4000 unidades UTF-16. Los parámetros binarios usan `VARBINARY(MAX)`. Los resultados `BINARY` y `VARBINARY` devuelven `JossBytes` y distinguen los valores vacíos de `NULL`. El controlador devuelve `DATE` y `DATETIME2` como texto ISO y conserva los dígitos de la escala declarada. Las respuestas TDS y los mensajes RPC tienen un límite de 16 MiB. Con `DB_ENCRYPT=verify-full`, PRELOGIN negocia el cifrado de toda la sesión TDS 7.4 y el cliente completa TLS 1.2 antes de LOGIN7. `DB_ENCRYPT=strict` inicia TLS 1.3 antes de PRELOGIN para TDS 8.0. La paridad de todos los tipos SQL sigue pendiente. `Schema` y `Blueprint` construyen en Joss la creación, alteración y eliminación de tablas, las claves foráneas, el renombrado y las consultas de catálogo de SQL Server.

El lector de imágenes SQLite en Joss valida la cabecera, recorre el árbol B de tablas con `rowid` y decodifica sus registros, incluidas las páginas de desbordamiento. Opera sobre una imagen inmutable con texto UTF-8. La ruta general de GranDB para SQLite sigue usando `sqlite3` para SQL, transacciones y escritura.

Para abrir una copia SQLite estable, `new JossSQLiteSnapshot(path, maxBytes)` valida el tamaño del archivo y lee bajo demanda las páginas del árbol B o de desbordamiento. `scanTable(name)` resuelve la página raíz en `sqlite_schema` y devuelve filas con `rowid` y campos en su orden de almacenamiento. Cierra los escritores antes de abrir la copia. El lector comprueba el tamaño declarado y rechaza el journal de reversión. Para una copia estable en modo WAL, pasa el archivo WAL correspondiente como tercer argumento. Joss valida sus sumas de comprobación, aplica los cambios hasta el último commit válido y deja fuera las transacciones sin confirmar. `findRowid(name, rowid)` busca una fila por su identificador firmado, recorre solo la rama correspondiente del árbol B y devuelve `null` si el identificador no existe. `schema(name)` lee los nombres y tipos declarados de las columnas de una tabla con `rowid` y reconoce su alias `INTEGER PRIMARY KEY`. `readRows(name)` devuelve filas indexadas por nombre de columna y reconstruye ese alias a partir de `rowid`. En registros anteriores a una adición de columnas, reconstruye los campos finales ausentes a partir de valores predeterminados de texto, binarios, booleanos, números decimales o nulos. Distingue los valores nulos almacenados de los campos ausentes. La lectura por nombre rechaza las columnas generadas virtuales y las conversiones de predeterminados reales a texto. `JossSQLitePager` permite leer una página por número de una copia inmutable en modo rollback. Cada lectura abre el archivo, comprueba el rango y cierra el stream antes de devolver los bytes. Con un WAL explícito, `JossSQLiteSnapshot` reconstruye la imagen en memoria y usa el mismo recorrido de páginas.

En MySQL, PostgreSQL y SQL Server, `make:crud` consulta el catálogo de columnas mediante GranDB y conserva el orden declarado. El CLI ejecuta la consulta en un binario nativo temporal. La generación de archivos sigue en el CLI de arranque. SQLite consulta su catálogo desde el mismo flujo. El catálogo en Joss conserva el orden de las claves primarias compuestas, identifica columnas de identidad y generadas, y consulta las relaciones entre tablas del mismo esquema. PostgreSQL usa la configuración TLS de GranDB.

`where()` y `orWhere()` conservan los paréntesis y el orden de los parámetros al agrupar filtros. `insertGetId()` devuelve la clave entera de la fila insertada. `insertReturningKey()` recupera claves del motor. Para generar una clave en MySQL, la columna debe usar `AUTO_INCREMENT`. `joss change db prefix` consulta y renombra las tablas mediante GranDB.

Los agregados de GranDB validan el identificador de columna y usan un alias común. `inRandomOrder()` selecciona la función de cada motor. `simplePaginate()` conserva el desplazamiento al leer una fila extra. La biblioteca estándar incorpora HKDF-SHA256 y el formato de etiqueta de TLS 1.3 para derivar claves. El cliente TLS 1.3 en Joss ofrece X25519 y P-256 y cifra y autentica registros con ChaCha20-Poly1305. Verifica la cadena RSA/SHA-256 contra un certificado de CA configurado, la vigencia y la identidad DNS o IPv4 mediante SAN antes de enviar credenciales. El perfil admite RSA-2048 con exponente 65537 y un máximo de ocho certificados por cadena.

Para reconstruir una copia en modo rollback con su journal correspondiente, `JossSQLiteRollbackJournal::apply(base, journal, maxBytes)` valida las cabeceras y las sumas de comprobación de cada segmento sincronizado. Devuelve la imagen anterior a la transacción con su tamaño original. Ambos archivos deben ser copias estables obtenidas en el mismo punto de la transacción. Se requiere una base existente y un journal de una sola base. La recuperación durante la apertura de una base activa requiere el paginador de escritura y sus bloqueos.

La biblioteca estándar selecciona los archivos de `std/sys` terminados en `.os.joss` o `.os-arch.joss` antes del análisis semántico. JIT selecciona el destino del proceso y AOT el de `--target`. Los adaptadores de archivos están escritos en Joss. En Windows llaman al sistema mediante `extern` y en Linux y macOS usan `__joss_syscall`. `JossOS::resizeRaw` cambia el tamaño de un archivo abierto sin mover el cursor. `JossOS::openLockableRaw` abre un archivo existente para usar `JossOS::lockRangeRaw` y `JossOS::unlockRangeRaw`. La adquisición devuelve 0 si obtiene el bloqueo, 1 si el rango está ocupado y −1 ante un error. En Unix se requieren bloqueos asociados al descriptor abierto. El llamador conserva el descriptor mientras usa el rango y lo cierra al terminar.

`JossSQLiteRollbackJournal::recoverCopy(path, maxBytes)` restaura en su sitio una copia estable y su journal correspondiente. Toma un bloqueo exclusivo, restaura únicamente las páginas registradas, recupera el tamaño original y sincroniza la base antes de vaciar el journal. El llamador debe usar una copia y un journal del mismo punto de la transacción. La ruta SQL habitual conserva la recuperación de SQLite hasta que se integre el paginador transaccional en Joss.

`JossSQLiteRollbackJournal::encodeFull(original, maxBytes)` codifica todas las páginas de una imagen en modo rollback y comprueba el límite del journal antes de asignarlo. El llamador debe publicar y sincronizar el journal antes de modificar la base.

`JossSQLiteRollbackJournal::commitImage(path, expected, replacement, maxBytes)` reemplaza una imagen SQLite válida dentro del mismo archivo en un directorio de la aplicación. Requiere modo rollback sin archivos auxiliares y rechaza los cambios concurrentes si el archivo difiere de `expected`. Mantiene el bloqueo exclusivo desde esa comprobación hasta que sincroniza la base y retira el journal. La operación trabaja con imágenes completas. La ejecución SQL normal todavía usa `sqlite3`.

El escritor de imágenes SQLite genera en Joss una base nueva con una tabla con `INTEGER PRIMARY KEY` y valores escalares. Distribuye las filas entre hojas, agrega niveles interiores según el tamaño de la tabla y encadena páginas de desbordamiento para registros grandes. La prueba de interoperabilidad compara los bytes producidos en JIT y AOT y abre la imagen con SQLite para ejecutar `PRAGMA integrity_check`. Quedan pendientes el paginador de escritura, la generación del journal y la integración con el flujo SQL de GranDB.

Para guardar una imagen nueva, `JossSQLiteImageWriter::saveNew` escribe en un temporal exclusivo del mismo directorio, sincroniza los bytes y publica el archivo completo sin reemplazar un destino existente. Debe usarse en un directorio controlado por la aplicación. Si falla la sincronización del directorio después de publicar, informa el error y el archivo puede estar visible.

`JossSQLiteImageWriter::buildDatabase` crea una imagen con varias tablas de rowid, cada una con su propia página raíz. Si `sqlite_schema` supera el espacio de la cabecera, usa el mismo constructor de árboles B multipágina. La primera columna de cada tabla debe ser `INTEGER PRIMARY KEY`.

La ruta nativa centraliza lowering y verificación en `ir.LowerAndVerify`.
`joss run`, `joss build` y `joss emit-ir` usan esa misma entrada y sus errores de lowering/verificación conservan la etapa. En
AMD64, JIT y AOT comparten ahora la emisión de instrucciones y solo separan la
publicación en memoria o en el contenedor ejecutable. ARM64 Unix también tiene
el destino JIT en memoria, con relocaciones a la dirección asignada y páginas
de código RX separadas de los datos RW; su prueba de ejecución se activa en un
host ARM64. En Windows ARM64 el ejecutable PE usa direcciones relativas a la
página y admite aleatorización de la base de carga. El JIT resuelve las
importaciones Win32 en la tabla de cada imagen antes de publicar el código
con permisos de lectura y ejecución. La calificación `emit-only` se mantiene
hasta verificar el conjunto de servicios en el destino. Las primitivas
POSIX sin adapter Windows, como `__joss_syscall`, fallan antes de emitir el PE;
así nunca se incorporan syscalls Unix en un binario Windows.
El ABI de sockets de servidor cubre Windows AMD64/ARM64, Linux/Android AMD64,
macOS AMD64 y Linux, Android y macOS ARM64. En macOS AMD64/ARM64 se emiten los
syscalls BSD/Darwin, el layout `sockaddr_in` nativo y CSPRNG mediante
`arc4random_buf`. En Windows ARM64, `listen`, `accept`, `recv`,
`send`, `close`, resolución de nombres y `connect` se emiten con Winsock. Para
conexiones salientes seguras (`https://`), `Socket::tls` carga dinámicamente en
tiempo de ejecución el proveedor TLS disponible (`LoadLibraryA`/`GetProcAddress`
en Windows, `dlopen`/`dlsym` en Linux, Android y macOS) con verificación de
certificados y SNI, fallando de forma explícita si no existe adaptador TLS sin
romper el arranque de binarios HTTP planos.
`joss server` mantiene el backend HTTP Go durante los reinicios supervisados.
`--native` fuerza el servidor Joss y termina con diagnóstico si JIT no soporta
una capacidad requerida.

El lowering poda funciones IR inalcanzables en proyectos de consola y web. Los
puntos de entrada son `main` y, cuando existe, `__joss_http_dispatch`; los
helpers de vistas y assets se conservan solo si son alcanzables desde ellos.
Así, una operación pura como `GranDB::toSql` no arrastra consultas DB de otros
métodos. `json_decode` y `JSON::parse/decode` usan el parser canónico de
`std/json/decoder.joss` y se bajan a llamadas Joss compartidas por intérprete,
JIT y AOT cuando el argumento tiene tipo estático `string`. Los emisores AMD64
y ARM64 compilan el parser; los mapas homogéneos de strings tienen helpers
tipados. Los mapas dinámicos heterogéneos aún pierden la etiqueta de tipo en el
IR/backend nativo, por lo que los argumentos `mixed` y leer un string de un
objeto JSON en AOT/JIT no tienen paridad completa y siguen pendientes.
La política de igualdad estricta vive en `std/mem/value_semantics.joss`:
`===` y `!==` comparan tipo y valor sin coerción, incluidas colecciones
recursivas. Los runtimes nativos sólo exponen la primitiva de representación
`__joss_value_kind`; no duplican la política semántica.
Los emisores tampoco fabrican adaptadores vacíos para métodos faltantes de
`Router`, `Schema`, `Plugin`, `GranDB` o `HttpServer`: cada llamada debe tener
una implementación Joss o una primitiva nativa real, o la compilación falla con
`JOSS-NATIVE-001`.

El lowering común enlaza llamadas a servicios y built-ins con sus funciones
Joss `__joss_host_<Clase>_<metodo>` y `__joss_builtin_<nombre>` cuando sus
firmas son compatibles. Puede completar argumentos opcionales, empaquetar
escalares para parámetros `mixed` y adaptar un array tipado a `array`
conservando su representación. El receptor de instancia se pasa como primer
argumento. La fachada `Request` consulta directamente el contexto de la
petición. Los emisores JIT y AOT consumen la misma llamada IR.

Los arrays gestionados por `std/mem/managed_array.joss` usan cuatro palabras de 64 bits para la etiqueta, longitud, capacidad y dirección de los elementos, en ese orden. La cabecera y los elementos pertenecen al mismo ámbito de memoria gestionada. `std/mem/value_words.joss` reconoce el array por su etiqueta y comprueba su longitud completa al convertirlo a booleano. Esta disposición es interna. El código nativo que acceda directamente a la cabecera anterior debe actualizarse y recompilarse.

`semanticanalyzer.LoadProject` conserva cada archivo como una `analyzer.SourceUnit` (incluyendo `main.joss`, `routes.joss`, `api.joss` y todos los archivos `.joss` bajo `app/`); no concatena ASTs perdiendo el origen. Primero registra declaraciones globales de funciones, clases, interfaces y enums, después valida contratos nominales y finalmente analiza cada método con un scope léxico independiente. Las clases nativas provienen de `Runtime.RegisterNativeClasses`; los plugins aportan sus índices de símbolos JP v2.

## Responsabilidades

| Paquete | Responsabilidad |
|---|---|
| `pkg/parser` | Tokens, lexer, precedencias, parser y nodos AST. |
| `pkg/typesystem` | Nombres canónicos, inferencia, coerción explícita, métodos primitivos y compatibilidad de asignación. |
| `pkg/analyzer` | Unidades fuente, scopes, símbolos, inferencia de expresiones, firmas, flujo alcanzable y generación de `PreparedProgram`. Nunca importa `pkg/core`. |
| `pkg/diagnostics` | Modelo común: código, severidad, mensaje, archivo, rango, explicación y sugerencia. |
| `pkg/core` | Adaptación de catálogos reales al analizador, intérprete (`ExecutePrepared`) y primitivas integradas. |
| `pkg/runtime/errors` | Error runtime estructurado y frames de stack Joss, sin dependencias de framework. |
| `pkg/runtime/value` | Semántica de valores independiente del evaluator, incluida indexación Unicode. |
| `pkg/runtime/plan`, `pkg/runtime/frame` | Planes de callables, slots y representación etiquetada usados para acelerar resolución local; no forman bytecode portable. |
| `pkg/pluginruntime`, `pkg/pluginpkg` | Carga aislada, verificación y resolución de símbolos de plugins JP v2. |
| `pkg/bytecode` | Serialización comprimida del AST (formato `JOSSBC2Z` exclusivo para plugins `.jp`, nunca para binarios nativos AOT). |
| `pkg/ir` | Joss Native IR canónico: CFG, bloques básicos, instrucciones SSA/3AC tipadas, lowerer desde `PreparedProgram` y verifier. |
| `pkg/backend/native` | Genera instrucciones para x86-64 y AArch64 y emite ejecutables PE, ELF y Mach-O. |
| `cmd/joss` | CLI, análisis de proyecto, ejecución (`run`), servidor (`server start`), compilación nativa (`build`) con poda selectiva (`no<driver>`) y herramientas. |
| `vscode-joss` | LSP/editor. Consume el catálogo generado del núcleo. |

## Fuentes de verdad

- Keywords y símbolos: `pkg/parser/token.go`; `parser.KeywordNames()` y `parser.SymbolDefinitions()` son las proyecciones para lexer, formatter y generadores.
- Tipos y compatibilidad: `pkg/typesystem`, incluidas clasificaciones semánticas como `Type.IsNumeric()`.
- Métodos de primitivas: nombre y retorno en `pkg/typesystem/primitive_methods.go`. `pkg/analyzer` proyecta esa metadata y `pkg/core/primitives.go` conserva únicamente la implementación runtime. Toda definición debe quedar cubierta por `TestPrimitiveMethodCatalogHasRuntimeImplementations`.
- Built-ins globales: `pkg/core/builtins.go` declara una sola vez nombre, dominio de dispatcher y retorno. El runtime despacha directamente por ese descriptor y rechaza nombres fuera del catálogo.
- Clases/métodos nativos: llamadas a `registerNative` dentro de `Runtime.RegisterNativeClasses()`; sus retornos se tipan en `pkg/core/native_signatures.go`.
- Símbolos de plugins: `pluginpkg.SymbolIndex` incluido en cada `.jp`.
- Diagnósticos: `pkg/diagnostics.Diagnostic` y códigos emitidos por `pkg/analyzer`.
- Catálogo de VS Code: `vscode-joss/src/server/generated/languageCatalog.json`, generado mediante `go run ./tools/cataloggen`.
- Catálogo nativo de documentación: `docs/CATALOGO_NATIVO.md`, generado mediante `go run ./tools/docgen`.

CI ejecuta `go run ./tools/cataloggen --check` y `go run ./tools/docgen --check`; editar a mano los catálogos generados no es válido.

## Scopes y símbolos

- Cada función, método, `Init` y closure tiene un scope propio.
- Los parámetros pertenecen únicamente a su callable.
- Los bloques de control usan el scope del callable para reflejar el runtime actual.
- El binding de `foreach` puede reutilizarse en otro loop; el runtime lo trata como asignación.
- Las clases y funciones top-level se resuelven a nivel de proyecto.
- Si una clase declarada en Joss comparte nombre con un handler nativo, sus contratos nativos no sobrescritos permanecen visibles al analyzer; los métodos estáticos con cuerpo fuente se ejecutan desde Joss y los métodos sin implementación fuente conservan el fallback nativo. Las propiedades estáticas Joss se inicializan una vez por runtime raíz, se comparten entre sus forks de request y se limpian al liberar el runtime propietario.
- Los globals nativos y símbolos de plugins se inyectan mediante `analyzer.Environment`.
- Una función con nombre no hereda variables fuente del caller ni variables top-level: recibe parámetros, locales, `this` y bindings del host/plugin. Una closure sí captura léxicamente.
- Los parámetros requieren tipo explícito; `mixed` nunca se introduce silenciosamente.
- Un parámetro `ref` recibe un alias temporal al binding mutable del caller. Analyzer y runtime exigen marca bilateral, l-value, no-constancia y tipo exactamente invariante.
- La visibilidad no tiene default: parser, analyzer y runtime conservan y validan `public`, `private` y `protected`.

## Build y ejecución

Los emisores de esta versión cubren AMD64 y ARM64. La selección de arquitectura no puede caer por defecto en AMD64: targets desconocidos y ARM de 32 bits se rechazan explícitamente porque no tienen emisor implementado.

El registro canónico de targets distingue cuatro estados: `unsupported`,
`emit-only`, `core-verified` y `stdlib-verified`. Emitir una cabecera PE, ELF o
Mach-O sólo demuestra `emit-only`; los estados verificados exigen ejecutar el
binario generado en hardware real de la misma combinación OS/arquitectura.
`joss targets` proyecta este registro para personas y `joss targets --json`
para CI. `arm69`/`aarch64` se normalizan a `arm64` y `amd69`/`x86_64` a
`amd64`, sin crear arquitecturas nuevas.

El modo de desarrollo interpreta el `PreparedProgram` (`Runtime.ExecutePrepared`). Cada invocación de callable crea un frame léxico independiente; no existe scope dinámico entre caller y callee. Esto evita que una llamada recursiva lea o sobrescriba locales del caller. El runtime limita la profundidad a 1024 frames por defecto y las closures escriben únicamente sobre su entorno capturado. Los tipos de retorno anotados se validan en analyzer/runtime y el analyzer exige terminación exhaustiva demostrable.

Antes de ejecutar un callable, `pkg/runtime/plan` puede asignar slots a parámetros
y locales. `frame_runtime.go` usa esos slots y conserva un fallback para bindings
que no caben en el plan. Metadatos de clase, accesos y scopes se cachean; cualquier
cambio semántico debe comparar la ruta rápida con la ruta general. Los controles
de loops buscan saltos directos en el AST planificado y hoy no atraviesan todos
los ternarios/match, un límite registrado en la auditoría.

Las referencias seguras no exponen punteros de Go: `core.VariableReference` conserva el binding de valor/tipo/constancia durante una llamada y el evaluator desreferencia automáticamente. Una referencia no es un valor Joss almacenable ni cruza fronteras async/plugin.

Los punteros crudos `*T` pertenecen únicamente al pipeline nativo y requieren
un bloque `unsafe`. El IR los representa mediante `LoadInst`, `StoreInst` y
`CastInst`; el optimizador sólo puede eliminar o reenviar stores cuyo destino
sea un `AllocaInst` conocido. La memoria externa, los chunks del arena y los
headers del mini-GC conservan siempre sus efectos laterales.

En ambas CPU, `std/mem/managed_heap.joss` decide cuándo reutilizar un bloque, ampliar una arena o pedir páginas al sistema. El recolector conserva una cabecera de 24 bytes por bloque. Las arenas reservan ese espacio para poder transferir páginas al recolector. Si el sistema deniega una reserva, se devuelve cero antes de modificar los cursores, las listas o los contadores. El adaptador nativo suministra el estado local del hilo, el tamaño de página y la sincronización. El marcado usa el índice de `std/mem/gc.joss`. El barrido de `std/mem/managed_heap.joss` solo descuenta las páginas que el sistema pudo liberar. Si falla la liberación, conserva el bloque para reintentarlo en otra colección.

En el código privilegiado, `JossOS::copyRaw` admite rangos válidos que se solapan.
Si el destino empieza dentro del origen y a su derecha, copia desde el final en
bloques disjuntos sin reservar memoria auxiliar. Los adaptadores de reserva y
redimensionamiento de `std/mem/raw.joss` devuelven cero ante tamaños negativos
y conservan el bloque original cuando falla el cambio de tamaño.

La política efectiva de memoria nativa vive en `std/mem/`: `arena.joss` crea,
crece, mide, reinicia y destruye arenas y `JossOwnedScope`; `gc.joss` asigna,
descubre raíces, marca, traza y barre el Mini-GC; `buffer.joss` controla la
creación, redimensión con copia y destrucción de `ByteBuffer`/`StringBuilder`;
y `raw.joss` gobierna la reserva, cero, redimensión y liberación del heap usado
por todos los módulos nativos. Cada emisor integra las primitivas de memoria y del sistema operativo que usa la biblioteca estándar. El código de Joss gestiona los ámbitos y la política de recolección.

Las rutas HTTP y las tareas `async` que reciben una closure literal sin capturas usan directamente la dirección de la función y evitan reservar memoria para el entorno. Cuando una closure captura variables, el runtime conserva su entorno mientras siga siendo alcanzable, incluso desde tareas que sobreviven a la petición HTTP.

`std/system/cache.joss` controla también el ciclo de vida completo de Cache:
TTL, exclusión concurrente, clonación profunda y un `JossOwnedScope` por
snapshot. Sobrescribir, expirar, olvidar o vaciar una entrada destruye su scope;
`Cache::get` clona el valor al arena activo o al Mini-GC del caller. Los antiguos
`fn_Cache_*` y sus tablas globales fueron eliminados de C.

`joss build` → `PreparedProgram` → Joss Native IR → `ir.VerifyProgram` → `pkg/backend/native`. Genera instrucciones para x86-64 y AArch64 y emite ejecutables PE, ELF y Mach-O.
- **Decimal exacto**. El IR conserva el coeficiente entero y la escala en base diez. JIT y AOT comparten la aritmética de `std/math/decimal.joss` y transportan el valor como una referencia etiquetada. La conversión a `float` se solicita de forma explícita.
- El tamaño depende de las funciones alcanzables y el formato de destino.
- Las aplicaciones web pueden incluir los assets y la configuración cifrada (`env.enc`) en el ejecutable.

Un símbolo global de runtime sin implementación para el target detiene la compilación con un error de símbolo no resuelto. La CLI ejecuta la validación de capacidades AOT antes de preparar CSS o consultar datos externos; así un target incompleto falla antes de esos efectos. Los adaptadores transitorios de paso se reservan a las familias `Router`, `Schema`, `Plugin`, `GranDB` y `HttpServer`; no sustituyen funciones de la Standard Library ni prueban paridad funcional de esos servicios. Los placeholders de `Auth`, `SEO` y `Turnstile` ya no pueden ocultar lógica ausente: esas llamadas requieren una implementación Joss y, si falta, se rechazan con `JOSS-NATIVE-001`. La paridad AOT de `strpos`, `substr`, `urldecode` y otras primitivas debe verificarse por separado en AMD64 y ARM64 antes de declarar completo un flujo HTTP.

La decodificación de URL vive en `std/strings/url_decode.joss`. `urldecode` interpreta el signo más como espacio y `rawurldecode` lo conserva. Un escape porcentual incompleto o inválido conserva la entrada completa.

Las primitivas nativas `Socket::listen`, `Socket::accept`, `Socket::receive`, `Socket::send`, `Socket::close` y `Socket::tcp` se validan según su ABI. `Socket::tcp` delega únicamente resolución (`getaddrinfo`) y `connect` al sistema: Winsock en Windows, libc más syscall en Linux/Android y libSystem más syscall en macOS; HTTP/TLS permanece en Joss. En JIT, los callbacks de HostBridge siguen limitados a Windows AMD64; los programas sin callbacks pueden usar las primitivas de socket nativas en los targets compatibles. Los programas que solo escuchan o usan sockets ya abiertos omiten los imports del resolvedor de conexiones salientes.

La validación de `Socket::listen` se comparte en `std/net/listener.joss`. Acepta `localhost` o cuatro octetos IPv4 de uno a tres dígitos decimales, incluidos los ceros iniciales. El puerto debe contener de uno a cinco dígitos y estar entre 0 y 65535. Con `"0"`, el sistema elige un puerto libre. Una dirección o un puerto inválidos hacen que la llamada nativa devuelva `null` antes de abrir el socket. Los adaptadores reciben el puerto y la dirección en orden de red.

En `std/net/listener.joss`, Joss abre el descriptor, asocia la dirección y solicita una cola de 128 conexiones. Si falla la asociación o la escucha, libera el descriptor. Para conexiones salientes, `std/net/dial.joss` recorre las direcciones del resolvedor, cierra cada intento fallido y libera la lista antes de devolver el socket o propagar una cancelación. `std/net/socket_object.joss` crea los objetos de conexión y de aceptación, valida el descriptor y el tamaño de cada lectura o escritura y marca el socket como cerrado antes de liberar los recursos TLS y el descriptor. Repetir el cierre en secuencia conserva cualquier conexión nueva que haya reutilizado ese número. En POSIX, el descriptor cero es válido.

La misma unidad Joss dirige la negociación de `Socket::tls` con OpenSSL y elige el transporte para cada lectura y escritura. Exige las rutas de confianza, la verificación del certificado y la identidad del servidor. Si falta una de estas operaciones o la verificación falla, libera los recursos y devuelve `null`. En una tarea cancelable, Joss determina si debe esperar lectura o escritura. Al cancelar durante la negociación, libera la sesión, el contexto, el descriptor y la referencia a la biblioteca antes de propagar la cancelación.

Cuando una tarea devuelve un objeto y la variable que contiene el `Future` no se reasigna, la generación de IR conserva el tipo nominal al usar `await`. Esto permite usar el socket obtenido en otra tarea sin una conversión explícita.

En Linux, `__joss_tcp_connect` pasa el plazo en milisegundos al resolvedor de Joss y a cada conexión TCP. El valor predeterminado es 3000. El valor 0 conserva los plazos de socket del sistema y el límite de 5000 ms para cada consulta DNS. Los límites de lectura y escritura bloqueantes se aplican por operación. Los reintentos y las consultas sucesivas pueden aumentar el tiempo total. En Windows, macOS y Android sigue vigente el plazo del sistema para esta ruta.

El método `$array->push(...)` devuelve una copia superficial con los valores añadidos en orden. Sin argumentos también crea una copia. La implementación compartida está en `std/mem/array.joss`. La función `array_push` modifica el arreglo recibido.

En Linux, `JossLinuxTCP::connectAddress(host, port)` abre conexiones a direcciones IPv4 e IPv6 numéricas. Joss prepara la dirección y entrega el descriptor conectado al mismo `Socket` que usa el transporte habitual. La ruta numérica puede ejecutarse en el JIT en memoria. La resolución de nombres sigue en `Socket::tcp`.

`JossDNSMessage` codifica consultas A y AAAA y valida la pregunta, las longitudes y la cadena CNAME de las respuestas. El resolvedor explícito `JossLinuxDNS::lookup` usa TCP con un servidor DNS numérico y sigue alias CNAME entre respuestas. `JossLinuxDNS::connectSystem` consulta `/etc/hosts` y usa los servidores, dominios de búsqueda y `ndots` de `/etc/resolv.conf` para las consultas TCP. El argumento `timeoutMs` de `JossLinuxDNS::lookup` limita cada operación bloqueante del socket DNS. Los drivers MySQL, PostgreSQL y SQL Server usan este resolvedor en Linux y conservan el nombre solicitado para validar el certificado TLS. Quedan pendientes el plazo total y el plazo de las esperas cancelables.

Las llamadas `extern` AMD64 clasifican por separado argumentos enteros/puntero y `float` según SysV, usan RDI–R9 y XMM0–XMM7, derraman los excedentes al stack en orden y conservan alineación de 16 bytes. AAPCS64 aplica la misma clasificación independiente sobre X0–X7 y D0–D7, incluido retorno flotante en D0 y spill alineado de excedentes. En Mach-O, el backend ISA llama mediante slots GOT no-lazy en `__DATA` y emite `__LINKEDIT` más la metadata de bind de `dyld`; añadir sólo `LC_LOAD_DYLIB` no se considera enlace válido.

Todo Mach-O emitido incluye firma ad-hoc integrada (`LC_CODE_SIGNATURE`, SuperBlob y CodeDirectory SHA-256 por páginas de 4 KiB). En ARM64, las direcciones de código, rodata, data y GOT se materializan con `ADRP+ADD` relativas al PC, no con direcciones absolutas incompatibles con el flag PIE y ASLR. Estas propiedades de formato no elevan el target a verificado sin ejecución en hardware macOS real.

Del mismo modo, JPBC sólo define ejecución de plugins. Al documentar
“compilación” indique cuál de las representaciones se está usando.

En JIT y AOT, un programa de consola puede consultar la memoria residente con `Memory::rss()` y solicitar una recolección con `Memory::trim()`. Si el sistema no entrega una lectura de RSS, `Memory::rss()` devuelve `0`. Los diagnósticos de crecimiento comparan RSS cuando ambas muestras están disponibles y siguen midiendo el heap administrado por separado.

En los bucles de aplicación `while`, `do while` y `foreach` que pueden reservar memoria, el compilador añade una comprobación al evaluar la condición. También se ejecuta al volver con `continue`. El recolector automático conserva el umbral adaptativo y, para evitar pausas frecuentes con pocos objetos vivos, espera al menos 1 MiB de memoria administrada salvo que la última muestra indique presión o poco espacio disponible. Una arena activa o una tarea sin raíces publicadas puede aplazar la recolección. El umbral no limita la RAM del proceso ni libera reservas manuales.

`Memory::gcStats()` informa la última pausa medida, el total acumulado y la pausa más larga en `last_pause_ns`, `total_pause_ns` y `max_pause_ns`. El reloj monotónico mide el trabajo de cada recolección completada desde que el recolector puede leer las raíces hasta el fin del barrido y del muestreo de presión. Los contadores empiezan en cero y omiten las muestras que el reloj no puede entregar.

La política escrita en Joss ajusta el umbral con el conjunto vivo, los bytes recuperados, el tiempo de recolección y la tasa de asignación entre pausas. `bytes_since_collection` y `mutator_interval_ns` exponen la última muestra de esa tasa. `system_headroom_bytes` informa la memoria disponible estimada en Windows y Linux. En macOS, `-3` indica presión normal y `-2` indica presión elevada. `-1` indica que aún no hay una muestra disponible. El runtime consulta al sistema al recolectar y usa el tamaño de página como margen mínimo.

### Memoización automática de recursión

El IR compartido de JIT y AOT puede memoizar funciones globales que reciben uno o dos `int`, devuelven `int`, operan sobre valores locales y pueden hacer dos llamadas recursivas por una misma ruta. La comprobación excluye el acceso a valores globales, la E/S y las llamadas ajenas a la propia función. Cada invocación, incluidas las que se ejecutan en paralelo, tiene su propia tabla y registra los resultados después de calcularlos.

La política en `std/compiler/autodp.joss` comienza con un presupuesto de una página del sistema. Solo admite otra página cuando ha observado reutilización y el recolector dispone de margen. Si la muestra se llena sin aciertos, las llamadas recursivas siguientes dejan de consultar la tabla. Usa `JOSS_DISABLE_AUTODP=1` para comparar la ejecución con la recursión original.

## Regla de dependencia

Las capas de lenguaje (`parser`, `typesystem`, `diagnostics`, `analyzer`) no importan `core`. `core` adapta sus registros al analizador. Esta dirección evita que el type checker dependa de efectos secundarios del servidor o de la base de datos.

El servidor mantiene sus adaptadores HTTP fuera del intérprete: `request_data.go` traduce `net/http` al mapa estable consumido por Joss y `rate_limiter.go` encapsula el estado de limitación. `handler.go` continúa como orquestador y no debe volver a absorber estas responsabilidades.

## Fronteras internas del evaluator

Las llamadas conservan una sola ruta evaluada. `call_arguments.go` transforma expresiones fuente y aplica binding posicional/nombrado/default/ref; `call_method.go` instala parámetros, administra el frame, recursión, defers y contrato de retorno; `callable_dispatch.go` adapta closures, métodos ligados, plugins y funciones Go a esa ruta; `evaluator_call.go` sólo resuelve una llamada fuente y el dominio del built-in. Los entry points públicos históricos delegan, no reimplementan reglas.

Los infijos se coordinan en `evaluator_infix.go` porque el orden observable —coalescencia, pipeline, short-circuit, entrada, evaluación derecha y salida— debe permanecer explícito. Sus conductas viven por dominio en `evaluator_control.go`, `evaluator_pipeline.go`, `evaluator_numeric.go`, `evaluator_stream.go` y `evaluator_update.go`. No se debe volver a añadir un operador directamente al coordinador salvo que afecte el orden de evaluación.

En el analyzer, `infer_nominal.go` amplía `typesystem.Assignable` con clases/interfaces del proyecto; `infer_narrowing.go` crea scopes refinados por `is` y comparaciones con null. Estas reglas permanecen separadas del runtime: comparten tipos y metadata, no ejecución ni estado.

## Tercera fase de arquitectura — septiembre de 2026

El analyzer tiene un pipeline semántico explícito: recolección de declaraciones, scope de proyecto, contratos nominales, cuerpos/callables y diagnósticos. Las responsabilidades se separan en archivos del mismo package para conservar encapsulación y evitar APIs públicas artificiales. `call_resolution.go` y `member_resolution.go` proyectan funciones, métodos, nativos, primitivos y plugins a la firma semántica de `Callable`; la ejecución continúa en `core`.

Antes de cambiar infraestructura se añadieron caracterizaciones de runtime (fork/reset/reuse), HTTP (503, CORS, sesiones, CSRF y respuesta) y publicación (ZIP, traversal, lockfile y registry). Estas pruebas ya encontraron y corrigieron un caso real de estado residual en `Runtime.Free`. El handler y el CLI siguen siendo coordinadores grandes: la extracción queda condicionada a completar WebSocket, response mapping y más casos registry.

Las reglas negativas se mantienen: analyzer no importa core, parser no conoce runtime, server no redefine semántica, formatter no descarta trivia para reutilizar lexer y VM no define semántica publicada. `@json` y `NativeMethodDefinition` siguen como deudas P1 hasta disponer de una representación común mantenible.

## Cuarta fase de arquitectura — septiembre de 2026

El lifecycle de runtime vive en `runtime_lifecycle.go`: construcción, pool, adquisición, bindings host y reset. `Runtime.Free` elimina todo estado per-request/per-execution y caches; no cierra `DB`, porque el pool SQL es un recurso externo compartido cuyo owner es la aplicación. `Fork` copia mapas mutables, reinicia cursores/caches y comparte únicamente AST/planes/configuración inmutable, plugin registry y recursos externos. Tests concurrentes y de aislamiento protegen estas reglas.

`MainHandler` adquiere el fork y registra inmediatamente un cleanup único. La adaptación de resultados reside en `response_writer.go`; request decoding continúa en `request_data.go`, rate limiting en `rate_limiter.go`, y session/CSRF permanece en el handler hasta completar sus backends. La frontera publicada reconoce string, JSON, RAW, FILE, STREAM y REDIRECT; otros valores continúan al fallback de archivo/404.

`NativeMethodDefinition` es metadata semántica, no reflection runtime. Publica sólo nombre, retorno y parámetros confiables, distinguiendo aridad desconocida. Stack, Queue y Math son la migración inicial; las demás clases usan el adaptador legacy. Todas se proyectan finalmente a `analyzer.Callable` y catálogos generados.

`pkg/viewtemplate` posee la sintaxis mínima compartida de directivas. El scanner reconoce rangos, quotes y paréntesis anidados; runtime y linter comparten la interpretación de `@json`. Rendering, acceso a archivos y políticas de lint permanecen en sus dominios.

La autoridad se divide explícitamente: syntax truth en parser, type truth en typesystem/analyzer, runtime truth en Interpreter/core y tooling como proyección. La VM sólo participa en un corpus diferencial declarado para features soportadas; nunca define semántica publicada.

## Quinta fase de arquitectura — septiembre de 2026

La quinta fase consolida ownership, concurrencia segura, contratos de sesión y ciclo de vida de plugins y WebSockets:

- **Ownership de Plugins y Drivers Nativos**: El registro de plugins comparte catálogos y ASTs tratados como inmutables; cada `Runtime` implementa `PluginAwareHost` y mantiene engines AST y namespaces ligados a su ejecución. Los drivers dinámicos usan ownership contado: el runtime cargador posee el handle, cada `Fork()` lo retiene y cada `Free()` lo libera. El último propietario ejecuta `FreeLibrary`/`dlclose`; `Unload()` rechaza una descarga explícita mientras existan borrowers y se serializa con las llamadas activas.
- **Contratos de Sesión y Flash en Respuestas**: `memory`, `file` y `redis` son los únicos backends aceptados; un nombre desconocido falla explícitamente. Cada request recibe un snapshot que clona recursivamente mapas y slices JSON para impedir aliasing antes de `saveSession`. Todo fallo al persistir flash cancela `Location` y produce HTTP 500.
- **Aislamiento y Callbacks WebSocket**: La conexión ejecuta actualmente `onMessage` y `onClose`; el handler recibe el socket seguido de los parámetros de ruta posicionales. `onConnect`, `onError` y una variable `$params` no forman parte todavía del contrato implementado. El servidor proporciona un runtime forkeado por request, mientras las pruebas protegen cleanup, panic isolation y mensajería concurrente.
- **Defensa del Pool de Runtimes**: `Runtime.Free()` usa `atomic.Bool.CompareAndSwap` para que sólo un caller pueda limpiar y devolver una instancia a `sync.Pool`. La inicialización global de assets se serializa independientemente para que adquisiciones concurrentes no escriban el singleton simultáneamente.
- **Expansión de Metadata Nativa**: Nueve clases usan `NativeMethodDefinition` (`Stack`, `Queue`, `Math`, `JSON`, `Markdown`, `UUID`, `Lang`, `Console`, `Zip`). Las operaciones sobre texto se exponen como funciones globales; la metadata nativa publica los nombres y retornos de las clases restantes.
- **Posicionamiento Rune-Aware en View Templates**: El scanner y linter de directivas (`pkg/viewtemplate`) computa columnas exactas contando runas UTF-8, garantizando consistencia absoluta en diagnostics frente a caracteres multibyte.

## Enlace con bibliotecas compartidas

El CLI de arranque se compila con Go. El motor de las aplicaciones genera sus propias instrucciones y reutiliza el mismo IR en JIT y AOT. Para declarar una biblioteca ajena y probarla en ambos modos, sigue el [ejemplo de `extern`](CLI.md#extern).

La autorización para primitivas internas se vincula al árbol y la ruta del módulo embebido revisado en `std/authority.go`. Las aplicaciones y plugins no la heredan al usar una API pública ni al imitar la ruta del módulo. Cada llamada directa a una biblioteca externa requiere un bloque `unsafe` dentro de la función que la realiza. Este control no aísla una biblioteca externa del proceso.

La imagen JIT se escribe y reubica sin permiso de ejecución. `FinalizeImage` publica código de lectura y ejecución en páginas separadas de los datos escribibles. `WithEntry` mantiene la imagen activa hasta que termina la llamada. La liberación espera a las llamadas en curso.

`JossBuffer` mantiene el almacenamiento privado. Usa `len()` y `cap()` para consultarlo. Si `ensure()` devuelve `false`, el contenido y la capacidad anteriores siguen siendo válidos. Un fallo de reserva al inicializar produce `JOSS-MEM-007`.

Los códecs Base64 y URL recorren una vista por tamaño en bytes. Un byte cero forma parte del contenido, incluso al final. FileStream conserva los bytes leídos y StreamReader mantiene los ceros dentro de una línea. JSON distingue el escape válido \u0000 de un cero literal inválido. Los lectores de campos de longitud declarada preservan los ceros en el texto. Las cadenas C y los campos de protocolo terminados en cero conservan su regla de terminación.
