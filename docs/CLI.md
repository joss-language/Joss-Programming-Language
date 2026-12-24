# CLI de Joss — Referencia Completa de Comandos

[Índice](README.md) · Antes: [primeros pasos](PRIMEROS_PASOS.md) · Después: [analizador](ANALIZADOR.md)

La fuente canónica de comandos es `cmd/joss/main.go`. `joss help` muestra la ayuda interactiva instalada. `joss version` muestra la versión definida en `std/cli/version.joss`, la misma que usan `JOSS_VERSION` y el empaquetado de distribuciones.

La CLI es el programa que recibe comandos en la terminal. Incorpora un entorno REPL
interactivo (`joss repl`), ejecución directa de scripts (`joss run`), servidor web nativo
(`joss server start` / `joss server`), escritorio (`joss program start`) y compilación AOT (`joss build`).
El pipeline común valida el `PreparedProgram`, genera Joss Native IR y emite código máquina para x86-64 o AArch64.

---

## 1. Ejecución, REPL y Build Nativo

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

- `run [archivo]`: Ejecuta un script `.joss` con **Joss Native JIT**. Las llamadas externas que requieren el cargador del sistema se ejecutan en un binario nativo enlazado. Los errores semánticos bloquean la ejecución y las advertencias permiten continuar.
- `repl`: Inicia la consola interactiva (Read-Eval-Print Loop) con prompt `joss> ` sobre Joss Native para evaluar expresiones, probar funciones y experimentar con código en tiempo real. Escribe `exit` o presiona `Ctrl+C` para salir.
- `server start` / `joss server`: Requiere `main.joss`. Inicia el servidor HTTP nativo de `std/http`. Presiona `q` o `Ctrl+C` para detenerlo.
  El servidor con recarga en vivo vuelve a analizar el proyecto al arrancar. Si el ejecutable nativo sigue en caché y la estructura de las vistas coincide, actualiza los fragmentos de HTML y reutiliza el ejecutable sin generar IR ni código máquina de nuevo.

- `program start`: Compila e inicia la aplicación de escritorio. En Windows, las apps que arrancan con `Server::start()` escuchan en loopback y abren una ventana de Microsoft Edge en modo aplicación. Al cerrar esa ventana se detiene el servidor local. Los ejecutables generados con `joss build --gui` tienen el mismo ciclo de vida en Windows. Si ejecutaste `joss program start` desde una terminal, también puedes detenerlo con `q`.
- `build [archivo.joss]`: Analiza el proyecto, baja el `PreparedProgram` al IR, verifica SSA y emite un ejecutable nativo (`pkg/backend/native`). El cargador de la plataforma resuelve las bibliotecas compartidas que use la aplicación.
  - `--backend=native` y `--backend native` seleccionan el backend nativo. También se aceptan `auto` y `standalone`. Indica la opción una sola vez. Un valor vacío, desconocido o retirado detiene el build antes de crear el ejecutable.
  - El tamaño depende de las funciones alcanzables y el formato de destino.
  - Con `env.joss` o `.env`, incluye `env.enc` cifrado en el ejecutable. La clave externa es obligatoria al compilar y al arrancar. Consulta [Configuración](CONFIGURACION.md).
  - `-o <salida>`: Nombre o ruta personalizada del binario ejecutable final.
  - `--target=<os>-<arch>` (o atajos directos `joss build linux`, `joss build macos`, `joss build android`): Compilación cruzada integrada para `windows-amd64`, `windows-arm64`, `linux-amd64`, `linux-arm64`, `darwin-arm64` (Apple Silicon), `darwin-amd64` y `android-arm64` (Termux).
  - `--release`: Compilación para producción sin símbolos de depuración.
  - `--debug`: Compilación con información de depuración.
  - `--trace`: Muestra las etapas del pipeline nativo.
  - `--native`: Aceptado por compatibilidad con scripts existentes (Joss Native es el único motor activo).
  - `build package [ruta]`: Empaqueta extensiones y plugins en paquetes `.jp` (v2) firmados con Ed25519 conteniendo bytecode puro.
  - `build web`: Prepara assets y distribución estática para despliegue web.
