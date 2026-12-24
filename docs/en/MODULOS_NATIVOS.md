# Native classes and built-in services

[Index](README.md) · [Global functions](FUNCIONES_GLOBALES.md) · [Complete catalog](CATALOGO_NATIVO.md)

A native class provides operations implemented in Go. Registered when preparing
the runtime; does not require imports. A facade uses `Clase::metodo(...)`; an object
with state use `$objeto->metodo(...)`. The catalog lists **each registered name,
its published return and the source handler**. This guide explains contracts and context;
Catalog aliases inherit the contract from their main name unless indicated debt.

Parameters in square brackets are optional in the reference notation.
Many APIs return null/false or print an error instead of throwing an exception.
That the parser accepts a native call does not demonstrate correct arity: missing
parameter metadata in part of the library.

`Request` policy lives in the Joss owners in `std/http/request.joss`:
`all`, `except`, `cookie`, `header`, `root`, `method`, `isMethod`, `path`,
`url`, `uri`, `ip`, `userAgent`, `bearerToken`, `has`, `file`, and `hasFile` are derived from `Request::input`.

On AMD64 and ARM64, `request` and `Request::input` read the same Joss context in `std/http/session_host.joss`. The default applies only to missing keys. Explicit `null`, `false` and `0` values are preserved. Each task holds its own request and session. Cleanup releases those references and clears flash data, the session error and the CSRF token before resetting the arena. `Request::header` returns `""` when the header is absent.

## Utilities without external services

| Class and signature | Result, errors and example |
|---|---|
| `Math::random(min,max)` | inclusive integer; requires two valid int and range; Inverted range can cause panic. Not cryptographic. Ex.: Math::random(1,6). |
| `Math::floor(n)`, `ceil(n)`, `abs(n)` | float result for convertible numeric inputs; They are not equivalent in type to the floor/ceil global helpers. |
| `UUID::generate()`, `v4()` | Textual UUID v4 identifier generated with operating-system entropy. Temporary entropy memory is released on every call. |
| `JSON::parse(texto)`, `decode(texto)` | Decoded value or null; JSON numbers are floats, not arbitrarily precise integers. |
| `JSON::stringify(valor)`, `encode(valor)` | Compact JSON or "" on failure. |

`json_decode(texto)`, `JSON::parse(texto)`, and `JSON::decode(texto)` share the
canonical parser in `std/json/decoder.joss`. It accepts objects, arrays,
literals, numbers, and Unicode escapes, including surrogate pairs. The
interpreter, JIT, and AOT call the same parser when the argument has the static
type `string`. Native emission still drops dynamic `mixed` value tags, so
dynamic arguments and reading strings from JSON objects do not yet have full
JIT/AOT parity. It also rejects unescaped U+0000–U+001F control characters
inside JSON strings.
| `Markdown::toHtml(texto)`, `readFile(ruta)` | Rendered HTML; readFile requires filesystem capability. It does not replace route authorization or sanitization of untrusted content. |
| `new Stack()` → `push(valor)`, `pop()`, `peek()` | Stack: last in, first out. pop does remove; void returns null. |
| `new Queue()` → `enqueue(valor)`, `dequeue()`, `peek()` | Queue: first in, first out. dequeue removes; void null. |
| `new Exception(mensaje,[codigo])` → `getMessage()`, `getCode()` | Error object with fields; default code 0. Does not itself generate a JOSS diagnostic. |
| `FileStream::open(ruta, modo)` | Binary or text file stream (`read`, `write`, `seek`, `size`, `close`); requires filesystem capability. |
| `StreamReader::open(fuente)` | Line-by-line or full stream reader (`readLine`, `readToEnd`, `close`); requires filesystem capability. |
| `StreamWriter::open(destino, append)` | Stream writer (`write`, `writeLine`, `flush`, `close`). Writes return the byte count, including the newline added by `writeLine`. Requires filesystem capability. |
| `Socket::tcp(host, puerto)`, `listen(...)` | TCP client/server network sockets (`connect`, `listen`, `accept`, `send`, `receive`, `close`); require network capability. |
| `DateTime::now()`, `parse(texto)`, `create(...)` | Object-oriented dates and times (`format`, `timestamp`, `iso`, `add`, `sub`, `diff`). |
| `DateInterval::days(n)`, `hours(n)`, ... | Time intervals for arithmetic operations on `DateTime`. |
| `new Mutex()`, `new RWMutex()`, `new WaitGroup()` | Thread-safe concurrency synchronization primitives (`lock`, `unlock`, `add`, `done`, `wait`). |

