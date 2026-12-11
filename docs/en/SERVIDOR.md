# HTTP Server

[Index](README.md) · Before: [web project](PROYECTO_WEB.md) · After: [HTTP](CONTROLADORES.md)

The server converts Joss routes into HTTP responses. Requires a web project
with `main.joss`, routes and `Server::start()`.

`joss server start` supervises the server process. Pressing `q` or `Ctrl+C`
stops the child process and releases its sockets; if the process exits because
of a startup error (for example, a port is already in use), the supervisor
also exits instead of waiting indefinitely.

```bash
joss server start
```
The default runtime port is 8000. The generated template writes
`PORT="80"` in `env.joss`, so that application uses 80 until you change it.

Before compiling the native process, the supervisor opens the configured
database, idempotently creates the internal migration, Auth, MFA, and Cron
tables, and runs pending project migrations. A new project uses `DB="sqlite"`
and `DB_PATH="database.sqlite"`, so its data is stored locally from the first
startup. If the persistent connection fails, the server does not start or
silently replace the database with memory. Switching later to MySQL,
PostgreSQL, or SQL Server keeps the same migration flow.

## Capabilities

- Static files from `public/` served directly at the root `/` (without the `/public/` prefix) and dynamic resources (CSS/SCSS compiled in an ephemeral cache and JS) under `/assets/`.
- Surgical hot-reload for styles (`.scss`/`.css`), scripts (`.js`), HTML views (`.joss.html` without restarting the server when static markup changes) and `.joss` logic with fast JIT compilation. Static HTML fragments are written atomically as text under `assets/.joss_cache/views/`, and the Joss runtime recomposes them with the view's dynamic expressions.
- CSRF, CORS, security headers and WebSockets.

  Web requests that modify data can send the session's CSRF token in the `_token` field or the `X-CSRF-Token` header. If the field has a value, the server verifies it first.

- Persistent sessions in file by default, or `memory` and `redis` drivers.
- The canonical session cookie is `joss_session`; `JOSS_SESSION` remains accepted for compatibility.
- `HttpRequestParser` in `std/http/request.joss` is the canonical source for method, route/query, headers, cookies, and URL-encoded or JSON form fields. The interpreter invokes this parser when it receives a raw request.
- The AOT server dispatches by method and route, but native execution of the Joss parser still needs string and map operation parity; AOT form support is incomplete.
- `Auth::check`, `Auth::guest` and web middleware share one session identity; the `joss_token` access token can restore it on each request.
- Rate limit per IP configurable with `RATE_LIMIT_REQUESTS` and `RATE_LIMIT_WINDOW_SECONDS`.
- Direct HTTPS/WSS via `TLS_CERT_FILE` and `TLS_KEY_FILE`.
- HTTP Timeouts: reading 15 s, writing 15 s and inactivity 60 s.```env
PORT="8443"
SESSION_DRIVER="file"
RATE_LIMIT_REQUESTS="120"
RATE_LIMIT_WINDOW_SECONDS="60"
TLS_CERT_FILE="certs/fullchain.pem"
TLS_KEY_FILE="certs/private.key"
```
In public deployments you can still use a reverse proxy for compression, balancing, and automatic certificate renewal.

The server starts or resumes `joss_session` on each dynamic route and passes its data to the dispatcher. With `SESSION_DRIVER="database"`, the server stores sessions in `http_sessions`, with the project’s table prefix, through the active GranDB connection. Joss Native supports SQLite and MySQL/MariaDB for this driver. An application can call `Session::useDatabase()` before starting the server to select the database driver even when the environment specifies another driver.

The database preserves the types in the session map and applies `SESSION_TTL_SECONDS`. Reads reject expired sessions. The server deletes their rows at startup and periodically while serving traffic. Switching from `file` starts new sessions. The server uses the SQL table in `database` mode.

In `database` mode, guest browsing and CSRF preparation create no rows in `http_sessions`. Joss changes the session ID and stores the authenticated session on sign-in. It deletes the row on sign-out.

Pre-login state such as two-factor challenges and flash messages lives in bounded server memory for 600 seconds by default. `SESSION_GUEST_TTL_SECONDS` sets that lifetime. With multiple replicas, configure proxy affinity for those steps.

Joss generates session identifiers with operating-system entropy. When a cookie uses the old format or refers to a missing, expired, or unreadable session, the server issues a new identifier and discards the previous authentication cookie. The request continues as an anonymous visit. Old rows are removed when they expire.
In the native dispatcher, the session map travels as a hidden parameter through each request’s IR calls; it is not stored in a shared global. The `Session::get`, `put`, `has`, and `forget` policies are written in Joss and use the generic IR operations `MapGet`, `MapSet`, and `MapDelete`, shared by the AMD64 and ARM64 emitters.
