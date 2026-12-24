# CLI de Joss — Referência Completa de Comandos

[Índice](README.md) · Antes: [primeiros passos](PRIMEROS_PASOS.md) · Depois: [analisador](ANALIZADOR.md)

A fonte canônica de comandos é `cmd/joss/main.go`. `joss help` mostra a ajuda interativa instalada. `joss version` mostra a versão definida em `std/cli/version.joss`, que também fornece o valor de `JOSS_VERSION` e a versão usada no empacotamento.

A CLI é o programa que recebe comandos no terminal. Incorpora um ambiente REPL
interativo (`joss repl`), execução direta de scripts (`joss run`), servidor web nativo
(`joss server start` / `joss server`), desktop (`joss program start`) e compilação AOT (`joss build`).
O pipeline compartilhado valida o `PreparedProgram`, gera Joss Native IR e emite código de máquina para x86-64 ou AArch64.

---

## 1. Execução, REPL e Build Nativo

```bash
joss run archivo.joss
joss repl
joss server start
joss program start
joss build [archivo.joss] [opciones]
joss targets [--json] [--target=os-arch]
joss emit-ir [archivo.joss] [-o salida.ir]
joss analyze [archivo.joss]
joss update [-f|--canary|--stable]
```

- `run [archivo]`: Executa um script `.joss` com **Joss Native JIT**. Chamadas externas que exigem o carregador do sistema são executadas em um binário nativo vinculado. Erros semânticos bloqueiam a execução e avisos permitem continuar.
- `repl`: Inicia o console interativo (Read-Eval-Print Loop) com prompt `joss> ` sobre Joss Native para avaliar expressões, testar funções e experimentar código em tempo real. Digite `exit` ou pressione `Ctrl+C` para sair.
- `server start` / `joss server`: Requer `main.joss`. Inicia o servidor HTTP nativo de `std/http`. Pressione `q` ou `Ctrl+C` para parar.
  O servidor com recarga ao vivo analisa o projeto novamente ao iniciar. Se o executável nativo estiver em cache e a estrutura das vistas coincidir, ele atualiza os fragmentos de HTML e reutiliza o executável sem gerar IR ou código de máquina novamente.

- `program start`: Compila e inicia o aplicativo de desktop. No Windows, aplicativos que iniciam com `Server::start()` escutam em loopback e abrem uma janela do Microsoft Edge no modo de aplicativo. Fechar essa janela encerra o servidor local. Os executáveis gerados com `joss build --gui` têm o mesmo ciclo de vida no Windows. Ao executar `joss program start` em um terminal, você também pode encerrá-lo com `q`.
- `build [archivo.joss]`: Analisa o projeto, converte o `PreparedProgram` para IR, verifica SSA e emite um executável nativo (`pkg/backend/native`). O carregador da plataforma resolve as bibliotecas compartilhadas usadas pelo aplicativo.
  - `--backend=native` e `--backend native` selecionam o backend nativo. A CLI também aceita `auto` e `standalone`. Informe a opção uma única vez. Um valor vazio, desconhecido ou descontinuado interrompe a compilação antes de criar o executável.
  - O tamanho depende das funções alcançáveis e do formato de destino.
  - Se houver `env.joss` ou `.env`, o executável inclui o arquivo criptografado `env.enc`. A chave externa é obrigatória ao compilar e ao iniciar. Consulte [Configuração](CONFIGURACION.md).
  - `-o <salida>`: Nome ou caminho personalizado do binário executável final.
  - `--target=<os>-<arch>` (ou atalhos diretos `joss build linux`, `joss build macos`, `joss build android`): Compilação cruzada integrada para `windows-amd64`, `windows-arm64`, `linux-amd64`, `linux-arm64`, `darwin-arm64` (Apple Silicon), `darwin-amd64` e `android-arm64` (Termux).
  - `--release`: Compilação para produção sem símbolos de depuração.
  - `--debug`: Compilação com informações de depuração.
  - `--trace`: Mostra as etapas do pipeline de compilação nativa.
  - `--native`: Aceito por compatibilidade com scripts existentes (Joss Native é o único motor ativo).
  - `build package [ruta]`: Empacota extensões e plugins em pacotes `.jp` (v2) assinados com Ed25519 contendo bytecode puro.
  - `build web`: Prepara assets e distribuição estática para implantação web.
