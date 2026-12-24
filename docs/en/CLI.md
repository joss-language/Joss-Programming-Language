# Joss CLI — Complete Command Reference

[Index](README.md) · Before: [getting started](PRIMEROS_PASOS.md) · After: [analyzer](ANALIZADOR.md)

The canonical source of commands is `cmd/joss/main.go`. `joss help` displays the installed interactive help. `joss version` shows the version defined in `std/cli/version.joss`, which also supplies `JOSS_VERSION` and distribution packaging.

The CLI is the program that receives commands in the terminal. It includes an interactive
REPL environment (`joss repl`), direct script execution (`joss run`), a native web server
(`joss server start` / `joss server`), desktop mode (`joss program start`), and AOT compilation (`joss build`).
The shared pipeline validates the `PreparedProgram`, generates Joss Native IR, and emits x86-64 or AArch64 machine code.

---

## 1. Execution, REPL, and Native Build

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

- `run [archivo]`: Runs a `.joss` script with **Joss Native JIT**. External calls that require the system loader run in a linked native executable. Semantic errors block execution and warnings allow it to proceed.
- `repl`: Starts the interactive console (Read-Eval-Print Loop) with prompt `joss> ` on Joss Native to evaluate expressions, test functions, and experiment with code in real time. Type `exit` or press `Ctrl+C` to quit.
- `server start` / `joss server`: Requires `main.joss`. Starts the native HTTP server from `std/http`. Press `q` or `Ctrl+C` to stop it.
  The live-reload server analyzes the project again at startup. If the native executable remains cached and the view structure matches, it refreshes the HTML fragments and reuses the executable without generating IR or machine code again.

- `program start`: Builds and starts the desktop application. On Windows, apps that start with `Server::start()` listen on loopback and open a Microsoft Edge app window. Closing that window stops the local server. Executables created by `joss build --gui` have the same lifecycle on Windows. When you run `joss program start` from a terminal, you can also stop it with `q`.
- `build [archivo.joss]`: Analyzes the project, lowers the `PreparedProgram` to IR, verifies SSA, and emits a native executable (`pkg/backend/native`). The platform loader resolves shared libraries used by the application.
  - `--backend=native` and `--backend native` select the native backend. The CLI also accepts `auto` and `standalone`. Specify the option once. An empty, unknown or retired value stops the build before it creates an executable.
  - Size depends on the reachable functions and the target format.
  - When `env.joss` or `.env` exists, the executable includes encrypted `env.enc`. An external key is required at build time and at startup. See [Configuration](CONFIGURACION.md).
  - `-o <salida>`: Custom name or path for the final executable binary.
  - `--target=<os>-<arch>` (or direct shortcuts `joss build linux`, `joss build macos`, `joss build android`): Built-in cross-compilation for `windows-amd64`, `windows-arm64`, `linux-amd64`, `linux-arm64`, `darwin-arm64` (Apple Silicon), `darwin-amd64`, and `android-arm64` (Termux).
  - `--release`: Production build without debug symbols.
  - `--debug`: Build with debugging information.
  - `--trace`: Shows the stages of the native compilation pipeline.
  - `--native`: Accepted for compatibility with existing scripts (Joss Native is the only active engine).
  - `build package [ruta]`: Packages extensions and plugins into Ed25519-signed `.jp` (v2) packages containing pure bytecode.
  - `build web`: Prepares assets and static distribution for web deployment.
- `targets`: Displays the canonical native support matrix. It distinguishes `emit-only`, `core-verified`, and `stdlib-verified`; cross-compilation or a valid executable header never promotes a target to verified on its own. `--json` emits the stable CI report and `--target=<os>-<arch>` filters one combination.
- `emit-ir [archivo.joss] [-o salida.ir]`: Emits the canonical intermediate representation (Joss Native IR) in deterministic textual format after semantic analysis and lowering.
- `analyze [archivo]`: Analyzes the project through `semanticanalyzer.LoadProject` (including the entry point, `routes.joss`, `api.joss`, and `app/**/*.joss`). Returns a non-zero exit code if errors exist and preserves file/line/column. See [ANALIZADOR.md](ANALIZADOR.md).
- `update`: Uses the updater implemented by the CLI (`--canary`, `--stable`, `-f`).


<a id="extern"></a>

### Call a C shared library with `extern`

This example adds two 64-bit integers in C. Use a C compiler to create the library and Joss to compile and run the program. Work in a directory containing `example.c` and `main.joss`, with `gcc` and `joss` available in the terminal. Both binaries must target the same operating system, architecture, and calling convention.

Save `example.c`. On Windows, `dllexport` makes the symbol available in the DLL export table.

```c
#include <stdint.h>

#ifdef _WIN32
__declspec(dllexport)
#endif
int64_t joss_example_add(int64_t left, int64_t right) {
    return left + right;
}
```

On x86-64 Windows, save `main.joss` with this declaration. The Joss `int` corresponds to `int64_t`, and the external call is inside `unsafe`.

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

