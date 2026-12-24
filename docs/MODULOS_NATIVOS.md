# Clases nativas y servicios integrados

[Índice](README.md) · [Funciones globales](FUNCIONES_GLOBALES.md) · [Catálogo completo](CATALOGO_NATIVO.md)

Una clase nativa ofrece operaciones implementadas en Go. Se registra al preparar
el runtime; no requiere imports. Una fachada usa `Clase::metodo(...)`; un objeto
con estado usa `$objeto->metodo(...)`. El catálogo enumera **cada nombre registrado,
su retorno publicado y el handler fuente**. Esta guía explica contratos y contexto;
los aliases del catálogo heredan el contrato de su nombre principal salvo deuda indicada.

Los parámetros entre corchetes son opcionales en la notación de referencia.
Muchas APIs retornan null/false o imprimen un error en vez de lanzar una excepción.
Que el analizador acepte una llamada nativa no demuestra aridad correcta: faltan
metadatos de parámetros en parte de la biblioteca.

La política de `Request` vive en los propietarios Joss de
`std/http/request.joss`: `all`, `except`, `cookie`, `header`, `root`, `method`,
`isMethod`, `path`, `url`, `uri`, `ip`, `userAgent`, `bearerToken`, `has`,
`file` y `hasFile` se derivan de
`Request::input`.

En AMD64 y ARM64, `request` y `Request::input` consultan el mismo contexto de Joss en `std/http/session_host.joss`. El valor por defecto solo se usa cuando falta la clave. Se conservan los valores explícitos `null`, `false` y `0`. Cada tarea mantiene su petición y su sesión. Al finalizar se liberan esas referencias y se limpian el mensaje temporal, el error de sesión y el token CSRF antes de reiniciar la arena. `Request::header` devuelve `""` si falta la cabecera.

## Utilidades sin servicios externos

| Clase y firma | Resultado, errores y ejemplo |
|---|---|
| `Math::random(min,max)` | Entero inclusivo; exige dos int y rango válido; rango invertido puede provocar panic. No criptográfico. Ej.: Math::random(1,6). |
| `Math::floor(n)`, `ceil(n)`, `abs(n)` | Resultado float para entradas numéricas convertibles; no equivalen en tipo a los helpers globales floor/ceil. |
| `UUID::generate()`, `v4()` | Identificador UUID v4 textual generado con entropía del sistema operativo. La memoria temporal de entropía se libera en cada llamada. |
| `JSON::parse(texto)`, `decode(texto)` | Valor decodificado o null; números JSON son float, no enteros arbitrariamente precisos. |
| `JSON::stringify(valor)`, `encode(valor)` | JSON compacto o "" al fallar. |

`json_decode(texto)`, `JSON::parse(texto)` y `JSON::decode(texto)` comparten el
parser canónico escrito en `std/json/decoder.joss`. Acepta objetos, arrays,
literales, números y escapes Unicode, incluidos pares sustitutos. Intérprete,
JIT y AOT llaman al mismo parser cuando el argumento tiene tipo estático
`string`. La emisión nativa aún no conserva etiquetas dinámicas de valores
`mixed`; por eso argumentos dinámicos y acceso a strings dentro de objetos JSON
todavía no tienen paridad completa en JIT/AOT. También rechaza controles
U+0000–U+001F sin escape dentro de strings JSON.
| `Markdown::toHtml(texto)`, `readFile(ruta)` | HTML renderizado; readFile requiere capacidad de filesystem. No sustituye autorización sobre la ruta ni saneamiento de contenido no confiable. |
| `new Stack()` → `push(valor)`, `pop()`, `peek()` | Pila: último en entrar, primero en salir. pop sí elimina; vacío retorna null. |
| `new Queue()` → `enqueue(valor)`, `dequeue()`, `peek()` | Cola: primero en entrar, primero en salir. dequeue elimina; vacío null. |
| `new Exception(mensaje,[codigo])` → `getMessage()`, `getCode()` | Objeto de error con campos; código predeterminado 0. No genera por sí mismo un diagnóstico JOSS. |
| `FileStream::open(ruta, modo)` | Flujo de archivo binario o de texto (`read`, `write`, `seek`, `size`, `close`); requiere capacidad de filesystem. |
| `StreamReader::open(fuente)` | Lector de flujos por líneas o completo (`readLine`, `readToEnd`, `close`); requiere capacidad de filesystem. |
| `StreamWriter::open(destino, append)` | Escritor de streams (`write`, `writeLine`, `flush`, `close`). Las escrituras devuelven bytes, incluido el salto de línea que agrega `writeLine`. Requiere capacidad de filesystem. |
| `Socket::tcp(host, puerto)`, `listen(...)` | Sockets de red TCP cliente/servidor (`connect`, `listen`, `accept`, `send`, `receive`, `close`); requieren capacidad de red. |
| `DateTime::now()`, `parse(texto)`, `create(...)` | Fechas y horas orientadas a objetos (`format`, `timestamp`, `iso`, `add`, `sub`, `diff`). |
| `DateInterval::days(n)`, `hours(n)`, ... | Intervalos de tiempo para aritmética sobre `DateTime`. |
| `new Mutex()`, `new RWMutex()`, `new WaitGroup()` | Primitivas de sincronización concurrente seguras (`lock`, `unlock`, `add`, `done`, `wait`). |