- `targets`: Mostra a matriz canônica de suporte nativo. Distingue `emit-only`, `core-verified` e `stdlib-verified`; compilação cruzada ou um cabeçalho executável válido nunca promovem sozinhos um target a verificado. `--json` produz o relatório estável para CI e `--target=<os>-<arch>` filtra uma combinação.
- `emit-ir [archivo.joss] [-o salida.ir]`: Emite a representação intermediária canônica (Joss Native IR) em formato textual determinístico após a análise semântica e o lowering.
- `analyze [archivo]`: Analisa o projeto através de `semanticanalyzer.LoadProject` (incluindo a entrada, `routes.joss`, `api.joss` e `app/**/*.joss`). Retorna código diferente de zero se existirem erros e preserva arquivo/linha/coluna. Consulte [ANALIZADOR.md](ANALIZADOR.md).
- `update`: Usa o atualizador implementado pela CLI (`--canary`, `--stable`, `-f`).


<a id="extern"></a>

### Chamar uma biblioteca compartilhada de C com `extern`

O exemplo soma dois inteiros de 64 bits em C. Use um compilador C para criar a biblioteca e Joss para compilar e executar o programa. Trabalhe em um diretório com `example.c` e `main.joss`, com `gcc` e `joss` disponíveis no terminal. Os dois binários devem usar o mesmo sistema operacional, a mesma arquitetura e a mesma convenção de chamada.

Salve `example.c`. No Windows, `dllexport` publica o símbolo na tabela de exportação da DLL.

```c
#include <stdint.h>

#ifdef _WIN32
__declspec(dllexport)
#endif
int64_t joss_example_add(int64_t left, int64_t right) {
    return left + right;
}
```

No Windows x86-64, salve `main.joss` com esta declaração. O `int` de Joss corresponde a `int64_t` e a chamada externa fica dentro de `unsafe`.

<!-- joss-check: example.c shared library required -->
```joss
extern "C" library "joss_example.dll" {
    public func joss_example_add(int $left, int $right): int
}

public func main(): int {
    unsafe {
        print(joss_example_add(19, 23))
    }
    return 0
}
```

Compile e teste no PowerShell. Adicione o diretório atual ao `PATH` da sessão para que o JIT possa carregar a DLL.

```powershell
$env:Path = "$($PWD.Path);$env:Path"
gcc -O2 -shared -o joss_example.dll example.c
joss run main.joss
joss build main.joss -o example.exe
& .\example.exe
```

No Linux, troque `joss_example.dll` por `libjoss_example.so` em `main.joss` e execute estes comandos. `joss run` usa um executável nativo vinculado para que o carregador do Linux resolva o símbolo.

```bash
gcc -O2 -shared -fPIC -o libjoss_example.so example.c
export LD_LIBRARY_PATH="$PWD${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
joss run main.joss
joss build main.joss -o example-linux
./example-linux
```

As duas execuções exibem `42`. Distribua a biblioteca compartilhada com o aplicativo ou instale-a onde o carregador do sistema possa encontrá-la. Declare as assinaturas com as larguras e a convenção de chamada exatas. O procedimento também funciona para bibliotecas Rust que exportam funções com ABI de C.

---

## 2. Criação de Projetos (`new`)

```bash
joss new mi_proyecto
joss new web mi_proyecto
joss new console mi_cli
joss new package mi_paquete
joss new plugin mi_plugin
```

