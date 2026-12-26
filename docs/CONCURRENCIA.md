# Concurrencia, operaciones asíncronas, Future y Canales

Antes: [Clases, objetos y herencia](CLASES.md). Después: [Proyecto práctico de consola](PROYECTO_CONSOLA.md).
Referencia técnica: [Módulos nativos](MODULOS_NATIVOS.md), [Arquitectura del runtime](ARQUITECTURA.md).

---

## ¿Qué vas a aprender aquí?

En el mundo físico, los seres humanos no hacemos una sola cosa estrictamente después de otra. Mientras la lavadora lava la ropa, tú puedes preparar la comida y escuchar música; no te quedas mirando fijamente la lavadora durante 40 minutos sin hacer nada más.

En la programación tradicional sincrónica, la computadora a menudo se queda "congelada" esperando:
- Espera a que un servidor remoto al otro lado del mundo responda a una consulta (500 milisegundos).
- Espera a que un disco duro lea un archivo grande (200 milisegundos).
- Espera a que se complete una consulta compleja a la base de datos.

Durante esa espera, el procesador está desperdiciando millones de ciclos de cálculo que podrían aprovecharse para atender a otros usuarios o procesar otros datos.

En esta guía aprenderás:
1. La diferencia conceptual entre operaciones **síncronas**, **asíncronas** y **concurrentes**.
2. Qué es un **`Future`** (promesa de un resultado futuro).
3. Cómo delegar tareas a segundo plano con la sintaxis **`async { ... }`**.
4. Qué significa conceptualmente **`await`**, qué devuelve y cómo propaga errores.
5. Qué es un **canal (`channel`)**, cómo enviar y recibir datos entre tareas independientes y cómo consumirlos con `foreach` y `select`.
6. Cómo aísla Joss la memoria entre tareas mediante `Runtime.Fork()`.
7. Cuándo utilizar concurrencia y qué errores clásicos evitar.

---

## 1. Los tres conceptos esenciales

Para evitar confusiones habituales, distingamos con precisión tres términos que a menudo se mezclan:

1. **Síncrono (bloqueante)**: Cada instrucción espera obligatoriamente a que la anterior termine. Si la línea 1 tarda 5 segundos, la línea 2 no empieza hasta que pasen esos 5 segundos.
2. **Asíncrono (no bloqueante)**: Inicias una tarea que tomará tiempo, pero en lugar de quedarte esperando con los brazos cruzados, el programa continúa inmediatamente haciendo otras cosas útiles mientras la tarea trabaja en segundo plano.
3. **Concurrente**: Múltiples tareas están en progreso durante el mismo intervalo de tiempo, coordinándose y compartiendo recursos de forma ordenada.

---

## 2. Lanzar tareas en segundo plano: `async` y `Future`

En Joss, cuando quieres que un bloque de código se ejecute en segundo plano sin detener el flujo principal, utilizas la construcción **`async { ... }`**:

<!-- joss-run: ["Preparando resultado", "42"] -->
```joss
var $futuro = async {
    return 20 + 22
}
print("Preparando resultado")
var $resultado = await($futuro)
print($resultado)
```

Salida en la terminal:

```text
Preparando resultado
42
```

### ¿Qué ocurre paso a paso en este programa?

1. `var $futuro = async { ... }`:
   - Joss Native pone el bloque en una cola que atiende un grupo de hilos reutilizables.
   - Inmediatamente, la llamada devuelve un objeto especial llamado **`Future`**. Un `Future` no es el número `42` todavía; es un "ticket de reclamo" que representa un resultado que estará listo más adelante.
2. `print("Preparando resultado")`:
   - Esta línea se ejecuta de inmediato, **sin esperar** a que el bloque `async` termine de calcular su suma.
3. `var $resultado = await($futuro)`:
   - Aquí interviene `await`. Conceptual y prácticamente significa:
     > **"Pausa la ejecución de esta línea hasta que la tarea en segundo plano termine, abre el ticket y deposita su resultado en `$resultado`"**.
   - Si la tarea ya había terminado, `await` entrega el resultado al instante sin demora.
4. `print($resultado)`:
   - Muestra el valor final `42`.

> [!NOTE]
> En Joss, `await` es una palabra clave y expresión unaria del lenguaje: puedes escribir tanto `await($futuro)` como `await $futuro`. Además, puede utilizarse en cualquier parte del código (en el nivel superior o dentro de cualquier función) sin obligarte a marcar tus funciones como `async func`.

### 2.1 Lanzar tareas con `go`: *fire-and-forget* y handle `Future`

