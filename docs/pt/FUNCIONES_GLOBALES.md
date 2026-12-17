# Funções globais

[Índice](README.md) · Antes: Funções [FUNCIONES.md](FUNCIONES.md) · [Classes nativas](MODULOS_NATIVOS.md)

Essas funções são fornecidas pelo runtime ou pela Standard Library Joss, sem pacotes extras nem instalação. `now()` é implementada em `std/date/` e compartilha a semântica entre o interpretador e a compilação nativa.
A assinatura nesta página descreve o uso suportado pelo despachante; nem todos
os parâmetros são publicados no analisador. `[x]` indica um argumento
opcional e `...` indica vários argumentos. Não são personagens que você deva copiar.

As famílias compartilham exemplos no final. Aliases de funções como
`doubleval` ainda existem; isso não restaura o tipo de fonte excluído
`double` . Os retornos declarados para ferramentais podem ser consultados no catálogo gerado
[CATALOGO_NATIVO.md](CATALOGO_NATIVO.md) ; O resultado do tempo de execução é descrito abaixo.

## Conversão e consultas do tipo

| Assinatura | Resultado e limites | Exemplo |
|---|---|---|
| `intval(valor)` | Todo; truncar float/decimal, bool definido como 0/1; inválido ou ausente dá 0. | `intval("12")` → 12 |
| `floatval(valor)` , `doubleval(valor)` | Flutuação aproximada; inválido dá 0. | `floatval("1.5")` |
| `decimal([valor])` | Decimal de número/texto/bool; inválido ou nulo dá zero. Os sufixos textuais m/M/d/D são cortados. | `decimal("1.25")` |
| `strval(valor)` | Formato Text by Go, null fornece texto vazio. Não é JSON. | `strval(12)` |
| `boolval(valor)` | Retorna `bool` com as mesmas regras das condições. Ambos os sinais de zero e as coleções vazias são falsos. O texto `"0"` é verdadeiro. | `boolval("")` → false |
| `is_numeric(valor)` | Bool: número ou texto interpretável como float/decimal. Não valida um domínio como “idade”. | `is_numeric("12")` |
| `is_int(valor)` , `is_integer(valor)` | Bool; inteiro, sem converter strings. | `is_int("12")` → falso |
| `is_float(valor)` , `is_double(valor)` | Bool; flutuar, não convertido. | `is_float(1.5)` |
| `is_decimal(valor)` | Bool; decimal concreto. | `is_decimal(1m)` |
| `is_string(valor)` | Bool; texto específico. | `is_string("a")` |
| `is_array(valor)` | Bool; matriz/fatia, não mapa. | `is_array([1])` |
| `is_null(valor)` | Bool; ausência de valor; nenhum argumento também é verdadeiro. | `is_null(null)` |
| `isset(expresiones...)` | Verifica a existência de variáveis, índices de array e chaves de map. Um valor vinculado a `null`, `false` ou `0` conta como presente. A avaliação para na primeira ausência. | `isset($nombre)` |
| `empty(expresion)` | Forma especial: verdadeiro se não existir ou se o valor for falso de acordo com as regras de tempo de execução. | `empty($ausente)` |

Na execução nativa, `intval`, `floatval` e `doubleval` aceitam espaços Unicode nas extremidades, sinal e expoente decimal. Por exemplo, `intval(" +1.5e2 ")` retorna `150` e `intval("12abc")` retorna `0`. A leitura de inteiros de 64 bits com sinal é exata. A conversão para float mantém até 18 algarismos significativos e o arredondamento pode variar para entradas mais longas. Texto hexadecimal, `NaN` e `Inf` retornam `0`.

Quando um valor do tipo `float` está fora do intervalo dos inteiros de 64 bits com sinal, `intval` retorna `-9223372036854775808` nas duas arquiteturas. Para valores dentro do intervalo, trunca em direção a zero.

As conversões explícitas são permissivas; Eles não substituem a validação.
Para condições exatas, compare com `0` , `null` ou `""` dependendo de qual
você precisa. Consulte os tipos [SISTEMA_TIPOS.md](SISTEMA_TIPOS.md) e a sintaxe [SINTAXIS.md](SINTAXIS.md) .

