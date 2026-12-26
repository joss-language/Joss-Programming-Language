# Catálogo y referencia de diagnósticos del lenguaje

Antes: [Manejo de errores y excepciones](ERRORES.md), [Sistema de tipos](SISTEMA_TIPOS.md). Después: [Analizador semántico AST](ANALIZADOR.md).
Índice general: [Documentación de Joss](README.md).

---

## ¿Qué es un diagnóstico en Joss?

Un **diagnóstico** es un informe técnico estructurado emitido por las herramientas de Joss (el compilador, el analizador semántico `joss analyze`, el linter o el runtime defensivo) cuando se detecta una violación a las reglas sintácticas, de tipos o de seguridad del lenguaje.

A diferencia de los mensajes de error genéricos de herramientas antiguas, cada diagnóstico de Joss está diseñado siguiendo estos principios:
1. **Identificador único y estable**: Cada regla tiene un código inmutable (por ejemplo `JOSS-TYPE-001`).
2. **Ubicación exacta**: Archivo, línea y columna precisa donde se originó el conflicto.
3. **Explicación pedagógica**: Describe claramente qué regla se incumplió y por qué.
4. **Sugerencia accionable**: Propone la corrección canónica recomendada.

### Niveles de severidad

- **`error`**: Impide la ejecución del programa (`joss run` y el compilador se detienen). Representa un fallo estructural o de seguridad.
- **`warning`**: Aviso informativo (como una variable declarada que nunca se usó o una convención de nombres desalineada). `joss analyze` finaliza con código de salida `0` si solo hay advertencias, permitiendo continuar la ejecución.

---

## 1. Parser, carga de proyectos y tabla de símbolos

| Código | Categoría | Significado y Causa | Ejemplo incorrecto | Solución y Caso correcto |
|---|---|---|---|---|
| `JOSS-IO-001` | Entrada / Salida | No se puede leer el archivo fuente en disco (permisos o ruta inexistente). | `joss run fantasma.joss` | Verificar que el archivo exista en la ruta indicada con permisos de lectura. |
| `JOSS-PARSE-001` | Sintaxis | Token o estructura gramatical inválida: falta una comilla, llave o visibilidad obligatoria. | `class MiClase {}`<br>`func prueba() {}` | Usar sintaxis canónica:<br>`public class MiClase {}`<br>`public func prueba() {}` |
| `JOSS-SYM-001` | Símbolos | Variable no declarada: se intenta leer o asignar a una variable que no ha sido declarada previamente. | `print($variable)`<br>`$nueva = 10` | Declarar la variable antes de usarla:<br>`var $variable = "valor"`<br>`var $nueva = 10` |
| `JOSS-SYM-002` | Símbolos | Redeclaración de variable en el mismo ámbito léxico. | `int $x = 1`<br>`int $x = 2` | Reasignar sin volver a declarar:<br>`$x = 2` |
| `JOSS-SYM-003` | Símbolos | Función no resuelta: se invoca una función que no existe en el proyecto ni en built-ins. | `calcularTotal()` | Definir la función con `public func` o verificar la ortografía del nombre. |
| `JOSS-SYM-004` | Símbolos | Clase no resuelta: intento de instanciar (`new`) una clase no declarada ni registrada. | `var $p = new Persona()` | Declarar `public class Persona {}` o cargar el plugin que la exponga. |
| `JOSS-SYM-005` | Símbolos | Herencia inválida: la clase especificada en `extends` no existe o crea herencia circular. | `public class A extends B {}` | Asegurarse de que la superclase `B` esté declarada en el proyecto sin ciclos. |
| `JOSS-SYM-006` | Símbolos | Intento de reasignar una constante inmutable. | `const int $MAX = 5`<br>`$MAX = 10` | Si el valor debe cambiar, declararla como variable mutable: `var $MAX = 5`. |
| `JOSS-SYM-007` | Símbolos | Interfaz no resuelta: la interfaz especificada en `implements` o `extends` no existe. | `public class A implements IDesconocida {}` | Asegurarse de declarar la interfaz o verificar su ortografía. |
| `JOSS-SYM-008` | Símbolos | Herencia cíclica en interfaces: una interfaz se extiende a sí misma directa o indirectamente. | `public interface A extends B {}`<br>`public interface B extends A {}` | Romper el ciclo de herencia entre las interfaces. |
| `JOSS-DECL-001` | Declaraciones | Conflicto de nombres: dos funciones globales tienen exactamente el mismo identificador. | Dos archivos con:<br>`public func procesar() {}` | Renombrar una de las dos funciones. En Joss no hay namespaces fuente por carpeta. |
| `JOSS-DECL-002` | Declaraciones | Conflicto de clases: dos clases globales tienen el mismo nombre en el proyecto. | Dos archivos con:<br>`public class Usuario {}` | Mantener una única declaración canónica de la clase en todo el proyecto. |
| `JOSS-DECL-003` | Declaraciones | Métodos duplicados en una misma clase/interfaz, o interfaz desconocida/duplicada en `implements`. | `public func id() {}`<br>`public func id(int $x) {}` | Joss no admite sobrecarga de métodos por firma; usa nombres descriptivos distintos. |
| `JOSS-DECL-004` | Declaraciones | Conflicto de nombres entre tipos nominales (clase/interfaz/enum) o incumplimiento de contrato de interfaz (`implements`). | `public class MiClase implements IFigura {}` (sin `calcularArea()`) | Usar nombres únicos para cada tipo e implementar todos los métodos de la interfaz con firmas compatibles. |
| `JOSS-DECL-005` | Declaraciones | Clase concreta sin implementar un método `abstract` heredado, o método `abstract` declarado en clase no abstracta. | `public class Perro extends Animal {}` (faltando `hablar()`) | Implementar todos los métodos abstractos en la subclase concreta o marcar la clase como `abstract`. |
| `JOSS-DECL-006` | Declaraciones / Migración | Intento de instanciar una clase `abstract` con `new` (`error`), o uso de la palabra histórica `let` (`warning` en modo migración). | `new AnimalAbstracto()`<br>`let $valor = 1` | Instancia una subclase concreta; para variables usa `var`, tipo explícito o `mixed`. |
| `JOSS-DECL-007` | Migración | Una asignación creó una variable implícitamente sin declaración previa. | `$valor = 1` | Declara antes con `var`, tipo explícito, `mixed` o `const`. |
| `JOSS-DECL-008` | Migración | Se usó la forma histórica `Init constructor(...)`. | `Init constructor() {}` | Migra a `public func constructor()` o `Init()`. |
| `JOSS-SEM-001` | Semántica | Método de interfaz implementado con visibilidad no pública. | `private func calcularArea(): int` | Todos los métodos que implementan una interfaz deben ser `public`. |
| `JOSS-CONST-001` | Constantes | Intento de modificar un campo inmutable de un `record` o propiedad `const`. | `$coordenada->x = 5` | Los campos de un `record` y propiedades `const` son de solo lectura tras la inicialización. |