Build and test in PowerShell. Add the current directory to the session's `PATH` so the JIT can load the DLL.

```powershell
$env:Path = "$($PWD.Path);$env:Path"
gcc -O2 -shared -o joss_example.dll example.c
joss run main.joss
joss build main.joss -o example.exe
& .\example.exe
```

On Linux, replace `joss_example.dll` with `libjoss_example.so` in `main.joss`, then run these commands. `joss run` uses a linked native executable so the Linux loader can resolve the symbol.

```bash
gcc -O2 -shared -fPIC -o libjoss_example.so example.c
export LD_LIBRARY_PATH="$PWD${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
joss run main.joss
joss build main.joss -o example-linux
./example-linux
```

Both runs print `42`. Distribute the shared library with the application or install it where the system loader can find it. Declare signatures with the exact widths and calling convention. The same procedure works for a Rust library exporting functions with the C ABI.

---

## 2. Project Creation (`new`)

```bash
joss new mi_proyecto
joss new web mi_proyecto
joss new console mi_cli
joss new package mi_paquete
joss new plugin mi_plugin
```

- `new web` / `new`: Generates the complete MVC structure of a web application with view engine, routes, middleware, and ORM.
- `new console`: Generates a lightweight template for command-line tools (`main.joss`, `env.joss`, and `app/`).
- `new package`: Creates a declarative package structure for the `pub` manager.
- `new plugin`: Creates an official multi-language plugin project compilable to `.jp` binary bytecode.

---

### Docker

The web and console templates include a multi-stage `Dockerfile`. The first
stage downloads and verifies a pinned Joss release for Linux AMD64 or ARM64
and compiles `main.joss`. The final image runs the AOT binary as an
unprivileged user. Configure the environment in Docker, Compose, or your
deployment dashboard.

```bash
docker build -t mi-proyecto .
docker run --rm -p 127.0.0.1:8080:8080 -v joss-data:/app/storage mi-proyecto
```

The example uses the web template and stores SQLite and local data in the
volume. Set `JWT_SECRET` and application credentials in the deployment
environment. For MySQL, set `DB=mysql` and its connection settings. Adjust
`JOSS_RUNTIME_PACKAGES` to the libraries your application uses and
`JOSS_RELEASE` to a compatible published release. Run the console template
with `docker run --rm mi-proyecto`. It starts with no additional runtime
packages. Package and plugin projects are imported into another application.

By default, the web and console Dockerfiles select the highest version published on GitHub across stable releases and prereleases. A stable release wins for the same base version. A beta with a higher base version takes precedence over an older stable release. Run `docker build --no-cache` to refresh the selection or use `--build-arg JOSS_RELEASE=TAG` to pin a tag.

---

## 3. Code Generators (`make:*` and `remove:*`)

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

- `make:controller [Nombre]`: Creates a controller in `app/controllers/<Nombre>.joss` (supports subdirectories such as `admin/DashboardController`). In web projects it generates `index(): mixed` returning `view(...)`; in console projects it generates `index(): void` with `print(...)`.
- `make:model [Nombre]`: Creates a model in `app/models/<Nombre>.joss` that inherits from `Model` with automatically pluralized `$table` and `$fillable = []`.
- `make:view [Nombre]`: Creates a template in `app/views/<Nombre>.joss.html` extending `@extends('layouts.master')` (exclusive to web projects).
- `make:middleware [Nombre]`: Creates a middleware in `app/middleware/<Nombre>.joss` with `Router::registerMiddleware(...)`.
- `make:mvc [Nombre]`: Runs in a single step `make:model <Nombre>`, `make:controller <Nombre>Controller`, and `make:view <nombre>/index`.
- If the destination file already exists, the generators safely skip it unless you pass the `--force` flag.

### 🛠️ `make:crud [Tabla]` (Intelligent Relational Generator)
Connects to the database configured in `env.joss`, inspects the table schema, and automatically generates a complete administrative module:
1. **Foreign Key Inspection (`_id`)**: Detects relationships with other tables, infers relational model names, and auto-detects display columns (`username`, `name`, `title`).
2. **Model and Related Models**: Generates `app/models/Model.joss` and any missing relational models.
3. **Complete CRUD Controller**: Generates `app/controllers/ModelController.joss` with `index`, `create`, `store`, `edit`, `update`, and `delete` methods including automatic `joins` and `selects`.
4. **Tailwind CSS Views**: Generates `app/views/model/index.joss.html`, `create.joss.html`, and `edit.joss.html` with dynamic forms and `<select>` dropdowns for relationships.
5. **Navbar and Route Injection**: Injects the menu item into `app/views/layouts/master.joss.html` and inserts the protected routes inside the `Router::middleware("auth")` group in `routes.joss`.

The command is only supported in web projects and requires the table to already exist.
Table/column names are validated as identifiers before querying
the schema. The generated controller accepts only the discovered editable
columns (no mass assignment), deletion uses `POST` with CSRF, and re-running
the generator does not duplicate routes or navigation links.