## Matrizes funcionais, mapas e coleções

| Assinatura | Resultado, mutação e erros | Exemplo |
|---|---|---|
| `len(array|map)`, `count(array|map)` | Número de elementos de uma coleção. Use `strlen` para texto. | `count([2,3])` → 2 |
| `keys(map)` , `array_keys(map)` | Matriz de chaves sem ordem garantida; inválido dá []. | `keys({"a":1})` |
| `values(map)` , `array_values(map)` | Matriz de valores sem pedido garantido; inválido dá []. | `values({"a":1})` |
| `explode(separador, texto)` | Array de segmentos; requer duas strings e o analisador rejeita tipos incompatíveis. | `explode(",", "a,b")` |
| `append(array, elemento)` | Retornar array expandido; reatribui o resultado. Inválido dá nulo. | `$a = append($a, 2)` |
| `merge(array1, array2)` | Novo contêiner com ambas as sequências; inválido dá nulo. | `merge([1],[2])` |
| `array_merge(primero, otros...)` | Matriz concatenada ou mapa combinado de acordo com o primeiro argumento; as últimas chaves vencem. Ignore o seguimento de outros tipos; inválido dá []. | `array_merge({"a":1},{"a":2})` |
| `array_push(array, elementos...)` | Matriz Expandida; não retorna comprimento. Reatribuir. Inválido dá nulo. | `$a = array_push($a,2,3)` |
| `end(array)` , `array_pop(array)` | Último elemento ou nulo. **Eles não reduzem a matriz**. | `array_pop([1,2])` → 2 |
| `array_shift(array)` | Primeiro elemento ou nulo. **Não reduz a matriz**. | `array_shift([1,2])` → 1 |
| `array_slice(array,inicio,[longitud])` | Vista de superfície; negativos em relação ao final; sai dá []. Compartilhe armazenamento. | `array_slice([1,2,3],1)` |
| `array_unique(array)` | Nova matriz, igualdade por representação textual; você pode mesclar valores de diferentes tipos. | `array_unique([1,1,2])` |
| `array_fill(inicio_o_longitud, cantidad_o_valor, [valor])` | Nova matriz preenchida com o valor indicado. Aceite `(longitud, valor)` ou `(inicio, cantidad, valor)` . Inválido fornece []. | `array_fill(3, "x")` → `["x","x","x"]` |
| `array_reverse(array)` | nova matriz invertida; inválido dá []. | `array_reverse([1,2])` |
| `array_column(array,clave)` | Valores dessa chave nos elementos do mapa; omite outros elementos/chaves ausentes. | `array_column([{"id":1}],"id")` |
| `in_array(valor,array)` | Bool; em matrizes Joss, ele suporta igualdade profunda ou textual. | `in_array(1,["1"])` → verdadeiro |
| `array_key_exists(clave,map)` | existência bool; não deve ser confundido com valor não nulo. | `array_key_exists("a",{"a":null})` |
| `map_delete(map, clave)` | Remove uma chave do mapa compartilhado; não faz nada se o mapa for null ou a chave não existir. | `map_delete($datos, "temporal")` |
| `map(array, closure)` | Retorna um novo array aplicando `closure` a cada elemento. | `map([1,2], func(int $x): int { return $x * 2 })` |
| `filter(array, closure)` | Retorna um novo array com os elementos onde `closure` retorna verdadeiro. | `filter([1,2,3], func(int $x): bool { return $x > 1 })` |
| `sum(array)` | Soma numérica dos elementos; preserva `decimal` , verifica o estouro de número inteiro e rejeita a mistura de `float` com `decimal` ( `JOSS-ARITH-003` ). | `sum([10, 20, 30])` → 60 |

## Texto e formato

| Assinatura | Resultado e limites | Exemplo |
|---|---|---|
| `print(valores...)` , `echo(valores...)` | Eles imprimem cada argumento com uma quebra de linha; retornar nulo. | `print("Hola")` |
| `printf(formato,valores...)` | Formato Go, sem salto implícito; retornar nulo. | `printf("%s: %d\\n","Edad",20)` |

