# Referencia de sintaxis y operadores

Para aprender: [fundamentos](FUNDAMENTOS.md), [flujo](CONTROL_FLUJO.md),
[colecciones](COLECCIONES.md), [funciones](FUNCIONES.md), [clases](CLASES.md).
Complementos: [gramática](GRAMATICA.md), [tipos](SISTEMA_TIPOS.md).

Esta referencia describe el parser y evaluator actuales de Joss. Las
limitaciones observadas se indican como tales; no son propuestas de diseño.

## Léxico

Las palabras reservadas se obtienen de `parser.KeywordNames()` (`pkg/parser/token.go`):

```text
Init abstract as async await break case catch class const continue default defer do echo empty
enum extends extern false foreach func go guard implements instanceof interface is isset let match new nil null print private
protected public record ref return select static struct this throw true try unsafe while yield
```

`var`, `int`, `float`, `decimal`, `string`, `bool`, `array`, `map`, `object`, `channel`, `mixed`, `void` y `make_chan` son identificadores de tipo o funciones integradas interpretados por contexto, no keywords cerradas del lexer.
Las constantes internas `IF` y `ELSE` no significan que esas construcciones estén disponibles: `if`, `else`, `elif`, `for` y `switch` no son estructuras fuente de Joss.

| Forma | Regla |
|---|---|
| Identificador | ASCII: letras, `_` o `@` al inicio; también dígitos después. Evita `@` fuera de APIs concretas; no es un sistema de anotaciones. |
| Variable | `$nombre`; el token `$` se separa del nombre. `$this` tiene tratamiento propio. |
| Comentarios | `//` y `#` hasta fin de línea; `/* ... */` sin anidamiento. |
| Strings | Comillas simples o dobles; escapes `\n`, `\t`, `\r`, `\'`, `\"`, `\\`; interpolación estilo Dart/Flutter en comillas dobles: `"${var}"` o `"${$expr}"` (escape `\${`); comillas simples sin interpolación. |
| Enteros | Secuencia de dígitos; el parser usa base automática: `010` se lee como octal, `08` falla. Evita ceros iniciales. |
| Float | Dígitos, punto y más dígitos: `0.5`. No hay literal exponencial, hexadecimal ni separador `_` en el lexer. |
| Decimal | Entero o fracción con sufijo `m`/`M`: `100m`, `1.25M`. |
| Ausencia | El único literal de ausencia de valor es `null`. |
| Separación | Nueva línea o `;`. Los espacios y tabs no delimitan bloques. |

El lexer elimina BOM UTF-8 inicial. Fuera de strings, omite bytes no ASCII:
no confíes en identificadores acentuados.

Además de nombres, literales y keywords, se tokenizan:

```text
= += -= *= /= ??= + - ! * / % < > == != === !== <=> <= >= << >> && || ++ --
, ; : ? ( ) { } [ ] . .. ... -> ?-> :: | |> ?? =>
NEWLINE EOF ILLEGAL
```

No hay exponenciación, AND binario `&` ni OR binario `|`;
este último separa tipos de una unión (`int|string`).

## Precedencia: de menor a mayor

La tabla reproduce `pkg/parser/parser.go`. A igual nivel, los infijos
ordinarios agrupan a la izquierda; la asignación analiza toda su derecha.

| Nivel | Operadores / construcciones |
|---|---|
| 1 | `=`, `+=`, `-=`, `*=`, `/=`, `??=` (derecha) |
| 2 | `? :`, `?:` |
| 3 | `??` |
| 4 | `\|>` |
| 5 | `\|\|` |
| 6 | `&&` |
| 7 | `==`, `!=`, `===`, `!==`, `<=>` |
| 8 | `<`, `>`, `<=`, `>=`, `is`, `instanceof` |
| 9 | `<<`, `>>` |
| 10 | `..` |
| 11 | `+`, `-`, `.` |
| 12 | `*`, `/`, `%` |
| 13 | Prefijos `-`, `!`, `await`, `ref`, `...` |
| 14 | Llamada `()` |
| 15 | Índice `[]`, miembros `->`, `?->`, `::`, postfix `++`, `--` |

Los operadores aritméticos y lógicos siguen su jerarquía convencional: `%`,
`*` y `/` comparten nivel, y `&&` liga más fuerte que `||`.
Los brazos del ternario se parsean como expresiones completas; parentetiza
ternarios anidados en vez de trasladar la asociatividad de otro lenguaje.