### 🗑️ `remove:crud [Tabla]`
Cleanly undoes generation: deletes the controller, model, and views folder, and removes the injected routes in `routes.joss` as well as the navbar link.

---

## 4. Database and Migrations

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

- `make:migration`: Generates a new timestamped migration in `app/database/migrations/`. `create_users`, `create_users_table`, and `user` are normalized to the logical table `users`; `make:miggrate` is not an alias and prints the suggested correction.
- `migrate`: Runs pending migrations in chronological order.
- `migrate:fresh`: Drops all database tables and re-runs all migrations from scratch.
- `db:seed`: Runs the database seeders defined in `app/database/seeders/`.
- `change db`: Switches the configured engine (`mysql`, `postgres`, `sqlserver`, or `sqlite`) or modifies the global table prefix (`DB_PREFIX`).
- `change db migrate`: Copies data to a destination configured with `DEST_DB` and `DEST_DB_*` settings such as `DEST_DB_HOST`, `DEST_DB_PORT`, `DEST_DB_USER`, `DEST_DB_PASSWORD`, `DEST_DB_NAME`, `DEST_DB_PATH`, and `DEST_DB_SSLROOTCERT`. It runs the project's schema migrations on the destination and changes the environment file after the copy is confirmed. Copied tables need primary keys and compatible destination columns. The copy preserves binary column bytes and distinguishes empty values from null values.

---

## 5. Plugin Compilation and Management (`.jp`)

```bash
joss plugin compile .
joss plugin compile script.py --lang=python --name=mi_plugin --exports=calcular
joss plugin inspect mi_plugin.jp
joss plugin verify mi_plugin.jp
```

- `plugin compile`: Produces signed JPBC from partial backends. Python/PHP/Java translate subsets; the Wasm path only validates the header and generates demo stubs. See [Plugins](PLUGINS.md).
- `plugin inspect`: Displays metadata, declared permissions, and the symbol table of the `.jp` package.
- `plugin verify`: Verifies the Ed25519 digital signature and structural integrity of the `.jp` container.

---

## 6. Package Manager (`pub`)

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

If `PUB_REGISTRY_URL` is not specified, Pub resolves dependencies using the official registry at `https://astriom.org`.

---

## 7. Code Quality and Tooling (`check`, `format`, `lint`, `fix`, `test`)

```bash
joss check [ruta]
joss format [ruta] [--write|--check]
joss lint [ruta] [--json]
joss fix [ruta] [--dry-run]
joss test [--filter=nombre] [ruta]
```

- `check`: Runs formatting, syntax, semantic analysis, and linter checks. Review its output: a formatting issue is reported as a warning in this pipeline.
- `format`: On a single file, modifies in place by default unless `--check` is used; on a directory, only writes when `--write` is passed. Always use `joss format ruta --check` in CI.
- `lint`: Runs static analysis with rules for type consistency, style, and detection of hardcoded secrets or credentials (`--json` for structured integration).
- `fix`: Applies lexically safe automatic fixes (`let` migration, required visibility, formatting) without touching strings or comments, with `--dry-run` support.
- `test`: Runs `*_test.joss` files with `test`/`it`, `assert`, `assertTrue`, `assertFalse`, `assertEqual`, `assertNotEqual`, `assertNull`, `assertNotNull`, and `assertThrows`. Place `--filter` before the path: the flag parser stops reading options after the first positional argument.

---

## 8. Plugin Commands and Dynamic Help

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

- `help plugins`: Lists all installed and available plugins along with their exposed CLI commands and status (`[protegido]`).
- `help plugins [nombre_plugin]`: Displays the technical datasheet, repository, options, and specific commands for the selected plugin.
- **Plugin commands**: Plugins installed in `plugins/` or declared in `joss.yaml` can register and dispatch autonomous, protected CLI commands.

---

## 9. Cloud Storage and Services (`userstorage`, `doctor` and `indexnow`)

```bash
joss userstorage local
joss userstorage oci
joss userstorage sync-oci
joss userstorage sync-local
joss doctor storage
joss indexnow generate
```

- `userstorage`: Switches the storage provider between local disk and **Oracle Cloud Infrastructure (OCI)**, enabling bidirectional synchronization via `sync-oci` and `sync-local`.
- `doctor storage`: Diagnoses declared storage in `STORAGE` (`local` or `OCI`) in layers without printing secrets. For OCI it checks `OCI_*` variables, OCID format, the PEM key, matching fingerprint against `OCI_FINGERPRINT`, real authentication, tenancy namespace, and bucket existence (listing existing buckets if not found). For `local` it checks that `./storage` is writable. Findings use a `JOSS-STORAGE-...` code ([Diagnostics](DIAGNOSTICOS.md)) and the command exits with code 1 on errors. `STORAGE=s3` does not have a driver yet and reports `JOSS-STORAGE-009`.
- `indexnow generate`: Generates and configures the instant indexing key for IndexNow in the project environment.
