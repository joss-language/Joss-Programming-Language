# Classes nativas e serviços integrados

[Índice](README.md) · [Funções globais](FUNCIONES_GLOBALES.md) · [Catálogo completo](CATALOGO_NATIVO.md)

Uma classe nativa fornece operações implementadas em Go. Registrado ao preparar
o tempo de execução; não requer importações. Uma fachada usa `Clase::metodo(...)`; um objeto
com estado use `$objeto->metodo(...)`. O catálogo lista **cada nome registrado,
seu retorno publicado e o manipulador de origem**. Este guia explica os contratos e o contexto;
Os aliases de catálogo herdam o contrato de seu nome principal, a menos que seja indicada dívida.

Os parâmetros entre colchetes são opcionais na notação de referência.
Muitas APIs retornam nulo/falso ou imprimem um erro em vez de lançar uma exceção.
O fato de o analisador aceitar uma chamada nativa não demonstra aridade correta: faltando
metadados de parâmetro em parte da biblioteca.

A política de `Request` vive nos proprietários Joss de
`std/http/request.joss`: `all`, `except`, `cookie`, `header`, `root`, `method`,
`isMethod`, `path`, `url`, `uri`, `ip`, `userAgent`, `bearerToken`, `has`,
`file` e `hasFile` são derivados de
`Request::input`.

Em AMD64 e ARM64, `request` e `Request::input` consultam o mesmo contexto em Joss em `std/http/session_host.joss`. O valor padrão só se aplica quando a chave está ausente. Os valores explícitos `null`, `false` e `0` são preservados. Cada tarefa mantém sua própria requisição e sessão. A limpeza libera essas referências e remove os dados temporários, o erro de sessão e o token CSRF antes de reiniciar a arena. `Request::header` retorna `""` quando o cabeçalho não existe.

## Utilitários sem serviços externos

| Classe e assinatura | Resultado, erros e exemplo |
|---|---|
| `Math::random(min,max)` | inteiro inclusivo; requer dois inteiros e intervalos válidos; Faixa invertida pode causar pânico. Não criptográfico. Ex.: Matemática::aleatório(1,6). |
| `Math::floor(n)`, `ceil(n)`, `abs(n)` | resultado flutuante para entradas numéricas conversíveis; Eles não são equivalentes em tipo aos auxiliares globais de piso/teto. |
| `UUID::generate()`, `v4()` | Identificador UUID v4 textual gerado com entropia do sistema operacional. A memória temporária de entropia é liberada a cada chamada. |
| `JSON::parse(texto)`, `decode(texto)` | Valor decodificado ou nulo; Os números JSON são flutuantes, e não números inteiros arbitrariamente precisos. |
| `JSON::stringify(valor)`, `encode(valor)` | JSON compacto ou "" em caso de falha. |

`json_decode(texto)`, `JSON::parse(texto)` e `JSON::decode(texto)` compartilham
o parser canônico em `std/json/decoder.joss`. Ele aceita objetos, arrays,
literais, números e escapes Unicode, incluindo pares substitutos. O
interpretador, JIT e AOT chamam o mesmo parser quando o argumento tem tipo
estático `string`. A emissão nativa ainda descarta as etiquetas dinâmicas de
valores `mixed`; por isso, argumentos dinâmicos e a leitura de strings de
objetos JSON ainda não têm paridade completa entre JIT e AOT. Também rejeita
caracteres de controle U+0000–U+001F sem escape em strings JSON.
| `Markdown::toHtml(texto)`, `readFile(ruta)` | HTML renderizado; readFile requer capacidade de sistema de arquivos. Não substitui a autorização de rota nem a higienização de conteúdo não confiável. |
| `new Stack()` → `push(valor)`, `pop()`, `peek()` | Pilha: último a entrar, primeiro a sair. pop remove; vazio retorna nulo. |
| `new Queue()` → `enqueue(valor)`, `dequeue()`, `peek()` | Fila: primeiro a entrar, primeiro a sair. desenfileirar remove; nulo nulo. |
| `new Exception(mensaje,[codigo])` → `getMessage()`, `getCode()` | Objeto de erro com campos; código padrão 0. Não gera um diagnóstico JOSS. |
| `FileStream::open(ruta, modo)` | Fluxo de arquivo binário ou de texto (`read`, `write`, `seek`, `size`, `close`); requer capacidade de sistema de arquivos. |
| `StreamReader::open(fuente)` | Leitor de streams por linhas ou completo (`readLine`, `readToEnd`, `close`); requer capacidade de sistema de arquivos. |
| `StreamWriter::open(destino, append)` | Escritor de streams (`write`, `writeLine`, `flush`, `close`). As gravações retornam a contagem de bytes, incluindo a quebra de linha adicionada por `writeLine`. Requer capacidade de sistema de arquivos. |
| `Socket::tcp(host, puerto)`, `listen(...)` | Sockets de rede TCP cliente/servidor (`connect`, `listen`, `accept`, `send`, `receive`, `close`); requerem capacidade de rede. |
| `DateTime::now()`, `parse(texto)`, `create(...)` | Datas e horas orientadas a objetos (`format`, `timestamp`, `iso`, `add`, `sub`, `diff`). |
| `DateInterval::days(n)`, `hours(n)`, ... | Intervalos de tempo para operações aritméticas em `DateTime`. |
| `new Mutex()`, `new RWMutex()`, `new WaitGroup()` | Primitivas de sincronização concorrente seguras (`lock`, `unlock`, `add`, `done`, `wait`). |<!-- joss-run: ["abc", "1", "dos", "uno"] -->

