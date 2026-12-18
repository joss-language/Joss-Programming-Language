# Configuración

[Índice](README.md)

Con `env.joss`, `joss build` cifra la configuración y empaqueta `env.enc` dentro del ejecutable. Al compilar para el equipo actual sin variables de clave, Joss genera una clave aleatoria por proyecto en `.joss-env-keys` dentro del perfil del usuario. El ejecutable la lee automáticamente antes de iniciar la aplicación. Mantén privada esta carpeta. Si pierdes la clave, vuelve a compilar desde el archivo original.

Para distribuir el programa a otro equipo, define `JOSS_ENV_KEY` o `JOSS_MASTER_KEY` al compilar y al iniciar el programa. La primera tiene prioridad. Distribuye la clave por separado. Los proyectos con solo `.env`, la compilación cruzada y `joss build web` requieren clave explícita. El paquete web guarda `build/env.enc`. Una clave incorrecta o ausente impide el arranque.

El programa usa la configuración autenticada del paquete. En desarrollo sin paquete, busca el primer archivo no vacío en este orden, desde el directorio de trabajo. Primero prueba `env.joss` y `.env`, luego `../env.joss` y `../.env`.

Cada línea contiene una clave y un valor separados por el primer signo `=`. Se ignoran los comentarios que empiezan con `#` y las líneas sin separador. Si una clave se repite, prevalece la última. Una variable de proceso no vacía tiene prioridad sobre el archivo. `System::env("KEY", "default")` conserva un valor vacío explícito del archivo y usa el valor predeterminado cuando falta la clave.

```env
APP_ENV="development"
APP_URL="https://127.0.0.1:8443"
PORT="8443"
PREFIX="js_"
JWT_SECRET="secreto-largo-y-unico"
APP_KEY="clave-larga-y-unica"
```

`PREFIX` es la clave canónica; `DB_PREFIX` se conserva como alias.

## Bases de datos

SQLite:

```env
DB="sqlite"
DB_PATH="database.sqlite"
```

Con MySQL, PostgreSQL o SQL Server, `joss build` y el paquete web omiten la copia automática de `database.sqlite`, `database.sqlite-wal` y `database.sqlite-shm`. La base remota permanece en su servidor. Para SQLite local, la copia de la base predeterminada queda fuera del ejecutable. Una compilación nativa conserva los archivos de compilaciones anteriores.

MySQL usa el puerto 3306 cuando `DB_HOST` no lo incluye:

```env
DB="mysql"
DB_HOST="127.0.0.1:3306"
DB_NAME="mi_app"
DB_USER="usuario"
DB_PASS="secreto"
```

Para autenticar una cuenta MySQL con caché fría y `caching_sha2_password`, configura `DB_MYSQL_RSA_MODULUS_FILE` con la ruta a un archivo que contenga los 512 caracteres hexadecimales del módulo de la clave pública RSA-2048 del servidor (exponente 65537). Obtén el módulo por un canal de confianza y entrega el archivo al cliente. RSA-OAEP protege el intercambio de la contraseña. Con `DB_SSLMODE=verify-full`, MySQL protege tanto la autenticación como las consultas con TLS.

PostgreSQL usa el puerto 5432. El controlador nativo admite `DB_SSLMODE=disable`, el valor predeterminado en loopback. Para exigir TLS y verificar el servidor, usa `DB_SSLMODE=verify-full`.

```env
DB="postgres"
DB_HOST="127.0.0.1:5432"
DB_NAME="mi_app"
DB_USER="usuario"
DB_PASS="secreto"
DB_SSLMODE="disable"
```

Los aliases `postgresql` y `pgx` también se normalizan a PostgreSQL.

Microsoft SQL Server usa el puerto 1433. Usa `DB_ENCRYPT=verify-full` para TDS 7.4 sobre TLS 1.2, `DB_ENCRYPT=strict` para TDS 8.0 sobre TLS 1.3 o `DB_ENCRYPT=disable` para TDS 7.4 en loopback.

```env
DB="sqlserver"
DB_HOST="127.0.0.1:1433"
DB_NAME="mi_app"
DB_USER="sa"
DB_PASS="secreto"
DB_ENCRYPT="disable"
```

Los aliases `mssql` y `mssqlserver` también se normalizan a SQL Server.