La palabra clave **`go`** ofrece una sintaxis concisa para iniciar tareas concurrentes mediante una llamada (`go fn(...)`, `go $obj->metodo(...)`, `go Clase::metodo(...)`) o un bloque (`go { ... }`):

- **Modo *fire-and-forget***: cuando `go` aparece como sentencia cuyo resultado se descarta, la tarea corre en segundo plano. Si lanza una excepción no capturada, el runtime la registra en `stderr` con el prefijo `[JOSS-TASK-ERR]` sin abortar el programa principal.
- **Handle `Future` capturable**: cuando `go` se usa como expresión (`var $t = go compute(21)`), devuelve un `Future` que puedes recoger con `await $t`, `await($t)` o `$t->wait()`, y cancelar con `cancel($t)`.
- **Transferencia segura (`move`)**: una tarea `go` no puede capturar `ref`, préstamos activos, punteros crudos `*T` ni variables `own<T>` sin mover (`JOSS-MEM-SEND-001`). Transfiere la propiedad explícitamente con `move`:

<!-- joss-check: requiere ejecución concurrente nativa -->
```joss
public func compute(int $n): int {
    return $n * 2
}

public func consume(own<int> $value): void {
    print($value)
}

var $t = go compute(21)
print(await $t)

own<int> $owner = 42
go consume(move $owner)
```

---

## 3. Ejecución paralela real: Lanzar primero, esperar después

Uno de los errores más comunes al empezar con asincronía es lanzar una tarea y esperar por ella en la línea inmediatamente siguiente:

```joss
// INCORRECTO si buscas paralelismo (se vuelve síncrono):
var $a = await(async { return tarea1() })
var $b = await(async { return tarea2() })
```
En el código anterior, `tarea2` nunca empieza hasta que `tarea1` haya terminado por completo.

Para lograr un verdadero beneficio de rendimiento cuando tienes tareas independientes (por ejemplo, consultar dos servicios web distintos o procesar dos imágenes), **debes lanzar todas las tareas primero y esperar sus resultados después**:

<!-- joss-run: ["30"] -->
```joss
var $uno = async { return 10 }
var $dos = async { return 20 }
var $a = await($uno)
var $b = await($dos)
print($a + $b)
```

Salida en la terminal:

```text
30
```

Las tareas pueden avanzar en paralelo cuando hay núcleos disponibles. La biblioteca estándar decide si despierta un hilo libre o arranca otro, hasta la capacidad de CPU detectada. Una tarea suspendida en un temporizador, un canal o `await` deja libre su hilo para otras tareas.

La cola de tareas listas es FIFO y sus operaciones de inserción y extracción viven en la biblioteca estándar. El backend protege esas operaciones con el mismo bloqueo al encolar y retirar tareas.

En Linux, cada hilo actualiza el conteo de hilos libres al entrar y salir de la espera del kernel. El planificador puede seguir despertando o creando hilos cuando coinciden la actividad de red y los temporizadores.

---

## 4. Qué sucede si una tarea asíncrona falla

¿Qué ocurre si el código dentro del bloque `async` sufre un error o lanza una excepción con `throw`?

Joss no permite que tu programa colapse silenciosamente:
1. El `Future` captura internamente la excepción ocurrida.
2. En el momento en que tú invocas `await($futuro)`, el error **se vuelve a lanzar automáticamente** en la tarea o el hilo que espera. Cada llamada a `await` observa el mismo valor de excepción.
3. Puedes capturar y solucionar ese fallo envolviendo el `await` dentro de un bloque `try / catch`:

<!-- joss-run: ["Error recuperado con éxito: Fallo al conectar con el servidor externo"] -->
```joss
var $tarea = async {
    throw "Fallo al conectar con el servidor externo"
}

try {
    var $resultado = await($tarea)
} catch ($e) {
    print("Error recuperado con éxito: " . $e)
}
```

Salida en la terminal:

```text
Error recuperado con éxito: Fallo al conectar con el servidor externo
```

Si el sistema rechaza el arranque, `async` lanza `NativeTaskStartError` sin ejecutar el bloque. Si falla la inicialización dentro del hilo, el `Future` publica ese error y `await` lo vuelve a lanzar.

Para solicitar la cancelación de una tarea, llama a `cancel($tarea)`. La tarea puede llamar a `check_cancellation()` para observar la solicitud. La cancelación también despierta las tareas bloqueadas en `send`, `recv` o `select`. También despierta a las tareas que esperan en `sleep` o `usleep`. Cancelar una tarea que está en `await` interrumpe su espera y deja que la tarea esperada continúe. Si una operación de canal ya se completó, conserva su resultado. Si el error sale de la tarea, `await($tarea)` vuelve a lanzar `ExecutionCancelled: task cancelled`.

