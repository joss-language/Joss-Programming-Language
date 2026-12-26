# Configuration

[Index](README.md)

With `env.joss`, `joss build` encrypts the configuration and embeds `env.enc` in the executable. When building for the current machine without a key variable, Joss generates a random per-project key in `.joss-env-keys` under the user profile. The executable reads it automatically before starting the application. Keep this directory private. If the key is lost, rebuild from the original file.

For deployment to another machine, set `JOSS_ENV_KEY` or `JOSS_MASTER_KEY` at build time and startup. The first takes precedence. Distribute the key separately. Projects using only `.env`, cross-compilation and `joss build web` require an explicit key. The web package stores `build/env.enc`. A missing or incorrect key prevents startup.

The program uses the authenticated configuration in the package. In development without a package, it uses the first nonempty file it finds. It checks `env.joss` and `.env` in the working directory, followed by `../env.joss` and `../.env`.

Each line contains a key and a value separated by the first `=`. Lines starting with `#` and lines without a separator are ignored. The last occurrence of a key wins. A nonempty process variable takes precedence over the file. `System::env("KEY", "default")` preserves an explicitly empty file value and uses the default when the key is absent.

```env
APP_ENV="development"
APP_URL="https://127.0.0.1:8443"
PORT="8443"
PREFIX="js_"
JWT_SECRET="secreto-largo-y-unico"
APP_KEY="clave-larga-y-unica"
```

`PREFIX` is the sole key for the table prefix. Retired aliases (`DB_PREFIX`, `DB_CONNECTION`, `DB_DRIVER`, `DB_MOTOR`, `DB_DATABASE`, `DB_USERNAME`, `DB_PASSWORD`, `DEBUG`, `CORS_ALLOWED_ORIGINS`, `SMTP_*`, `TWITTER_CLIENT_*`, `JOSS_PORT`, `HOST`, `JOSS_HOST`) are no longer accepted. The server bind host is chosen automatically (`127.0.0.1` in development/hot-reload/desktop and `0.0.0.0` in production/standalone).

## Databases

SQLite:

```env
DB="sqlite"
DB_PATH="database.sqlite"
```

With MySQL, PostgreSQL or SQL Server, `joss build` and the web package skip automatic copying of `database.sqlite`, `database.sqlite-wal` and `database.sqlite-shm`. The remote database stays on its server. For local SQLite, the copy of the default database remains outside the executable. Native builds preserve files from previous builds.

MySQL uses port 3306 when `DB_HOST` does not include it:

```env
DB="mysql"
DB_HOST="127.0.0.1:3306"
DB_NAME="mi_app"
DB_USER="usuario"
DB_PASS="secreto"
```

For full MySQL authentication with `caching_sha2_password`, set `DB_MYSQL_RSA_MODULUS_FILE` to a file containing the 512 hexadecimal characters of the server RSA-2048 public modulus (exponent 65537). Obtain the modulus through a trusted channel and provide the file to the client. RSA-OAEP protects the password exchange. With `DB_SSLMODE=verify-full`, MySQL protects both authentication and SQL traffic with TLS.

PostgreSQL uses port 5432. The native driver supports `DB_SSLMODE=disable`, the default on loopback. Use `DB_SSLMODE=verify-full` to require TLS and verify the server.

```env
DB="postgres"
DB_HOST="127.0.0.1:5432"
DB_NAME="mi_app"
DB_USER="usuario"
DB_PASS="secreto"
DB_SSLMODE="disable"
```

The aliases `postgresql` and `pgx` are also normalized to PostgreSQL.

Microsoft SQL Server uses port 1433. Use `DB_ENCRYPT=verify-full` for TDS 7.4 over TLS 1.2, `DB_ENCRYPT=strict` for TDS 8.0 over TLS 1.3, or `DB_ENCRYPT=disable` for TDS 7.4 on loopback.

```env
DB="sqlserver"
DB_HOST="127.0.0.1:1433"
DB_NAME="mi_app"
DB_USER="sa"
DB_PASS="secreto"
DB_ENCRYPT="disable"
```

The aliases `mssql` and `mssqlserver` are also normalized to SQL Server.

For these TLS connections, set `DB_SSLROOTCERT` to a PEM or DER CA certificate. Set `DB_HOST` to the DNS name, IPv4, or IPv6 address from the server SAN. To include the port with an IPv6 address, use `[2001:db8::99]:5432`. The server must offer TLS 1.3 with `TLS_CHACHA20_POLY1305_SHA256`, X25519 or P-256, and an RSA-2048 certificate signed with SHA-256. The TDS 7.4 path uses `TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256` or `TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256` and requires the extended master secret extension. Both TLS versions use the same certificate profile.

## Server and sessions

```env
SESSION_DRIVER="file"
SESSION_FILE="storage/sessions.json"
RATE_LIMIT_REQUESTS="120"
RATE_LIMIT_WINDOW_SECONDS="60"
TLS_CERT_FILE="certs/fullchain.pem"
TLS_KEY_FILE="certs/private.key"
CORS_WEB="https://app.example.com"
```

