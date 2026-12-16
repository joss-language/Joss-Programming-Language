# Semilla de hojas enteras · contrato v1

El adaptador común `pkg/backend/native/leaf.go` se ejecuta en `emitIRFunction` después de verificar el programa, registrar el nombre de la función y antes de crear un frame. Comparte la selección para JIT y AOT. La traza indica `Joss leaf v1` con función, operación, entradas y longitud.

## Alcance

Se seleccionan funciones i64 de un bloque sin efectos ni atributos. Admiten retorno de constante, suma o resta de constantes, identidad de un parámetro y suma o resta en orden de dos parámetros. La ABI interna de Joss usa RCX y RDX en x86-64 en todos los sistemas, y X0 y X1 en AArch64. Las llamadas externas quedan fuera de este contrato. Los registros elegidos son volátiles en las ABI admitidas. El código no contiene llamadas, datos, referencias a punteros ni acceso a pila. La entrada está al inicio del texto. La capa de publicación mantiene la propiedad de la imagen terminada.

Las demás funciones conservan la ruta previa. Si un plan seleccionado falla al cargar, validar o escribir texto, la compilación se interrumpe. Este subconjunto no demuestra independencia global del backend.

## Regeneración

1. Obtén el compilador de referencia descrito en [NATIVE_INVENTORY.md](NATIVE_INVENTORY.md) y verifica el SHA-256 de [native-reference.json](native-reference.json).
2. En la raíz, ejecuta `go run ./tools/leafseed --compiler <ruta-al-ejecutable>`. La herramienta verifica el hash del ejecutable antes de usarlo, prepara las fuentes de `std/compiler/native/` junto al controlador de generación en un directorio temporal y escribe `seed_generated.go`.
3. Repite la generación y compara el archivo. Ejecuta `go run ./tools/leafseed --check` y `go test ./std/compiler/native ./pkg/backend/native -run Leaf -count=1`. La compilación habitual usa los planes incorporados, sin invocar el compilador de referencia.

## Datos y validación

`NativeLeafSelector` selecciona movimientos, operación y retorno. `NativeLeafISA` declara las formas por arquitectura y `NativeLeafEncoder` materializa los bytes directamente en Joss para validar ambos destinos. La semilla contiene doce planes, seis por arquitectura. Para cada CPU hay retorno, suma y resta de constantes, identidad y suma y resta de parámetros. Cada fragmento especifica longitud, palabra base, selector del operando, primer bit de origen, número de bits y primer bit de destino. La terminación se codifica con longitud cero.

La integración Go comprueba versiones mediante los hashes del contrato, generador y semilla, verifica que los campos quepan y que cada operando cubra los 64 bits sin solapamiento. Aplica las reubicaciones a los valores concretos al compilar cada función. SHA-256 detecta divergencia entre artefactos y fuentes. La confianza en la versión fijada y la revisión de sus cambios sigue siendo necesaria.

Las pruebas contrastan la salida de Joss con vectores independientes, regeneran los planes usando el compilador actual y ejecutan las hojas de la CPU anfitriona a través de la publicación JIT. Otras pruebas rechazan versiones y formas inválidas, campos solapados, imágenes truncadas y errores de escritura. La ejecución en QEMU es emulación.


## Formas y desplazamientos de la fase 5.1

La misma semilla incorpora las formas declaradas en `std/compiler/native/isa/*.joss`. Cada forma combina una base de hasta ocho bytes con campos de hasta cuatro operandos. Los desplazamientos con signo se verifican antes de reducirlos al ancho del campo. El adaptador `pkg/backend/native/register_writer.go` solicita cada forma por nombre. El materializador común en `std/compiler/native/registers.go` valida registros y campos antes de escribir. Las ramas relativas usan el origen, la escala y el ancho del campo declarado. Un desplazamiento desalineado o fuera del intervalo con signo debe interrumpir la publicación.

Ejecutar `go test ./std/compiler/native ./pkg/backend/native -run 'Leaf|RegisterForms|SignedRelativeFields'` después de regenerar. Consultar `go_selection` por variante en `migration/native-inventory.json` para localizar las llamadas que siguen eligiendo formas en Go. El archivo `migration/native-emission-limits.json` limita la emisión manual directa y las rutinas ASM. Llegar a cero en ese archivo no demuestra por sí solo independencia.

## Bloques de transferencia