En Windows, cancelar una tarea que espera en `System::Run` interrumpe la espera y libera el handle de la tarea. Si la cancelación gana, `await` propaga `ExecutionCancelled`. El proceso hijo sigue ejecutándose.

En Linux, `System::Run` usa un descriptor del proceso (`pidfd`) para interrumpir la espera cuando se cancela la tarea. El hijo continúa y el runtime recoge su estado al salir. Si el kernel o el entorno impiden crear los descriptores necesarios, la tarea mantiene la espera hasta la salida del hijo.

En macOS, `System::Run` combina la notificación de salida del hijo y la señal de cancelación en una cola de eventos del sistema (`kqueue`). Si se cancela la espera, el hijo continúa y el runtime recoge su estado al salir. Si el sistema impide crear o registrar la cola, la tarea espera hasta que termine el hijo.

`FileStream`, `StreamReader` y `StreamWriter` observan la cancelación antes de abrir un archivo o iniciar una transferencia y entre llamadas de lectura o escritura. En Windows, las tareas pueden cancelar lecturas y escrituras pendientes de archivos normales y tuberías con nombre cuando el controlador admite la cancelación. El runtime espera la confirmación del sistema antes de liberar el búfer. Las operaciones que comparten la posición de un archivo se ejecutan en serie. Las escrituras en modo append siguen agregando datos al final del archivo.

En Linux, las tareas pueden cancelar una lectura o escritura pendiente cuando el kernel permite `io_uring` con memoria suministrada por la aplicación. El runtime mantiene el búfer hasta que el sistema confirma que la transferencia terminó y serializa las operaciones que comparten la posición de un archivo. El descriptor queda abierto y los bytes ya escritos permanecen en el destino. Cuando el kernel no admite la ruta asíncrona, se conserva la espera síncrona y se vuelve a comprobar la cancelación entre transferencias.

En macOS, el runtime solicita la cancelación mediante AIO para las lecturas y escrituras pendientes de archivos que admiten una posición. Si el kernel ya está procesando la operación y requiere que termine, el runtime conserva el búfer hasta recibir el resultado. Las operaciones comparten la posición del archivo en serie y las escrituras en modo append conservan su comportamiento.

`StreamReader::readLine()` usa un búfer ajustado al tamaño de página cuando tiene acceso exclusivo a la posición de un archivo. Al encontrar el fin de línea, retrocede el cursor tantos bytes como leyó de más para que la siguiente lectura empiece donde corresponde. En una tubería puede devolver una línea corta mientras la otra parte sigue conectada.

El runtime mantiene los parámetros HTTP, la sesión activa, el token CSRF y los mensajes flash en el contexto de ejecución. Una tarea suspendida publica esas referencias junto con su pila para que el recolector pueda conservarlas. El cierre de la petición elimina las referencias antes de reiniciar su arena.

El servidor nativo reutiliza workers y limita la cola de conexiones según la capacidad de CPU disponible. El servidor sigue leyendo conexiones en paralelo cuando la aplicación usa una conexión de base de datos compartida o sesiones de archivo. En estos casos serializa la preparación de respuestas para proteger esos recursos.

El permiso interno que coordina esas respuestas transporta un booleano. Los nodos de espera se asignan fuera del arena de la petición, así que adquirir y liberar ese permiso conserva el reinicio normal del arena. Si otro código comparte datos de la petición con una tarea, el runtime conserva esas páginas mientras sigan siendo alcanzables.

Las consultas y sentencias SQLite ejecutadas por una tarea pueden interrumpirse mientras avanza la máquina virtual de SQLite. Joss retira el callback de esa tarea y finaliza la sentencia antes de propagar `ExecutionCancelled`. Las esperas dentro del sistema de archivos siguen dependiendo de SQLite y del sistema operativo.

---

## 5. Canales (`channel`): Comunicación segura entre tareas

Cuando dos tareas concurrentes necesitan pasarse mensajes continuamente (como una línea de ensamblaje donde un proceso descarga datos y otro los procesa), compartir variables globales mutables es muy peligroso porque pueden sobrescribirse y generar condiciones de carrera (*race conditions*).

La solución canónica y segura de Joss son los **canales (`channel`)**. Un canal es una tubería unidireccional: un extremo introduce datos y el otro extremo los extrae en estricto orden de llegada (FIFO).