<!-- joss-run: ["null"] -->
```joss
echo null;
```
| `strlen(texto)` | Número de pontos Unicode; nulo dá 0. | `strlen("é")` → 1 |
| `str_contains(texto,parte)` | Bool; requer duas strings. | `str_contains("casa","as")` |
| `str_starts_with(texto,prefijo)` | Prefixo bool. | `str_starts_with("abc","a")` |
| `str_ends_with(texto,sufijo)` | Postfix bool. | `str_ends_with("abc","c")` |
| `str_replace(buscar,reemplazo,texto)` | Substitui todas as correspondências. | `str_replace("a","o","casa")` |
| `strtolower(texto)` | Unicode minúscula. | `strtolower("HOLA")` |
| `strtoupper(texto)` | Unicode maiúscula. | `strtoupper("hola")` |
| `ucfirst(texto)` , `lcfirst(texto)` | Altere o primeiro ponto Unicode para maiúsculas/minúsculas. | `ucfirst("hola")` |
| `ucwords(texto)` | Capitalização de acordo com Go strings.Title; não análise linguística. | `ucwords("hola mundo")` |
| `trim(texto,[conjunto])` | Remove espaços ou caracteres Unicode do conjunto nas extremidades. | `trim(" hola ")` |
| `ltrim(texto,[conjunto])` , `rtrim(texto,[conjunto])` | Apare em uma extremidade; espaços ASCII padrão. | `ltrim(" hola")` |
| `substr(texto,inicio,[longitud])` | Pontos Unicode; negativos em relação ao final; sai dá "". | `substr("abc",-2)` → bc |
| `strpos(texto,parte)` | Posição em pontos Unicode ou falso se estiver faltando. Zero é uma correspondência válida. | `strpos("abc","a")` → 0 |
| `implode(separador,array)` | Converte os elementos do array para texto e os une; requer uma string e um array. | `implode("-",[1,2])` |
| `str_pad(texto,longitud,[relleno])` | Adiciona preenchimento à direita em **bytes**, espaço padrão. O enchimento vazio pode causar pânico; não use. | `str_pad("7",3,"0")` → 700 |
| `str_repeat(texto,cantidad)` | Texto repetido; Negativo é igual a zero. | `str_repeat("a",3)` |
| `str_random([longitud])` | Texto alfanumérico não criptográfico, 16 por padrão; zero ou negativo retorna texto vazio. Não use para tokens ou segredos. | `str_random(8)` |
| `html_escape(valor)` | Escapes &, <, > e aspas para HTML; nulo dá "". | `html_escape("<b>")` |
| `md5(texto)` , `sha1(texto)` , `sha256(texto)` | resumo hexadecimal de bytes; sem criptografia ou hash de senha. | `sha256("dato")` |
| `base64_encode(texto)` | Texto Base64, sem segredo criptográfico. | `base64_encode("a")` → YQ== |
| `base64_decode(texto)` | String de bytes ou falso se for inválido. | `base64_decode("YQ==")` |

Para senhas, use o contrato Auth. Para caracteres percebidos como emojis compostos
, consulte unidades de texto [COLECCIONES.md](COLECCIONES.md) .

## Números e hora

