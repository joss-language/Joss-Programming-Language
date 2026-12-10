package files

import "path/filepath"

// GetConsoleConfigFiles returns configuration files for console projects
func GetConsoleConfigFiles(path string) map[string]string {
	return map[string]string{
		filepath.Join(path, "main.joss"): `// Aplicación de Consola Joss
// Entry Point

public class Main {
    Init main() {
        print("=== Aplicación de Consola Joss ===")
        print("")
        
        // ========================================
        // Tu lógica de aplicación aquí
        // ========================================
        
        print("¡Hola desde Joss Console!")
        print("")
        print("Este es un proyecto de consola backend-only.")
        print("Puedes agregar tu lógica en este archivo main.joss")
        print("")
        
        // Ejemplo: Usar modelos y controladores
        // $controller = new ExampleController()
        // $controller->ejecutar()
        
        // Ejemplo: Trabajar con base de datos
        // $model = new ExampleModel()
        // $datos = $model->obtenerTodos()
        // print($datos)
        
        print("Aplicación finalizada correctamente.")
    }
}`,
		filepath.Join(path, "env.joss"): `APP_ENV="development"

# Database Configuration (sqlite or mysql)
DB="sqlite"
DB_PATH="database.sqlite"

# MySQL Configuration (Only if DB="mysql")
# DB_HOST="localhost"
# DB_NAME="joss_console_db"
# DB_USER="root"
# DB_PASS=""

# Database Table Prefix
PREFIX="js_"

# Application Settings
APP_NAME="Joss Console App"
APP_VERSION="1.0.0"`,
		filepath.Join(path, "config", "reglas.joss"): `// Constantes Globales para Aplicación de Consola
const string $APP_NAME = "Joss Console"
const string $APP_VERSION = "1.0.0"

// Configuración de la aplicación
const bool $DEBUG_MODE = true
const int $MAX_RETRIES = 3`,
		filepath.Join(path, "tests", "main_test.joss"): `test("Ejecución de aplicación de consola", func() {
    string $appName = "Joss Console"
    assertEqual($appName, "Joss Console")
    assertTrue(true)
})`,
		filepath.Join(path, ".gitignore"): `plugins/
env.joss
env.enc
database.sqlite
log.txt
`,
		filepath.Join(path, ".dockerignore"): dockerIgnore,
		filepath.Join(path, "Dockerfile"):    getDockerfile(false),
	}
}

// GetConsoleAppFiles returns app structure files for console projects
func GetConsoleAppFiles(path string) map[string]string {
	return map[string]string{
		// .gitkeep files to maintain directory structure
		filepath.Join(path, "app", "models", ".gitkeep"):                 "",
		filepath.Join(path, "app", "controllers", ".gitkeep"):            "",
		filepath.Join(path, "app", "libs", ".gitkeep"):                   "",
		filepath.Join(path, "app", "database", "migrations", ".gitkeep"): "",

		// Example controller
		filepath.Join(path, "app", "controllers", "ExampleController.joss"): `// Controlador de Ejemplo para Consola
public class ExampleController {
    
    public func ejecutar(): mixed {
        print("Ejecutando ExampleController...")
        
        // Tu lógica aquí
        var $resultado = $this->procesarDatos()
        
        return $resultado
    }
    
    public func procesarDatos(): bool {
        // Ejemplo de procesamiento
        var $datos = ["item1", "item2", "item3"]
        
        foreach ($datos as $item) {
            print("Procesando: " . $item)
        }
        
        return true
    }
}`,

		// Example model
		filepath.Join(path, "app", "models", "ExampleModel.joss"): `// Modelo de Ejemplo
public class ExampleModel extends Model {
    protected string $table = "example"
    protected array $fillable = ["name", "description"]

    public func obtenerTodos(): array {
        return ExampleModel::all()
    }
    
    public func buscarPorId(mixed $id): mixed {
        return ExampleModel::find($id)
    }
}`,

		// README for console project
		filepath.Join(path, "README.md"): `# Proyecto de Consola Joss

Este es un proyecto backend-only de Joss, diseñado para aplicaciones de línea de comandos.

## Estructura del Proyecto

` + "```" + `
/
├── main.joss              # Punto de entrada de la aplicación
├── env.joss               # Variables de entorno
├── config/
│   └── reglas.joss        # Constantes globales
├── app/
│   ├── controllers/       # Lógica de negocio
│   ├── models/            # Acceso a datos
│   ├── libs/              # Librerías personalizadas
│   └── database/
│       └── migrations/    # Migraciones de base de datos
└── README.md              # Este archivo
` + "```" + `

## Ejecutar la Aplicación

` + "```bash" + `
joss run main.joss
` + "```" + `

## Comandos Útiles

` + "```bash" + `
# Ejecutar migraciones
joss migrate

# Crear un nuevo controlador
joss make:controller MiControlador

# Crear un nuevo modelo
joss make:model MiModelo
` + "```" + `

## Desarrollo

1. Edita ` + "`main.joss`" + ` para agregar tu lógica principal
2. Crea controladores en ` + "`app/controllers/`" + `
3. Crea modelos en ` + "`app/models/`" + `
4. Configura variables de entorno en ` + "`env.joss`" + `

## Base de Datos

Por defecto, este proyecto usa SQLite. Para cambiar a MySQL:

1. Edita ` + "`env.joss`" + ` y cambia ` + "`DB=\"mysql\"`" + `
2. Configura las credenciales de MySQL
3. Ejecuta ` + "`joss migrate`" + ` para crear las tablas

## Notas

Este es un proyecto de **consola** (backend-only). No incluye:
- Rutas web (` + "`routes.joss`" + `)
- API REST (` + "`api.joss`" + `)
- Vistas HTML (` + "`app/views/`" + `)
- Assets estáticos (` + "`assets/`" + `)

Si necesitas un proyecto web completo, usa:
` + "```bash" + `
joss new web mi_proyecto_web
` + "```" + `
`,
	}
}