<!-- joss-run: ["1", "true", "true"] -->
```joss
print(8 * 5 % 3)
print(true || false && false)
print(true || (false && false))
```

Da `1`, `true` y `true`. La primera expresión es `(8 * 5) % 3`.

## Evaluación

- `+`, `-`, `*`: enteros exactos con overflow comprobado; operaciones entre `int` y `decimal` promueven a `decimal`; mezclar `int` con `float` o `float` con `decimal` requiere conversión explícita (`JOSS-ARITH-003`).
- `/`: resultado `float` para enteros; `decimal` si interviene `decimal`.
- `+=`, `-=`, `*=`, `/=`, `??=`: asignación compuesta y asignación nula
  coalescente (`$a ??= $b` equivale a `$a = $a ?? $b`) con validación
  estricta de tipos.
- `%`: resto entero; con float trunca operandos a entero; decimal usa `Mod`.
- `.`: representa operandos como texto y concatena; `null` contribuye texto vacío.
- `..`: operador de rango numérico (`$a..$b`); genera una secuencia entera entre
  ambos límites, útil en expresiones y bucles `foreach (1..10 as $i)`.
- `"${...}"`: interpolación de cadenas estilo Flutter / Dart dentro de comillas
  dobles. Permite incrustar variables simples (`"${indice}"`) o expresiones (`"${$a + $b}"`),
  desazucarándose automáticamente a concatenaciones de tipo string. El escape `\${`
  imprime `${` de forma literal.
- `++`, `--`: incrementa o decrementa la variable numérica y retorna el valor anterior.
- `&&`, `||`: cortocircuito y resultado bool. `!`: negación de truthiness.
- `==`/`!=`: comparación numérica cuando corresponde; fallback mediante
  representación textual para otros valores. Para colecciones prefiere
  `===`/`!==`, basados en comparación estructural.
- `===`/`!==`: comparación estricta por tipo y valor, sin coerción.
  `null === null` es verdadero; `false`, `0`, `""`, `"0"` y `null` son valores distintos.
  Dos strings se comparan como strings, y nunca son iguales a un número o bool.
  Arrays y mapas se comparan estructuralmente, aplicando esta misma regla a
  cada elemento. `match` usa exactamente esta semántica.
- `<=>`: retorna `-1`, `0` o `1`; compara números, strings, nulos y
  finalmente representaciones textuales.
- `??`: evalúa la derecha sólo si la izquierda produce `null`. Los errores al
  evaluar la izquierda se propagan y deben manejarse con `try`/`catch`.
- `?:` (Elvis): conserva la izquierda si es verdadera según truthiness.
- Ternario completo y de una sola rama: `cond ? expr : expr` y `(cond) ? { cuerpo }`
  (permite omitir la rama `: {}` cuando no se requiere alternativa falsa).
- `guard (cond) : { cuerpo }`: asegura que `cond` sea verdadera; si es falsa ejecuta el bloque, el cual debe terminar el flujo con `return` o `throw` (`JOSS-FLOW-005`).
- `match`: selección múltiple por valor estricta (`===`); admite expresiones o bloques `{ ... }`.
- `?->`: devuelve nulo ante receptor nulo; no valida ni corrige otros accesos.
- `|>`: antepone el valor izquierdo a los argumentos de una función, llamada
  o closure.
- `cout << valor`: imprime sin agregar salto y retorna `cout`.
  `canal << valor`: envía al canal. `cin >> $variable`: lee de forma adaptativa
  desde la entrada estándar (convirtiendo automáticamente a número si la variable
  o entrada es numérica y leyendo líneas completas con espacios si es texto).

## Verdad de valores

Joss conserva una truthiness pequeña y uniforme. Son falsos: `null`, `false`,
cero de cualquier tipo numérico, string vacío, array vacío y map vacío. Todo
valor restante es verdadero; en particular, `"0"` es verdadero porque es un
string no vacío. `empty` usa esta misma interpretación después de comprobar la
existencia del valor.

## Declaraciones y ámbitos