---

## 2. Sistema de tipos, llamadas y accesibilidad

| Código | Categoría | Significado y Causa | Ejemplo incorrecto | Solución y Caso correcto |
|---|---|---|---|---|
| `JOSS-TYPE-001` | Tipos | Reasignación incompatible: se asigna un dato de tipo distinto a una variable tipada o inferida. | `var $edad = 20`<br>`$edad = "veinte"` | Mantener el tipo homogéneo, o usar dinamismo voluntario:<br>`mixed $edad = 20`<br>`$edad = "veinte"` |
| `JOSS-TYPE-002` | Tipos | Valor inicial incompatible con la anotación de tipo explícita. | `int $x = "texto"` | Proveer un valor del tipo esperado o una cadena convertible según `CoerceString`. |
| `JOSS-TYPE-003` | Tipos | Argumento incompatible con el parámetro tipado de una función o método. | `public func f(int $n) {}`<br>`f("hola")` | Pasar el tipo correcto o convertir el argumento antes de la llamada. |
| `JOSS-TYPE-004` | Tipos | Operador aplicado a operandos no admitidos (ej. sumar texto con `+`). | `"hola" + " mundo"` | Para aritmética usa números; para unir texto usa el operador punto (`.`): `"hola" . " mundo"`. |
| `JOSS-TYPE-005` | Tipos | Tipo de clave no admitido en un mapa asociativo. | `{[1, 2]: "valor"}` | Las claves de un `map` deben ser de tipo `string`. |
| `JOSS-TYPE-006` | Tipos | Tipo de índice incorrecto para una colección conocida. | `$arr["clave"]` (en un array)<br>`$map[true]` (en un map) | Los arrays se indexan con enteros (`$arr[0]`); los maps con cadenas (`$map["clave"]`). |
| `JOSS-TYPE-007` | Tipos | Intento de indexar con `[...]` un valor que no es indexable (ej. un entero o booleano). | `var $n = 42`<br>`print($n[0])` | Indexar únicamente arrays, maps, cadenas o instancias compatibles. |
| `JOSS-TYPE-008` | Tipos | El valor retornado por `return` no coincide con el tipo prometido en la firma `: Tipo`. | `public func f(): int {`<br>`    return "no es int"`<br>`}` | Devolver un valor compatible con la firma declarada. |
| `JOSS-TYPE-009` | Tipos | Tipo de dato o clase inexistente (incluye aliases eliminados como `integer`, `double`, `boolean`, `any`, `list`). | `integer $x = 10`<br>`boolean $flag = true` | Usar los tipos canónicos de Joss:<br>`int $x = 10`<br>`bool $flag = true` |
| `JOSS-TYPE-010` | Tipos | Función con tipo de retorno anotado puede terminar sin ejecutar un `return` o `throw`. | `public func f(int $n): string {`<br>`    $n > 0 ? { return "si" } : {}`<br>`}` | Garantizar que todas las rutas posibles retornen un valor del tipo prometido. |
| `JOSS-TYPE-011` | Tipos | Se declaró un parámetro sin tipo explícito. | `public func f($x) {}` | En Joss todos los parámetros deben declarar su tipo:<br>`public func f(int $x) {}` o `public func f(mixed $x) {}` |
| `JOSS-TYPE-012` | Warning | Una colección mutable sin parámetros se usa como colección tipada. El alias original podría insertar valores incompatibles. | `array $origen = [1]`<br>`array<int> $numeros = $origen` | Mantener el tipo desde la declaración o validar y copiar en el límite: `array<int> $origen = [1]`. |
| `JOSS-TYPE-014` | Migración | Una callable con nombre omitió su contrato de retorno. | `public func guardar() {}` | Declara `: Tipo` o `: void` cuando no retorna un valor. |
| `JOSS-ARITH-003` | Aritmética | Una operación exige una conversión numérica implícita que puede perder precisión. | `9007199254740993 / 1`<br>`1 + 0.5`<br>`0.1 + 1.00m` | Usar operandos del mismo tipo y convertir explícitamente; para dinero, conservar toda la operación en `decimal`. |
| `JOSS-DECIMAL-001` | Aritmética | Entrada inválida para `decimal`. | `decimal("1e")` | Proporciona un número decimal válido o un `float` finito. |
| `JOSS-DECIMAL-002` | Aritmética | El exponente o la escala exceden su rango representable. | `decimal("1e2147483648")` | Reduce el exponente o la escala. |
| `JOSS-CALL-001` | Llamadas | Cantidad incorrecta de argumentos respecto a los parámetros de la firma conocida. | `public func f(int $a, int $b) {}`<br>`f(1)` | Proporcionar todos los argumentos obligatorios requeridos por la función. |
| `JOSS-MEMBER-001` | Miembros | Se intenta invocar un método que no existe en la clase receptora resuelta. | `$usuario->metodoInexistente()` | Comprobar el nombre del método en la definición de la clase o en el catálogo nativo. |
| `JOSS-MEM-001` | Memoria | Se usa una variable `own<T>` después de transferirla con `move`. | `var $b = move $a; print($a)` | Usar el propietario original solamente antes de `move`. |
| `JOSS-MEM-002` | Memoria | Se intenta mover dos veces el mismo valor propietario. | `move $a; move $a` | Transferir cada valor `own<T>` una sola vez. |
| `JOSS-MEM-003` | Memoria | Una dirección local o regional puede escapar por retorno, captura, excepción o almacenamiento externo. | `region $r { explicit *int $p = &$x; return $p; }` | Mantener el puntero dentro de la región o devolver una copia con ownership propio. |
| `JOSS-MEM-004` | Memoria | El acceso a un puntero crudo o la llamada directa a una función externa requiere `unsafe`. Una función externa no puede guardarse como valor. | `struct Nodo { Nodo* siguiente }` | Encapsular la declaración y cada uso del puntero en `unsafe { ... }`; para alias temporales seguros usa `ref`. |
| `JOSS-MEM-005` | Memoria | Un tipo de ancho fijo se declara sin el modificador `explicit`. | `u8 $byte = 65` | Escribir `explicit u8 $byte = 65`. |
| `JOSS-MEM-006` | Memoria | `unsafe` no autoriza convertir enteros a direcciones, declarar una biblioteca vacía ni acceder a primitivas internas. | `var $allocate = JossOS::allocRaw` | Usar `ref` o `JossArena::withScope` con handles comprobados. |
| `JOSS-MEM-007` | Memoria | Falló una reserva o el crecimiento de un buffer. | `$r->allocChecked(0)` | Para reservar un byte en una región con espacio usa `$r->allocChecked(1)`. |
| `JOSS-MEM-008` | Memoria | Reserva manual sin liberar | `var $b = new ByteBuffer(8)` | `defer { $b->free() }` |
| `JOSS-MEM-009` | Memoria | Acceso tras liberar | `$b->free() → $b->appendByte(1)` | `$b->appendByte(1) → $b->free()` |
| `JOSS-MEM-010` | Memoria | Una ruta puede omitir la limpieza | `($ok) ? { $b->free() }` | `defer { $b->free() }` |
| `JOSS-MEM-011` | Memoria | Puntero nulo | `$p = null → * $p` | `$p = &$n → * $p` |
| `JOSS-MEM-SEND-001` | Memoria | Una tarea `go` intenta capturar o usar un `ref`, un préstamo o vista activa, un puntero crudo `*T` o un `own<T>` sin `move`. | `own<int> $a = 1; go { print($a) }` | Copiar el valor antes de lanzar `go` o transferir la propiedad explícitamente con `go consume(move $a)`. |
| `JOSS-MEM-LIFE-001` | Memoria | Un préstamo o vista (`JossByteView`, `JossIntView` o `subview`) sobre una variable local escapa mediante `return` o se asigna a una variable de un ámbito exterior. | `string $local = "abc"; return new JossByteView($local, 0, 1)` | Usar la vista dentro del ámbito de su propietario, devolver una vista de un parámetro o retornar una copia independiente. |
| `JOSS-MEM-UNSAFE-001` | Memoria | Un puntero crudo `*T` escapa fuera de su bloque `unsafe` mediante `return`, `throw`, propiedad estática/global, campo, contenedor, variable exterior, closure o tarea `go`. | `unsafe { int $x = 1; explicit *int $p = &$x; return $p }` | Desreferenciar y copiar el valor dentro de `unsafe { ... }` o utilizar `own<T>` / `ref`. |
| `JOSS-BINARY-001` | Memoria | Cero usado como terminador de datos decodificados | `while (__joss_string_byte_at($data, $i) != 0)` | `while ($i < strlen($data))` |
| `JOSS-BINARY-002` | Memoria | Conversión que puede perder un byte cero | `chr(__joss_string_byte_at($data, $i))` | `$b->appendByte(__joss_string_byte_at($data, $i))` |
| `JOSS-ACCESS-001` | Visibilidad | Se intenta usar una clase o función declarada como `private` desde otro archivo. | Llamar a una función privada de otro archivo. | Declarar la función o clase como `public` si debe ser compartida en el proyecto. |
| `JOSS-ACCESS-002` | Visibilidad | Intento de acceder a una propiedad o método `private` o `protected` fuera de su ámbito autorizado. | `$cuenta->saldo` (siendo privado) | Acceder a través de métodos públicos autorizados (getters/setters). |