- `new web` / `new`: Gera a estrutura MVC completa de uma aplicação web com motor de views, rotas, middleware e ORM.
- `new console`: Gera um template leve para ferramentas de linha de comando (`main.joss`, `env.joss` e `app/`).
- `new package`: Cria uma estrutura declarativa de pacote para o gerenciador `pub`.
- `new plugin`: Cria um projeto de plugin multilíngue oficial traduzível para bytecode binário `.jp`.

---

### Docker

Os modelos web e de console incluem um `Dockerfile` em múltiplos estágios.
O primeiro estágio baixa e verifica uma versão fixa do Joss para Linux AMD64
ou ARM64 e compila `main.joss`. A imagem final executa o binário AOT como
usuário sem privilégios. Configure o ambiente no Docker, Compose ou painel de
implantação.

```bash
docker build -t mi-proyecto .
docker run --rm -p 127.0.0.1:8080:8080 -v joss-data:/app/storage mi-proyecto
```

O exemplo usa o modelo web e guarda o SQLite e os dados locais no volume.
Defina `JWT_SECRET` e as credenciais da aplicação no ambiente de implantação.
Para MySQL, defina `DB=mysql` e os dados da conexão. Ajuste
`JOSS_RUNTIME_PACKAGES` às bibliotecas que a aplicação usa e
`JOSS_RELEASE` a uma versão publicada compatível. Execute o modelo de
console com `docker run --rm mi-proyecto`. Ele começa sem pacotes adicionais
de runtime. Projetos de pacote e plugin são importados em outra aplicação.

Por padrão, os Dockerfiles para web e console selecionam a versão mais alta publicada no GitHub entre as versões estáveis e preliminares. Para a mesma versão base, a estável tem prioridade. Uma beta com versão base superior tem prioridade sobre uma estável anterior. Execute `docker build --no-cache` para atualizar a seleção ou use `--build-arg JOSS_RELEASE=TAG` para fixar uma tag.

---

## 3. Geradores de Código (`make:*` e `remove:*`)

```bash
joss make:controller UsersController
joss make:controller admin/DashboardController
joss make:middleware AuthGuard
joss make:model User
joss make:view users/index
joss make:mvc Product
joss make:crud products
joss remove:crud products
joss make:migration create_products
```

```mermaid
flowchart LR
    CLI["joss make:<componente>"] --> CTRL["make:controller → app/controllers/<Nombre>.joss"]
    CLI --> MOD["make:model → app/models/<Nombre>.joss (extends Model)"]
    CLI --> VIEW["make:view → app/views/<nombre>.joss.html"]
    CLI --> MID["make:middleware → app/middleware/<Nombre>.joss"]
    CLI --> MVC["make:mvc → Modelo + Controlador + Vista"]
    CLI --> MIG["make:migration → app/database/migrations/<timestamp>_<nombre>.joss"]
    CLI --> CRUD["make:crud → Modelo + Controlador + Vistas Tailwind + Rutas"]
```

- `make:controller [Nombre]`: Cria um controlador em `app/controllers/<Nombre>.joss` (suporta subdiretórios como `admin/DashboardController`). Em projetos web gera `index(): mixed` retornando `view(...)`; em console gera `index(): void` com `print(...)`.
- `make:model [Nombre]`: Cria um modelo em `app/models/<Nombre>.joss` que herda de `Model` com `$table` pluralizada automaticamente e `$fillable = []`.
- `make:view [Nombre]`: Cria um template em `app/views/<Nombre>.joss.html` estendendo `@extends('layouts.master')` (exclusivo para projetos web).
- `make:middleware [Nombre]`: Cria um middleware em `app/middleware/<Nombre>.joss` com `Router::registerMiddleware(...)`.
- `make:mvc [Nombre]`: Executa em um único passo `make:model <Nombre>`, `make:controller <Nombre>Controller` e `make:view <nombre>/index`.
- Se o arquivo de destino já existir, os geradores o ignoram de forma segura, a menos que você passe a flag `--force`.