- `targets`: Muestra la matriz canónica de soporte nativo. Distingue `emit-only`, `core-verified` y `stdlib-verified`; una compilación cruzada o una cabecera válida nunca promueven por sí solas un target a verificado. `--json` produce el reporte estable para CI y `--target=<os>-<arch>` filtra una combinación.
- `emit-ir [archivo.joss] [-o salida.ir]`: Emite la representación intermedia canónica (Joss Native IR) en formato textual determinista tras el análisis semántico y lowering.
- `analyze [archivo]`: Analiza el proyecto a través de `semanticanalyzer.LoadProject` (incluyendo la entrada, `routes.joss`, `api.joss` y `app/**/*.joss`). Devuelve código distinto de cero si existen errores y conserva archivo/línea/columna. Consulte [ANALIZADOR.md](ANALIZADOR.md).
- `update`: Usa el actualizador implementado por el CLI (`--canary`, `--stable`, `-f`).


<a id="extern"></a>

### Llamar una biblioteca compartida de C con `extern`

El ejemplo suma dos enteros de 64 bits en C. Usa un compilador C para crear la biblioteca y Joss para compilar y ejecutar el programa. Trabaja en una carpeta con `example.c` y `main.joss`, con `gcc` y `joss` disponibles en la terminal. Ambos binarios deben compartir sistema, arquitectura y convención de llamada.

Guarda `example.c`. En Windows, `dllexport` publica el símbolo en la tabla de exportaciones de la DLL.

```c
#include <stdint.h>

#ifdef _WIN32
__declspec(dllexport)
#endif
int64_t joss_example_add(int64_t left, int64_t right) {
    return left + right;
}
```

En Windows x86-64, guarda `main.joss` con esta declaración. El `int` de Joss corresponde a `int64_t` y la llamada externa se hace dentro de `unsafe`.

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

Compila y prueba en PowerShell. El directorio actual se añade al `PATH` de la sesión para que el JIT pueda cargar la DLL.

```powershell
$env:Path = "$($PWD.Path);$env:Path"
gcc -O2 -shared -o joss_example.dll example.c
joss run main.joss
joss build main.joss -o example.exe
& .\example.exe
```

En Linux, cambia `joss_example.dll` por `libjoss_example.so` en `main.joss` y ejecuta estos comandos. `joss run` recurre a un ejecutable nativo enlazado para que el cargador de Linux resuelva el símbolo.

```bash
gcc -O2 -shared -fPIC -o libjoss_example.so example.c
export LD_LIBRARY_PATH="$PWD${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
joss run main.joss
joss build main.joss -o example-linux
./example-linux
```

Ambas ejecuciones imprimen `42`. Distribuye la biblioteca compartida junto con la aplicación o instálala donde el cargador del sistema pueda encontrarla. Declara las firmas con el ancho y la convención de llamada exactos. Puedes reutilizar el procedimiento con una biblioteca Rust que exporte funciones con ABI de C.

---

## 2. Creación de Proyectos (`new`)

```bash
joss new mi_proyecto
joss new web mi_proyecto
joss new console mi_cli
joss new package mi_paquete
joss new plugin mi_plugin
```

- `new web` / `new`: Genera la estructura MVC completa de una aplicación web con motor de vistas, rutas, middleware y ORM.
- `new console`: Genera una plantilla ligera para herramientas de línea de comandos (`main.joss`, `env.joss` y `app/`).
- `new package`: Crea una estructura declarativa de paquete para el gestor `pub`.
- `new plugin`: Crea un proyecto de plugin multilenguaje oficial traducible a bytecode binario `.jp`.

---

### Docker

Las plantillas web y de consola incluyen un `Dockerfile` multietapa. La primera
etapa verifica y descarga una versión fija de Joss para Linux AMD64 o ARM64 y
compila `main.joss`. La imagen final ejecuta el binario AOT como usuario sin
privilegios. Configura el entorno en Docker, Compose o el panel de despliegue.

```bash
docker build -t mi-proyecto .
docker run --rm -p 127.0.0.1:8080:8080 -v joss-data:/app/storage mi-proyecto
```

El ejemplo usa la plantilla web y guarda SQLite y los datos locales en el
volumen. Define `JWT_SECRET` y las credenciales de tu aplicación en el entorno
de despliegue. Para MySQL, indica `DB=mysql` y su configuración. Puedes ajustar
`JOSS_RUNTIME_PACKAGES` a las bibliotecas que use tu aplicación y
`JOSS_RELEASE` a una versión publicada compatible. La plantilla de consola
se ejecuta con `docker run --rm mi-proyecto` y comienza sin paquetes adicionales
de runtime. Los proyectos de paquete y plugin se importan en otra aplicación.