Con `joss analyze main.joss`, cada entrada `[memory]` identifica una operación en el código y su origen `L`. Los alias comparten la reserva. `?` marca rutas condicionales, `defer` una operación programada y `scope-exit` la limpieza automática prevista. Para `GC` se desconoce el momento de recolección. En llamadas directas a funciones del proyecto con flujo lineal, el análisis sigue los buffers y arenas que se crean, se devuelven como alias o se liberan mediante un parámetro. Descartar el resultado de una función que crea un buffer manual activa `JOSS-MEM-008`. Devolverlo mientras un `defer` lo cierra activa `JOSS-MEM-009`. Guarda el resultado y programa la limpieza en la función que lo recibe. Las ramas, la recursión, las llamadas indirectas y los campos pueden impedir demostrar el destino del recurso. MEM-010 advierte y los demás casos de la tabla de memoria 008–011 y binarios 001–002 bloquean la ejecución y la compilación.

Al capturar `throw new Exception("error", 77)`, puedes llamar a `$e->getMessage()` y `$e->getCode()` en `catch ($e)`. Si capturas `throw "error"`, la cadena carece de esos métodos. Intentar usarlos en ejecución nativa produce `JOSS-MEMBER-001`.

---

## 3. Referencias temporales (`ref`)

| Código | Categoría | Significado y Causa | Solución |
|---|---|---|---|
| `JOSS-REF-001` | Referencias | Falta el marcador bilateral `ref` en la llamada o en la definición, o cruce ilegal a nativo/async. | Si la función espera `ref int $x`, la llamada debe ser `f(ref $x)`. |
| `JOSS-REF-002` | Referencias | Se pasa una expresión, un literal, un campo de objeto o un índice de array como referencia. | Pasar únicamente variables locales mutables directas (`ref $miVariable`). |
| `JOSS-REF-003` | Referencias | La variable pasada como referencia es una constante inmutable (`const`). | Una referencia muta el valor original; no puedes pasar constantes a un parámetro `ref`. |
| `JOSS-REF-004` | Referencias | Discrepancia de tipo en la referencia (el tipo de la variable no coincide exactamente con el parámetro). | Las referencias son estrictamente invariantes: un `ref float` exige exactamente una variable `float`. |
| `JOSS-REF-005` | Referencias | Intento de almacenar, capturar en closure, retornar o hacer escapar una referencia. | Una referencia solo vive durante la llamada; para devolver datos usa `return`. |
| `JOSS-REF-006` | Referencias | Parámetro `ref` declarado con un valor por defecto. | Los parámetros por referencia no admiten valores por defecto; quita el `= valor`. |