`std/compiler/native/blocks.joss` selecciona las operaciones de copia y relleno por ABI. En AMD64 preserva los registros de cadena exigidos por Win64 y usa directamente los argumentos de System V. En ARM64 calcula los saltos de cada bucle a partir de las posiciones de las instrucciones. La inicialización del bloque rechaza operandos fuera de rango y desplazamientos inválidos.

El generador serializa seis bloques de transferencia sin direcciones absolutas. La integración en `raw_memory.go` solo selecciona el bloque, vincula el símbolo y adapta las llamadas al sistema. `TestTransferBlockABI` contrasta los bytes de AMD64 y `TestTransferBlockARM64Branches` verifica el destino de los saltos en ARM64. `TestDifferential_ResourceAndViewLifetime/transfer` recorre 130 longitudes con UTF-8 y NUL en JIT y AOT.

## Exclusión mutua

La semilla incluye otros seis bloques para adquirir y liberar un mutex. `nativeAMD64Mutex` adapta el primer argumento de Win64 y System V. `nativeARM64Mutex` comprueba tanto el estado ocupado como el fallo de la escritura exclusiva antes de reintentar. Ambos calculan saltos locales en Joss sin incorporar direcciones del compilador al listado. `TestMutexBlockABI` conserva los vectores comprobados contra binarios anteriores. La creación del mutex y la reserva de memoria siguen pendientes de migración.

## Selección de formas

`std/compiler/native/choices.joss` declara alternativas ordenadas para bancos de registros, inmediatos y direcciones AMD64 y para comparación y acceso escalado a memoria ARM64. Cada par de límites es inclusivo. La escala divide el último operando antes de comprobar el rango y exige resto cero. Una forma más corta solo puede omitir un operando si la regla lo restringe a cero. Si ninguna alternativa coincide, la compilación falla.

`tools/leafseed/testdata/project.joss` vincula operaciones con las reglas. El adaptador Go verifica el catálogo una vez al cargar la semilla. Las decisiones sobre qué operación solicitar siguen en el backend. El inventario cuenta tanto las solicitudes delegadas como los usos directos de formas y auxiliares. No interpretar el total como instrucciones emitidas ni porcentaje de migración.

Ejecutar `go test ./std/compiler/native -run Choices -bench BenchmarkJossChoices -benchmem`. Las pruebas recorren los pares de registros y límites de desplazamiento AMD64 y los 4096 desplazamientos de palabra ARM64. El benchmark mide la selección y materialización en el host, sin ejecutar la instrucción resultante.

## Planes de pila

Las funciones con frame de AMD64 y AArch64 usan `std/compiler/native/frames.joss`. Cada plan contiene entrada y salida, tamaño mínimo, alineación y alternativas ordenadas por tamaño. La máscara adicional permite cargar una constante con una sola mitad no nula. La entrada y la salida reciben el mismo tamaño solicitado y el adaptador valida la cobertura de los bits antes de publicar los bytes.

`TestFramePlans` compara las dos mitades del frame alrededor de los cambios de codificación. En AMD64 se comprueban los ajustes de 8 y 32 bits. En AArch64 se prueban los límites de los registros emparejados, los inmediatos de 12 bits, los valores de 16 bits y la materialización de dos mitades. `TestFrameRejectsMalformedSteps` cubre truncamiento, registros fuera de rango, bits ausentes y duplicados y mezcla de arquitecturas.

La selección de operaciones vive en Joss. El cálculo de variables, registros preservados y derrames sigue en Go, al igual que la aplicación de los campos de la semilla. La traza resume el tamaño y longitud de cada secuencia de entrada y salida.

## Pila y registros

`frames.joss` define el orden de los argumentos y de los registros preservados, el tamaño de los huecos y las instrucciones emparejadas para guardarlos y recuperarlos. `StackABI.Local` asigna un único desplazamiento verificado por hueco. El adaptador consume las mismas formas para el prólogo y todos los retornos. Los campos públicos del asignador son copias generadas. Modificarlos no altera la ABI de producción.

En ARM64, los desplazamientos de palabra de 0 a 32760 bytes usan una sola instrucción. `nativeStackAddresses` combina los dos segmentos de 16 bits del desplazamiento en X17 para posiciones mayores. X16 conserva el argumento. La suma extendida admite FP y SP. En Windows, `nativeStackWalk` toca las páginas de 4096 bytes en orden antes de reservar marcos grandes. En AMD64 incluye los ocho bytes de la base guardada. En ARM64 cubre también el área temporal de argumentos salientes.