`FileStream::seek` returns the absolute byte position after moving the cursor. A reader or writer opened on a `FileStream` shares its cursor. Closing the adapter leaves the original file open. `readLine()` returns `""` for a blank line and `null` at end of file. It preserves a final line without a line break.

`DateTime::create` and zone-less `DateTime::parse` use UTC. In an ISO date with `T`, the suffix `Z` denotes UTC. An offset such as `+05:30` or `-03:30` is preserved by `iso()` and date arithmetic. `timestamp()` represents the same instant in Unix seconds. `DateTime::now()` uses the local offset.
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
`Markdown::readFile` and `Markdown::toHtml` use the same Joss renderer on x86-64 and ARM64. On Linux ARM64, `joss run` executes programs that render Markdown as linked native binaries.

## HTTP outgoing

An HTTP client requests information from another server; Router responds to requests
that come to your application. Don't confuse them.

| Http Signature | Return and behavior |
|---|---|
| `get(url,[headers])`, `delete(url,[headers])` | Body string; error may look like "". Timeout 15 seconds. |
| `post/put/patch(url,[datos,headers])` | String body. Map is serialized to JSON, or form if Content-Type indicates it. |
| `head(url,[headers])`, `options(url,[headers])` | Map of first headers by name; empty in the face of certain errors. |
| `json(metodo,url,[datos,headers])` | Decoded JSON value; errors can be converted to map error.message. Timeout 30 seconds. An HTTP 4xx with valid JSON still returns that JSON. |
| `request(metodo,url,[opciones])` | status map, status_text, body, headers, success; may include json or error. success requires 2xx. |