### Parámetros y retorno de un generador

El generador puede seguir activo cuando termine la llamada. Retener un parámetro `ref` produciría una referencia caducada (`JOSS-REF-005`).

<!-- joss-error: JOSS-REF-005 -->
```joss
public func sequence(ref int $value): mixed {
    yield $value
}
```

El tipo de retorno describe el generador. Declarar `int` para un generador de enteros produce `JOSS-TYPE-008`.

<!-- joss-error: JOSS-TYPE-008 -->
```joss
public func sequence(int $value): int {
    yield $value
}
```

Pasa el valor por copia y declara el retorno como `mixed` o `JossGenerator`.

<!-- joss-run: ["7"] -->
```joss
public func sequence(int $value): mixed {
    yield $value
}
foreach (sequence(7) as $item) {
    print($item)
}
```

---

## 4. Control de flujo, linter y plantillas

| Código | Severidad | Significado y Causa | Solución |
|---|---|---|---|
| `JOSS-FLOW-001` | Warning | Código inalcanzable (*dead code*): instrucciones escritas después de un `return` incondicional. | Mover las instrucciones antes del `return` o eliminarlas. |
| `JOSS-FLOW-002` | Warning / Error | Match no exhaustivo en enum (sin cubrir todos los casos ni `default`), o `break`/`continue` fuera de un ciclo. | Agregar los casos de enum faltantes o incluir `default => ...`; usar `break`/`continue` solo dentro de bucles. |
| `JOSS-FLOW-003` | Warning | Acceso a miembro sobre un valor cuyo tipo todavía incluye `null`. | Comprobar el valor contra `null` o usar el operador seguro `?->`. |
| `JOSS-FLOW-005` | Error | El bloque `: { ... }` de una cláusula `guard` no termina el flujo del callable con `return` o `throw`. | Asegurarse de que el bloque `guard` finalice siempre con `return` o `throw`. |
| `JOSS-COMPLEXITY-001` | Warning | Ternario de valor anidado o `guard` dentro del bloque de fallo de otro `guard`. | Dar nombre a la decisión intermedia o separar el manejo del fallo conservando el orden de evaluación. |
| `JOSS-COMPLEXITY-002` | Warning | Una llamada a `in_array` puede recorrer un array por cada iteración de un bucle, con hasta `O(n × m)` comparaciones. | Si la colección es estable, valorar un mapa de consulta con claves y reglas de igualdad equivalentes. |
| `JOSS-COMPLEXITY-003` | Warning | En un bucle, `substr($texto, $i, 1)` puede recorrer de nuevo el prefijo Unicode con cada cambio de índice. | Reutiliza la lectura o recorre el texto una vez. Una lectura de posición fija como `substr($texto, 0, 1)` queda fuera de esta regla. |
| `JOSS-LINT-001` | Warning | Variable local declarada pero nunca leída en el cuerpo. | Utilizar la variable o retirarla para mantener el código limpio. |
| `JOSS-SYNTAX-001` | Error | Error sintáctico capturado durante la fase de análisis del linter. | Corregir la puntuación o estructura señalada por el parser. |
| `JOSS-LINT-002` | Error | Parámetro sin tipo explícito reportado por el linter. | Añadir la anotación de tipo correspondiente (`int`, `string`, `mixed`). |
| `JOSS-LINT-007` | Warning | Desviación de convenciones de nombres del proyecto (clases en PascalCase, funciones en camelCase). | Ajustar el nombre al estándar canónico. |
| `JOSS-LINT-009` | Warning | Clase, función global o método privado sin uso detectable desde la entrada elegida. | Revisar llamadas dinámicas y otros puntos de entrada antes de borrar la declaración. |
| `JOSS-SEC-001` | Warning | Detección heurística de un posible secreto sensible escrito en texto plano (claves API, tokens). | Mover el secreto al archivo de configuración de entorno (`env.joss`). |
| `JOSS-VIEW-001` | Error | Fallo crítico al compilar o parsear una plantilla de vista HTML. | Verificar el cierre de directivas (`@foreach`, `@endforeach`) y archivos incluidos. |
| `JOSS-VIEW-SYNTAX` | Error | Expresión de Joss mal formada dentro de una etiqueta de vista `{{ ... }}`. | Corregir la sintaxis de la expresión embebida. |
| `JOSS-VIEW-UNDEF` | Warning | Variable de vista accedida sin protección ante valores indefinidos o nulos. | Proteger con el operador de coalescencia nula: `{{ $variable ?? 'default' }}`. |