### 🛠️ `make:crud [Tabla]` (Gerador Relacional Inteligente)
Conecta ao banco de dados configurado em `env.joss`, inspeciona o esquema da tabela e gera automaticamente um módulo administrativo completo:
1. **Inspeção de Chaves Estrangeiras (`_id`)**: Detecta relações com outras tabelas, infere nomes de modelos relacionais e autodetecta colunas visíveis (`username`, `name`, `title`).
2. **Modelo e Modelos Relacionados**: Gera `app/models/Model.joss` e qualquer modelo relacional faltante.
3. **Controlador CRUD completo**: Gera `app/controllers/ModelController.joss` com métodos `index`, `create`, `store`, `edit`, `update` e `delete` que incluem `joins` e `selects` automáticos.
4. **Views Tailwind CSS**: Gera `app/views/model/index.joss.html`, `create.joss.html` e `edit.joss.html` com formulários dinâmicos e menus suspensos `<select>` para relações.
5. **Injeção na Navbar e Rotas**: Injeta a opção em `app/views/layouts/master.joss.html` e insere as rotas protegidas dentro do grupo `Router::middleware("auth")` em `routes.joss`.

O comando só é suportado em projetos web e requer que a tabela já exista.
Os nomes de tabela/colunas são validados como identificadores antes de consultar
o esquema. O controlador gerado aceita unicamente as colunas editáveis
descobertas (não faz atribuição em massa), a exclusão usa `POST` com CSRF e executar
novamente o gerador não duplica rotas nem links de navegação.

### 🗑️ `remove:crud [Tabla]`
Desfaz de forma limpa a geração: remove o controlador, modelo, pasta de views e remove as rotas injetadas em `routes.joss` e o link da navbar.

---

## 4. Banco de Dados e Migrações

```bash
joss make:migration create_users_table
joss migrate
joss migrate:fresh
joss db:seed
joss change db mysql
joss change db sqlite
joss change db prefix app_
joss change db migrate
```

- `make:migration`: Gera uma nova migração com timestamp em `app/database/migrations/`. `create_users`, `create_users_table` e `user` são normalizados para a tabela lógica `users`; `make:miggrate` não é um alias e mostra a correção sugerida.
- `migrate`: Executa as migrações pendentes em ordem cronológica.
- `migrate:fresh`: Remove todas as tabelas do banco de dados e executa novamente todas as migrações do zero.
- `db:seed`: Executa os seeders populadores definidos em `app/database/seeders/`.
- `change db`: Altera o motor configurado (`mysql`, `postgres`, `sqlserver` ou `sqlite`) ou modifica o prefixo global de tabelas (`DB_PREFIX`).
- `change db migrate`: Copia os dados para um destino configurado com `DEST_DB` e variáveis `DEST_DB_*`, como `DEST_DB_HOST`, `DEST_DB_PORT`, `DEST_DB_USER`, `DEST_DB_PASSWORD`, `DEST_DB_NAME`, `DEST_DB_PATH` e `DEST_DB_SSLROOTCERT`. Executa as migrações do projeto no destino e altera o arquivo de ambiente após confirmar a cópia. As tabelas copiadas precisam ter chaves primárias e colunas compatíveis no destino. A cópia preserva os bytes das colunas binárias e distingue valores vazios de valores nulos.

---

## 5. Compilação e Gerenciamento de Plugins (`.jp`)

```bash
joss plugin compile .
joss plugin compile script.py --lang=python --name=mi_plugin --exports=calcular
joss plugin inspect mi_plugin.jp
joss plugin verify mi_plugin.jp
```

- `plugin compile`: Produz JPBC assinado a partir de backends parciais. Python/PHP/Java traduzem subconjuntos; a rota Wasm apenas valida o cabeçalho e gera stubs de demonstração. Consulte [Plugins](PLUGINS.md).
- `plugin inspect`: Mostra metadados, permissões declaradas e tabela de símbolos do pacote `.jp`.
- `plugin verify`: Verifica a assinatura digital Ed25519 e a integridade estrutural do contêiner `.jp`.