Request options: `headers` and `query` as maps; priority body
`body`, then `json`, then `form`; `timeout` in seconds (15 if <=0);
`follow_redirects` bool, true by default. The json key is decoded
automatically only when the body starts with { or [. A network failure
gives status 0 and error, not a successful HTTP response.

Contextual Fragment: Requires a server listening at that address.<!-- joss-check: necesita servicio HTTP local -->
```joss
var $respuesta = Http::request("GET", "http://127.0.0.1:8080/saludo/Ana", {"timeout": 3})
$respuesta["success"] ? {
    print($respuesta["body"])
} : {
    print("No se pudo consultar el servicio")
}
```
`Http::query` has internal code but is **not registered**. Use
`Http::request("QUERY", url, opciones)` if the server supports that method.

## Server, request and response

`Server::start()` handles concurrent requests to the same route without requiring `async` in the handler. A second request can complete while the first waits. With one CPU there are two serving tasks and the scheduler switches work when one suspends. If all tasks are busy, the next request waits. Use `async` to start independent operations within a request.

Each request inherits the `Sitemap` entries, exclusions and providers registered at startup. The server discards changes made by the handler when the request ends. A WebSocket subscribes with `$ws->subscribe($canal)` and leaves with `$ws->unsubscribe($canal)`. An HTTP handler in the same process can call `WebSocket::publish($canal, $mensaje)` to notify those subscribers. Check permissions before subscribing or publishing.

The HTTP and WebSocket connection table grows on demand without a fixed Joss cap. Memory, available descriptors and operating system limits determine actual capacity. Incomplete messages release workers while waiting for data. HTTP headers are limited to 64 KiB and bodies to 8 MiB. Incomplete requests expire after 30 seconds. Handlers use a bounded worker pool. Each HTTP request or WebSocket event using GranDB opens its own connection on demand and closes it when finished. Transactions must complete within that event. Use a file to share SQLite data across requests. Each `:memory:` connection creates a separate database. Set `JOSS_HTTP_SERIAL=1` to process events serially.

There is no default per-IP request quota. Setting a positive `RATE_LIMIT_REQUESTS` applies a quota to HTTP requests and WebSocket handshakes. The default window is 60 seconds. Messages on established connections do not count toward this quota.

| Class | Contracts |
|---|---|
| `Router` | get/post/put/patch/delete/head/options/query(path,handler); any(path,handler); match(methods, path, handler); api(path,handler); ws(path,handler). Register routes; does not make outgoing requests. group(name,callback), middleware(name), registerMiddleware(name,callback), end() manage middleware. See [HTTP](CONTROLADORES.md) and [middleware](MIDDLEWARE.md). |
| `Request` | input/post(key,[default]) get combined data; all() and except(arrayClaves) return a map filtered by a specific list of internal fields. They are not validation or a list of allowed fields. |
| `Request` | file(key) → map with content or null; hasFile/hasfile(key) → bool; these accessors are derived from `Request::input` in Joss. `has(key)` requires a value other than null and "". |
| `Request` | cookie(key,[default]), header(key), root(), method(), isMethod/ismethod(verb), path(), url(), uri(), ip(), userAgent/useragent(), bearerToken/bearertoken(). Policy lives in `std/http/request.joss`; `header` returns `""` when absent and `uri` prefers `_uri` before `path`. `url` returns the path and does not promise an absolute URL. Without context several return defaults. |
| `Response` | json(data,[status=200]), error(message,[status=400]), redirect(url,[status=302]), back(), raw(body,[status=200,mime,headers]), stream(callback), download(path,[name]). return WebResponse; download and stream are resolved when dispatching HTTP. |
| `Redirect` | to(url,[status=302]) → WebResponse. |
| `WebResponse` | with(key,value) add flash; withCookie(name,value), withHeader(name,value), status(code) mutate and return the same response. |
| `Session` | get(key), put(key,value), has(key), forget(key), all(). No session injected returns null; does not log in by calling the facade. |
| `View` | render(name,[map]), exists(name), share(key,value) or share(map). See [views](VISTAS.md). |
| `Stream` | Object received by SSE callback: send(data) or send(type, data), close(). Without a valid writer it doesn't work. |
| `WebSocket` | send(message), onMessage(callback), onClose(callback), subscribe(channel), unsubscribe(channel), publish(channel, message), subscriberCount(channel), broadcast(message), close(). Local hub to the process; [full contract](WEBSOCKETS.md). |
| `Server` | start() requests server mode from the host; It is not a new standalone listener in any context. spawn(name, command, port) launches auxiliary process and registers proxy according to configuration; needs execute permission. |
| `Middleware`, `Migration` | Registered base classes without public native methods; Framework conventions, not type system interfaces. |

In uploads use `$archivo["content"]`. For binaries use raw with MIME and
Suitable Content-Disposition, or download for file. The normal HTML body
can receive hot reload in development.

## Data, state and storage

| Class and signatures | Return, context and errors |
|---|---|
| `GranDB` | Builder and SQL operations: [full reference](MODELOS.md). Requires DB configured. || `Schema`, `Blueprint` | Table/column changes: [Schema Builder](SCHEMA_BUILDER.md). Names like integer, double, and boolean are valid SQL methods, not Joss type aliases. |
| `SQLite::open(ruta)`, `query(sql,[bindings])`, `close()` | Native SQLite connection; open/close bool, query collection or null and error printing. Maintain connection to the instance. |
| `Cache::put(clave,valor,[segundos=60])` | Global cache in process memory; true or null for invalid arguments. Non-persistent. |
| `Cache::get(clave,[default])`, `has(clave)`, `forget(clave)` | get returns value/default/null. Expired entry returns null even if default was delivered. have bool; forget true/null. |
| `Redis::connect(host,[password,db])` | Sets host:port for the client. Without manual configuration it uses REDIS_HOST, REDIS_PORT, REDIS_USER, REDIS_PASSWORD and REDIS_DB. Sessions always use the environment. |
| `Redis::set(clave,valor,[ttl])`, `get(clave)`, `has(clave)` | Native RESP2. get preserves bytes, including the empty string, and returns null for missing keys or errors. TTL in seconds. |
| `Redis::del(clave)`, `forget(clave)`, `ttl(clave)`, `flush()` | Clear, TTL in seconds (-1 no expiration, -2 absent); flush flushes the current Redis DB. |
| `UserStorage::put(token,nombre,contenido)` | Bool; local storage/OCI selected by environment; requires configuration and internal tables. |
| `UserStorage::get(token,nombre)`, `getToFile(token,nombre,destino)`, `delete(token,nombre)` | String/null, bool and bool respectively. Token can be user with user_token. |
| `UserStorage::path([ruta])` | Local route under storage; does not download OCI objects. |

The standard library signs OCI requests from Joss. Signing uses `libcrypto.so.3` on Linux and CryptoAPI on Windows.

`Zip::extract(archivo,destino)` — In `run` and `build`, Joss Native extracts single-volume ZIP32 files with ASCII names and stored or DEFLATE entries. It requires a new destination with an existing parent. Limits are 4096 entries, 128 MiB per file and 512 MiB total. Discard partial output on false.

Do not use a cache as the only copy of irreplaceable information. A saved map
in Cache can still share its content: the concurrent container does not
automatically makes all stored values safe.

## System, plugins and tasks

`Memory::gcStats()` reports reclaimed objects (`objects_reclaimed`) and reclaimed bytes (`bytes_reclaimed`) separately. In native execution, `bytes_reserved` measures memory held by the GC heap, `bytes_reusable` measures the capacity of freed objects, and `bytes_released` counts bytes cumulatively returned to the platform allocator. `Memory::rss()` measures the process, and `Memory::arenaUsed()` reports active arena usage without walking its chunks.

In native execution, `worker_capacity` reports the number of logical CPUs detected by the runtime on its first successful query. Linux uses the main thread’s affinity. On Windows with multiple processor groups, the process mask may cover only the primary group. This capacity is independent of the number of active threads or tasks.

Several tasks can await the same `Future`. The task publishes its result and notifies each waiter, including in programs without `cancel`. If the task has a dedicated thread, a single thread joins it and releases its native resource.

In native execution, `$socket->send($texto)` returns the number of bytes written in one attempt. A partial write can end inside a UTF-8 character. HTTP, WebSocket and TLS resume at the next unsent byte. `$socket->receive($limite)` can return fewer bytes than requested. It preserves embedded zeros and uses 4096 bytes when the limit is zero or negative.

On Linux and Windows, `cancel` wakes a blocked plain TCP read inside an `async` task. If cancellation wins the wait, `await` propagates `ExecutionCancelled`. The connection stays open and another task can read from it.

`thread_handles` counts native thread resources still held by a `Future`. The runtime releases them when `await` completes or when it collects an unreachable `Future` whose thread has exited.

Each closure instance carries its own capture environment. The native call passes that environment directly to the compiled function.

Each native thread has its own allocation state. A task uses the managed heap until it opens an arena of its own. When a request starts an `async` task, the GC takes ownership of the request blocks at request close. Captures and results can keep references into those blocks.

`await` returns a task result as `mixed` and preserves the value type. A boolean result retains its identity in strict comparisons.

An uncaught exception on the entry thread ends execution with status 1. In the Windows in-memory JIT, a failing task records the error and `await` ends execution with that status after joining the thread. On POSIX targets, `joss run` executes programs that use `async` through a linked native binary to resolve threading functions.

`try/catch` handlers live on the stack of the thread that installed them. Leaving a `try` via `return`, `break` or `continue` removes the handlers for the scopes being exited.

`JossArena` reserves its first chunk on allocation. On reuse, it clears previously used memory as it hands it out. `snapshot($handle)` returns a `JossBytes` copy independent of the explicit arena or `null` if the handle has expired or belongs to another arena.

At request completion, the runtime checks the persistent heap threshold. On a WebSocket upgrade, it keeps the route in the managed heap and resets the HTTP arena before calling the handler and reading frames. The collector validates root ranges before marking and traverses the graph with an address index and a queue of live objects. The entry thread can collect when every active task has published its stack and roots while waiting safely in `sleep`, `usleep`, `await` or `Socket::accept`. Tasks also publish roots during TCP and TLS reads of text and bytes. The collector retains the receive buffer and treats it as bytes without references. Tasks withdraw their roots before resuming. Collection is deferred if a task is still running or has an active arena. `Memory::gcStats()` reports the number of tasks at a safe wait in `parked_threads`.

The `memory` session driver keeps a snapshot per session, releases the previous snapshot on save, and removes expired sessions on read. `SESSION_MAX_ENTRIES` bounds the store and favors the most recently used sessions.

With `MEMORY_WARN_MB`, the server warns when RSS reaches the limit in MiB. It warns again after observing a recovery below the limit and another crossing. The optional `MEMORY_AUTO_TRIM_MB` limit requests one trim per crossing.

| Signature | Contract |
|---|---|
| `System::env(clave,[default])` | Value of r.Env or default. |
| `System::Run(comando)` | Native execution passes a trusted command to the system shell and returns an `int`. Windows returns the exit code and POSIX returns the raw wait status. For `exit 7` these are `7` and `1792` respectively. Zero remains an integer in `mixed` and after `await`. A null byte in the command returns `-1`. |
| `System::load_driver(ruta,[nombre])` | Bool when loading DLL/SO/dylib ABI C v1; depends on platform/build. |
| `System::driver_call(nombre,metodo,[args])` | Decoded JSON result, text or null on error. |
| `System::log(mensaje)`, `sleep(segundos)`, `now([días])` | Log, integer wait and textual date delegated to the Joss library's `now("Y-m-d H:i:s", días)`. |
| `Plugin::platform()`, `path(nombre,ruta)` | os-arch platform and resource path; Invalid routes can launch. |
| `Plugin::call(nombre,metodo,[args])`, `stream(nombre,metodo,[args,callback])` | Bridge to plugin; polymorphic results and map/null error depending on route. [Plugins](PLUGINS.md). || `new Process(comando,[arrayArgs])` | Prepare process; requires permission. start() → bool; wait() → exit code or -1; kill() → bool; pid() → integer; stdin(text) → instance; stdout_chan()/stderr_chan() → channels. Drain outlets to avoid blockage. |
| `Cron::schedule(nombre,expresion,callback)` | Register homework; minute cron with limited grammar and local state. |
| `Task::on_request(nombre,intervalo,callback)` | Currently starts goroutine when calling; interval is not used. It does not promise execution for each request. |

For coordination and closure of channels read [concurrency](CONCURRENCIA.md).
External resources are not serializable like ordinary language data.

## Identity, translation and publication

Auth, AuthLoginResult, MFA and TwoFactor are explained in
[authentication](AUTENTICACION.md): need context, tables and a policy
authorization of the application.

`Lang::get(clave,[reemplazos])` return translation; `set(locale)` changes locale;
`locale()` queries current and `locales()` lists available ones. The files
language are loaded by i18n infrastructure. The translation is not obtained
from the network automatically.

`SEO::title(texto)`, `description(texto)`, `keywords(textoOArray)`,
`canonical(url)`, `og(propiedad,contenido)` and `meta(nombre,contenido)`
update metadata; `render()` produces HTML. **SEO::twitter is not registered**:
use meta for twitter names:*.

`Sitemap::add(url,[lastmod,changefreq,priority])` or `add(mapa)`, `exclude(rutaOArray)`,
`generate()`, `xsl()` generate XML/XSL. `provider(callback)` registers a dynamic
URL provider. See [SEO and sitemap](SEO_SITEMAP.md).

`IndexNow::key([clave])`, `enabled()`, `keyLocation([base])` and `submit(urls,[clave])`
enable real-time instant indexing to Bing and Yandex. The command
`joss indexnow generate` automatically configures the key in the environment.

The closed list of the [catalog](CATALOGO_NATIVO.md) allows you to check which APIs
are available. The presence of a Go function, a comment or a suggestion
of the editor is not enough to make it a public method.