---

### Declaraciones sin uso

`joss build` muestra `JOSS-LINT-009` en stderr con archivo, línea y columna. `joss analyze` lo incluye en su informe sin compilar. El aviso no impide generar el binario ni cambia la salida de `joss run`. Si una clase completa queda fuera del recorrido, solo se avisa por la clase.

Si declaras `public func doble(int $n): int { return $n * 2 }` y solo ejecutas `print(4)`, aparece el aviso. Si ejecutas `print(doble(2))`, desaparece. Una llamada desde otra función sin uso no basta. El análisis sigue rutas conocidas y referencias transitivas, pero puede omitir usos dinámicos. Para conservar clases o funciones invocadas externamente, enuméralas bajo `keep_classes` o `keep_symbols` en `joss.yaml`, respectivamente, con una entrada por línea precedida por `- `.

### Avisos de complejidad

`joss check`, `joss run`, `joss server start`, `joss program` y `joss build` muestran estos avisos por defecto. Por ejemplo, `$active ? ($admin ? 2 : 1) : 0` activa `JOSS-COMPLEXITY-001`, mientras que `$active ? 1 : 0` es una sola decisión. `in_array($id, $ids)` dentro de un bucle puede activar `JOSS-COMPLEXITY-002`. Una sola llamada antes del bucle queda fuera de esa regla.