---

## 6. Gerenciador de Pacotes (`pub`)

```bash
joss pub add paquete ^1.2.0
joss pub remove paquete
joss pub install
joss pub install --offline
joss pub update
joss pub search termino
joss pub info paquete
joss pub publish
joss pub login
joss pub logout
joss pub cache clean
```

Se `PUB_REGISTRY_URL` não for especificado, o Pub resolve as dependências utilizando o registro oficial em `https://astriom.org`.

---

## 7. Qualidade de Código e Tooling (`check`, `format`, `lint`, `fix`, `test`)

```bash
joss check [ruta]
joss format [ruta] [--write|--check]
joss lint [ruta] [--json]
joss fix [ruta] [--dry-run]
joss test [--filter=nombre] [ruta]
```

- `check`: Executa formatação, sintaxe, análise e linter. Revise sua saída: um problema de formatação é comunicado como warning neste pipeline.
- `format`: Em um arquivo, modifica por padrão salvo se você usar `--check`; em um diretório só escreve com `--write`. Use sempre `joss format ruta --check` no CI.
- `lint`: Executa análise estática com regras de consistência de tipos, estilo e detecção de segredos ou credenciais fixas no código (`--json` para integração estruturada).
- `fix`: Aplica correções automáticas lexicamente seguras (migração de `let`, visibilidade exigida, formatação) sem tocar em strings nem comentários, com suporte para `--dry-run`.
- `test`: Executa arquivos `*_test.joss` com `test`/`it`, `assert`, `assertTrue`, `assertFalse`, `assertEqual`, `assertNotEqual`, `assertNull`, `assertNotNull` e `assertThrows`. Coloque `--filter` antes do caminho: o parser de flags deixa de ler opções após o primeiro argumento posicional.

---

## 8. Comandos de Plugins e Ajuda Dinâmica

```bash
joss help plugins
joss help plugins [nombre_plugin]
joss ai:activate
joss brevo:config [--enable|--disable] [--api-key=CLAVE]
joss backup:create [destino]
joss backup:restore <archivo.zip>
joss bg:remove <input.jpg> [output.png]
joss notify:send <canal> <mensaje>
```

- `help plugins`: Mostra todos os plugins instalados e disponíveis junto com seus comandos CLI expostos e seu estado (`[protegido]`).
- `help plugins [nombre_plugin]`: Mostra a ficha técnica, repositório, opções e comandos específicos do plugin selecionado.
- **Comandos de plugins**: Os plugins instalados em `plugins/` ou declarados em `joss.yaml` podem registrar e despachar comandos CLI autônomos e protegidos.

---

## 9. Armazenamento e Serviços em Nuvem (`userstorage`, `doctor` e `indexnow`)

```bash
joss userstorage local
joss userstorage oci
joss userstorage sync-oci
joss userstorage sync-local
joss doctor storage
joss indexnow generate
```

- `userstorage`: Alterna o provedor de armazenamento entre disco local e **Oracle Cloud Infrastructure (OCI)**, permitindo sincronização bidirecional mediante `sync-oci` e `sync-local`.
- `doctor storage`: Diagnostica em camadas o armazenamento declarado em `STORAGE` (`local` ou `OCI`) sem exibir segredos. Para OCI verifica as variáveis `OCI_*`, o formato dos OCIDs, a chave PEM, a correspondência do fingerprint com `OCI_FINGERPRINT`, autenticação real, namespace da tenancy e existência do bucket (listando os existentes se não for encontrado). Para `local` verifica se `./storage` é gravável. Cada diagnóstico usa um código `JOSS-STORAGE-...` ([Diagnósticos](DIAGNOSTICOS.md)) e o comando encerra com código 1 em caso de erro. `STORAGE=s3` ainda não possui driver e emite `JOSS-STORAGE-009`.
- `indexnow generate`: Gera e configura a chave para indexação instantânea IndexNow no ambiente do projeto.