Por defecto, el Dockerfile de web y consola selecciona la versión más alta publicada en GitHub entre estables y preliminares. Para la misma versión base gana la estable. Una beta de una versión superior tiene prioridad sobre una estable anterior. Ejecuta `docker build --no-cache` para renovar la selección o usa `--build-arg JOSS_RELEASE=TAG` para fijar una etiqueta.

---

## 3. Generadores de Código (`make:*` y `remove:*`)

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

- `make:controller [Nombre]`: Crea un controlador en `app/controllers/<Nombre>.joss` (admite subdirectorios como `admin/DashboardController`). En proyectos web genera `index(): mixed` retornando `view(...)`; en consola genera `index(): void` con `print(...)`.
- `make:model [Nombre]`: Crea un modelo en `app/models/<Nombre>.joss` que hereda de `Model` con `$table` pluralizada automáticamente y `$fillable = []`.
- `make:view [Nombre]`: Crea una plantilla en `app/views/<Nombre>.joss.html` extendiendo `@extends('layouts.master')` (exclusivo para proyectos web).
- `make:middleware [Nombre]`: Crea un middleware en `app/middleware/<Nombre>.joss` con `Router::registerMiddleware(...)`.
- `make:mvc [Nombre]`: Ejecuta en un solo paso `make:model <Nombre>`, `make:controller <Nombre>Controller` y `make:view <nombre>/index`.
- Si el archivo destino ya existe, los generadores lo omiten de forma segura salvo que pases el flag `--force`.

### 🛠️ `make:crud [Tabla]` (Generador Relacional Inteligente)
Conecta a la base de datos configurada en `env.joss`, inspecciona el esquema de la tabla y genera automáticamente un módulo administrativo completo:
1. **Inspección de Claves Foráneas (`_id`)**: Detecta relaciones con otras tablas, infiere nombres de modelos relacionales y auto-detecta columnas visibles (`username`, `name`, `title`).
2. **Modelo y Modelos Relacionados**: Genera `app/models/Model.joss` y cualquier modelo relacional faltante.
3. **Controlador CRUD completo**: Genera `app/controllers/ModelController.joss` con métodos `index`, `create`, `store`, `edit`, `update` y `delete` que incluyen `joins` y `selects` automáticos.
4. **Vistas Tailwind CSS**: Genera `app/views/model/index.joss.html`, `create.joss.html` y `edit.joss.html` con formularios dinámicos y menús desplegables `<select>` para relaciones.
5. **Inyección en Navbar y Rutas**: Inyecta la opción en `app/views/layouts/master.joss.html` e inserta las rutas protegidas dentro del grupo `Router::middleware("auth")` en `routes.joss`.

El comando sólo se admite en proyectos web y requiere que la tabla ya exista.
Los nombres de tabla/columnas se validan como identificadores antes de consultar
el esquema. El controlador generado acepta únicamente las columnas editables
descubiertas (no hace asignación masiva), el borrado usa `POST` con CSRF y volver
a ejecutar el generador no duplica rutas ni enlaces de navegación.

### 🗑️ `remove:crud [Tabla]`
Deshace limpiamente la generación: elimina el controlador, modelo, carpeta de vistas y remueve las rutas inyectadas en `routes.joss` y el enlace del navbar.

---

## 4. Base de Datos y Migraciones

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

- `make:migration`: Genera una nueva migración con timestamp en `app/database/migrations/`. `create_users`, `create_users_table` y `user` se normalizan a la tabla lógica `users`; `make:miggrate` no es un alias y muestra la corrección sugerida.
- `migrate`: Ejecuta las migraciones pendientes en orden cronológico.
- `migrate:fresh`: Elimina todas las tablas de la base de datos y vuelve a ejecutar todas las migraciones desde cero.
- `db:seed`: Ejecuta los seeders pobladores definidos en `app/database/seeders/`.
- `change db`: Cambia el motor configurado (`mysql`, `postgres`, `sqlserver` o `sqlite`) o modifica el prefijo global de tablas (`DB_PREFIX`).
- `change db migrate`: Copia los datos a un destino configurado mediante `DEST_DB` y las variables `DEST_DB_*`, como `DEST_DB_HOST`, `DEST_DB_PORT`, `DEST_DB_USER`, `DEST_DB_PASSWORD`, `DEST_DB_NAME`, `DEST_DB_PATH` y `DEST_DB_SSLROOTCERT`. Ejecuta las migraciones del proyecto para preparar el destino y cambia el archivo de entorno después de confirmar la copia. Las tablas que se copian deben tener clave primaria y columnas compatibles en el destino. La copia conserva los bytes de las columnas binarias y distingue los valores vacíos de los valores nulos.