`FileStream::seek` retorna a posição absoluta em bytes após mover o cursor. Um leitor ou gravador aberto sobre um `FileStream` compartilha o cursor. Fechar o adaptador mantém o arquivo original aberto. `readLine()` retorna `""` para uma linha vazia e `null` ao chegar ao fim do arquivo. Preserva a última linha mesmo sem uma quebra de linha.

`DateTime::create` e `DateTime::parse` sem fuso usam UTC. Em uma data ISO com `T`, o sufixo `Z` indica UTC. Um deslocamento como `+05:30` ou `-03:30` é mantido por `iso()` e pelas operações com datas. `timestamp()` representa o mesmo instante em segundos Unix. `DateTime::now()` usa o deslocamento local.
```joss
print(trim(" abc "))
print(strpos("casa", "a"))
var $pila = new Stack()
$pila->push("uno")
$pila->push("dos")
print($pila->pop())
print($pila->peek())
```
`Markdown::readFile` e `Markdown::toHtml` usam o mesmo renderizador em Joss em x86-64 e ARM64. No Linux ARM64, `joss run` executa programas que renderizam Markdown como binários nativos vinculados.

## HTTP de saída

Um cliente HTTP solicita informações de outro servidor; O roteador responde às solicitações
que chegam à sua aplicação. Não os confunda.

| Assinatura HTTP | Retorno e comportamento |
|---|---|
| `get(url,[headers])`, `delete(url,[headers])` | Corda corporal; o erro pode ser semelhante a "". Tempo limite de 15 segundos. |
| `post/put/patch(url,[datos,headers])` | Corpo de corda. O mapa é serializado para JSON ou formulário, se Content-Type indicar. |
| `head(url,[headers])`, `options(url,[headers])` | Mapa dos primeiros cabeçalhos por nome; vazio diante de certos erros. |
| `json(metodo,url,[datos,headers])` | Valor JSON decodificado; erros podem ser convertidos para mapear error.message. Tempo limite de 30 segundos. Um HTTP 4xx com JSON válido ainda retorna esse JSON. |
| `request(metodo,url,[opciones])` | mapa de status, status_text, corpo, cabeçalhos, sucesso; pode incluir json ou erro. o sucesso requer 2xx. |

