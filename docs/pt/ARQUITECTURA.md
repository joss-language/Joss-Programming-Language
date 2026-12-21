# Arquitetura da linguagem Joss

[Índice](README.md) · Antes: [estado](ESTADO_IMPLEMENTACION.md) · Depois: [contribuir](CONTRIBUIR.md)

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

Todos os comandos de execução e compilação do usuário (`joss run`, `joss server start`, `joss program start`, `joss build`, `joss test`, `joss eval`, `joss repl` e `joss emit-ir`) operam **100% sobre Joss Native (`BackendNative` x86_64 e AArch64)** com **zero Rust e zero runtime C11 no núcleo** (garantido por `TestArchitecture_ZeroRustAndZeroCInCore` e `TestArchitecture_ZeroGoRuntimeEngineOrLegacyRunner`).

A biblioteca padrão em **Joss (`std/*.joss`)** compartilha lógica entre plataformas e usa vínculos `extern` e adaptadores nativos para acessar o sistema operacional.

Os planos em `std/compiler/native/constants.joss` descrevem como AMD64 e ARM64 carregam constantes. `addresses.joss` define endereços absolutos e relativos à página em ARM64. O adaptador de inicialização em Go ainda resolve símbolos e importações para JIT e AOT.

Nas chamadas internas, `std/compiler/native/frames.joss` define a ordem dos argumentos e reserva os registradores de entrada e ambiente das funções com capturas. O adaptador em Go valida o plano, coloca primeiro os argumentos na pilha e depois carrega os registradores. As duas CPUs compartilham o mapeamento dos parâmetros para posições locais. As chamadas externas mantêm a ABI da plataforma.

Em AMD64 e ARM64, `std/compiler/native/call_targets.joss` define os redirecionamentos de chamadas diretas, internas e do runtime. O adaptador verifica se o programa inclui a função necessária. A ligação falha explicitamente se faltar `__joss_dev_view_chunk`.

As regras em `std/compiler/native/call_targets.joss` selecionam as conversões de `intval`, `floatval` e `doubleval`. As sequências numéricas são definidas em `arithmetic.joss`. Após a otimização da IR, `values.joss` determina quais conversões preservam a representação e qual etiqueta cada valor requer. `std/mem/box.joss` reserva duas palavras gerenciadas para o cabeçalho e o dado. O decimal conserva o ponteiro para suas partes com a etiqueta 10. `std/mem/value_words.joss` recupera o dado sem alterar as vistas de bytes.

O verificador rejeita receptores constantes de um `struct`, inclusive os que passam por cópias SSA ou conversões de palavra. Para receptores sem alocação direta, `GuardStructAccesses` verifica antes de cada leitura ou escrita o endereço mínimo, o alinhamento e se toda a estrutura cabe no intervalo de endereços gerenciados. A propriedade e a vida útil do armazenamento exigem verificações independentes.

O otimizador só elimina uma comparação de limites quando todos os caminhos de entrada demonstram que o índice é válido e o comprimento continua atual. Uma escrita ou chamada que possa modificar a coleção invalida a prova, mesmo por meio de um alias. Se várias consultas medirem o mesmo valor de formas diferentes, o compilador mantém as comparações. Por exemplo, o comprimento em bytes de um texto comum não comprova a existência de um cabeçalho binário.

`std/mem/word_format.joss` formata valores e escreve na saída padrão ou na saída de erros com os descritores 1 e 2, respectivamente. Uma escrita parcial continua a partir do primeiro byte pendente. Se o sistema indicar um erro ou deixar de avançar, Joss lança `ConsoleWriteError`.

`std/mem/managed_object.joss` inicializa objetos com o tamanho do descritor verificado. Os campos dinâmicos são pesquisados por nome em uma lista de nós gerenciados. O mesmo código delega as operações de mapas a `managed_map.joss`. A leitura de uma string sem valor retorna a string vazia nas duas arquiteturas. O verificador acompanha as referências a buffers em variáveis locais quando o endereço não escapa e todos os caminhos concordam quanto ao valor armazenado.

Em AMD64 e ARM64, as classes reservam duas palavras para o nome da classe e a lista de campos dinâmicos. O primeiro campo fixo começa no byte 16. As estruturas e os ambientes de closures mantêm o primeiro campo no byte 8. O verificador rejeita o uso comprovado de um buffer liberado. Dentro de um bloco `try` com tratador, os métodos verificados de JossBuffer preservam a exceção capturável `JOSS-MEM-007`.

Quando o receptor é `mixed`, o compilador fornece os deslocamentos verificados para o nome solicitado. Joss seleciona o correspondente ao tipo real. A leitura e a escrita compartilham o armazenamento do acesso tipado. Um campo ausente em uma estrutura gera um erro antes de acessar os dados.

O descritor também identifica campos inteiros, de ponto flutuante e booleanos para preservar sua representação ao cruzar o limite de `mixed`. Uma escrita escalar incompatível falha antes de modificar o campo. `std/system/exception.joss` implementa a mensagem e o código de `Exception`, incluindo valores padrão, com métodos comuns de Joss. O desenrolamento da pilha ainda depende do backend.

`std/mem/managed_string.joss` mede o tamanho em bytes, compara e concatena strings nativas. Uma vista binária preserva o tamanho, incluindo os zeros internos. A cópia usa palavras inteiras quando os dois endereços estão alinhados e trata os demais bytes individualmente. O proprietário do resultado reserva espaço para o terminador.

As duas CPUs usam `std/mem/managed_string.joss` para criar uma string de um octeto e consultar o comprimento binário. A consulta retorna −1 para texto terminado em NUL. `std/mem/managed_leaf.joss` diferencia o armazenamento da requisição daquele gerenciado pelo coletor. Apenas o segundo recebe uma marca para impedir a varredura de bytes durante a recepção, a leitura de arquivos e o carregamento do ambiente. O cabeçalho de um arquivo binário mantém a referência ao conteúdo e continua visível para o coletor. A camada TLS de `std/net/socket_object.joss` especifica a operação de conexão, leitura ou escrita antes de chamar o adaptador de plataforma. No macOS, cada tentativa de envio TCP cancelável ativa temporariamente `O_NONBLOCK` e restaura o modo anterior antes da espera. Assim, o laço comum pode processar o cancelamento quando o buffer de envio fica cheio.

As chamadas internas diretas e indiretas compartilham o plano de argumentos de `std/compiler/native/frames.joss`. O adaptador carrega os valores e consome as etapas para registradores vazios e argumentos na pilha. O verificador acompanha a origem dos ponteiros em variáveis locais cujo endereço não escapa quando todos os caminhos de entrada coincidem.

O módulo `std/mem/managed_closure.joss` cria a representação de uma função com capturas e recupera sua entrada e seu ambiente. Funções sem capturas podem ter um endereço de código desalinhado. O adaptador reserva uma palavra temporária por chamada para receber o ambiente e a libera antes de posicionar os argumentos.

Chamadas indiretas e tarefas de `Future` usam o mesmo plano de invocação em Joss. No ARM64, o ajuste de pilha de chamadas grandes usa um registrador temporário distinto dos que guardam a entrada e o ambiente. No Windows, cada página é verificada antes de mover o ponteiro da pilha.

Cada instância de uma função com capturas guarda suas variáveis em uma estrutura interna. O compilador ordena os nomes uma vez e verifica os deslocamentos dos campos. As chamadas leem os valores diretamente e as atribuições atualizam o ambiente da instância. Uma variável do tipo `mixed` mantém sua etiqueta dinâmica.