- `file` is the default session driver and persists reboots.`memory` is explicitly volatile.
- `SESSION_DRIVER="redis"` stores web sessions in Redis instead of disk.
- `SESSION_TTL_SECONDS`, `SESSION_GUEST_TTL_SECONDS`, `SESSION_MAX_ENTRIES`, and `SESSION_SECURE` control session expiration, in-memory entry limits, and the cookie `Secure` flag.
- `JWT_TTL_SECONDS` sets JWT token expiration in seconds.
- `TRUST_PROXY="true"` enables reading the real client IP from `X-Forwarded-For` behind a reverse proxy.
- `JOSS_HTTP_WORKERS` sets the number of concurrent HTTP workers; `JOSS_HTTP_SERIAL="1"` forces serial request handling.
- `JOSS_DEBUG_ROUTES="1"` prints detailed registered route information at startup.
- TLS certificate and key must be configured together.
- `CORS_WEB=*` allows any origin without credentials;a comma separated list creates an exact whitelist.

## Observability and memory

- `JOSS_VERBOSE_METRICS="1"`: always prints the full telemetry line (CPU/RAM/GC/SQL/HTTP) and periodic `[CPU]` windows even when there are no anomalies. Without it, logs stay compact and emit structured JSON automatically only on anomalies or `5xx` errors.
- `JOSS_MEM_PROFILE="1"`: enables detailed memory profiling.
- `MEMORY_WARN_MB`: MiB threshold for emitting memory usage warnings.
- `MEMORY_AUTO_TRIM_MB`: MiB threshold for triggering automatic memory trimming.

## Storage (OCI), Mail, OAuth, and IndexNow

- **Storage**: `STORAGE` (`local` or `OCI`). For OCI Object Storage: `OCI_REGION`, `OCI_NAMESPACE`, `OCI_BUCKET_NAME`, `OCI_TENANCY_ID`, `OCI_USER_ID`, `OCI_FINGERPRINT`, `OCI_PRIVATE_KEY_PATH`, and `OCI_PUBLIC_URL`.
- **Mail (SMTP)**: `MAIL_HOST`, `MAIL_PORT`, `MAIL_USERNAME`, `MAIL_PASSWORD`, and `MAIL_FROM_ADDRESS`.
- **Social OAuth**: `GOOGLE_CLIENT_ID`, `GITHUB_CLIENT_ID`, `FACEBOOK_CLIENT_ID`, `APPLE_CLIENT_ID`, `MICROSOFT_CLIENT_ID`, `TWITCH_CLIENT_ID`, `YAHOO_CLIENT_ID`, `X_CLIENT_ID`, and their corresponding `*_CLIENT_SECRET` keys.
- **IndexNow**: `INDEXNOW_KEY` and `INDEXNOW_ENDPOINT`.
- **CLI and plugins**: `JOSS_LANG`, `JOSS_LOG_FILE`, `JOSS_PUB_CACHE_DIR`, `JOSS_PLUGINS_PATH`, and `PUB_REGISTRY_URL`.

## Redis and Distributed Cache

Joss includes a native Redis client with auto-connection and session support:

```env
# Opción A: URL completa estándar
REDIS_URL="redis://default:password@127.0.0.1:6379/0"

# Opción B: Variables individuales (puerto 6379 y DB 0 por defecto)
REDIS_HOST="127.0.0.1"
REDIS_PORT="6379"
REDIS_USER="default"
REDIS_PASSWORD="password"
REDIS_DB="0"
```

- If `REDIS_URL` or `REDIS_HOST` are present, the class `Redis::set()` , `Redis::get()` , etc.It auto-connects on the first call.
- `SESSION_DRIVER="redis"` automatically uses these credentials.

## Processes and plugins

- `ALLOW_SYSTEM_RUN=true` enables `System::Run()`. The command is copied as UTF-8. If it contains a NUL byte, the call returns `-1` without starting the process.
- `JOSS_PLUGIN_SIGNING_KEY` allows selecting an existing Ed25519 private key to compile JP.If not specified, Joss generates and manages one key automatically per plugin under `~/.joss/keys/` .
- `.jp` plugins run directly in memory (VM and AST Engine bytecode), with access to the `r.Env` environment map according to their executor;this does not constitute an operating system sandbox.

## Security, Error Pages and Deception Mode

```env
APP_DEBUG="false"
SECURITY_DECEPTION="true"
```

- **Native Error Pages**: Instead of plain text, Joss serves integrated visual error pages with modern design (animated SVG, status code and home navigation).You can customize views per project in `app/views/errors/{status}.joss.html` (for example `errors/404` or `errors/500` ).If the client sends `Accept: application/json` or requests routes under `/api/` , it automatically responds with a structured JSON.
- **Deception Mode ( `SECURITY_DECEPTION="true"` )**: Obfuscates unauthorized or prohibited access (codes `403 Forbidden` and `401 Unauthorized` ) by responding to the client with `404 Not Found` .To the attacker or external scanner the resource appears non-existent, while the server console logs the actual event with the prefix `[SECURITY DECEPTION]` and the client IP for audit.
- **Internal Error Protection ( `APP_DEBUG="false"` )**: Prevents leakage of stack traces, file paths or source code in the event of uncontrolled internal exceptions (code 500), displaying a safe generic message and sending detailed diagnostics to the console logs.

Do not publish environment files or private keys.

## Database CLI

```bash
joss change db mysql
joss change db sqlite
joss change db postgres
joss change db prefix app_
```

The `joss change db migrate` interactive migration continues to focus on preparing a new MySQL server.The runtime, CRUD, migrations and Schema Builder do work with adapters for four engines, with differences per operation.