`FileStream::seek` devuelve la posición absoluta en bytes tras mover el cursor. Un lector o escritor abierto sobre un `FileStream` comparte ese cursor. Cerrar el adaptador deja abierto el archivo original. `readLine()` devuelve `""` para una línea vacía y `null` al llegar al final. Conserva el último renglón aunque falte el salto de línea.

`DateTime::create` y `DateTime::parse` sin zona usan UTC. En una fecha ISO con `T`, el sufijo `Z` indica UTC y un desfase como `+05:30` o `-03:30` se conserva en `iso()` y en la aritmética. `timestamp()` representa el mismo instante en segundos Unix. `DateTime::now()` usa el desfase local.


<!-- joss-run: ["abc", "1", "dos", "uno"] -->
```joss
print(trim(" abc "))
print(strpos("casa", "a"))
var $pila = new Stack()
$pila->push("uno")
$pila->push("dos")
print($pila->pop())
print($pila->peek())
```

`Markdown::readFile` y `Markdown::toHtml` usan el mismo renderizador en Joss en x86-64 y ARM64. En Linux ARM64, `joss run` ejecuta los programas que renderizan Markdown como binarios nativos enlazados.

## HTTP saliente

Un cliente HTTP pide información a otro servidor; Router responde a peticiones
que llegan a tu aplicación. No los confundas.

| Firma Http | Retorno y comportamiento |
|---|---|
| `get(url,[headers])`, `delete(url,[headers])` | Cuerpo string; error puede verse como "". Timeout 15 segundos. |
| `post/put/patch(url,[datos,headers])` | Cuerpo string. Map se serializa a JSON, o formulario si Content-Type lo indica. |
| `head(url,[headers])`, `options(url,[headers])` | Map de primeras cabeceras por nombre; vacío ante ciertos errores. |
| `json(metodo,url,[datos,headers])` | Valor JSON decodificado; errores pueden convertirse a map error.message. Timeout 30 segundos. Un HTTP 4xx con JSON válido sigue devolviendo ese JSON. |
| `request(metodo,url,[opciones])` | Map de status, status_text, body, headers, success; puede incluir json o error. success exige 2xx. |