O compilador distingue parâmetros e declarações locais de referências ao ambiente externo. Uma declaração local entra em vigor após a avaliação do inicializador. Reutilizar o nome de uma variável de outro ramo não exige capturar essa variável.

Nas duas arquiteturas, `references.joss` seleciona saltos e chamadas e `comparisons.joss` converte os indicadores da comparação em resultados booleanos ou inteiros. Para dois valores `float` comparáveis, `<=>` retorna -1, 0 ou 1 conforme o primeiro seja menor, igual ou maior que o segundo.

Nas duas CPUs, `arithmetic.joss` define as operações inteiras, de bits e de ponto flutuante. A IR converte a condição em um booleano antes de aplicar `!`. A avaliação de deslocamentos constantes usa os seis bits inferiores do contador, como na execução. Se o imediato não couber, o adaptador usa o plano de registradores. Uma operação sem plano gera um erro.

- `std/sys/os.joss`, `std/mem/arena.joss`, `std/mem/gc.joss`: alocador Arena per-request, Mini-GC e primitivas do sistema operacional.
- `std/net/socket_native.joss`, `std/http/server.joss`, `std/http/runtime_helpers.joss`, `std/http/client_host.joss` · Servidor HTTP/TCP, sessões, limites de requisições e cliente HTTP.
- `std/websocket/runtime.joss` · Cada conexão WebSocket usa seu próprio `JossTCPBufferedReader`. Ele preserva os bytes do próximo quadro e reúne cabeçalhos ou mensagens divididos entre leituras TCP.
- `std/auth/crypto_host.joss`: SHA-256, PBKDF2, HMAC, MD5, JWT e TOTP em Joss puro, com CSPRNG direto do SO (`BCryptGenRandom` / `getrandom`).
- `std/database/db_native.joss`, `std/database/sqlite_ffi.joss`, `std/database/blueprint.joss`, `std/database/model_native.joss`, `std/database/grandb.joss`: despacho de conexões, adaptador FFI do SQLite, Schema DDL e Model ORM.
- A fila de tarefas e a decisão de acordar ou iniciar um trabalhador ficam em `std/mem/scheduler_queue.joss` e `std/system/scheduler.joss`. O compilador vincula as mesmas funções quando recebe IR diretamente.
- Antes do cancelamento, `std/mem/future_cancel.joss` procura o valor na lista de alocações gerenciadas e verifica a marca de Future. Em `std/mem/future_wait.joss`, cada tarefa em espera mantém seu registro até removê-lo da lista. A conclusão avisa todas as tarefas que continuam esperando. Ao terminar, a tarefa armazena o resultado ou a exceção no `Future` e libera a referência à função e às suas capturas. Chamadas posteriores a `await` retornam o mesmo resultado ou lançam novamente a exceção original. Cada chamada a `await` lê o estado após a espera e copia o valor para a própria pilha sem modificar o `Future`. O estado distingue um zero retornado de um zero lançado como exceção. O escalonador gerencia o grupo de threads. Tanto `await` quanto o coletor podem acessar o `Future` sem esperar que a thread que executou a tarefa termine.
- `std/mem/future_start.joss` reserva a tarefa e desfaz a reserva se a inicialização falhar. `std/mem/scheduler_submit.joss` coordena a publicação com a capacidade calculada por `std/system/worker_capacity.joss`. `await` recebe um valor `mixed` e verifica se é um `Future` gerenciado antes da leitura. Caso contrário, retorna `null`.
- Os módulos `file_open` e `process_events` de `std/sys` cuidam da abertura de arquivos e da espera por processos. Em `std/net`, os módulos `socket_events` coordenam a espera e o cancelamento. `std/http/route_dispatch.joss` escolhe a primeira rota compatível na ordem de registro, incluindo solicitações de atualização para WebSocket.
- Sockets, arquivos e processos compartilham o registro dos eventos de cancelamento em `std/mem/future_io.joss`. Os adaptadores do sistema mantêm o bloqueio enquanto publicam ou removem o evento. Eles liberam o recurso após a remoção. Quando o adaptador assíncrono de arquivos está inativo, as consultas de disponibilidade indicam essa condição e as operações diretas lançam um erro.
- No Linux e no macOS, `std/net/socket_poll.joss` repete as esperas interrompidas e prioriza o cancelamento quando o socket também está pronto. O adaptador mantém os dois descritores até o fim da espera.
- No Linux e no macOS, as operações canceláveis de leitura, envio, aceitação, conexão e TLS compartilham os módulos `std/net/socket_*.joss`. Quando uma conexão não bloqueante fica pendente, o runtime aguarda o socket e verifica o valor e o comprimento de `SO_ERROR`. A aceitação, a conexão e o TLS restauram os indicadores originais do descritor antes de retornar.
- Windows, Linux e macOS compartilham as novas tentativas de leitura e escrita TLS em `std/net/socket_tls.joss`. No Windows, o primeiro evento sinaliza atividade de rede e é redefinido automaticamente. O segundo sinaliza o cancelamento. Se o registro ou a espera falhar, a operação retorna um erro.
- A saída nativa de `float` e a conversão com `strval` usam `std/math/float_format.joss`, inclusive para valores `mixed`. O formatador trunca a fração após multiplicá-la por 10 000 e exibe quatro dígitos. Para magnitudes a partir de 2⁶³, reconstrói o inteiro representado em grupos de nove dígitos para evitar exceder o limite de `int`.
- Nas esperas POSIX, `std/date/timer.joss` retoma apenas o tempo restante de `sleep` e `usleep` após uma interrupção (`EINTR`). Outros erros do sistema e tempos restantes maiores que a duração solicitada geram um erro explícito.
- Em tarefas assíncronas, `std/date/task_timer.joss` registra e libera o evento de espera de `sleep` e `usleep`, mesmo se a tarefa for cancelada ou o temporizador falhar ao iniciar. `std/date/timer_queue.joss` ordena os prazos e preserva a ordem de inserção em caso de empate. A thread nativa só precisa consultar o início da fila.
- `std/date/datetime.joss`, `std/json/decoder.joss`, `std/system/io_streams.joss`, `std/system/cron_host.joss`, `std/system/cron_scheduler.joss`: datas, JSON, streams de arquivos e tarefas Cron em Joss puro.
- **Bibliotecas do sistema e do aplicativo** podem ser declaradas com `extern`. O backend nativo emite as chamadas diretamente. Veja o [exemplo com uma biblioteca C](CLI.md#extern).

A inicialização do esquema e o registro de migrações de SQLite, MySQL, PostgreSQL e SQL Server em `joss server start` e `joss migrate` são executados em Joss. O CLI localiza, analisa e compila os arquivos de migração. O SQLite ainda delega o armazenamento a `sqlite3` e registra o cancelamento por uma primitiva do escalonador. O PostgreSQL usa SCRAM-SHA-256 e o protocolo estendido para consultas com até 65535 parâmetros. As configurações de sessão informadas pelo servidor ficam disponíveis durante a conexão após o fim de uma requisição HTTP. O driver interpreta os escapes nos literais SQL conforme `standard_conforming_strings` e mantém os valores dos parâmetros na mensagem Bind. O driver aceita conexões sem TLS quando `DB_SSLMODE=disable` e usa esse modo por padrão no loopback. O modo `DB_SSLMODE=verify-full` usa SSLRequest e verifica o certificado antes da troca SCRAM. SASLprep continua pendente. PostgreSQL retorna inteiros como `int`, valores `NUMERIC` finitos como `decimal` e resultados finitos `REAL` e `DOUBLE PRECISION` como `float`. O driver preserva os nomes de valores não finitos como texto e valores SQL nulos como `null`. Parâmetros binários são enviados como `BYTEA`. Resultados `BYTEA` retornam `JossBytes` tanto com `bytea_output=hex` quanto com `bytea_output=escape`.

O driver MySQL do GranDB envia consultas parametrizadas com `COM_STMT_PREPARE`, `COM_STMT_EXECUTE` e `COM_STMT_CLOSE`. Joss codifica os valores e decodifica os resultados binários. A conexão fica reservada durante toda a troca. O driver valida a sequência de pacotes da operação preparada, incluindo a volta do contador após 255. Erros SQL informam o código do servidor e o SQLSTATE quando disponível. Uma troca interrompida fecha a conexão para evitar reutilizar um protocolo fora de sincronia ou repetir uma escrita. Consultas sem parâmetros continuam usando `COM_QUERY`. Consultas preparadas preservam bytes NUL em valores binários e distinguem `BLOB` vazio de `NULL`. A autenticação rápida com `caching_sha2_password` funciona para contas com uma entrada no cache do MySQL. A autenticação completa sobre TCP sem TLS usa RSA-OAEP em Joss com o módulo público RSA-2048 configurado em `DB_MYSQL_RSA_MODULUS_FILE`. O driver rejeita a conexão se o módulo estiver ausente ou inválido. Com `DB_SSLMODE=verify-full`, SSLRequest estabelece TLS antes da resposta de autenticação. O servidor pode solicitar a senha completa dentro do canal autenticado.

Para SQL Server, o GranDB usa TDS 7.4 sobre o socket do Joss. Consultas parametrizadas usam o RPC `sp_executesql`, com valores serializados separadamente. Esse caminho aceita conexões de laboratório em `127.0.0.1` com `DB_ENCRYPT=disable`. A inicialização do esquema preserva os IDs dos papéis do framework. O driver lê `NVARCHAR(MAX)` e o subconjunto ASCII de `VARCHAR(MAX)` sem o truncamento padrão de 4 KiB do servidor. O RPC usa `NVARCHAR(MAX)` para parâmetros Unicode com mais de 4000 unidades UTF-16. Parâmetros binários usam `VARBINARY(MAX)`. Resultados `BINARY` e `VARBINARY` retornam `JossBytes` e distinguem valores vazios de `NULL`. O driver retorna `DATE` e `DATETIME2` como texto ISO com a precisão fracionária declarada. As respostas TDS e as mensagens RPC têm limite de 16 MiB. Com `DB_ENCRYPT=verify-full`, PRELOGIN negocia a criptografia de toda a sessão TDS 7.4 e o cliente completa TLS 1.2 antes de LOGIN7. `DB_ENCRYPT=strict` estabelece TLS 1.3 antes de PRELOGIN para TDS 8.0. A paridade de todos os tipos SQL continua pendente. `Schema` e `Blueprint` constroem em Joss a criação, alteração e exclusão de tabelas, chaves estrangeiras, renomeação e consultas de catálogo do SQL Server.

O leitor de imagens SQLite em Joss valida o cabeçalho, percorre a árvore B de tabelas com `rowid` e decodifica os registros, incluindo páginas de transbordamento. Ele lê uma imagem imutável com texto UTF-8. A rota geral de SQLite do GranDB ainda usa `sqlite3` para SQL, transações e escritas.

Para abrir uma cópia SQLite estável, `new JossSQLiteSnapshot(path, maxBytes)` valida o tamanho do arquivo e lê as páginas da árvore B ou de transbordamento sob demanda. `scanTable(name)` encontra a página raiz em `sqlite_schema` e retorna linhas com `rowid` e campos na ordem de armazenamento. Feche os escritores antes de abrir a cópia. O leitor verifica o tamanho declarado e rejeita arquivos de rollback journal. Para uma cópia estável em modo WAL, passe o arquivo WAL correspondente como terceiro argumento. Joss valida as somas de verificação e aplica as alterações até o último commit válido, sem aplicar transações não confirmadas. `findRowid(name, rowid)` busca uma linha pelo seu identificador com sinal, percorre o ramo correspondente da árvore B e retorna `null` quando o identificador não existe. `schema(name)` lê os nomes e tipos declarados das colunas de uma tabela com `rowid` e reconhece seu alias `INTEGER PRIMARY KEY`. `readRows(name)` retorna linhas indexadas pelo nome da coluna e reconstrói esse alias a partir de `rowid`. Para registros anteriores à adição de colunas, reconstrói os campos finais ausentes a partir dos valores padrão de texto, binários, booleanos, números decimais ou nulos. Distingue valores nulos armazenados de campos ausentes. A leitura por nome rejeita colunas virtuais geradas e a conversão de valores padrão reais para texto. `JossSQLitePager` lê uma página numerada de uma cópia imutável em modo rollback. Cada leitura abre o arquivo, verifica o intervalo e fecha o stream antes de devolver os bytes. Com um WAL explícito, `JossSQLiteSnapshot` reconstrói a imagem em memória e usa o mesmo percurso de páginas.

Em MySQL, PostgreSQL e SQL Server, `make:crud` consulta o catálogo de colunas pelo GranDB e preserva a ordem de declaração. O CLI executa a consulta em um binário nativo temporário. A geração dos arquivos continua no CLI de bootstrap. SQLite consulta seu catálogo pelo mesmo fluxo. O catálogo em Joss preserva a ordem das chaves primárias compostas, identifica colunas de identidade e geradas e consulta as relações entre tabelas do mesmo esquema. PostgreSQL usa a configuração TLS do GranDB.

`where()` e `orWhere()` preservam os parênteses e a ordem dos parâmetros ao agrupar filtros. `insertGetId()` retorna a chave inteira da linha inserida. `insertReturningKey()` recupera chaves do banco. No MySQL, a geração exige uma coluna `AUTO_INCREMENT`. O comando `joss change db prefix` lista e renomeia tabelas pelo GranDB.

Os agregados do GranDB validam o identificador da coluna e usam um alias comum. `inRandomOrder()` seleciona a função para cada banco. `simplePaginate()` preserva o deslocamento ao ler uma linha extra. A biblioteca padrão inclui HKDF-SHA256 e o formato de etiqueta de TLS 1.3 para derivação de chaves. O cliente TLS 1.3 em Joss oferece X25519 e P-256 e cifra e autentica registros com ChaCha20-Poly1305. Ele verifica a cadeia RSA/SHA-256 contra um certificado de CA configurado, a validade e a identidade DNS ou IPv4 no SAN antes de enviar credenciais. O perfil aceita RSA-2048 com expoente 65537 e até oito certificados na cadeia.

Para reconstruir uma cópia em modo rollback com seu journal correspondente, `JossSQLiteRollbackJournal::apply(base, journal, maxBytes)` valida os cabeçalhos e as somas de verificação de cada segmento sincronizado. Retorna a imagem anterior à transação com seu tamanho original. Os dois arquivos devem ser cópias estáveis obtidas no mesmo ponto da transação. É necessário um banco existente e um journal de um único banco. A recuperação ao abrir um banco ativo requer o paginador de escrita e seus bloqueios.

A biblioteca padrão seleciona os arquivos em `std/sys` que terminam em `.os.joss` ou `.os-arch.joss` antes da análise semântica. O JIT seleciona o destino do processo e o AOT seleciona `--target`. Os adaptadores de arquivos são escritos em Joss. No Windows, chamam o sistema por `extern`. Linux e macOS usam `__joss_syscall`. `JossOS::resizeRaw` altera o tamanho de um arquivo aberto sem mover o cursor. `JossOS::openLockableRaw` abre um arquivo existente para uso com `JossOS::lockRangeRaw` e `JossOS::unlockRangeRaw`. A aquisição retorna 0 ao obter o bloqueio, 1 quando o intervalo está ocupado e −1 em caso de erro. Unix requer bloqueios associados à descrição do arquivo aberto. O chamador mantém o descritor enquanto usa o intervalo e o fecha ao terminar.

`JossSQLiteRollbackJournal::recoverCopy(path, maxBytes)` restaura no próprio arquivo uma cópia estável com seu journal correspondente. Obtém um bloqueio exclusivo, restaura apenas as páginas registradas, recupera o tamanho original e sincroniza o banco antes de esvaziar o journal. O chamador deve usar uma cópia e um journal capturados no mesmo ponto da transação. O caminho SQL habitual usa a recuperação do SQLite até a integração do paginador transacional em Joss.

`JossSQLiteRollbackJournal::encodeFull(original, maxBytes)` codifica todas as páginas de uma imagem em modo rollback e verifica o limite do journal antes de alocá-lo. O chamador deve publicar e sincronizar o journal antes de modificar o banco.

`JossSQLiteRollbackJournal::commitImage(path, expected, replacement, maxBytes)` substitui uma imagem SQLite válida dentro do mesmo arquivo em um diretório da aplicação. Exige modo rollback sem arquivos auxiliares e rejeita alterações concorrentes se o arquivo diferir de `expected`. Mantém o bloqueio exclusivo desde essa verificação até sincronizar o banco e retirar o journal. A operação trabalha com imagens completas. A execução SQL normal ainda usa `sqlite3`.

O escritor de imagens SQLite gera em Joss um banco novo com uma tabela com `INTEGER PRIMARY KEY` e valores escalares. Ele distribui as linhas entre folhas, adiciona níveis internos conforme a tabela cresce e encadeia páginas de transbordamento para registros grandes. O teste de interoperabilidade compara os bytes produzidos em JIT e AOT e abre a imagem no SQLite para executar `PRAGMA integrity_check`. O paginador de escrita, a geração do journal e a integração com o fluxo SQL do GranDB continuam pendentes.

`JossSQLiteImageWriter::saveNew` salva uma nova imagem em um arquivo temporário exclusivo no mesmo diretório, sincroniza os bytes e publica o arquivo completo sem substituir um destino existente. Use um diretório controlado pela aplicação. Se a sincronização do diretório falhar após a publicação, a função informa o erro e o arquivo já pode estar visível.

`JossSQLiteImageWriter::buildDatabase` cria uma imagem com várias tabelas de rowid, cada uma com sua própria página raiz. Quando `sqlite_schema` excede o espaço da página de cabeçalho, usa o mesmo construtor de árvores B de várias páginas. A primeira coluna de cada tabela deve ser `INTEGER PRIMARY KEY`.

O caminho nativo centraliza lowering e verificação em `ir.LowerAndVerify`.
`joss run`, `joss build` e `joss emit-ir` usam a mesma entrada
e preservam a etapa do erro de lowering ou verificação. JIT e AOT compartilham
a emissão de instruções x86_64; diferem apenas ao publicar o código em memória
ou em um executável. O JIT em memória também tem um caminho ARM64 Unix, com
relocations e páginas de código RX separadas dos dados RW. No Windows ARM64,
o executável PE usa endereços relativos à página e permite a aleatorização do
endereço de carga. O JIT resolve as importações Win32 na tabela de cada imagem
antes de publicar o código com permissões de leitura e execução. A classificação
`emit-only` continua até a verificação do conjunto de serviços no destino.
Primitivas POSIX sem adapter Windows, incluindo `__joss_syscall`, falham antes
da emissão PE; assim um binário Windows nunca incorpora syscalls Unix.

O ABI de sockets de servidor cobre Windows AMD64/ARM64, Linux/Android AMD64,
macOS AMD64 e Linux, Android e macOS ARM64. O macOS AMD64/ARM64 emite syscalls
BSD/Darwin, o layout `sockaddr_in` nativo e CSPRNG via `arc4random_buf`. No Windows ARM64, `listen`, `accept`, `recv`,
`send`, `close`, resolução de nomes e `connect` usam Winsock. Para conexões de saída
seguras (`https://`), `Socket::tls` carrega dinamicamente em tempo de execução o
provedor TLS disponível (`LoadLibraryA`/`GetProcAddress` no Windows, `dlopen`/`dlsym`
no Linux, Android e macOS) com verificação de certificados e SNI, falhando de forma
explícita quando não há adaptador TLS sem quebrar a inicialização de binários HTTP simples.
`joss server` mantém o backend HTTP Go durante os reinícios supervisionados.
`--native` força o servidor Joss e encerra com diagnóstico quando o JIT não
suporta uma capacidade necessária.

O lowering remove funções IR inalcançáveis em projetos de console e web. As
raízes são `main` e, quando existe, `__joss_http_dispatch`; helpers de views e
assets são mantidos somente quando alcançáveis a partir dessas raízes. Assim,
uma operação pura como `GranDB::toSql` não inclui consultas DB de outros
métodos. `json_decode` e `JSON::parse/decode` usam o parser canônico em
`std/json/decoder.joss` e são reduzidos a chamadas Joss compartilhadas pelo
interpretador, JIT e AOT quando o argumento tem tipo estático `string`. Os
emissores AMD64 e ARM64 compilam o parser; mapas homogêneos de strings usam
helpers tipados. Mapas dinâmicos heterogêneos ainda perdem as etiquetas de tipo
no IR/backend nativo; portanto, argumentos `mixed` e ler uma string de um
objeto JSON ainda não têm paridade completa de JIT/AOT e continuam pendentes.
A política de igualdade estrita vive em `std/mem/value_semantics.joss`: `===` e
`!==` comparam tipo e valor sem coerção, incluindo coleções recursivas. Os
runtimes nativos expõem apenas a primitiva de representação
`__joss_value_kind`; eles não duplicam a política semântica.
Os emissores também deixaram de fabricar adaptadores vazios para métodos
ausentes de `Router`, `Schema`, `Plugin`, `GranDB` ou `HttpServer`. Cada chamada
precisa ter uma implementação Joss ou uma primitiva nativa real; caso contrário,
a compilação falha com `JOSS-NATIVE-001`.

O lowering comum vincula chamadas a serviços e built-ins às funções Joss
`__joss_host_<Clase>_<metodo>` e `__joss_builtin_<nombre>` quando suas
assinaturas são compatíveis. Ele pode preencher argumentos opcionais,
empacotar escalares para parâmetros `mixed` e adaptar um array tipado a
`array` preservando sua representação. O receptor da instância é passado
como primeiro argumento. A fachada `Request` consulta diretamente o contexto
da requisição. Os emissores JIT e AOT consomem a mesma chamada IR.

Os arrays gerenciados por `std/mem/managed_array.joss` usam quatro palavras de 64 bits para a etiqueta, o comprimento, a capacidade e o endereço dos elementos, nessa ordem. O cabeçalho e os elementos pertencem ao mesmo escopo de memória gerenciada. `std/mem/value_words.joss` identifica o array pela etiqueta e verifica o comprimento completo na conversão para booleano. Essa disposição é interna. O código nativo que lê diretamente o cabeçalho anterior precisa ser atualizado e recompilado.

`semanticanalyzer.LoadProject` preserva cada arquivo como uma `analyzer.SourceUnit` (incluindo `main.joss`, `routes.joss`, `api.joss` e todos os arquivos `.joss` sob `app/`); não concatena ASTs perdendo a origem. Primeiro registra declarações globais de funções, classes, interfaces e enums, depois valida contratos nominais e finalmente analisa cada método com um escopo léxico independente. As classes nativas provêm de `Runtime.RegisterNativeClasses`; os plugins fornecem seus índices de símbolos JP v2.

## Responsabilidades

| Pacote | Responsabilidade |
|---|---|
| `pkg/parser` | Tokens, lexer, precedências, parser e nós AST. |
| `pkg/typesystem` | Nomes canônicos, inferência, coerção explícita, métodos primitivos e compatibilidade de atribuição. |
| `pkg/analyzer` | Unidades-fonte, escopos, símbolos, inferência de expressões, assinaturas, fluxo alcançável e geração de `PreparedProgram`. Nunca importa `pkg/core`. |
| `pkg/diagnostics` | Modelo comum: código, severidade, mensagem, arquivo, intervalo, explicação e sugestão. |
| `pkg/core` | Adaptação de catálogos reais ao analisador, interpretador (`ExecutePrepared`) e primitivas integradas. |
| `pkg/runtime/errors` | Erro de runtime estruturado e frames de pilha Joss, sem dependências de framework. |
| `pkg/runtime/value` | Semântica de valores independente do evaluator, incluindo indexação Unicode. |
| `pkg/runtime/plan`, `pkg/runtime/frame` | Planos de callables, slots e representação etiquetada usados para acelerar resolução local; não formam bytecode portável. |
| `pkg/pluginruntime`, `pkg/pluginpkg` | Carregamento isolado, verificação e resolução de símbolos de plugins JP v2. |
| `pkg/bytecode` | Serialização comprimida do AST (formato `JOSSBC2Z` exclusivo para plugins `.jp`, nunca para binários nativos AOT). |
| `pkg/ir` | Joss Native IR canônico: CFG, blocos básicos, instruções SSA/3AC tipadas, lowerer a partir de `PreparedProgram` e verifier. |
| `pkg/backend/native` | Emite instruções x86-64 e AArch64 e produz executáveis PE, ELF e Mach-O. |
| `cmd/joss` | CLI, análise de projeto, execução (`run`), servidor (`server start`), compilação nativa (`build`) com poda seletiva (`no<driver>`) e ferramentas. |
| `vscode-joss` | LSP/editor. Consome o catálogo gerado do núcleo. |

## Fontes da verdade

- Keywords e símbolos: `pkg/parser/token.go`; `parser.KeywordNames()` e `parser.SymbolDefinitions()` são as projeções para lexer, formatter e geradores.
- Tipos e compatibilidade: `pkg/typesystem`, incluindo classificações semânticas como `Type.IsNumeric()`.
- Métodos de primitivas: nome e retorno em `pkg/typesystem/primitive_methods.go`. `pkg/analyzer` projeta esses metadados e `pkg/core/primitives.go` preserva unicamente a implementação de runtime. Toda definição deve ficar coberta por `TestPrimitiveMethodCatalogHasRuntimeImplementations`.
- Built-ins globais: `pkg/core/builtins.go` declara uma única vez nome, domínio de dispatcher e retorno. O runtime despacha diretamente por esse descritor e rejeita nomes fora do catálogo.
- Classes/métodos nativos: chamadas a `registerNative` dentro de `Runtime.RegisterNativeClasses()`; seus retornos são tipados em `pkg/core/native_signatures.go`.
- Símbolos de plugins: `pluginpkg.SymbolIndex` incluído em cada `.jp`.
- Diagnósticos: `pkg/diagnostics.Diagnostic` e códigos emitidos por `pkg/analyzer`.
- Catálogo do VS Code: `vscode-joss/src/server/generated/languageCatalog.json`, gerado mediante `go run ./tools/cataloggen`.
- Catálogo nativo de documentação: `docs/CATALOGO_NATIVO.md`, gerado mediante `go run ./tools/docgen`.

O CI executa `go run ./tools/cataloggen --check` e `go run ./tools/docgen --check`; editar manualmente os catálogos gerados não é válido.

## Escopos e símbolos

- Cada função, método, `Init` e closure tem um escopo próprio.
- Os parâmetros pertencem unicamente ao seu callable.
- Os blocos de controle usam o escopo do callable para refletir o runtime atual.
- O binding de `foreach` pode ser reutilizado em outro laço; o runtime o trata como atribuição.
- As classes e funções top-level são resolvidas em nível de projeto.
- Se uma classe declarada em Joss compartilhar o nome de um handler nativo, seus contratos nativos não sobrescritos continuam visíveis ao analyzer; métodos estáticos com corpo-fonte são executados em Joss, enquanto métodos sem implementação-fonte mantêm o fallback nativo. Propriedades estáticas Joss são inicializadas uma vez por runtime raiz, compartilhadas por seus forks de request e limpas quando o runtime proprietário é liberado.
- Os globais nativos e símbolos de plugins são injetados mediante `analyzer.Environment`.
- Uma função com nome não herda variáveis-fonte do caller nem variáveis top-level: recebe parâmetros, locais, `this` e bindings do host/plugin. Uma closure captura lexicamente.
- Os parâmetros exigem tipo explícito; `mixed` nunca é introduzido silenciosamente.
- Um parâmetro `ref` recebe um alias temporário para o binding mutável do caller. Analyzer e runtime exigem marcação bilateral, l-value, não-constância e tipo estritamente invariante.
- A visibilidade não tem padrão: parser, analyzer e runtime preservam e validam `public`, `private` e `protected`.

## Build e execução

Os emissores desta versão cobrem AMD64 e ARM64. A seleção de arquitetura não pode cair por padrão em AMD64: targets desconhecidos e ARM de 32 bits são rejeitados explicitamente porque não há emissor implementado para eles.

O registro canônico de targets distingue quatro estados: `unsupported`,
`emit-only`, `core-verified` e `stdlib-verified`. Emitir um cabeçalho PE, ELF ou
Mach-O comprova apenas `emit-only`; os estados verificados exigem executar o
binário gerado em hardware real da mesma combinação de OS/arquitetura.
`joss targets` projeta esse registro para pessoas e `joss targets --json` para
CI. `arm69`/`aarch64` são normalizados para `arm64`, enquanto
`amd69`/`x86_64` são normalizados para `amd64`, sem criar novas arquiteturas.

O modo de desenvolvimento interpreta o `PreparedProgram` (`Runtime.ExecutePrepared`). Cada invocação de callable cria um frame léxico independente; não existe escopo dinâmico entre caller e callee. Isso evita que uma chamada recursiva leia ou sobrescreva locais do caller. O runtime limita a profundidade a 1024 frames por padrão e as closures escrevem unicamente sobre seu ambiente capturado. Os tipos de retorno anotados são validados no analyzer/runtime e o analyzer exige terminação exaustiva demonstrável.

Antes de executar um callable, `pkg/runtime/plan` pode atribuir slots a parâmetros
e locais. `frame_runtime.go` usa esses slots e preserva um fallback para bindings
que não cabem no plano. Metadados de classe, acessos e escopos são armazenados em cache; qualquer
mudança semântica deve comparar a rota rápida com a rota geral. Os controles
de laços buscam saltos diretos no AST planejado e hoje não atravessam todos
os ternários/match, um limite registrado na auditoria.

As referências seguras não expõem ponteiros de Go: `core.VariableReference` preserva o binding de valor/tipo/constância durante uma chamada e o evaluator desreferencia automaticamente. Uma referência não é um valor Joss armazenável nem cruza fronteiras async/plugin.

Os ponteiros crus `*T` pertencem exclusivamente ao pipeline nativo e exigem um
bloco `unsafe`. O IR os representa com `LoadInst`, `StoreInst` e `CastInst`; o
otimizador só pode remover ou encaminhar stores cujo destino seja um
`AllocaInst` conhecido. Memória externa, chunks do arena e headers do mini-GC
sempre preservam seus efeitos laterais.

Nas duas CPUs, `std/mem/managed_heap.joss` decide quando reutilizar um bloco, ampliar uma arena ou solicitar páginas ao sistema. O coletor mantém um cabeçalho de 24 bytes por bloco. As arenas reservam esse espaço para transferir páginas ao coletor. Se a alocação falhar, a função retorna zero antes de alterar cursores, listas ou contadores. O adaptador nativo fornece o estado local da thread, o tamanho da página e a sincronização. A marcação usa o índice de `std/mem/gc.joss`. A varredura de `std/mem/managed_heap.joss` desconta apenas as páginas liberadas pelo sistema. Se a liberação falhar, o coletor mantém o bloco para tentar novamente em outra coleta.

Em código privilegiado, `JossOS::copyRaw` aceita intervalos válidos sobrepostos.
Quando o destino começa dentro da origem em um endereço maior, a cópia começa
pelo fim em blocos disjuntos, sem alocar memória auxiliar. As funções de alocação
e redimensionamento de `std/mem/raw.joss` retornam zero para tamanhos negativos
e preservam o bloco original se o redimensionamento falhar.

A política efetiva de memória nativa vive em `std/mem/`: `arena.joss` cria,
expande, mede, reinicia e destrói arenas e `JossOwnedScope`; `gc.joss` aloca,
descobre raízes, marca, rastreia e varre o Mini-GC; `buffer.joss` controla a
criação, redimensionamento com cópia e destruição de
`ByteBuffer`/`StringBuilder`; e `raw.joss` governa a reserva, zeragem,
redimensionamento e liberação do heap usado por todos os módulos nativos. Cada emissor oferece as primitivas de memória e do sistema operacional usadas pela biblioteca padrão. O código Joss gerencia os escopos e a política de coleta.

Rotas HTTP e tarefas `async` que recebem um literal de closure sem capturas usam diretamente o endereço da função e evitam alocar um ambiente. Quando uma closure captura variáveis, o runtime mantém seu ambiente enquanto ele for alcançável, inclusive por tarefas que sobrevivem à requisição HTTP.

`std/system/cache.joss` também controla todo o ciclo de vida do Cache: TTL,
exclusão concorrente, clonagem profunda e um `JossOwnedScope` por snapshot.
Sobrescrever, expirar, esquecer ou esvaziar uma entrada destrói seu scope;
`Cache::get` clona o valor para a arena ativa ou para o Mini-GC do caller. As
antigas funções `fn_Cache_*` e suas tabelas globais foram removidas de C.

`joss build` → `PreparedProgram` → Joss Native IR → `ir.VerifyProgram` → `pkg/backend/native`. Emite instruções x86-64 e AArch64 e produz executáveis PE, ELF e Mach-O.
- **Decimal exato**. O IR preserva o coeficiente inteiro e a escala em base dez. JIT e AOT compartilham a aritmética de `std/math/decimal.joss` e transportam o valor como uma referência etiquetada. A conversão para `float` é explícita.
- O tamanho depende das funções alcançáveis e do formato de destino.
- Aplicativos web podem incluir assets e a configuração criptografada (`env.enc`) no executável.

Um símbolo global de runtime sem implementação para o target interrompe a compilação com erro de símbolo não resolvido. A CLI valida as capacidades AOT antes de preparar CSS ou consultar dados externos; assim, um target incompleto falha antes desses efeitos. Adaptadores transitórios de passagem ficam reservados às famílias de métodos `Router`, `Schema`, `Plugin`, `GranDB` e `HttpServer`; eles não substituem funções da Standard Library nem comprovam paridade funcional desses serviços. Os placeholders de `Auth`, `SEO` e `Turnstile` não ocultam mais a lógica ausente: essas chamadas exigem uma implementação Joss e falham com `JOSS-NATIVE-001` quando ela não existe. A paridade AOT de `strpos`, `substr`, `urldecode` e outras primitivas deve ser verificada separadamente em AMD64 e ARM64 antes de considerar completo um fluxo HTTP.

A decodificação de URL fica em `std/strings/url_decode.joss`. `urldecode` interpreta o sinal de mais como espaço e `rawurldecode` o preserva. Um escape percentual incompleto ou inválido preserva a entrada inteira.

As primitivas nativas `Socket::listen`, `Socket::accept`, `Socket::receive`, `Socket::send`, `Socket::close` e `Socket::tcp` são verificadas conforme a ABI. `Socket::tcp` delega apenas resolução (`getaddrinfo`) e `connect` ao sistema: Winsock no Windows, libc mais syscall no Linux/Android e libSystem mais syscall no macOS; HTTP/TLS permanece em Joss. No modo JIT, os callbacks de HostBridge continuam limitados a Windows AMD64; programas sem callbacks podem usar as primitivas nativas de socket nos targets compatíveis. Programas que apenas escutam ou usam sockets já abertos omitem as importações do resolvedor de conexões de saída.

As duas arquiteturas validam `Socket::listen` em `std/net/listener.joss`. O host deve ser `localhost` ou quatro octetos IPv4 de um a três dígitos decimais cada. São permitidos zeros à esquerda. A porta deve conter de um a cinco dígitos e estar entre 0 e 65535. Com `"0"`, o sistema escolhe uma porta livre. Se o host ou a porta forem inválidos, a chamada nativa retorna `null` antes de abrir o socket. Os adaptadores recebem a porta e o endereço na ordem de bytes da rede.

Em `std/net/listener.joss`, Joss abre o descritor, associa o endereço e solicita uma fila de 128 conexões. Se a associação ou a escuta falhar, libera o descritor. Para conexões de saída, `std/net/dial.joss` percorre os endereços do resolvedor, fecha cada tentativa malsucedida e libera a lista antes de retornar o socket ou propagar um cancelamento. `std/net/socket_object.joss` cria os sockets de conexão e de aceitação, valida o descritor e o tamanho de cada leitura ou escrita e marca o socket como fechado antes de liberar os recursos TLS e o descritor. Repetir o fechamento em sequência preserva qualquer nova conexão que tenha reutilizado esse número. Em POSIX, o descritor zero é válido.

O mesmo módulo Joss controla a negociação de `Socket::tls` com OpenSSL e escolhe o transporte de cada leitura e escrita. Exige os caminhos de confiança, a verificação do certificado e a identidade do servidor. Se uma dessas operações estiver indisponível ou a verificação falhar, libera os recursos e retorna `null`. Em uma tarefa cancelável, Joss determina se deve aguardar leitura ou escrita. Cancelar uma negociação libera a sessão, o contexto, o descritor e a referência à biblioteca antes de propagar o cancelamento.

Quando uma tarefa retorna um objeto e a variável que contém o `Future` não recebe outra atribuição, a geração de IR preserva o tipo nominal ao usar `await`. Assim, outra tarefa pode usar o socket retornado sem uma conversão explícita.

No Linux, `__joss_tcp_connect` passa o tempo limite em milissegundos ao resolvedor de Joss e a cada conexão TCP. O padrão é 3000. O valor 0 mantém os tempos limite de socket do sistema e o limite de 5000 ms por consulta DNS. Os limites de leitura e escrita bloqueantes se aplicam a cada operação. Novas tentativas e consultas sucessivas podem aumentar o tempo total. No Windows, macOS e Android, esse caminho ainda usa o tempo limite do sistema.

O método `$array->push(...)` retorna uma cópia superficial com os valores adicionados em ordem. A chamada sem argumentos também cria uma cópia. A implementação compartilhada está em `std/mem/array.joss`. A função `array_push` modifica o array recebido.

No Linux, `JossLinuxTCP::connectAddress(host, port)` abre conexões para endereços IPv4 e IPv6 numéricos. Joss prepara o endereço e entrega o descritor conectado ao mesmo `Socket` usado pelo transporte habitual. O caminho numérico pode ser executado no JIT em memória. A resolução de nomes continua em `Socket::tcp`.

`JossDNSMessage` codifica consultas A e AAAA e valida a pergunta, os comprimentos e a cadeia CNAME das respostas. O resolvedor explícito `JossLinuxDNS::lookup` usa TCP com um servidor DNS numérico e segue aliases CNAME entre respostas. `JossLinuxDNS::connectSystem` consulta `/etc/hosts` e usa os servidores, os domínios de busca e `ndots` de `/etc/resolv.conf` nas consultas TCP. O argumento `timeoutMs` de `JossLinuxDNS::lookup` limita cada operação bloqueante do socket DNS. Os drivers MySQL, PostgreSQL e SQL Server usam esse resolvedor no Linux e mantêm o nome solicitado para validar o certificado TLS. O prazo total e o prazo para esperas canceláveis ainda estão pendentes.

As chamadas `extern` AMD64 classificam separadamente argumentos inteiros/ponteiro e `float` conforme SysV, usam RDI–R9 e XMM0–XMM7, derramam excedentes para a pilha na ordem de origem e preservam alinhamento de 16 bytes. AAPCS64 aplica a mesma classificação independente sobre X0–X7 e D0–D7, incluindo retorno flutuante em D0 e spill alinhado dos excedentes. No Mach-O, o backend ISA chama por slots GOT non-lazy em `__DATA` e emite `__LINKEDIT` mais a metadata de bind do `dyld`; adicionar apenas `LC_LOAD_DYLIB` não é considerado link válido.

Todo Mach-O emitido inclui assinatura ad-hoc integrada (`LC_CODE_SIGNATURE`, SuperBlob e CodeDirectory SHA-256 por páginas de 4 KiB). No ARM64, os endereços de código, rodata, data e GOT usam `ADRP+ADD` relativos ao PC, não endereços absolutos incompatíveis com PIE e ASLR. Essas propriedades de formato não promovem o target a verificado sem execução em hardware macOS real.

Do mesmo modo, JPBC só define execução de plugins. Ao documentar
“compilação”, indique qual das representações está sendo usada.

Em JIT e AOT, um programa de console pode consultar a memória residente com `Memory::rss()` e solicitar uma coleta com `Memory::trim()`. Se o sistema não fornecer uma leitura de RSS, `Memory::rss()` retorna `0`. Os diagnósticos de crescimento comparam RSS quando as duas amostras estão disponíveis e continuam medindo o heap gerenciado separadamente.

Nos laços de aplicação `while`, `do while` e `foreach` que podem alocar memória, o compilador adiciona uma verificação ao avaliar a condição. Ela também ocorre após `continue`. A coleta automática respeita o limite adaptativo. Para evitar pausas frequentes com poucos objetos vivos, ela aguarda pelo menos 1 MiB de memória gerenciada, salvo quando a última amostra indica pressão ou pouco espaço disponível. Uma arena ativa ou uma tarefa sem raízes publicadas pode adiar a coleta. O limite não restringe a RAM do processo nem libera alocações manuais.

`Memory::gcStats()` informa a última pausa medida, o tempo acumulado de pausas e a pausa mais longa em `last_pause_ns`, `total_pause_ns` e `max_pause_ns`. Um relógio monotônico mede cada coleta concluída desde o momento em que o coletor pode ler as raízes até o fim da varredura e da amostragem da pressão de memória. Os contadores começam em zero e ignoram amostras indisponíveis.

A política escrita em Joss ajusta o limiar com o conjunto vivo, os bytes recuperados, o tempo de coleta e a taxa de alocação entre pausas. `bytes_since_collection` e `mutator_interval_ns` expõem a última amostra da taxa. `system_headroom_bytes` informa a folga de memória estimada no Windows e no Linux. No macOS, `-3` indica pressão normal e `-2` indica pressão elevada. `-1` indica que ainda não há uma amostra disponível. O runtime consulta o sistema operacional durante a coleta e usa o tamanho de página como margem mínima de alocação.

### Memoização automática de recursão

O IR compartilhado por JIT e AOT pode memoizar funções globais que recebem um ou dois parâmetros `int`, retornam `int`, operam sobre valores locais e podem fazer duas chamadas recursivas no mesmo caminho. A verificação exclui acesso a valores globais, E/S e chamadas a outras funções. Cada invocação, inclusive quando executada em paralelo, tem sua própria tabela e registra os resultados depois de calculá-los.

A política em `std/compiler/autodp.joss` começa com um orçamento de uma página do sistema. Só admite outra página quando observa reutilização e há margem no coletor. Se a amostra encher sem acertos, as chamadas recursivas seguintes deixam de consultar a tabela. Use `JOSS_DISABLE_AUTODP=1` para comparar a execução com a recursão original.

## Regra de dependência

As camadas da linguagem (`parser`, `typesystem`, `diagnostics`, `analyzer`) não importam `core`. `core` adapta seus registros ao analisador. Essa direção evita que o verificador de tipos dependa de efeitos colaterais do servidor ou do banco de dados.

O servidor mantém seus adaptadores HTTP fora do interpretador: `request_data.go` traduz `net/http` para o mapa estável consumido por Joss e `rate_limiter.go` encapsula o estado de limitação. `handler.go` continua como orquestrador e não deve voltar a absorver essas responsabilidades.

## Fronteiras internas do evaluator

As chamadas preservam uma única rota avaliada. `call_arguments.go` transforma expressões-fonte e aplica binding posicional/nomeado/default/ref; `call_method.go` instala parâmetros, administra o frame, recursão, defers e contrato de retorno; `callable_dispatch.go` adapta closures, métodos ligados, plugins e funções Go a essa rota; `evaluator_call.go` apenas resolve uma chamada-fonte e o domínio do built-in. Os entry points públicos históricos delegam, não reimplementam regras.

Os operadores infix são coordenados em `evaluator_infix.go` porque a ordem observável —coalescência, pipeline, short-circuit, entrada, avaliação à direita e saída— deve permanecer explícita. Seus comportamentos vivem por domínio em `evaluator_control.go`, `evaluator_pipeline.go`, `evaluator_numeric.go`, `evaluator_stream.go` e `evaluator_update.go`. Não se deve voltar a adicionar um operador diretamente ao coordenador salvo se afetar a ordem de avaliação.

No analyzer, `infer_nominal.go` amplia `typesystem.Assignable` com classes/interfaces do projeto; `infer_narrowing.go` cria escopos refinados por `is` e comparações com null. Essas regras permanecem separadas do runtime: compartilham tipos e metadados, não execução nem estado.

## Terceira fase de arquitetura — setembro de 2026

O analyzer tem um pipeline semântico explícito: coleta de declarações, escopo de projeto, contratos nominais, corpos/callables e diagnósticos. As responsabilidades são separadas em arquivos do mesmo pacote para preservar o encapsulamento e evitar APIs públicas artificiais. `call_resolution.go` e `member_resolution.go` projetam funções, métodos, nativos, primitivos e plugins para a assinatura semântica de `Callable`; a execução continua em `core`.

Antes de alterar a infraestrutura foram adicionadas caracterizações de runtime (fork/reset/reuse), HTTP (503, CORS, sessões, CSRF e resposta) e publicação (ZIP, traversal, lockfile e registry). Esses testes já encontraram e corrigiram um caso real de estado residual em `Runtime.Free`. O handler e a CLI continuam sendo coordenadores grandes: a extração fica condicionada a completar WebSocket, mapeamento de resposta e mais casos de registry.

As regras negativas são mantidas: analyzer não importa core, parser não conhece runtime, server não redefine semântica, formatter não descarta trivia para reutilizar lexer e VM não define semântica publicada. `@json` e `NativeMethodDefinition` seguem como dívidas P1 até dispor de uma representação comum sustentável.

## Quarta fase de arquitetura — setembro de 2026

O ciclo de vida do runtime vive em `runtime_lifecycle.go`: construção, pool, aquisição, bindings do host e reset. `Runtime.Free` elimina todo estado por requisição/por execução e caches; não fecha `DB`, porque o pool SQL é um recurso externo compartilhado cujo proprietário é a aplicação. `Fork` copia mapas mutáveis, reinicia cursores/caches e compartilha unicamente AST/planos/configuração imutável, registro de plugins e recursos externos. Testes concorrentes e de isolamento protegem essas regras.

`MainHandler` adquire o fork e registra imediatamente uma limpeza única. A adaptação de resultados reside em `response_writer.go`; a decodificação de requisições continua em `request_data.go`, o rate limiting em `rate_limiter.go` e sessão/CSRF permanece no handler até completar seus backends. A fronteira publicada reconhece string, JSON, RAW, FILE, STREAM e REDIRECT; outros valores continuam para o fallback de arquivo/404.

`NativeMethodDefinition` é metadado semântico, não reflexão em runtime. Publica apenas nome, retorno e parâmetros confiáveis, distinguindo aridade desconhecida. Stack, Queue e Math são a migração inicial; as demais classes usam o adaptador legado. Todas são finalmente projetadas para `analyzer.Callable` e catálogos gerados.

`pkg/viewtemplate` possui a sintaxe mínima compartilhada de diretivas. O scanner reconhece intervalos, aspas e parênteses aninhados; runtime e linter compartilham a interpretação de `@json`. Renderização, acesso a arquivos e políticas de lint permanecem em seus domínios.

A autoridade é dividida explicitamente: verdade sintática no parser, verdade de tipos no typesystem/analyzer, verdade de execução no Interpreter/core e tooling como projeção. A VM só participa em um corpus diferencial declarado para funcionalidades suportadas; nunca define semântica publicada.

## Quinta fase de arquitetura — setembro de 2026

A quinta fase consolida ownership, concorrência segura, contratos de sessão e ciclo de vida de plugins e WebSockets:

- **Ownership de Plugins e Drivers Nativos**: O registro de plugins compartilha catálogos e ASTs tratados como imutáveis; cada `Runtime` implementa `PluginAwareHost` e mantém motores AST e namespaces vinculados à sua execução. Os drivers dinâmicos usam ownership contado: o runtime carregador possui o handle, cada `Fork()` o retém e cada `Free()` o libera. O último proprietário executa `FreeLibrary`/`dlclose`; `Unload()` rejeita um descarregamento explícito enquanto existirem borrowers e é serializado com as chamadas ativas.
- **Contratos de Sessão e Flash em Respostas**: `memory`, `file` e `redis` são os únicos backends aceitos; um nome desconhecido falha explicitamente. Cada requisição recebe um snapshot que clona recursivamente mapas e slices JSON para impedir aliasing antes de `saveSession`. Qualquer falha ao persistir flash cancela `Location` e produz HTTP 500.
- **Isolamento e Callbacks WebSocket**: A conexão executa atualmente `onMessage` e `onClose`; o handler recebe o socket seguido dos parâmetros de rota posicionais. `onConnect`, `onError` e uma variável `$params` ainda não fazem parte do contrato implementado. O servidor fornece um runtime forkeado por requisição, enquanto os testes protegem limpeza, isolamento de panic e mensageria concorrente.
- **Defesa do Pool de Runtimes**: `Runtime.Free()` usa `atomic.Bool.CompareAndSwap` para que apenas um caller possa limpar e devolver uma instância ao `sync.Pool`. A inicialização global de assets é serializada independentemente para que aquisições concorrentes não escrevam no singleton simultaneamente.
- **Expansão de Metadados Nativos**: Nove classes usam `NativeMethodDefinition` (`Stack`, `Queue`, `Math`, `JSON`, `Markdown`, `UUID`, `Lang`, `Console`, `Zip`). As operações de texto são expostas como funções globais; os metadados nativos publicam os nomes e tipos de retorno das classes restantes.
- **Posicionamento Rune-Aware em View Templates**: O scanner e linter de diretivas (`pkg/viewtemplate`) computam colunas exatas contando runas UTF-8, garantindo consistência absoluta nos diagnósticos diante de caracteres multibyte.

## Vinculação de bibliotecas compartilhadas

Go compila o CLI de bootstrap. Os aplicativos usam o emissor de código de máquina do projeto e compartilham o mesmo IR em JIT e AOT. O [exemplo de `extern`](CLI.md#extern) mostra como declarar e testar uma biblioteca externa nos dois modos.

Os privilégios internos ficam vinculados à árvore sintática e ao caminho do módulo incorporado revisado em `std/authority.go`. Aplicações e plugins não os herdam ao chamar uma API pública ou imitar o caminho do módulo. Cada chamada externa direta exige um bloco `unsafe` dentro da função que a executa. Esse controle não isola a biblioteca externa do processo.

O JIT escreve e realoca a imagem sem permissão de execução. `FinalizeImage` publica código de leitura e execução em páginas separadas dos dados graváveis. `WithEntry` mantém a imagem ativa durante a chamada. A liberação aguarda as chamadas em andamento.

`JossBuffer` mantém o armazenamento privado. Consulte-o com `len()` e `cap()`. Se `ensure()` retornar `false`, o conteúdo e a capacidade anteriores permanecem válidos. Uma falha de alocação ao inicializar gera `JOSS-MEM-007`.

Os codecs Base64 e URL percorrem uma visão pelo tamanho em bytes. Um byte zero faz parte do conteúdo, mesmo no fim. FileStream preserva os bytes lidos e StreamReader mantém os zeros dentro de uma linha. JSON distingue o escape válido \u0000 de um byte zero literal inválido. Os leitores preservam os zeros em campos de texto com comprimento declarado. As strings C e os campos de protocolo terminados em zero mantêm as regras de terminação.