Los avisos permiten continuar. Define `JOSS_SUPPRESS_COMPLEXITY` en el entorno del CLI con los códigos que quieras silenciar, separados por comas. JIT y AOT simplifican ramas constantes, reutilizan comparaciones escalares sobre los mismos valores y pueden organizar `match` de enteros literales en un árbol de búsqueda. Un `match` con claves que requieren evaluación conserva la secuencia original. Para comparar resultados o rendimiento puedes ejecutar con `JOSS_DISABLE_COMPLEXITY_OPT=1`, que desactiva estas tres transformaciones.

### Diagnóstico de CPU por ruta

Cada petición registra por defecto el método, la CPU del proceso durante la petición, el RSS final redondeado en MiB y la ruta sin parámetros de consulta. Cada respuesta HTTP registra la duración desde la lectura completa hasta el envío, la CPU de proceso en microsegundos, el RSS antes y después en bytes, las asignaciones del GC y las pausas en nanosegundos. Se miden las operaciones SQL de GranDB, HTTP saliente y JSON de la tarea actual. Las métricas omiten la consulta de la URL. Las rutas pueden contener identificadores privados.

La tarea cuenta los intentos de recolección de la biblioteca estándar en `gc_attempts`. El proceso cuenta recolecciones ejecutadas en `gc_runs`. Una petición activa puede impedir una recolección. En Windows los intervalos breves pueden registrar cero por la resolución del reloj de CPU.

Usa `joss check --cpu server.log` o `joss check --cpu -` para leer la entrada estándar. Las rutas se ordenan por suma de CPU observada. Los promedios usan muestras completas. `cpu_focus` y `wall_focus` señalan componentes que ocupan al menos la mitad de la ventana de CPU o duración, respectivamente. El resumen exige mayoría de muestras. `other` indica que ningún componente medido domina. Con concurrencia, la CPU, el RSS y el GC son compartidos y las ventanas se solapan. Una pausa de GC mide tiempo transcurrido. Un aumento de RSS antes de limpiar una petición puede ser temporal.

Con un umbral del 80 %, el servidor informa al aceptar conexiones en ventanas de al menos cinco segundos. Un núcleo equivale al 100 %. Sin conexiones nuevas, la muestra espera. `CPUWatch::micros()` mide CPU acumulada. `observe` recibe los incrementos de CPU y duración en microsegundos, unidades de trabajo y límite porcentual.

- `JOSS-CPU-001` avisa tras tres ventanas consecutivas sobre el límite o en él. Un pico aislado queda fuera.
- `JOSS-CPU-002` avisa tras tres ventanas con coste por conexión al menos doble y 1000 µs adicional respecto al promedio de las tres primeras ventanas válidas. Se requieren diez conexiones por ventana. Más tráfico al mismo coste queda fuera.
- `JOSS-CPU-003` indica una muestra inválida o ausente. Usa una duración positiva y registros con métricas.
- `JOSS-CPU-004` señala una posible espera activa como `while (true) { continue; }`. Una espera bloqueante como `while (true) { recv($canal); }` queda fuera.
- `JOSS-CPU-005` avisa en la misma línea con método y ruta si la CPU de proceso alcanza 100 ms, la duración alcanza 500 ms o el GC acumula 50 ms de pausa. Muestra los costes del componente dominante, separando lectura y escritura de JSON. Una petición de 5 ms al 100 % de CPU no dispara el aviso. La atribución es orientativa y no identifica una línea de código.

### Selección del backend

`JOSS-EXEC-001` indica que la opción `--backend` está repetida, vacía o fuera de los valores admitidos. Por ejemplo, `joss build main.joss --backend=llvm` falla. Usa `joss build main.joss --backend=native` o deja que el CLI seleccione el backend con `auto`.

## 5. Errores aritméticos e indexación en tiempo de ejecución

| Código | Categoría | Operación inválida en Runtime | Cómo prevenirlo |
|---|---|---|---|
| `JOSS-ARITH-001` | Runtime | Desbordamiento de entero con signo de 64 bits o precisión de redondeo fuera del intervalo. Por ejemplo, `round(1.25, 309)` falla y `round(1.25, 308)` es válido. | Validar los límites antes de operar o utilizar el tipo `decimal` para cálculos de gran escala. |
| `JOSS-ARITH-002` | Runtime | División o módulo por cero (`$x / 0` o `$x % 0`). | Comprobar que el divisor sea distinto de cero antes de ejecutar la división: `($divisor != 0) ? ($x / $divisor) : 0.0`. |
| `JOSS-INDEX-001` | Runtime | Índice fuera de rango: acceso a posición negativa o mayor/igual a la longitud. | Verificar `count($arr)` antes de indexar o comprobar la existencia con `array_key_exists`. |
| `JOSS-INDEX-002` | Runtime | Tipo de índice no compatible con la estructura de datos. | Indexar arrays con números enteros y maps con cadenas de texto. |

### Almacenamiento (`joss doctor storage`)

Hallazgos de configuración emitidos por `joss doctor storage`. No son errores del lenguaje, pero comparten el mismo modelo de diagnóstico.