| Assinatura | Resultado e limites | Exemplo |
|---|---|---|
| `round(numero,[precision])` | Retorna um float e arredonda as metades para longe de zero. A precisão padrão é 0 e o intervalo aceito vai de −308 a 308. | `round(1.25,1)` → 1.3 |
| `floor(numero)`, `ceil(numero)` | Retornam um int arredondado para baixo ou para cima. Aceitam int e float. Um resultado fora do intervalo gera `JOSS-ARITH-001`. | `floor(1.9)` → 1 |
| `abs(numero)` | Retorna o valor absoluto de um int ou float. O menor inteiro gera o erro `JOSS-ARITH-001`. | `abs(-2)` |
| `min(valores...)`, `max(valores...)` | Aceitam vários valores ou um array. Sem argumentos retornam `null`. Preservam o array vazio quando é o único argumento e mantêm o primeiro valor em caso de empate. | `max([1,3,2])` |
| `rand([min,max])` | Gera um inteiro no intervalo inclusivo com entropia do sistema operacional. Com menos de dois limites usa 0..2147483647. Se max ≤ min retorna min. Se a fonte de entropia falhar lança um erro. | `rand(1,6)` |
| `time()` | Segundos Unix como número inteiro. | `time()` |
| `microtime([comoFloat])` | Com true, flutue em segundos; por padrão, texto "fração de segundos". | `microtime(true)` |
| `date([formato,timestamp])` | Texto; padrão Ymd H:i:s e hora atual. O carimbo de data/hora oferece suporte a número, texto ou hora do host.Valor de hora. | `date("Y-m-d",0)` |
| `now([formato[, días]])` | Texto da data local; formato padrão `Y-m-d H:i:s`. O argumento `días` altera a data do calendário e preserva a hora local ao cruzar mudanças de horário sazonal. Deslocamentos e abreviações vêm do TZif analisado em Joss no Linux/macOS; o Windows lê o deslocamento do relógio do sistema e sintetiza `UTC±HH:MM` para o token `T`. | `now("H:i:s", 2)` |
| `strtotime(texto,[base])` | Inteiro Unix ou nulo se o texto não for reconhecido. Reconhece RFC3339 com zona explícita; datas sem zona usam o fuso horário local da base. Analisador limitado de datas e deslocamentos. | `strtotime("+1 day",0)` |
| `sleep(segundos)` , `usleep(microsegundos)` | Pausam a tarefa atual e retornam null. Aceitam int e float. No Windows, esperas positivas são arredondadas para cima em milissegundos. Durações nulas ou negativas verificam o cancelamento sem esperar. | `sleep(0.01)` |

Os tokens de `date()` e expressões relativas suportados são implementados em
[date_utils.go](../../pkg/core/date_utils.go) ; o formatador de `now()` e o
parser TZif ficam em `std/date/` . Nem toda a gramática de data do PHP é
incorporada. O fuso horário local depende da configuração do sistema; evite
saídas locais em testes que devem ser idênticos em qualquer máquina.

## Arquivos, serialização e processos

| Assinatura | Resultado e erros | Exemplo |
|---|---|---|
| `file_exists(ruta)` | Bool; inclui diretórios; false em erro de estatística. | `file_exists("datos.json")` |
| `is_dir(ruta)` , `is_file(ruta)` | Bool; is_file significa existente e não diretório. | `is_dir("storage")` |
| `file_get_contents(ruta)` | Lê um arquivo local. Preserva os bytes NUL e retorna uma string vazia para um arquivo vazio ou null em caso de falha. | `file_get_contents("datos.json")` |
| `file_put_contents(ruta,texto)` | Substituir/criar arquivo; verdadeiro ou falso. Não crie pais. | `file_put_contents("nota.txt","Hola")` |
| `unlink(ruta)` , `file_delete(ruta)` | Exclua arquivo ou diretório vazio; sucesso bool. | `unlink("nota.txt")` |
| `mkdir(ruta)` | Crie pai incluindo diretórios; bool. | `mkdir("storage/informes")` |
| `json_encode(valor)` | JSON com recuo conforme JsonEncode; "" em caso de erro. | `json_encode({"ok":true})` |
| `json_decode(texto)` | Valor nativo ou nulo em caso de erro (também JSON nulo). Os números são decodificados para flutuar. | `json_decode("[1,2]")` |
| `json_verify(texto)` | Sintaxe JSON bool, não estrutura de negócios bool. | `json_verify("{}")` |
| `toon_encode(valor)` | Formato textual simplificado de registros; fuga não binária e não completa. | `toon_encode([{"a":"b"}])` |
| `toon_decode(texto)` | Matriz de registros do subconjunto ou nulo. Valores textuais. | Use saída de codificador compatível. |
| `toon_verify(texto)` | Verificação limitada de cabeçalho/estrutura; não integridade criptográfica. | Não use para validar dados hostis. |
| `hive_read_box(ruta)` | Matriz de entradas ou nulo; erro de impressão. Leitor de formato Hive parcial. | Requer arquivo Hive compatível. |
| `run(ruta,args...)` | Execute .py com python ou .php com php; saída combinada. Requer ALLOW_SYSTEM_RUN=true e executável instalado. Falha na impressão e retorno de saída/""; Ele nem sempre joga. | `run("script.py","dato")` |

