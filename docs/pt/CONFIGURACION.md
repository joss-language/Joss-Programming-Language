# Configuração

[Índice](README.md)

Com `env.joss`, `joss build` criptografa a configuração e inclui `env.enc` no executável. Ao compilar para a máquina atual sem variáveis de chave, o Joss gera uma chave aleatória por projeto em `.joss-env-keys` no perfil do usuário. O executável lê a chave automaticamente antes de iniciar a aplicação. Mantenha essa pasta privada. Se perder a chave, compile novamente a partir do arquivo original.

Para distribuir o programa em outra máquina, defina `JOSS_ENV_KEY` ou `JOSS_MASTER_KEY` ao compilar e ao iniciar o programa. A primeira tem prioridade. Distribua a chave separadamente. Projetos que usam apenas `.env`, compilação cruzada e `joss build web` exigem uma chave explícita. O pacote web armazena `build/env.enc`. Uma chave ausente ou incorreta impede a inicialização.

O programa usa a configuração autenticada do pacote. Durante o desenvolvimento sem pacote, usa o primeiro arquivo não vazio que encontrar. Primeiro procura `env.joss` e `.env` no diretório de trabalho, depois `../env.joss` e `../.env`.

Cada linha contém uma chave e um valor separados pelo primeiro sinal `=`. Linhas iniciadas por `#` e linhas sem separador são ignoradas. A última ocorrência de uma chave prevalece. Uma variável de processo não vazia tem prioridade sobre o arquivo. `System::env("KEY", "default")` preserva um valor explicitamente vazio do arquivo e usa o valor padrão quando falta a chave.

```env
APP_ENV="development"
APP_URL="https://127.0.0.1:8443"
PORT="8443"
PREFIX="js_"
JWT_SECRET="secreto-largo-y-unico"
APP_KEY="clave-larga-y-unica"
```

`PREFIX` é a chave canônica; `DB_PREFIX` é mantido como um alias.

## Bancos de dados

SQLite:

```env
DB="sqlite"
DB_PATH="database.sqlite"
```

Com MySQL, PostgreSQL ou SQL Server, `joss build` e o pacote web ignoram a cópia automática de `database.sqlite`, `database.sqlite-wal` e `database.sqlite-shm`. O banco remoto permanece no servidor. Para SQLite local, a cópia do banco padrão fica fora do executável. A compilação nativa preserva os arquivos de compilações anteriores.

MySQL usa a porta 3306 quando `DB_HOST` não a inclui:

```env
DB="mysql"
DB_HOST="127.0.0.1:3306"
DB_NAME="mi_app"
DB_USER="usuario"
DB_PASS="secreto"
```

Para autenticação completa do MySQL com `caching_sha2_password`, configure `DB_MYSQL_RSA_MODULUS_FILE` com o caminho de um arquivo que contenha os 512 caracteres hexadecimais do módulo público RSA-2048 do servidor (expoente 65537). Obtenha o módulo por um canal confiável e entregue o arquivo ao cliente. RSA-OAEP protege a troca da senha. Com `DB_SSLMODE=verify-full`, o MySQL protege a autenticação e as consultas com TLS.

PostgreSQL usa a porta 5432. O driver nativo aceita `DB_SSLMODE=disable`, o padrão em loopback. Use `DB_SSLMODE=verify-full` para exigir TLS e validar o servidor.

```env
DB="postgres"
DB_HOST="127.0.0.1:5432"
DB_NAME="mi_app"
DB_USER="usuario"
DB_PASS="secreto"
DB_SSLMODE="disable"
```

Os aliases `postgresql` e `pgx` também são normalizados para PostgreSQL.

O Microsoft SQL Server usa a porta 1433. Use `DB_ENCRYPT=verify-full` para TDS 7.4 sobre TLS 1.2, `DB_ENCRYPT=strict` para TDS 8.0 sobre TLS 1.3 ou `DB_ENCRYPT=disable` para TDS 7.4 em loopback.

```env
DB="sqlserver"
DB_HOST="127.0.0.1:1433"
DB_NAME="mi_app"
DB_USER="sa"
DB_PASS="secreto"
DB_ENCRYPT="disable"
```

Os aliases `mssql` e `mssqlserver` também são normalizados para SQL Server.