Opciones de request: `headers` y `query` como mapas; cuerpo con prioridad
`body`, luego `json`, luego `form`; `timeout` en segundos (15 si <=0);
`follow_redirects` bool, true por defecto. La clave json se decodifica
automáticamente sólo cuando el cuerpo empieza con { o [. Un fallo de red
da status 0 y error, no una respuesta HTTP satisfactoria.

Fragmento contextual: requiere un servidor escuchando en esa dirección.

<!-- joss-check: necesita servicio HTTP local -->
```joss
var $respuesta = Http::request("GET", "http://127.0.0.1:8080/saludo/Ana", {"timeout": 3})
$respuesta["success"] ? {
    print($respuesta["body"])
} : {
    print("No se pudo consultar el servicio")
}
```

`Http::query` tiene código interno pero **no está registrado**. Usa
`Http::request("QUERY", url, opciones)` si el servidor admite ese método.

## Servidor, petición y respuesta

`Server::start()` atiende solicitudes de la misma ruta de forma concurrente sin exigir `async` en el controlador. Una segunda petición puede terminar mientras la primera espera. Con una sola CPU hay dos tareas de atención y el planificador alterna el trabajo cuando una se suspende. Si todas están ocupadas, la siguiente petición espera. Usa `async` para iniciar operaciones independientes dentro de una petición.

Cada petición hereda las entradas, exclusiones y proveedores de `Sitemap` registrados al arrancar. Los cambios realizados en el controlador se descartan al finalizar. Un WebSocket se suscribe con `$ws->subscribe($canal)` y sale con `$ws->unsubscribe($canal)`. Un controlador HTTP del mismo proceso puede llamar a `WebSocket::publish($canal, $mensaje)` para avisar a esos suscriptores. Valida los permisos antes de suscribir o publicar.

La tabla de conexiones HTTP y WebSocket crece bajo demanda, sin un máximo fijo de Joss. La memoria, los descriptores disponibles y los límites del sistema determinan la capacidad real. Un mensaje incompleto no ocupa un trabajador mientras espera datos. Las cabeceras HTTP admiten hasta 64 KiB y el cuerpo hasta 8 MiB. Las solicitudes incompletas vencen tras 30 segundos. Los controladores usan un grupo limitado de trabajadores. Cada petición HTTP o evento de WebSocket que utiliza GranDB abre su propia conexión bajo demanda y la cierra al terminar. Una transacción debe completarse dentro de ese evento. Para compartir datos entre peticiones con SQLite usa un archivo en disco. Cada conexión a `:memory:` crea una base independiente. Con `JOSS_HTTP_SERIAL=1` se procesan los eventos en serie.

Por defecto no hay cuota de peticiones por IP. Si el proyecto configura `RATE_LIMIT_REQUESTS` con un valor positivo, la cuota incluye HTTP y la apertura de WebSockets. La ventana por defecto es de 60 segundos. Los mensajes de una conexión abierta no consumen esta cuota.

| Clase | Contratos |
|---|---|
| `Router` | get/post/put/patch/delete/head/options/query(ruta,handler); any(ruta,handler); match(metodos,ruta,handler); api(ruta,handler); ws(ruta,handler). Registra rutas; no hace peticiones salientes. group(nombre,callback), middleware(nombre), registerMiddleware(nombre,callback), end() administran middleware. Véase [HTTP](CONTROLADORES.md) y [middleware](MIDDLEWARE.md). |
| `Request` | input/post(clave,[default]) obtienen datos combinados; all() y except(arrayClaves) devuelven mapa filtrado por una lista concreta de campos internos. No son validación ni lista de campos permitidos. |
| `Request` | file(key) → map con content o null; hasFile/hasfile(key) → bool; estos accesores derivan de `Request::input` en Joss. `has(key)` exige valor distinto de null y "". |
| `Request` | cookie(clave,[default]), header(clave), root(), method(), isMethod/ismethod(verbo), path(), url(), uri(), ip(), userAgent/useragent(), bearerToken/bearertoken(). Su política está en `std/http/request.joss`; `header` devuelve `""` si falta y `uri` prioriza `_uri` antes de `path`. `url` devuelve la ruta, no promete URL absoluta. Sin contexto varios retornan valores por defecto. |
| `Response` | json(datos,[status=200]), error(mensaje,[status=400]), redirect(url,[status=302]), back(), raw(cuerpo,[status=200,mime,headers]), stream(callback), download(ruta,[nombre]). Retornan WebResponse; descarga y stream se resuelven al despachar HTTP. |
| `Redirect` | to(url,[status=302]) → WebResponse. |
| `WebResponse` | with(clave,valor) añade flash; withCookie(nombre,valor), withHeader(nombre,valor), status(codigo) mutan y devuelven la misma respuesta. |
| `Session` | get(clave), put(clave,valor), has(clave), forget(clave), all(). Sin sesión inyectada retorna null; no inicia sesión por llamar a la fachada. |
| `View` | render(nombre,[mapa]), exists(nombre), share(clave,valor) o share(mapa). Véase [vistas](VISTAS.md). |
| `Stream` | Objeto recibido por callback SSE: send(datos) o send(tipo,datos), close(). Sin writer válido no funciona. |
| `WebSocket` | send(mensaje), onMessage(callback), onClose(callback), subscribe(canal), unsubscribe(canal), publish(canal,mensaje), subscriberCount(canal), broadcast(mensaje), close(). Hub local al proceso; [contrato completo](WEBSOCKETS.md). |
| `Server` | start() solicita modo servidor al host; no es un nuevo listener independiente en cualquier contexto. spawn(nombre,comando,puerto) lanza proceso auxiliar y registra proxy según configuración; necesita permiso de ejecución. |
| `Middleware`, `Migration` | Clases base registradas sin métodos nativos públicos; convenciones del framework, no interfaces del sistema de tipos. |

En uploads usa `$archivo["content"]`. Para binarios utiliza raw con MIME y
Content-Disposition adecuados, o download para archivo. El cuerpo HTML normal
puede recibir hot reload en desarrollo.

## Datos, estado y almacenamiento

| Clase y firmas | Retorno, contexto y errores |
|---|---|
| `GranDB` | Builder y operaciones SQL: [referencia completa](MODELOS.md). Requiere DB configurada. |
| `Schema`, `Blueprint` | Cambios de tablas/columnas: [Schema Builder](SCHEMA_BUILDER.md). Nombres como integer, double y boolean son métodos SQL válidos, no aliases de tipos Joss. |
| `SQLite::open(ruta)`, `query(sql,[bindings])`, `close()` | Conexión SQLite nativa; open/close bool, query colección o null e impresión de error. Conserva conexión en la instancia. |
| `Cache::put(clave,valor,[segundos=60])` | Cache global en memoria del proceso; true o null por argumentos inválidos. No persistente. |
| `Cache::get(clave,[default])`, `has(clave)`, `forget(clave)` | get retorna valor/default/null. Entrada expirada retorna null aun si se entregó default. has bool; forget true/null. |
| `Redis::connect(host,[password,db])` | Configura host:puerto para el cliente. Sin configuración manual se usan REDIS_HOST, REDIS_PORT, REDIS_USER, REDIS_PASSWORD y REDIS_DB. Las sesiones usan siempre el entorno. |
| `Redis::set(clave,valor,[ttl])`, `get(clave)`, `has(clave)` | RESP2 nativo. get conserva los bytes, incluida la cadena vacía, y devuelve null ante ausencia o error. TTL en segundos. |
| `Redis::del(clave)`, `forget(clave)`, `ttl(clave)`, `flush()` | Borrado, TTL en segundos (-1 sin expiración, -2 ausente); flush vacía la DB Redis actual. |
| `UserStorage::put(token,nombre,contenido)` | Bool; almacenamiento local/OCI seleccionado por entorno; requiere configuración y tablas internas. |
| `UserStorage::get(token,nombre)`, `getToFile(token,nombre,destino)`, `delete(token,nombre)` | String/null, bool y bool respectivamente. Token puede ser usuario con user_token. |
| `UserStorage::path([ruta])` | Ruta local bajo storage; no descarga objetos OCI. |

La biblioteca estándar firma las solicitudes OCI desde Joss. En Linux usa `libcrypto.so.3` al firmar y en Windows usa CryptoAPI.

`Zip::extract(archivo,destino)` — En `run` y `build`, Joss Native extrae ZIP32 de un volumen con nombres ASCII y entradas almacenadas o DEFLATE. Requiere una carpeta de destino nueva con padre existente. Admite 4096 entradas, 128 MiB por archivo y 512 MiB en total. Si devuelve false, descarta el destino parcial.

No uses una cache como única copia de información irremplazable. Un map guardado
en Cache puede seguir compartiendo su contenido: el contenedor concurrente no
vuelve automáticamente seguros todos los valores almacenados.

## Sistema, plugins y tareas

`Memory::gcStats()` separa el número de objetos recuperados (`objects_reclaimed`) de los bytes recuperados (`bytes_reclaimed`). En ejecución nativa, `bytes_reserved` mide los bloques que conserva el heap del GC, `bytes_reusable` mide la capacidad de los objetos libres y `bytes_released` acumula los bytes entregados al asignador de la plataforma. `Memory::rss()` mide el proceso y `Memory::arenaUsed()` informa del uso de la arena activa sin recorrer sus bloques.

En ejecución nativa, `worker_capacity` indica cuántas CPU lógicas detectó el runtime en la primera consulta exitosa. En Linux se usa la afinidad del hilo principal. En Windows con varios grupos de procesadores, la máscara del proceso puede representar solo el grupo principal. El valor describe la capacidad detectada y es independiente de cuántas tareas o hilos están activos.

Varias tareas pueden esperar el mismo `Future`. La tarea publica su resultado y avisa a quienes esperan, incluso en programas sin `cancel`. Si la tarea tiene un hilo dedicado, un solo hilo recoge y libera su recurso nativo.

En la ejecución nativa, `$socket->send($texto)` devuelve los bytes escritos en un intento. Una escritura parcial puede terminar dentro de un carácter UTF-8. HTTP, WebSocket y TLS reintentan desde el siguiente byte pendiente. `$socket->receive($limite)` puede devolver menos bytes de los solicitados. Conserva los ceros binarios y usa 4096 bytes si el límite es cero o negativo.

En Linux y Windows, `cancel` despierta una lectura TCP sin TLS que esté bloqueada dentro de una tarea `async`. Si la cancelación gana la espera, `await` propaga `ExecutionCancelled`. La conexión sigue abierta y se puede volver a leer desde otra tarea.

`thread_handles` cuenta los recursos de hilos nativos que siguen asociados a un `Future`. El runtime los libera al completar `await` o al recolectar un `Future` inaccesible cuyo hilo ya terminó.

Cada instancia de una clausura lleva su propio entorno de captura. La llamada nativa entrega ese entorno directamente a la función compilada.

Cada hilo nativo tiene su propio estado de asignación. Una tarea usa el heap administrado hasta que abre un arena propia. Cuando una petición inicia una tarea `async`, el GC recibe los bloques de esa petición al cerrarla. Las capturas y los resultados pueden conservar referencias a esos bloques.

`await` entrega el resultado de una tarea como `mixed` y conserva el tipo del valor. Por ejemplo, un resultado booleano conserva su identidad en las comparaciones estrictas.

Una excepción sin capturar en el hilo principal termina la ejecución con código 1. En el JIT en memoria de Windows, una tarea que falla registra el error y `await` termina la ejecución con ese código después de esperar el hilo. En los destinos POSIX, `joss run` ejecuta los programas que usan `async` mediante un binario nativo enlazado para resolver las funciones de hilos de la plataforma.

Los manejadores de `try/catch` pertenecen a la pila del hilo que los instaló. Al salir de un `try` por `return`, `break` o `continue`, el runtime retira los manejadores de los ámbitos que se abandonan.

`JossArena` reserva el primer bloque al recibir una asignación. Al reutilizarlo limpia solo la memoria previamente usada que vuelve a entregar. `snapshot($handle)` devuelve una copia `JossBytes` independiente de la arena explícita o `null` si el handle ya caducó o pertenece a otra arena.

Al cerrar una petición, el runtime comprueba el umbral del heap persistente. Al actualizar la conexión a WebSocket, conserva la ruta en el heap administrado y cierra el arena HTTP antes de invocar el callback y empezar a recibir tramas. El recolector valida los rangos de raíces antes de marcar y recorre el grafo con un índice de direcciones y una cola de objetos vivos. El hilo principal puede recolectar si cada tarea activa publicó su pila y sus raíces en una espera segura de `sleep`, `usleep`, `await` o `Socket::accept`. Las tareas también publican sus raíces durante lecturas TCP y TLS de texto y de bytes. El recolector conserva el búfer de recepción y lo trata como un bloque de bytes sin referencias. Las tareas retiran esas raíces al reanudarse. Si alguna tarea sigue ejecutándose o tiene una arena activa, la recolección se aplaza. `Memory::gcStats()` muestra el número de tareas en una espera segura en `parked_threads`.

El driver de sesiones `memory` conserva una copia por sesión, libera la copia anterior al guardar y elimina las sesiones vencidas al leerlas. `SESSION_MAX_ENTRIES` limita la cantidad de sesiones almacenadas y favorece las de acceso más reciente.

Con `MEMORY_WARN_MB`, el servidor emite una advertencia al alcanzar el límite de RSS en MiB. Vuelve a advertir después de observar una recuperación por debajo del límite y un nuevo cruce. El límite opcional `MEMORY_AUTO_TRIM_MB` solicita un recorte por cruce.

| Firma | Contrato |
|---|---|
| `System::env(clave,[default])` | Valor de r.Env o default. |
| `System::Run(comando)` | En ejecución nativa, envía un comando de confianza al intérprete de órdenes y devuelve un `int`. Windows entrega el código de salida y POSIX el estado de espera sin convertir. Con `exit 7` son `7` y `1792` respectivamente. Un cero conserva el tipo entero en `mixed` y tras `await`. Un byte nulo en el comando produce `-1`. |
| `System::load_driver(ruta,[nombre])` | Bool al cargar DLL/SO/dylib ABI C v1; depende de plataforma/build. |
| `System::driver_call(nombre,metodo,[args])` | Resultado JSON decodificado, texto o null ante error. |
| `System::log(mensaje)`, `sleep(segundos)`, `now([días])` | Log, espera entera y fecha textual delegada a `now("Y-m-d H:i:s", días)` de la biblioteca Joss. |
| `Plugin::platform()`, `path(nombre,ruta)` | Plataforma os-arch y ruta de recurso; rutas inválidas pueden lanzar. |
| `Plugin::call(nombre,metodo,[args])`, `stream(nombre,metodo,[args,callback])` | Puente al plugin; resultados polimórficos y error map/null según ruta. [Plugins](PLUGINS.md). |
| `new Process(comando,[arrayArgs])` | Prepara proceso; requiere permiso. start() → bool; wait() → exit code o -1; kill() → bool; pid() → entero; stdin(texto) → instancia; stdout_chan()/stderr_chan() → channels. Drena salidas para evitar bloqueo. |
| `Cron::schedule(nombre,expresion,callback)` | Registra tarea; cron de minutos con gramática limitada y estado local. |
| `Task::on_request(nombre,intervalo,callback)` | Actualmente inicia goroutine al llamar; intervalo no se utiliza. No promete ejecución por cada petición. |

Para coordinación y cierre de canales lee [concurrencia](CONCURRENCIA.md).
Los recursos externos no son serializables como datos ordinarios del lenguaje.

## Identidad, traducción y publicación

Auth, AuthLoginResult, MFA y TwoFactor se explican en
[autenticación](AUTENTICACION.md): necesitan contexto, tablas y una política de
autorización de la aplicación.

`Lang::get(clave,[reemplazos])` devuelve traducción; `set(locale)` cambia locale;
`locale()` consulta actual y `locales()` enumera disponibles. Los archivos
de idioma se cargan por infraestructura de i18n. La traducción no se obtiene
de la red automáticamente.

`SEO::title(texto)`, `description(texto)`, `keywords(textoOArray)`,
`canonical(url)`, `og(propiedad,contenido)` y `meta(nombre,contenido)`
actualizan metadatos; `render()` produce HTML. **SEO::twitter no está registrado**:
usa meta para nombres twitter:*.

`Sitemap::add(url,[lastmod,changefreq,priority])` o `add(mapa)`, `exclude(rutaOArray)`,
`generate()`, `xsl()` generan XML/XSL. `provider(callback)` registra un proveedor
dinámico de URLs. Véase [SEO y sitemap](SEO_SITEMAP.md).

`IndexNow::key([clave])`, `enabled()`, `keyLocation([base])` y `submit(urls,[clave])`
permiten indexación instantánea en tiempo real hacia Bing y Yandex. El comando
`joss indexnow generate` configura la clave automáticamente en el entorno.

La lista cerrada del [catálogo](CATALOGO_NATIVO.md) permite comprobar qué APIs
están disponibles. La presencia de una función Go, un comentario o una sugerencia
del editor no basta para convertirla en método público.