---

## 5. Compilación y Gestión de Plugins (`.jp`)

```bash
joss plugin compile .
joss plugin compile script.py --lang=python --name=mi_plugin --exports=calcular
joss plugin inspect mi_plugin.jp
joss plugin verify mi_plugin.jp
```

- `plugin compile`: Produce JPBC firmado desde backends parciales. Python/PHP/Java traducen subconjuntos; la ruta Wasm sólo valida la cabecera y genera stubs de demostración. Consulte [Plugins](PLUGINS.md).
- `plugin inspect`: Muestra metadatos, permisos declarados y tabla de símbolos del paquete `.jp`.
- `plugin verify`: Comprueba la firma digital Ed25519 y la integridad estructural del contenedor `.jp`.

---

## 6. Gestor de Paquetes (`pub`)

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

Si no se especifica `PUB_REGISTRY_URL`, Pub resuelve las dependencias utilizando el registro oficial en `https://astriom.org`.

---

## 7. Calidad de Código y Tooling (`check`, `format`, `lint`, `fix`, `test`)

```bash
joss check [ruta]
joss format [ruta] [--write|--check]
joss lint [ruta] [--json]
joss fix [ruta] [--dry-run]
joss test [--filter=nombre] [ruta]
```

- `check`: Ejecuta formato, sintaxis, análisis y linter. Revisa su salida: un problema de formato se comunica como warning en este pipeline.
- `format`: En un archivo, modifica por defecto salvo que uses `--check`; en un directorio sólo escribe con `--write`. Usa siempre `joss format ruta --check` en CI.
- `lint`: Ejecuta análisis estático con reglas de consistencia de tipos, estilo y detección de secretos o credenciales en código duro (`--json` para integración estructurada).
- `fix`: Aplica correcciones automáticas léxicamente seguras (migración de `let`, visibilidad requerida, formateo) sin tocar strings ni comentarios, con soporte para `--dry-run`.
- `test`: Ejecuta archivos `*_test.joss` con `test`/`it`, `assert`, `assertTrue`, `assertFalse`, `assertEqual`, `assertNotEqual`, `assertNull`, `assertNotNull` y `assertThrows`. Coloca `--filter` antes de la ruta: el parser de flags deja de leer opciones tras el primer argumento posicional.

---

## 8. Comandos de Plugins y Ayuda Dinámica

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

- `help plugins`: Muestra todos los plugins instalados y disponibles junto con sus comandos CLI expuestos y su estado (`[protegido]`).
- `help plugins [nombre_plugin]`: Muestra la ficha técnica, repositorio, opciones y comandos específicos del plugin seleccionado.
- **Comandos de plugins**: Los plugins instalados en `plugins/` o declarados en `joss.yaml` pueden registrar y despachar comandos CLI autónomos y protegidos.

---

## 9. Almacenamiento y Servicios en la Nube (`userstorage`, `doctor` e `indexnow`)

```bash
joss userstorage local
joss userstorage oci
joss userstorage sync-oci
joss userstorage sync-local
joss doctor storage
joss indexnow generate
```

- `userstorage`: Conmuta el proveedor de almacenamiento entre disco local y **Oracle Cloud Infrastructure (OCI)**, permitiendo sincronización bidireccional mediante `sync-oci` y `sync-local`.
- `doctor storage`: Diagnostica por capas el almacenamiento declarado en `STORAGE` (`local` u `OCI`) sin imprimir secretos. Para OCI comprueba las variables `OCI_*`, el formato de los OCIDs, la llave PEM, que su fingerprint coincida con `OCI_FINGERPRINT`, la autenticación real, el namespace del tenancy y la existencia del bucket (si no existe, lista los que sí hay). Para `local` verifica que `./storage` sea escribible. Cada hallazgo usa un código `JOSS-STORAGE-...` ([Diagnósticos](DIAGNOSTICOS.md)) y el comando termina con código 1 si hay errores. `STORAGE=s3` todavía no tiene driver y se reporta como `JOSS-STORAGE-009`.
- `indexnow generate`: Genera y configura la clave para indexación instantánea IndexNow en el entorno del proyecto.