Para essas conexões TLS, configure `DB_SSLROOTCERT` com um certificado de CA em PEM ou DER. Use em `DB_HOST` o DNS, IPv4 ou IPv6 incluído no SAN do servidor. Para indicar a porta com um endereço IPv6, use `[2001:db8::99]:5432`. O servidor deve oferecer TLS 1.3 com `TLS_CHACHA20_POLY1305_SHA256`, X25519 ou P-256 e um certificado RSA-2048 assinado com SHA-256. O caminho TDS 7.4 usa `TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256` ou `TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256` e exige a extensão de segredo mestre estendido. As duas versões de TLS usam o mesmo perfil de certificados.

## Servidor e sessões

```env
SESSION_DRIVER="file"
SESSION_FILE="storage/sessions.json"
RATE_LIMIT_REQUESTS="120"
RATE_LIMIT_WINDOW_SECONDS="60"
TLS_CERT_FILE="certs/fullchain.pem"
TLS_KEY_FILE="certs/private.key"
CORS_WEB="https://app.example.com"
```

- `file` é o driver de sessão padrão e persiste nas reinicializações. `memory` é explicitamente volátil.
- `SESSION_DRIVER="redis"` armazena sessões da web no Redis em vez de disco.
– O certificado TLS e a chave devem ser configurados juntos.
- `CORS_WEB=*` permite qualquer origem sem credenciais; uma lista separada por vírgulas cria uma lista de permissões exata.

## Redis e cache distribuído

Joss inclui um cliente Redis nativo com conexão automática e suporte de sessão:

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

- Se `REDIS_URL` ou `REDIS_HOST` estiverem presentes, a classe `Redis::set()` , `Redis::get()` , etc. Ele se conecta automaticamente na primeira chamada.
- `SESSION_DRIVER="redis"` usa automaticamente essas credenciais.

##

Processos e plug-ins - `ALLOW_SYSTEM_RUN=true` ativa `System::Run()`. O comando é copiado em UTF-8. Se contiver um byte NUL, a chamada retorna `-1` sem iniciar o processo.
- `JOSS_PLUGIN_SIGNING_KEY` permite selecionar uma chave privada Ed25519 existente para compilar JP. Se não for especificado, Joss gera e gerencia uma chave automaticamente por plugin em `~/.joss/keys/` .
- Plugins `.jp` rodam diretamente na memória (bytecode VM e AST Engine), com acesso ao mapa do ambiente `r.Env` de acordo com seu executor; isso não constitui uma sandbox do sistema operacional.

## Segurança, páginas de erro e modo de engano

```env
APP_DEBUG="false"
SECURITY_DECEPTION="true"
```

- **Páginas de erro nativas**: em vez de texto simples, Joss oferece páginas de erro visuais integradas com design moderno (SVG animado, código de status e navegação inicial). Você pode personalizar visualizações por projeto em `app/views/errors/{status}.joss.html` (por exemplo `errors/404` ou `errors/500` ). Se o cliente enviar `Accept: application/json` ou solicitar rotas em `/api/` , ele responderá automaticamente com um JSON estruturado.
- **Modo Deception ( `SECURITY_DECEPTION="true"` )**: Ofusca o acesso não autorizado ou proibido (códigos `403 Forbidden` e `401 Unauthorized` ) respondendo ao cliente com `404 Not Found` . Para o invasor ou scanner externo, o recurso parece inexistente, enquanto o console do servidor registra o evento real com o prefixo `[SECURITY DECEPTION]` e o IP do cliente para auditoria.
- **Proteção contra erros internos ( `APP_DEBUG="false"` )**: Evita vazamento de rastreamentos de pilha, caminhos de arquivos ou código-fonte em caso de exceções internas não controladas (código 500), exibindo uma mensagem genérica segura e enviando diagnósticos detalhados para os logs do console.

Não publique arquivos de ambiente ou chaves privadas.

## CLI do banco de dados

```bash
joss change db mysql
joss change db sqlite
joss change db postgres
joss change db prefix app_
```

A migração interativa `joss change db migrate` continua focada na preparação de um novo servidor MySQL. O runtime, CRUD, migrações e Schema Builder funcionam com adaptadores para quatro mecanismos, com diferenças por operação.