| Código | Qué indica | Cómo resolverlo |
|---|---|---|
| `JOSS-STORAGE-000` | Comprobación superada (severidad `info`). | Nada que hacer. |
| `JOSS-STORAGE-001` | `STORAGE` tiene un valor desconocido. | Usar `STORAGE=local` o `STORAGE=OCI`. |
| `JOSS-STORAGE-002` | La llave privada falta, no es PEM, no es RSA o está cifrada sin `OCI_PASSPHRASE`. | Corregir `OCI_PRIVATE_KEY_PATH` o generar una API key nueva. |
| `JOSS-STORAGE-003` | El fingerprint del PEM local no coincide con `OCI_FINGERPRINT`. | Usar el PEM que corresponde al fingerprint registrado en OCI, o actualizar `OCI_FINGERPRINT`. |
| `JOSS-STORAGE-004` | Falta una variable `OCI_*` o su formato es inválido. | Copiar los valores exactos desde la consola de OCI. |
| `JOSS-STORAGE-005` | OCI rechazó la autenticación (401) o no fue alcanzable. | Registrar la clave pública en el usuario; si es reciente, esperar un par de minutos. |
| `JOSS-STORAGE-006` | `OCI_NAMESPACE` no pertenece al tenancy; la sugerencia incluye el real. | Usar el namespace sugerido. |
| `JOSS-STORAGE-007` | El bucket no existe en el namespace o no hay permisos. | Crear el bucket, corregir `OCI_BUCKET_NAME` o revisar las políticas IAM. |
| `JOSS-STORAGE-008` | `./storage` no es escribible con `STORAGE=local`. | Revisar permisos y espacio en disco. |
| `JOSS-STORAGE-009` | El proveedor (`s3`, `aws`, `azure`) aún no tiene driver. | Usar `local` u `OCI`. |

Ejemplo inválido: `OCI_NAMESPACE=axghxqmjl3jf` con credenciales de otro tenancy produce `JOSS-STORAGE-006`. Vecino válido: el mismo archivo con el namespace que indica la sugerencia.
---

## 6. Casos completos de prueba verificados

Las operaciones de canal también tienen defensas runtime estables. `JOSS-CHANNEL-001`
se produce al cerrar dos veces un canal o enviar después del cierre; el vecino
válido es enviar mientras está abierto y cerrarlo una sola vez. `JOSS-CHANNEL-002`
se produce con `make_chan(-1)`; `make_chan(0)` es una capacidad válida para un
canal sin búfer. Estos estados pueden depender de otra tarea concurrente, así
que el analyzer no puede sustituir la defensa runtime.

`JOSS-SELECT-001` indica un caso de `select` inválido o un segundo `default`. Por ejemplo, `case strlen("x"):` es inválido. Un caso válido usa `case $msg = recv($ch):` con un canal abierto o cerrado.

A continuación se presentan ejemplos ejecutables que validan formalmente la emisión de los diagnósticos y su contraparte correcta:

### Tipo inexistente o alias eliminado (`JOSS-TYPE-009`)

<!-- joss-error: JOSS-TYPE-009 -->
```joss-invalid
integer $edad = 20
```

Caso corregido con el tipo canónico `int`:

<!-- joss-run: ["20"] -->
```joss
int $edad = 20
print($edad)
```

---

### Parámetro sin tipo explícito (`JOSS-TYPE-011`)

<!-- joss-error: JOSS-TYPE-011 -->
```joss-invalid
public func duplicar($valor) { return $valor * 2 }
```

Caso corregido tipando el parámetro y el retorno:

<!-- joss-run: ["6"] -->
```joss
public func duplicar(int $valor): int { return $valor * 2 }
print(duplicar(3))
```

---

### Reasignación con tipo incompatible (`JOSS-TYPE-001`)

<!-- joss-error: JOSS-TYPE-001 -->
```joss-invalid
var $edad = 20
$edad = "veinte"
```

Caso corregido usando dinamismo voluntario (`mixed`):

<!-- joss-run: ["veinte"] -->
```joss
mixed $dato = 20
$dato = "veinte"
print($dato)
```

---

### Estrechamiento inseguro de colección mutable (`JOSS-TYPE-012`)

La compatibilidad heredada permite la operación, pero el analyzer avisa porque ambos nombres pueden compartir la misma colección mutable.

<!-- joss-error: JOSS-TYPE-012 -->
```joss-invalid
array $origen = [1]
array<int> $numeros = $origen
```

Caso seguro manteniendo el tipo desde el origen:

<!-- joss-run: ["1"] -->
```joss
array<int> $origen = [1]
array<int> $numeros = $origen
print($numeros[0])
```

---

### Retorno ausente en rutas de flujo (`JOSS-TYPE-010`)

<!-- joss-error: JOSS-TYPE-010 -->
```joss-invalid
public func signo(int $n): string {
    $n > 0 ? { return "positivo" } : {}
}
```

Caso corregido garantizando retorno en todas las rutas posibles:

<!-- joss-run: ["no positivo"] -->
```joss
public func signo(int $n): string {
    return $n > 0 ? "positivo" : "no positivo"
}
print(signo(0))
```

---

### Conversión numérica con pérdida (`JOSS-ARITH-003`)

Con dos operandos de tipo `int`, `/` produce un `float`. Por ejemplo, `7 / 2` da `3.5`. Cuando un operando se conoce solo al ejecutar, Joss comprueba que su conversión sea exacta antes de dividir, incluso dentro de `intval(...)`.

<!-- joss-error: JOSS-ARITH-003 -->
```joss-invalid
var $resultado = 9007199254740993 / 1
```

Caso corregido conservando precisión decimal:

<!-- joss-run: ["9007199254740993"] -->
```joss
decimal $resultado = 9007199254740993m / 1m
print($resultado)
```

---

### Match no exhaustivo en enum (`JOSS-FLOW-002`)

<!-- joss-error: JOSS-FLOW-002 -->
```joss-invalid
public enum Estado {
    case Activo;
    case Inactivo;
}

public func describir(Estado $e): string {
    return match ($e) {
        Estado::Activo => "activo",
    }
}
```

Caso corregido cubriendo exhaustivamente todos los casos del enum:

<!-- joss-run: ["activo"] -->
```joss
public enum Estado {
    case Activo;
    case Inactivo;
}

public func describir(Estado $e): string {
    return match ($e) {
        Estado::Activo => "activo",
        Estado::Inactivo => "inactivo",
    }
}
print(describir(Estado::Activo))
```

---

### Acceso potencialmente nulo (`JOSS-FLOW-003`)

<!-- joss-error: JOSS-FLOW-003 -->
```joss-invalid
public class Usuario { public string $nombre = "Ada" }
public func nombre(Usuario|null $usuario): string {
    return $usuario->nombre
}
```

Caso corregido mediante acceso seguro:

<!-- joss-run: ["sin usuario"] -->
```joss
public class Usuario { public string $nombre = "Ada" }
public func nombre(Usuario|null $usuario): string {
	return $usuario == null ? "sin usuario" : $usuario->nombre
}
print(nombre(null))
```

---

### Captura no transferible en tarea `go` (`JOSS-MEM-SEND-001`)

<!-- joss-error: JOSS-MEM-SEND-001 -->
```joss-invalid
public func f(): void {
    own<int> $owner = 42
    go {
        print($owner)
    }
}
```

Caso corregido transfiriendo la propiedad con `move`:

<!-- joss-check: transferencia válida con move hacia tarea go -->
```joss
public func consume(own<int> $value): void {
    print($value)
}

public func f(): void {
    own<int> $owner = 42
    go consume(move $owner)
}
```

---

### Escape de vida útil de préstamo o vista (`JOSS-MEM-LIFE-001`)

<!-- joss-error: JOSS-MEM-LIFE-001 -->
```joss-invalid
public func f(): mixed {
    string $local = "abc"
    return new JossByteView($local, 0, 1)
}
```

Caso corregido devolviendo una copia independiente:

<!-- joss-check: retorno seguro de copia independiente -->
```joss
public func f(): string {
    string $local = "abc"
    return substr($local, 0, 1)
}
```

---

### Escape de puntero crudo fuera de `unsafe` (`JOSS-MEM-UNSAFE-001`)

<!-- joss-error: JOSS-MEM-UNSAFE-001 -->
```joss-invalid
public func f(): mixed {
    unsafe {
        int $x = 1
        explicit *int $p = &$x
        return $p
    }
}
```

Caso corregido desreferenciando y devolviendo el valor dentro de `unsafe`:

<!-- joss-check: uso seguro de puntero crudo sin escape -->
```joss
public func f(): int {
    int $out = 0
    unsafe {
        int $x = 1
        explicit *int $p = &$x
        (*$p) = 42
        $out = *$p
    }
    return $out
}
```

---

## Compilación nativa (`JOSS-NATIVE-001`)

Si no puede materializar una capacidad, el backend emite `JOSS-NATIVE-001`. Cuando la capacidad requiere el cargador del sistema y el destino admite el enlace, `joss run` puede ejecutar un binario nativo enlazado.

## `extern`

El analizador valida la firma declarada en Joss y exige `unsafe` para la llamada. El cargador de la plataforma resuelve la biblioteca y el símbolo cuando se ejecuta el programa. Si falla, comprueba el nombre del archivo y del símbolo exportado, la ruta de búsqueda del cargador, la arquitectura y las dependencias transitivas. Una declaración que no coincide con la ABI de la biblioteca puede producir resultados incorrectos o terminar el proceso.

Consulta [la prueba completa de `extern`](CLI.md#extern).

## Siguiente paso

Ahora que conoces todos los diagnósticos y cómo resolverlos, puedes profundizar en cómo el analizador semántico examina el árbol de sintaxis abstracta para emitir estos códigos:

Continúa con: [Analizador estático AST](ANALIZADOR.md).