<!-- joss-run: ["hola"] -->
```joss
var $canal = make_chan(1)
send($canal, "hola")
print(recv($canal))
close($canal)
```

Salida en la terminal:

```text
hola
```

En Joss Native, `make_chan`, `send`, `recv` y `close` comparten una cola FIFO. Las tareas que esperan publican sus raíces para el GC cuando pueden hacerlo de forma segura. Tras el cierre se entregan primero los mensajes encolados y luego `recv` devuelve `null`. Cerrar dos veces o enviar después del cierre produce `JOSS-CHANNEL-001`.

### Operaciones esenciales con canales:

1. `make_chan($capacidad)`:
   - Crea un nuevo canal. El argumento define el tamaño del **búfer** (cuántos mensajes pueden guardarse en la tubería antes de que quien envía tenga que detenerse a esperar a que alguien lea).
   - Si creas `make_chan(1)`, puedes depositar un mensaje sin esperar a que haya un receptor escuchando en ese preciso milisegundo.
   - Si creas `make_chan()` (sin argumentos o con `0`), es un canal sin búfer: el emisor se bloqueará hasta que el receptor esté listo para recibir el dato mano a mano.
2. `send($canal, $valor)` (o el operador `$canal << $valor`):
   - Envía un dato a través de la tubería.
3. `recv($canal)`:
   - Espera a que llegue un mensaje por el canal y lo extrae.
4. `close($canal)`:
   - Cierra el canal, avisando a todos los receptores que ya no se enviarán más datos.

---

## 6. Patrón Productor-Consumidor con `foreach`

Una de las características más elegantes del lenguaje es que puedes utilizar un bucle `foreach` ordinario para consumir todos los mensajes de un canal hasta que sea cerrado:

<!-- joss-run: ["10", "20"] -->
```joss
var $canal = make_chan()
var $productor = async {
    send($canal, 10)
    send($canal, 20)
    close($canal)
}
foreach ($canal as $valor) {
    print($valor)
}
await($productor)
```

Salida en la terminal:

```text
10
20
```

### ¿Por qué funciona esto tan limpiamente?
1. El bloque `async` actúa como **productor**: envía `10`, luego `20` y finalmente avisa que terminó cerrando el canal con `close($canal)`.
2. El bucle `foreach` actúa como **consumidor**: espera pacientemente cada número, lo imprime y, en cuanto detecta que el canal fue cerrado y está vacío, el bucle termina de forma limpia y automática.

En Joss Native, `foreach` entrega un mensaje `null` igual que cualquier otro valor. Con `foreach ($canal as $indice => $valor)`, el índice comienza en cero y cuenta los mensajes recibidos. `break` termina el bucle y deja el canal disponible para otros consumidores.

---

## 7. Multiplexación de canales con `select`

La sentencia **`select`** permite esperar y reaccionar ante múltiples operaciones de canales simultáneamente, ejecutando el primer caso que esté listo para completarse sin bloquear el hilo si se provee una cláusula `default:`:

- `case send($ch, $valor):` Intenta enviar un valor a un canal.
- `case recv($ch):` Espera recibir de un canal descartando el valor.
- `case $msg = recv($ch):` Recibe de un canal y asigna el valor recibido a una variable.
- `default:` Se ejecuta de inmediato si ninguno de los canales tiene operaciones listas (no bloqueante).

Joss Native evalúa las expresiones de los casos una sola vez. Cuando varios casos están listos, elige uno de ellos. Si ninguno está listo y no hay `default`, la tarea duerme hasta que una operación puede completarse o un canal se cierra. Al despertar, retira los casos descartados.

<!-- joss-run: ["recibido: listo"] -->
```joss
var $ch = make_chan(1)
send($ch, "listo")

select {
    case $msg = recv($ch):
        print("recibido: " . $msg)
    default:
        print("sin mensajes")
}
```

Salida en la terminal:

```text
recibido: listo
```

---

## 8. Funciones generadoras y `yield`

Al llamar a una función con `yield` obtienes un generador. Su cuerpo empieza a ejecutarse cuando `foreach` pide el primer elemento o llamas a `->next()`. Cada `yield` suspende el cuerpo hasta la siguiente petición. Declara el retorno como `mixed` o `JossGenerator` y pasa los argumentos por valor.

`yield $valor` asigna claves enteras desde cero. `yield $clave => $valor` conserva la clave explícita sin avanzar el contador. También puedes emitir `null`, `false` y `0`. Un `yield` sin valor emite `null`.