Opções de solicitação: `headers` e `query` como mapas; órgão prioritário
`body`, depois `json`, depois `form`; `timeout` em segundos (15 se <=0);
`follow_redirects` bool, verdadeiro por padrão. A chave json é decodificada
automaticamente somente quando o corpo começa com { ou [. Uma falha de rede
fornece status 0 e erro, não uma resposta HTTP bem-sucedida.

Fragmento Contextual: Requer um servidor escutando nesse endereço.<!-- joss-check: necesita servicio HTTP local -->
```joss
var $respuesta = Http::request("GET", "http://127.0.0.1:8080/saludo/Ana", {"timeout": 3})
$respuesta["success"] ? {
    print($respuesta["body"])
} : {
    print("No se pudo consultar el servicio")
}
```
`Http::query` possui código interno mas **não está registrado**. Usar
`Http::request("QUERY", url, opciones)` se o servidor suportar esse método.

## Servidor, solicitação e resposta

`Server::start()` atende solicitações simultâneas à mesma rota sem exigir `async` no controlador. A segunda solicitação pode terminar enquanto a primeira aguarda. Com uma única CPU há duas tarefas de atendimento e o escalonador alterna o trabalho quando uma delas é suspensa. Se todas estiverem ocupadas, a próxima solicitação aguarda. Use `async` para iniciar operações independentes dentro de uma solicitação.

Cada solicitação herda as entradas, exclusões e os provedores de `Sitemap` registrados na inicialização. As alterações feitas no controlador são descartadas ao final. Um WebSocket se inscreve com `$ws->subscribe($canal)` e sai com `$ws->unsubscribe($canal)`. Um controlador HTTP no mesmo processo pode chamar `WebSocket::publish($canal, $mensaje)` para avisar esses assinantes. Verifique as permissões antes de inscrever ou publicar.

A tabela de conexões HTTP e WebSocket cresce sob demanda, sem um teto fixo do Joss. A memória, os descritores disponíveis e os limites do sistema determinam a capacidade real. Mensagens incompletas liberam os trabalhadores enquanto aguardam dados. Os cabeçalhos HTTP admitem até 64 KiB e o corpo até 8 MiB. Solicitações incompletas expiram após 30 segundos. Os controladores usam um grupo limitado de trabalhadores. Cada solicitação HTTP ou evento de WebSocket que usa GranDB abre uma conexão própria sob demanda e a fecha ao terminar. Conclua cada transação no mesmo evento. Use um arquivo para compartilhar dados SQLite entre solicitações. Cada conexão a `:memory:` cria um banco independente. Use `JOSS_HTTP_SERIAL=1` para processar eventos em série.

Por padrão não há cota de solicitações por IP. Um valor positivo de `RATE_LIMIT_REQUESTS` ativa a cota para HTTP e a abertura de WebSockets. A janela padrão é de 60 segundos. Mensagens de conexões abertas não consomem essa cota.

| Classe | Contratos |
|---|---|
| `Router` | get/post/put/patch/delete/head/options/query(caminho,manipulador); qualquer(caminho,manipulador); match(métodos, caminho, manipulador); api(caminho,manipulador); ws(caminho, manipulador). Cadastrar rotas; não faz solicitações de saída. group(name,callback), middleware(name), RegisterMiddleware(name,callback), end() gerencia middleware. Consulte [HTTP](CONTROLADORES.md) e [middleware](MIDDLEWARE.md). |
| `Request` | input/post(key,[default]) obtém dados combinados; all() e except(arrayClaves) retornam um mapa filtrado por uma lista específica de campos internos. Eles não são uma validação ou uma lista de campos permitidos. |
| `Request` | file(chave) → mapear com conteúdo ou nulo; hasFile/hasfile(chave) → bool; esses acessores são derivados de `Request::input` em Joss. `has(key)` requer valor diferente de null e "". |
| `Request` | cookie(chave,[padrão]), header(chave), root(), method(), isMethod/ismethod(verbo), path(), url(), uri(), ip(), userAgent/useragent(), bearerToken/bearertoken(). A política está em `std/http/request.joss`; `header` retorna `""` quando ausente e `uri` prioriza `_uri` antes de `path`. `url` retorna a rota e não promete URL absoluta. Sem contexto vários retornam valores padrão. |
| `Response` | json(dados,[status=200]), erro(mensagem,[status=400]), redirecionamento(url,[status=302]), back(), raw(corpo,[status=200,mime,cabeçalhos]), stream(retorno de chamada), download(caminho,[nome]). retornar WebResponse; download e stream são resolvidos ao despachar HTTP. |
| `Redirect` | to(url,[status=302]) → WebResponse. |
| `WebResponse` | com(chave,valor) adicione flash; withCookie(nome,valor), withHeader(nome,valor), status(código) sofrem mutação e retornam a mesma resposta. |
| `Session` | get(chave), put(chave,valor), has(chave), esquecer(chave), todos(). Nenhuma sessão injetada retorna nulo; não faz login chamando a fachada. |
| `View` | render(nome,[mapa]), existe(nome), compartilhar(chave,valor) ou compartilhar(mapa). Consulte [visualizações](VISTAS.md). |
| `Stream` | Objeto recebido pelo retorno de chamada SSE: send(data) ou send(type, data), close(). Sem um escritor válido não funciona. |
| `WebSocket` | enviar(mensagem), onMessage(retorno de chamada), onClose(retorno de chamada), inscrever-se(canal), cancelar(canal), publicar(canal, mensagem), subscriberCount(canal), transmitir(mensagem), fechar(). Hub local para o processo; [contrato completo](WEBSOCKETS.md). |
| `Server` | start() solicita modo servidor do host; Não é um novo ouvinte independente em nenhum contexto. spawn(nome, comando, porta) inicia o processo auxiliar e registra o proxy de acordo com a configuração; precisa de permissão de execução. |
| `Middleware`, `Migration` | Classes base registradas sem métodos nativos públicos; Convenções de estrutura, não tipo de interfaces de sistema. |

Nos uploads use `$archivo["content"]`. Para binários use raw com MIME e
Disposição de conteúdo adequada ou download para arquivo. O corpo HTML normal
pode receber recarga a quente em desenvolvimento.

## Dados, estado e armazenamento

| Classe e assinaturas | Retorno, contexto e erros |
|---|---|
| `GranDB` | Operações de construtor e SQL: [referência completa](MODELOS.md). Requer banco de dados configurado. || `Schema`, `Blueprint` | Alterações de tabela/coluna: [Construtor de esquema](SCHEMA_BUILDER.md). Nomes como inteiro, duplo e booleano são métodos SQL válidos, não aliases do tipo Joss. |
| `SQLite::open(ruta)`, `query(sql,[bindings])`, `close()` | Conexão SQLite nativa; abrir/fechar bool, coleção de consultas ou impressão nula e de erros. Mantenha a conexão com a instância. |
| `Cache::put(clave,valor,[segundos=60])` | Cache global na memória do processo; verdadeiro ou nulo para argumentos inválidos. Não persistente. |
| `Cache::get(clave,[default])`, `has(clave)`, `forget(clave)` | get retorna valor/padrão/nulo. A entrada expirada retorna nulo mesmo que o padrão tenha sido entregue. tem bool; esqueça verdadeiro/nulo. |
| `Redis::connect(host,[password,db])` | Configura host:porta para o cliente. Sem configuração manual usa REDIS_HOST, REDIS_PORT, REDIS_USER, REDIS_PASSWORD e REDIS_DB. As sessões sempre usam o ambiente. |
| `Redis::set(clave,valor,[ttl])`, `get(clave)`, `has(clave)` | RESP2 nativo. get preserva os bytes, inclusive a string vazia, e retorna null em caso de ausência ou erro. TTL em segundos. |
| `Redis::del(clave)`, `forget(clave)`, `ttl(clave)`, `flush()` | Limpo, TTL em segundos (-1 sem expiração, -2 ausente); flush libera o banco de dados Redis atual. |
| `UserStorage::put(token,nombre,contenido)` | Bool; armazenamento local/OCI selecionado por ambiente; requer configuração e tabelas internas. |
| `UserStorage::get(token,nombre)`, `getToFile(token,nombre,destino)`, `delete(token,nombre)` | String/nulo, bool e bool respectivamente. O token pode ser um usuário com user_token. |
| `UserStorage::path([ruta])` | Rota local em armazenamento; não baixa objetos OCI. |

A biblioteca padrão assina requisições OCI em Joss. A assinatura usa `libcrypto.so.3` no Linux e CryptoAPI no Windows.

`Zip::extract(archivo,destino)` — Em `run` e `build`, Joss Native extrai ZIP32 de volume único com nomes ASCII e entradas armazenadas ou DEFLATE. Exige um destino novo com diretório pai existente. Os limites são 4096 entradas, 128 MiB por arquivo e 512 MiB no total. Descarte o destino parcial se retornar false.

Não use um cache como única cópia de informações insubstituíveis. Um mapa salvo
no Cache ainda pode compartilhar seu conteúdo: o contêiner simultâneo não
torna automaticamente todos os valores armazenados seguros.

## Sistema, plugins e tarefas

`Memory::gcStats()` informa separadamente os objetos recuperados (`objects_reclaimed`) e os bytes recuperados (`bytes_reclaimed`). Na execução nativa, `bytes_reserved` mede a memória mantida pelo heap do GC, `bytes_reusable` mede a capacidade dos objetos livres, e `bytes_released` acumula os bytes devolvidos ao alocador da plataforma. `Memory::rss()` mede o processo, e `Memory::arenaUsed()` informa o uso da arena ativa sem percorrer seus blocos.

Na execução nativa, `worker_capacity` informa o número de CPUs lógicas detectadas pelo runtime na primeira consulta bem-sucedida. O Linux usa a afinidade da thread principal. No Windows com vários grupos de processadores, a máscara do processo pode abranger apenas o grupo primário. Essa capacidade independe do número de threads ou tarefas ativas.

Várias tarefas podem aguardar o mesmo `Future`. A tarefa publica seu resultado e avisa quem está esperando, inclusive em programas sem `cancel`. Se a tarefa tiver uma thread dedicada, uma única thread aguarda seu término e libera o recurso nativo.

Na execução nativa, `$socket->send($texto)` retorna a quantidade de bytes escritos em uma tentativa. Uma escrita parcial pode terminar no meio de um caractere UTF-8. HTTP, WebSocket e TLS retomam a escrita no próximo byte pendente. `$socket->receive($limite)` pode retornar menos bytes do que o solicitado. Preserva os zeros binários e usa 4096 bytes quando o limite é zero ou negativo.

No Linux e no Windows, `cancel` acorda uma leitura TCP sem TLS que esteja bloqueada em uma tarefa `async`. Se o cancelamento vencer a espera, `await` propaga `ExecutionCancelled`. A conexão permanece aberta e outra tarefa pode continuar a leitura.

`thread_handles` conta os recursos de threads nativas ainda associados a um `Future`. O runtime os libera ao concluir `await` ou ao coletar um `Future` inacessível cuja thread já terminou.

Cada instância de uma clausura carrega seu próprio ambiente de captura. A chamada nativa entrega esse ambiente diretamente à função compilada.

Cada thread nativa tem seu próprio estado de alocação. Uma tarefa usa o heap gerenciado até abrir sua própria arena. Quando uma requisição inicia uma tarefa `async`, o GC assume os blocos da requisição quando ela termina. Capturas e resultados podem manter referências a esses blocos.

`await` entrega o resultado de uma tarefa como `mixed` e preserva o tipo do valor. Um resultado booleano mantém sua identidade nas comparações estritas.

Uma exceção não capturada na thread principal encerra a execução com código 1. No JIT em memória do Windows, uma tarefa que falha registra o erro e `await` encerra a execução com esse código depois de aguardar a thread. Nos destinos POSIX, `joss run` executa os programas que usam `async` por meio de um binário nativo vinculado para resolver as funções de threads da plataforma.

Os manipuladores de `try/catch` ficam na pilha da thread que os instalou. Ao sair de um `try` por `return`, `break` ou `continue`, o runtime remove os manipuladores dos escopos encerrados.

`JossArena` reserva o primeiro bloco ao receber uma alocação. Na reutilização, limpa a memória usada anteriormente à medida que a entrega. `snapshot($handle)` retorna uma cópia `JossBytes` independente da arena explícita ou `null` se o handle expirou ou pertence a outra arena.

Ao encerrar uma requisição, o runtime verifica o limite do heap persistente. Ao atualizar a conexão para WebSocket, mantém a rota no heap gerenciado e reinicia a arena HTTP antes de chamar o handler e ler os quadros. O coletor valida os intervalos de raízes antes da marcação e percorre o grafo com um índice de endereços e uma fila de objetos vivos. A thread principal pode coletar quando todas as tarefas ativas publicaram suas pilhas e raízes durante uma espera segura em `sleep`, `usleep`, `await` ou `Socket::accept`. As tarefas também publicam suas raízes durante leituras TCP e TLS de texto e de bytes. O coletor mantém o buffer de recepção e o trata como um bloco de bytes sem referências. As tarefas retiram essas raízes antes de retomar a execução. A coleta é adiada enquanto uma tarefa estiver executando ou mantiver uma arena ativa. `Memory::gcStats()` informa o número de tarefas em espera segura em `parked_threads`.

O driver de sessões `memory` mantém uma cópia por sessão, libera a cópia anterior ao salvar e remove sessões expiradas ao ler. `SESSION_MAX_ENTRIES` limita o número de sessões armazenadas e prioriza as acessadas mais recentemente.

Com `MEMORY_WARN_MB`, o servidor avisa quando o RSS atinge o limite em MiB. Ele volta a avisar após observar uma recuperação abaixo do limite e um novo cruzamento. O limite opcional `MEMORY_AUTO_TRIM_MB` solicita uma redução por cruzamento.

| Assinatura | Contrato |
|---|---|
| `System::env(clave,[default])` | Valor de r.Env ou padrão. |
| `System::Run(comando)` | A execução nativa passa um comando de confiança ao interpretador de comandos e retorna um `int`. O Windows fornece o código de saída e o POSIX fornece o estado bruto de espera. Para `exit 7` os valores são `7` e `1792`, respectivamente. O zero continua sendo um inteiro em `mixed` e após `await`. Um byte nulo no comando resulta em `-1`. |
| `System::load_driver(ruta,[nombre])` | Bool ao carregar DLL/SO/dylib ABI C v1; depende da plataforma/construção. |
| `System::driver_call(nombre,metodo,[args])` | Resultado JSON decodificado, texto ou nulo em caso de erro. |
| `System::log(mensaje)`, `sleep(segundos)`, `now([días])` | Log, espera inteira e data textual delegada a `now("Y-m-d H:i:s", días)` da biblioteca Joss. |
| `Plugin::platform()`, `path(nombre,ruta)` | plataforma os-arch e caminho de recursos; Rotas inválidas podem ser iniciadas. |
| `Plugin::call(nombre,metodo,[args])`, `stream(nombre,metodo,[args,callback])` | Ponte para plugin; resultados polimórficos e erro de mapa/nulo dependendo da rota. [Plugins](PLUGINS.md). || `new Process(comando,[arrayArgs])` | Preparar processo; requer permissão. start() → bool; wait() → código de saída ou -1; matar() → bool; pid() → inteiro; stdin(texto) → instância; stdout_chan()/stderr_chan() → canais. Drene as saídas para evitar bloqueios. |
| `Cron::schedule(nombre,expresion,callback)` | Registrar trabalhos de casa; cron de minuto com gramática e estado local limitados. |
| `Task::on_request(nombre,intervalo,callback)` | Atualmente inicia goroutine ao ligar; intervalo não é usado. Não promete execução para cada solicitação. |

Para coordenação e fechamento de canais leia [concurrency](CONCURRENCIA.md).
Os recursos externos não são serializáveis ​​como os dados da linguagem comum.

## Identidade, tradução e publicação

Auth, AuthLoginResult, MFA e TwoFactor são explicados em
[autenticação](AUTENTICACION.md): precisa de contexto, tabelas e uma política
autorização do pedido.

`Lang::get(clave,[reemplazos])` tradução de retorno; `set(locale)` altera o local;
`locale()` consulta os atuais e `locales()` lista os disponíveis. Os arquivos
idioma são carregados pela infraestrutura i18n. A tradução não foi obtida
da rede automaticamente.

`SEO::title(texto)`, `description(texto)`, `keywords(textoOArray)`,
`canonical(url)`, `og(propiedad,contenido)` e `meta(nombre,contenido)`
atualizar metadados; `render()` produz HTML. **SEO::twitter não está registrado**:
use meta para nomes do Twitter:*.

`Sitemap::add(url,[lastmod,changefreq,priority])` ou `add(mapa)`, `exclude(rutaOArray)`,
`generate()`, `xsl()` geram XML/XSL. `provider(callback)` registra um provedor
dinâmico de URLs. Veja [SEO e sitemap](SEO_SITEMAP.md).

`IndexNow::key([clave])`, `enabled()`, `keyLocation([base])` e `submit(urls,[clave])`
permitem indexação instantânea em tempo real para Bing e Yandex. O comando
`joss indexnow generate` configura a chave automaticamente no ambiente.

A lista fechada do [catálogo](CATALOGO_NATIVO.md) permite verificar quais APIs
estão disponíveis. A presença de uma função Go, um comentário ou sugestão
do editor não é suficiente para torná-lo um método público.