| Forma | Clasificación y efecto |
|---|---|
| `var $x = valor` | **Canónica**: Declaración con inferencia estricta y fija. |
| `T $x = valor` | **Canónica**: Declaración con tipo explícito (`int`, `string`, `Persona`, etc.). |
| `mixed $x = valor` | **Canónica**: Dinamismo explícito voluntario; permite cambiar de tipo en reasignaciones. |
| `const [T] $x = valor` | **Canónica**: Binding constante inmutable; requiere inicializador. |
| `int $a = 1, $b = 2` | **Canónica**: Declaración múltiple del mismo tipo. |
| `$x = valor` (sin declaración previa) | **Reasignación** si `$x` ya existe; si no fue declarada previamente, emite error `JOSS-SYM-001` (y aviso histórico `JOSS-DECL-007`). |
| `let [T] $x = valor` | **Transición**: Soportada por compatibilidad, emite advertencia `JOSS-DECL-006`. Usa `var`, `T` o `mixed`. |
| `public/private func f(T $p): R { ... }` | **Canónica**: Función global; parámetros tipados y retorno `: R` o `: void`. |
| `func(T $p): R { ... }` | **Canónica**: Closure sin modificador de visibilidad. |
| `public/private [abstract] class C [<T>] [extends B] [implements I1, I2] { ... }` | **Canónica**: Clase nominal (con soporte para genéricos `<T>`, herencia e interfaces). |
| `public/private record R(T $campo, ...)` | **Canónica**: Clase de datos inmutable con campos `public const` y constructor automático. |
| `struct S { T campo, ... }` | **Canónica**: Agregado nominal mutable con layout nativo y constructor posicional automático. |
| `public/private interface I [extends I1, I2] { ... }` | **Canónica**: Interfaz de contratos de métodos públicos sin cuerpo. |
| `public/private enum E [: int\|string] { case ... }` | **Canónica**: Enumeración pura o respaldada (`int`/`string`). |
| `public func constructor(...) { ... }` o `Init(...) { ... }` | **Canónica**: Inicializador de instancia (`Init constructor(...)` es forma de transición `JOSS-DECL-008`). |

Al omitir argumentos finales de `Init` o `constructor`, JIT y AOT usan los valores predeterminados de la declaración. Un argumento explícito conserva su valor.

Las funciones y clases globales se registran antes de analizar cuerpos.
Las variables de nivel superior no son globals implícitos de funciones con
nombre. Cada llamada usa su frame; una closure captura su entorno léxico.
La visibilidad de métodos y propiedades es obligatoria. No hay sobrecargas
por firma.

## Bloques, colecciones y sentencias

`[]` crea un array, `{}` crea un map vacío en contexto de expresión y
`{"clave": valor}` crea un map no vacío. Una llave en un lugar que exige un
cuerpo (función/ciclo) delimita un bloque.

- Ternario: elige un valor o ejecuta el bloque seleccionado; `return` puede
  salir del callable desde ese bloque.
- `guard (condición) : { ... }`: cláusula de guarda con salida obligatoria (`return` o `throw`).
- `while (condición) { ... }`: comprueba antes de cada vuelta.
- `do { ... } while (condición)`: comprueba después.
- `foreach (array_o_canal as $valor)` o `foreach ($coleccion as $clave => $valor)`:
  recorre secuencias, rangos `1..$n`, mapas asociativos, generadores y canales de concurrencia.
- `break` y `continue`: salir/saltar vuelta.
- `defer { ... }` o `defer expresión`: registra una acción cada vez que la
  ejecución alcanza la sentencia. Al retornar, incluso desde una rama temprana,
  primero se evalúa el valor de retorno y luego se ejecutan en orden LIFO las
  acciones registradas en ese frame.
- `[$a, $b] = $expr`: destructuración secuencial de arreglos.
- `match (valor) { clave, clave => resultado, default => resultado }`: compara
  estrictamente, primer brazo coincidente; sin coincidencia/default retorna nulo.
- `try { ... } catch ($error) { ... }`, `throw expresión`: recuperación runtime.
- La variable de `catch` solo existe dentro de su bloque. Si tiene el mismo nombre que una variable exterior, esta conserva su valor al salir del bloque, incluso si se vuelve a lanzar la excepción.
- Al lanzar un entero, un booleano, un `float` o un `decimal`, el manejador recibe el valor con su tipo original. Por ejemplo, `throw false` y `throw 0` se distinguen de `null` incluso después de relanzar el valor.
- `return [expresión]`: sale del callable.
- `async { ... }`: crea un `Future`; se recoge con `await($futuro)` o `await $futuro`.
- `go fn(...)`, `go { ... }`, `var $task = go fn(...)`: lanza una tarea concurrente en segundo plano; como sentencia descartada (*fire-and-forget*) informa errores no capturados en `stderr` con `[JOSS-TASK-ERR]`, y como expresión devuelve un `Future` recogible con `await`, `->wait()` o cancelable con `cancel`. Exige `move` explícito para `own<T>` y rechaza `ref`, préstamos o punteros crudos (`JOSS-MEM-SEND-001`).
- `select { case ... default: ... }`: multiplexación sobre canales.
- `yield [clave =>] valor`: emisión perezosa en funciones generadoras.
- `Console::*`: módulo nativo para colores ANSI (`Console::green`, `Console::red`, `Console::bold`, etc.).
- `joss repl`: entorno interactivo por terminal (Read-Eval-Print Loop).