Os caminhos são relativos ao diretório de trabalho. As operações não possuem
caixa de areia de arquivo. O exemplo completo está no relatório de compras [PROYECTO_CONSOLA.md](PROYECTO_CONSOLA.md) .

## Contexto web, testes e simultaneidade

| Assinatura | Contrato e disponibilidade |
|---|---|
| `env(clave,[default])`, `config(clave,[default])` | Consulta o ambiente do processo e depois a configuração carregada ao iniciar. A execução nativa retorna texto. |
| `view(nombre,[datos])` | Delegar Visualização::render; contexto do modelo de projeto. |
| `json(datos,[status])` | Delega Response::json e retorna WebResponse; **não é serialização para string**. |
| `response(cuerpo,[status,mime,headers])` | Resposta dos delegados::raw. |
| `redirect(url,[status])` , `back()` | redirecionar WebResponse; back usa contexto de solicitação. |
| `request([clave,default])` | Sem chave você obtém Request::all; com a chave Request::input. |
| `session([clave])` | Nenhuma chave de objeto de sessão ou nula; com a chave Session::get. Não incorpora uma sessão de console. |
| `__(clave)` | Tradução usando localidade atual e gerenciador i18n. |
| `csrf_field()` | _token campo HTML usando sessão; sem ele token vazio. |
| `async { instrucciones }` | Sintaxe que cria Future e executa um encerramento em fork/goroutine. |
| `await(future)` | Espera e retorna resultado; propaga o fracasso. |
| `make_chan([capacidad])` | Canal; capacidade 0 sincroniza transmissor e receptor. |
| `send(channel,valor)` | Enviar; pode bloquear, canal fechado causa falha. Também canal << valor. |
| `recv(channel)` | Receber; bloqueia até dados/fechamento; o fechamento esgotado produz nulo. |
| `close(channel)` | Fechar; fechar duas vezes ou enviar após falhar. |
| `Ok(valor)` , `Err(error)` | Construtores do tipo `Result<T, E>` para retorno explícito de sucesso ou falha. |
| `test(nombre, closure)` , `it(nombre, closure)` | Registra e executa um caso de teste nos arquivos `*_test.joss` ( `joss test` ). |
| `assert(cond,[msg])` , `assertTrue(...)` , `assertFalse(...)` , `assertEqual(a,b)` , `assertNotEqual(a,b)` , `assertNull(v)` , `assertNotNull(v)` , `assertThrows(closure)` | Asserções nativas integradas para testes automatizados com `joss test` . |

Consulte [classes HTTP e nativas](MODULOS_NATIVOS.md) , visualizações [VISTAS.md](VISTAS.md) e
[CONCURRENCIA.md](CONCURRENCIA.md) simultaneidade para exemplos com o contexto necessário.

##

Exemplo executável de utilitários

<!-- joss-run: ["Ana", "3", "a-b", "true", "Hola", "2"] -->
```joss
print(ucfirst(trim(" ana ")))
print(strlen("sol"))
print(implode("-", ["a", "b"]))
print(array_key_exists("id", {"id": null}))
print(base64_decode(base64_encode("Hola")))
print(floor(2.8))
```

## Diferenças entre metadados e implementação

Algumas assinaturas ainda estão incompletas. `json` declara string, mas retorna WebResponse.
`microtime` declara float, mas retorna string sem true. `base64_decode` pode
retornar false e `array_merge` também pode retornar map. Não atribua esses erros
ao usuário nem force anotações incompatíveis para satisfazer o catálogo.
O relatório de auditoria [DOCUMENTATION_AUDIT.md](DOCUMENTATION_AUDIT.md) registra esta dívida.

Fontes: catálogo [../pkg/core/builtins.go](../../pkg/core/builtins.go) ,
[matrizes e conversões](../../pkg/core/builtins_array.go) ,
[textos](../../pkg/core/builtins_string.go) , [E/S](../../pkg/core/builtins_io.go) ,
[tempo](../../pkg/core/builtins_date.go) , [assíncrono](../../pkg/core/builtins_async.go) .