Para estas conexiones TLS, configura `DB_SSLROOTCERT` con la ruta a un certificado de CA en PEM o DER. Usa en `DB_HOST` el DNS, IPv4 o IPv6 incluido en el SAN del servidor. Para indicar el puerto junto a una IPv6, usa `[2001:db8::99]:5432`. El servidor debe ofrecer TLS 1.3 con `TLS_CHACHA20_POLY1305_SHA256`, X25519 o P-256 y un certificado RSA-2048 firmado con SHA-256. La ruta TDS 7.4 usa `TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256` o `TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256` y requiere la extensión de secreto maestro extendido. El perfil de certificados es el mismo para ambas versiones de TLS.

## Servidor y sesiones

```env
SESSION_DRIVER="file"
SESSION_FILE="storage/sessions.json"
RATE_LIMIT_REQUESTS="120"
RATE_LIMIT_WINDOW_SECONDS="60"
TLS_CERT_FILE="certs/fullchain.pem"
TLS_KEY_FILE="certs/private.key"
CORS_WEB="https://app.example.com"
```

- `file` es el driver de sesión predeterminado y persiste reinicios. `memory` es explícitamente volátil.
- `SESSION_DRIVER="redis"` almacena las sesiones web en Redis en lugar de disco.
- Certificado y llave TLS deben configurarse juntos.
- `CORS_WEB=*` permite cualquier origen sin credenciales; una lista separada por comas crea una whitelist exacta.

## Redis y Caché Distribuida

Joss incluye un cliente nativo de Redis con auto-conexión y soporte de sesiones:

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

- Si `REDIS_URL` o `REDIS_HOST` están presentes, la clase `Redis::set()`, `Redis::get()`, etc. se auto-conecta en la primera llamada.
- `SESSION_DRIVER="redis"` utiliza automáticamente estas credenciales.

## Procesos y plugins

- `ALLOW_SYSTEM_RUN=true` habilita `System::Run()`. El comando se copia en UTF-8. Si contiene un byte NUL, la llamada devuelve `-1` sin iniciar el proceso.
- `JOSS_PLUGIN_SIGNING_KEY` permite seleccionar una llave privada Ed25519 existente para compilar JP. Si no se especifica, Joss genera y gestiona una llave automáticamente por plugin bajo `~/.joss/keys/`.
- Los plugins `.jp` se ejecutan directamente en memoria (bytecode VM y AST Engine), con acceso al mapa de entorno `r.Env` según su ejecutor; esto no constituye un sandbox del sistema operativo.

## Seguridad, Páginas de Error y Modo Engaño

```env
APP_DEBUG="false"
SECURITY_DECEPTION="true"
```

- **Páginas de Error Nativas**: En lugar de texto plano, Joss sirve páginas de error visuales integradas con diseño moderno (SVG animado, código de estado y navegación al inicio). Puedes personalizar las vistas por proyecto en `app/views/errors/{status}.joss.html` (por ejemplo `errors/404` o `errors/500`). Si el cliente envía `Accept: application/json` o solicita rutas bajo `/api/`, responde automáticamente un JSON estructurado.
- **Modo Engaño (`SECURITY_DECEPTION="true"`)**: Ofusca accesos no autorizados o prohibidos (códigos `403 Forbidden` y `401 Unauthorized`) respondiendo al cliente con `404 Not Found`. Para el atacante o escáner externo el recurso parece inexistente, mientras que la consola del servidor registra el evento real con el prefijo `[SECURITY DECEPTION]` y la IP del cliente para auditoría.
- **Protección de Errores Internos (`APP_DEBUG="false"`)**: Evita la filtración de trazas de pila (stack traces), rutas de archivos o código fuente ante excepciones internas no controladas (código 500), mostrando un mensaje genérico seguro y enviando el diagnóstico detallado a los logs de consola.

No publiques archivos de entorno ni llaves privadas.

## CLI de base de datos

```bash
joss change db mysql
joss change db sqlite
joss change db postgres
joss change db prefix app_
```

La migración interactiva `joss change db migrate` sigue orientada a preparar un servidor MySQL nuevo. El runtime, CRUD, migraciones y Schema Builder sí funcionan con adaptadores para cuatro motores, con diferencias por operación.