Para recorrerlo a mano, llama a `->next()`, comprueba `->valid()` y lee `->key()` y `->current()`. Antes del primer avance y tras agotar el generador, `->valid()` devuelve `false`. Si interrumpes el recorrido manual, llama a `->close()`. Puedes repetir el cierre.

`foreach` cierra el generador al terminar, incluso ante `break`, `return` o una excepción. El cierre ejecuta los bloques `defer` pendientes. Si el productor lanza una excepción, el consumidor la recibe al solicitar el elemento.

<!-- joss-run: ["0: 10", "1: 20", "2: 30"] -->
```joss
public func contar(): mixed {
    yield 10
    yield 20
    yield 30
}

var $gen = contar()
foreach ($gen as $k => $v) {
    print($k . ": " . $v)
}
```

Salida en la terminal:

```text
0: 10
1: 20
2: 30
```

---

## 9. El modelo de aislamiento de memoria: `Runtime.Fork()`

Muchos lenguajes sufren de errores oscuros de concurrencia cuando dos tareas modifican las mismas variables al mismo tiempo.

Joss previene esto en su arquitectura interna:
- Cada vez que ejecutas `async { ... }`, el motor realiza una operación de bifurcación controlada (`Runtime.Fork()`).
- Esto **copia las variables locales, tipos y constantes** para la nueva tarea, asegurando que la tarea en segundo plano no corrompa los nombres de quien la lanzó.
- Los recursos que legítimamente deben compartirse (como las conexiones activas a bases de datos y los canales `channel`) se mantienen accesibles para la coordinación.

---

## 10. Tareas periódicas: Cron

Para operaciones que deben repetirse periódicamente en el tiempo (como limpiar sesiones inactivas cada medianoche o generar reportes cada hora), Joss incluye la clase nativa `Cron`:

```joss
Cron::schedule("limpieza_diaria", "0 0 * * *", {
    print("Ejecutando limpieza programada del sistema...")
})
```

`Cron::schedule` acepta expresiones estándar de 5 campos cron o atajos comunes como `hourly`, `daily`, `weekly` o `monthly`.

---

## 11. Buenas prácticas y errores comunes

| Situación | Qué debes hacer | Qué debes evitar |
|---|---|---|
| Múltiples tareas independientes | Lanza todas con `async` primero y haz `await` al final. | Hacer `await` inmediatamente después de cada `async`. |
| Comunicación entre tareas | Usa canales (`make_chan`, `send`, `recv`) o el valor devuelto por `return`. | Modificar variables globales compartidas desde distintos hilos. |
| Canales sin búfer en un solo hilo | Si no usas `async`, dale al menos tamaño 1 (`make_chan(1)`). | Usar `make_chan()` y llamar a `send` antes de `recv` en el mismo hilo (provocará un bloqueo permanente o *deadlock*). |
| Fin de transmisión en canales | El productor debe llamar siempre a `close($canal)` al terminar de emitir datos. | Dejar un canal abierto indefinidamente si un `foreach` está esperando por él. |

---

## 12. Ejercicios prácticos

### Nivel 1 — Prueba rápida
Lanza una tarea con `var $f = async { return "Tarea completada" }`, imprime primero `"Esperando..."` y luego imprime el resultado de `await($f)`.

### Nivel 2 — Ejercicio guiado
1. Simula descargar tres archivos lanzando tres bloques `async` en paralelo:
   ```joss
   var $f1 = async { return "archivo1.png descargado" }
   var $f2 = async { return "archivo2.pdf descargado" }
   var $f3 = async { return "archivo3.zip descargado" }
   ```
2. Espera los tres resultados con `await` e imprime cada uno en consola.

### Nivel 3 — Reto
1. Crea un canal con búfer para 3 elementos: `var $cola = make_chan(3)`.
2. Lanza un bloque `var $productor = async { ... }` que envíe tres tareas (`"enviar_correo"`, `"generar_pdf"`, `"actualizar_stock"`) y cierre el canal con `close($cola)`.
3. En el flujo principal, recorre `$cola` con `foreach ($cola as $tarea)` e imprime `"Procesando: " . $tarea`.
4. Al terminar el bucle, espera al productor con `await($productor)`.

---

## Siguiente paso

¡Felicidades! Has completado el aprendizaje de todos los fundamentos del lenguaje Joss: tipos, estructuras de control, colecciones, funciones, excepciones, programación orientada a objetos y concurrencia.

Ahora pondremos todo este conocimiento en práctica construyendo proyectos reales paso a paso:

Continúa con: [Construir un proyecto de consola completo](PROYECTO_CONSOLA.md).