## Memoria explícita y punteros `unsafe`

Joss mantiene referencias seguras (`ref`) separadas de los punteros crudos. Los
tipos de sistema `own<T>`, `region`, `slice<T>`, `u8`, `u16`, `u32`, `u64`,
`i32`, `usize` y `*T` deben declararse explícitamente. Una dirección cruda sólo
puede crearse, convertirse, leerse o escribirse dentro de `unsafe { ... }`.

Los `struct` seguros se asignan mediante la política nativa activa: arena en un
request/region y memoria rastreada por el Mini-GC fuera de ella. No requieren
`free` manual. Sus campos son mutables y se construyen en orden con `new`:

<!-- joss-run: ["cafe", "5"] -->
```joss
struct Producto {
    string nombre,
    decimal precio,
    int stock
}
Producto $producto = new Producto("cafe", 19.5m, 4)
$producto->stock = 5
print($producto->nombre)
print($producto->stock)
```

Un campo puntero admite `T*` o `*T`; ambas formas significan `*T`. La
declaración completa y cada acceso al campo puntero deben estar en `unsafe`.
`null` es la dirección vacía válida y los punteros son invariantes por tipo.

<!-- joss-check: requiere punteros y memoria nativa -->
```joss
unsafe {
    struct Nodo {
        int valor,
        Nodo* anterior,
        Nodo* siguiente
    }
}

unsafe {
    Nodo $nodo = new Nodo(1, null, null)
    Nodo* $siguiente = $nodo->siguiente
}
```

`float` y `decimal` son los únicos tipos reales canónicos. `double` permanece
eliminado y emite `JOSS-TYPE-009`, también dentro de un `struct`.

<!-- joss-check: requiere memoria nativa -->
```joss
JossArena $arena = new JossArena(4096)
ArenaHandle $word = $arena->allocChecked(16)
$arena->writeWord($word, 0, 42)
int $value = $arena->readWord($word, 0)
$arena->destroy()
```

La arena solo acepta los handles que emitió. Un handle deja de ser válido al moverlo, reiniciar la arena o destruirla.

El compilador conserva las escrituras mediante punteros como efectos laterales:
las pasadas de forwarding y eliminación de variables muertas sólo operan sobre
punteros creados por `alloca`, nunca sobre memoria externa. Una dirección de una
`region` no puede escapar del bloque y un `own<T>` queda inválido después de
`move`.

Un recurso de clase `own<T>` necesita un método de instancia `public func free(): void`. Inicialízalo con `new`, una función que devuelva `own<T>` o `move`. Al salir del ámbito, los recursos aún propios se liberan en orden inverso. No llames a `free` manualmente.

En `region $r { ... }`, `$r->allocChecked(8)` reserva ocho bytes en la arena del bloque. El handle pertenece a esa región y no puede escapar. Las demás asignaciones conservan su ámbito habitual.

Las vistas de solo lectura `slice<int>` y `slice<u8>` conservan el propietario. Usa `new JossIntView($valores, 0, 2)` para dos enteros o `new JossByteView($texto, 0, 2)` para dos bytes. El índice empieza en cero. Tanto el acceso como `subview(inicio, longitud)` comprueban los límites y lanzan `JOSS-INDEX-001` si el rango es inválido.

## Ausencias y compatibilidad

No hay imports fuente, namespaces, exports de archivos, traits, protocolos,
`switch`, `for` clásico ni syntax sugar de funciones flecha. Los punteros
manuales existen exclusivamente como operación explícita dentro de `unsafe`.
`ref` sólo sirve como parámetro/argumento temporal y no es un puntero almacenable.

`function`, `import`, `@import`, `use`, `Use`, `Import`,
`namespace` y `Namespace` generan errores de sintaxis eliminada (`JOSS-PARSE-001`).
Los nombres heredados de APIs no son necesariamente tipos fuente válidos:
`is_integer` sigue registrado como función built-in, pero `integer $x` no es alias de `int` (`JOSS-TYPE-009`).

[Índice](README.md)