`TestFramePageWalk` y `TestFrameAccessLargeDisplacements` validan las palabras generadas. `TestNativeLargeFrameArguments` compara JIT y AOT con 4130 argumentos y compila para los destinos ARM64. La prueba no sustituye a la ejecución en cada destino.

## Constantes, símbolos y direcciones

`constants.joss` genera planes por registro. En ARM64 una máscara de cuatro bits marca los segmentos de 16 bits distintos de cero. El primero inicializa el registro y los demás conservan los segmentos anteriores. En AMD64 la carga ancha conserva los indicadores de condición, incluso para cero. El adaptador distingue enteros, bits de coma flotante y movimientos que deben preservar indicadores. Los vectores de `TestConstantAMD64` incluyen cero negativo y extremos con signo. `TestConstantARM64` comprueba las 16 máscaras en los 31 registros.

`addresses.joss` define los tres pasos del hueco de dirección ARM64. Se valida el hueco completo antes de sustituirlo. Una dirección absoluta ocupa 48 bits. En Mach-O el desplazamiento firmado entre páginas ocupa 21 bits y el desplazamiento interior ocupa 12. `TestAddressSlots` verifica ambos sentidos del desplazamiento y el registro de destino.

Durante la migración, `nativeImage` mantiene por compilación el texto, las constantes, las etiquetas y las importaciones. El adaptador `imageRelocations` resuelve ambas CPU y rechaza etiquetas fuera de rango, campos desconocidos y desbordamientos. Las reubicaciones del cargador ELF conservan sus metadatos propios. La resolución y la selección de planes todavía requieren el arranque en Go.

## Referencias y comparaciones

`references.joss` genera cada referencia con su operación, variante, mnemónico, campo relativo y bytes originales. Para AMD64 incluye llamadas a importaciones y accesos relativos a RIP. Para ARM64 incluye saltos directos, condicionales y por registro cero. La posición de parcheo señala los últimos cuatro bytes. El adaptador coteja el prefijo y el campo antes de aplicar el desplazamiento. Los registros de la GOT de ELF usan el mismo plan de llamada AMD64. Una importación sin resolver o una referencia incompatible debe cancelar la publicación. Los índices de IR y de reubicaciones en `image_symbols.go` tienen la duración de una compilación y distinguen las llamadas externas de las locales.

`comparisons.joss` produce 28 bloques para siete predicados, dos dominios y dos CPU. El adaptador sigue preparando los operandos. Los resultados se entregan en RAX o X2. En AMD64 el caso de coma flotante usa la paridad para excluir pares no ordenados de igualdad y orden. En ARM64 usa MI y LS para menor y menor o igual. La comparación de tres vías resta el indicador de menor al de mayor. `TestComparisonPlansJIT` cubre NaN, infinitos y cero con signo. `TestDifferential_FloatOrder` comprueba el programa completo contra core y la salida esperada.

La tabla de `arithmetic.joss` agrupa secuencias por CPU, dominio y operación. En AMD64 las reglas de inmediato prueban primero los casos unitarios y después los rangos con signo de 8 y 32 bits. Solo `TryImmediate` permite continuar con operandos en registros y comprueba que exista esa forma. La selección obligatoria de pila, enteros y flotantes devuelve error ante una forma desconocida. La negación lógica consume un booleano verificado. Los tres built-ins internos de bits se reducen a las mismas instrucciones binarias de IR en ambas CPU.

El selector de `operands.joss` cubre las ocho combinaciones de dirección, registro asignado y ranura de pila. Una dirección requiere almacenamiento. Un valor en registro tiene prioridad sobre su copia en la pila. El adaptador de `operand.go` resuelve parámetros, constantes y referencias, y rechaza ubicaciones desconocidas. Al inicializar un alloca se escribe en la ranura reservada. Al leer el temporal se obtiene su dirección. Las pruebas TestTempOperandSelection, TestScalarOperandResolution y TestScalarOperandLiveRegisterAndSpill cubren el contrato.

Para obtener la dirección de un local ARM64, `addresses.joss` proyecta planes ordenados con una, dos o tres instrucciones. El registro de destino sirve también para materializar un desplazamiento grande. El adaptador comprueba cobertura de bits, orden, destino y tamaño antes de escribir en la imagen. TestARM64LocalAddress comprueba los límites y los registros reservados. AMD64 conserva el selector de direccionamiento de memoria de `choices.joss`.
