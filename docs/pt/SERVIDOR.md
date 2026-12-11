# Servidor HTTP

[Índice](README.md) · Antes: [projeto web](PROYECTO_WEB.md) · Depois: [HTTP](CONTROLADORES.md)

O servidor converte rotas Joss em respostas HTTP. Requer um projeto web
com `main.joss`, rotas e `Server::start()`.

`joss server start` supervisiona o processo do servidor. Ao pressionar `q` ou
`Ctrl+C`, encerra o processo filho e libera seus sockets; se o processo termina
por um erro de inicialização (por exemplo, porque a porta já está em uso), o
supervisor também sai em vez de continuar aguardando.

```bash
joss server start
```
A porta de tempo de execução padrão é 8000. O modelo gerado grava
`PORT="80"` em `env.joss`, para que o aplicativo use 80 até você alterá-lo.

Antes de compilar o processo nativo, o supervisor abre o banco configurado,
cria de forma idempotente as tabelas internas de migrações, Auth, MFA e Cron e
executa as migrações pendentes do projeto. Um projeto novo usa `DB="sqlite"` e
`DB_PATH="database.sqlite"`, portanto seus dados ficam armazenados localmente
desde a primeira inicialização. Se a conexão persistente falhar, o servidor não
inicia nem substitui silenciosamente o banco por memória. Mudar depois para
MySQL, PostgreSQL ou SQL Server mantém o mesmo fluxo de migrações.

## Capacidades

- Arquivos estáticos de `public/` servidos diretamente na raiz `/` (sem o prefixo `/public/`) e recursos dinâmicos (CSS/SCSS compilado em cache efêmero e JS) em `/assets/`.
- Hot-reload cirúrgico de estilos (`.scss`/`.css`), scripts (`.js`), visualizações HTML (`.joss.html` sem reiniciar o servidor quando o HTML estático muda) e lógica `.joss` com compilação JIT rápida. Os fragmentos HTML estáticos são gravados atomicamente como texto em `assets/.joss_cache/views/`, e o runtime Joss os recompõe com as expressões dinâmicas da visualização.
- CSRF, CORS, cabeçalhos de segurança e WebSockets.

  As requisições web que modificam dados podem enviar o token CSRF da sessão no campo `_token` ou no cabeçalho `X-CSRF-Token`. Quando o campo contém um valor, o servidor o verifica primeiro.

- Sessões persistentes em arquivo por padrão, ou drivers `memory` e `redis`.
- O cookie canônico de sessão é `joss_session`; `JOSS_SESSION` continua aceito por compatibilidade.
- `HttpRequestParser` em `std/http/request.joss` é a fonte canônica para método, rota/query, headers, cookies e campos de formulários URL-encoded ou JSON. O interpretador chama esse parser ao receber uma requisição bruta.
- O servidor AOT despacha por método e rota, mas a execução nativa do parser Joss ainda precisa de paridade nas operações de strings e mapas; o suporte a formulários no AOT está incompleto.
- `Auth::check`, `Auth::guest` e o middleware web compartilham a identidade da sessão; o token de acesso `joss_token` pode restaurá-la em cada requisição.
- Limite de taxa por IP configurável com `RATE_LIMIT_REQUESTS` e `RATE_LIMIT_WINDOW_SECONDS`.
- HTTPS/WSS direto via `TLS_CERT_FILE` e `TLS_KEY_FILE`.
- HTTP Timeouts: leitura 15 s, escrita 15 s e inatividade 60 s.```env
PORT="8443"
SESSION_DRIVER="file"
RATE_LIMIT_REQUESTS="120"
RATE_LIMIT_WINDOW_SECONDS="60"
TLS_CERT_FILE="certs/fullchain.pem"
TLS_KEY_FILE="certs/private.key"
```
Em implantações públicas, você ainda pode usar um proxy reverso para compactação, balanceamento e renovação automática de certificados.

O servidor inicia ou recupera `joss_session` em cada rota dinâmica e passa seus dados ao despachante. Com `SESSION_DRIVER="database"`, o servidor armazena sessões em `http_sessions`, com o prefixo de tabelas do projeto, pela conexão ativa do GranDB. O Joss Native oferece suporte a SQLite e MySQL/MariaDB para esse driver. Um aplicativo pode chamar `Session::useDatabase()` antes de iniciar o servidor para selecionar o driver do banco de dados mesmo quando o ambiente indicar outro driver.

O banco de dados preserva os tipos do mapa da sessão e aplica `SESSION_TTL_SECONDS`. As leituras rejeitam sessões expiradas. O servidor exclui as linhas expiradas na inicialização e periodicamente enquanto atende requisições. A mudança de `file` inicia novas sessões. O servidor usa a tabela SQL no modo `database`.

No modo `database`, a navegação anônima e a preparação do CSRF não criam linhas em `http_sessions`. Joss troca o identificador e armazena a sessão autenticada após o login. Ao encerrar a sessão, exclui a linha.

O estado temporário anterior ao login, como desafios de dois fatores e mensagens flash, fica na memória limitada do servidor durante 600 segundos por padrão. `SESSION_GUEST_TTL_SECONDS` ajusta esse prazo. Com várias réplicas, configure a afinidade no proxy para essas etapas.

Joss gera identificadores de sessão com entropia do sistema operacional. Quando um cookie usa o formato antigo ou aponta para uma sessão inexistente, expirada ou ilegível, o servidor emite um novo identificador e descarta o cookie de autenticação anterior. A requisição continua como uma visita anônima. As linhas antigas são removidas quando expiram.
No dispatcher nativo, o mapa de sessão viaja como parâmetro oculto pelas chamadas IR de cada requisição; ele não é armazenado em um global compartilhado. As políticas `Session::get`, `put`, `has` e `forget` são escritas em Joss e usam as operações genéricas `MapGet`, `MapSet` e `MapDelete` do IR, compartilhadas pelos emissores AMD64 e ARM64.
