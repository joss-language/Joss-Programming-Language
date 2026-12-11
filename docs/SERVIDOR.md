# Servidor HTTP

[Índice](README.md) · Antes: [proyecto web](PROYECTO_WEB.md) · Después: [HTTP](CONTROLADORES.md)

El servidor convierte rutas Joss en respuestas HTTP. Requiere un proyecto web
con `main.joss`, rutas y `Server::start()`.

`joss server start` supervisa el proceso del servidor. Al pulsar `q` o `Ctrl+C`,
detiene el proceso hijo y libera sus sockets; si el proceso termina por un error
de inicio (por ejemplo, porque el puerto está ocupado), el supervisor también
sale en lugar de quedarse esperando.

```bash
joss server start
```

El puerto predeterminado del runtime es 8000. La plantilla generada escribe
`PORT="80"` en `env.joss`, por lo que esa aplicación usa 80 hasta que lo cambies.

Antes de compilar el proceso nativo, el supervisor abre la base configurada,
crea de forma idempotente las tablas internas de migraciones, Auth, MFA y Cron,
y ejecuta las migraciones pendientes del proyecto. Un proyecto nuevo usa
`DB="sqlite"` y `DB_PATH="database.sqlite"`, por lo que sus datos se conservan
localmente desde el primer arranque. Si la conexión persistente falla, el
servidor no arranca ni sustituye silenciosamente la base por memoria. Cambiar
después a MySQL, PostgreSQL o SQL Server conserva el mismo flujo de migraciones.

## Capacidades

- Archivos estáticos de `public/` servidos directamente en la raíz `/` (sin prefijo `/public/`) y recursos dinámicos (CSS/SCSS compilado en caché efímera y JS) bajo `/assets/`.
- Hot-reload quirúrgico de estilos (`.scss`/`.css`), scripts (`.js`), vistas HTML (`.joss.html` sin reiniciar el servidor cuando cambia el marcado estático) y lógica `.joss` con compilación JIT rápida. Los fragmentos HTML estáticos se guardan atómicamente como texto en `assets/.joss_cache/views/` y el runtime Joss los recompone con las expresiones dinámicas de la vista.
- CSRF, CORS, headers de seguridad y WebSockets.

  Las solicitudes web que modifican datos pueden enviar el token CSRF de la sesión en el campo `_token` o en el encabezado `X-CSRF-Token`. Si el campo contiene un valor, el servidor lo verifica primero.

- Sesiones persistentes en archivo por defecto, o drivers `memory` y `redis`.
- La cookie canónica de sesión es `joss_session`; se acepta `JOSS_SESSION` por compatibilidad.
- `HttpRequestParser` en `std/http/request.joss` es la fuente canónica para método, ruta/query, headers, cookies y campos de formularios URL-encoded o JSON. El intérprete invoca ese parser al recibir una petición cruda.
- El servidor AOT ya despacha por método y ruta, pero la ejecución nativa del parser Joss aún requiere paridad de operaciones de strings y mapas; el soporte de formularios en AOT no está completo.
- `Auth::check`, `Auth::guest` y el middleware web comparten la identidad de sesión; el token de acceso `joss_token` puede reconstruirla en cada petición.
- Rate limit por IP configurable con `RATE_LIMIT_REQUESTS` y `RATE_LIMIT_WINDOW_SECONDS`.
- HTTPS/WSS directo mediante `TLS_CERT_FILE` y `TLS_KEY_FILE`.
- Timeouts HTTP: lectura 15 s, escritura 15 s e inactividad 60 s.

```env
PORT="8443"
SESSION_DRIVER="file"
RATE_LIMIT_REQUESTS="120"
RATE_LIMIT_WINDOW_SECONDS="60"
TLS_CERT_FILE="certs/fullchain.pem"
TLS_KEY_FILE="certs/private.key"
```

En despliegues públicos todavía puedes usar un proxy inverso para compresión, balanceo y renovación automática de certificados.

El servidor inicia o recupera `joss_session` en cada ruta dinámica y pasa sus datos al despacho. Con `SESSION_DRIVER="database"`, el servidor guarda sesiones en `http_sessions`, con el prefijo de tablas del proyecto, usando la conexión activa de GranDB. Joss Native admite SQLite y MySQL/MariaDB para este controlador. Una aplicación puede llamar `Session::useDatabase()` antes de iniciar el servidor para elegir el controlador de base de datos incluso si el entorno declara otro.

La base conserva los tipos del mapa de sesión y aplica `SESSION_TTL_SECONDS`. Las sesiones caducadas se rechazan en cada lectura y sus filas se eliminan al arrancar y periódicamente mientras el servidor atiende tráfico. El cambio desde `file` inicia sesiones nuevas. El servidor solo utiliza la tabla SQL en modo `database`.

En modo `database`, la navegación anónima y la preparación de CSRF no crean filas en `http_sessions`. Al completar el inicio de sesión, Joss cambia el identificador y guarda la sesión autenticada. Al cerrar sesión, elimina esa fila.

El estado temporal de pasos previos al inicio de sesión, como los desafíos de dos factores y los mensajes flash, se conserva en la memoria acotada del servidor durante 600 segundos por defecto. `SESSION_GUEST_TTL_SECONDS` ajusta ese plazo. Si existen varias réplicas, el proxy debe mantener la afinidad durante esos pasos.

Joss genera identificadores de sesión con entropía del sistema operativo. Si la cookie tiene un formato anterior o señala una sesión inexistente, caducada o ilegible, el servidor emite un identificador nuevo y descarta la cookie de autenticación anterior. La petición continúa como una visita anónima. Las filas antiguas se eliminan al caducar.

En el dispatcher nativo, el mapa de sesión viaja como parámetro oculto por las llamadas IR de cada petición; no se guarda en un global compartido. Las políticas `Session::get`, `put`, `has` y `forget` están escritas en Joss; usan operaciones genéricas `MapGet`, `MapSet` y `MapDelete` del IR, compartidas por los emisores AMD64 y ARM64.
