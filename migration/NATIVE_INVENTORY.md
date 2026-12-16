# Inventario de emisión y acceso privilegiado

Desde la raíz ejecuta `go run ./tools/nativeinventory --check`. La prueba de arquitectura ejecuta esta verificación en CI. Después de revisar un cambio usa `go run ./tools/nativeinventory`, revisa el diff de `migration/native-inventory.json` y vuelve a comprobarlo. No edites el archivo generado.

## Cómo seguir una operación

Busca su clave en `operations`. Cada variante registra archivo y símbolo, plataforma y modo estimados, llamadas, etiquetas, referencias y expresiones dinámicas detectadas. Consulta `family` en `families` para obtener la categoría, fase, destino, contrato y prueba inicial. Las clasificaciones por nombre y plataforma son aproximaciones para revisión. Las pruebas y la matriz de ejecución del plan determinan la paridad.

- `symbol:Server_start` identifica la fachada en std/http/server.joss. La ruta de compatibilidad resuelve el propietario Joss directamente y prescinde de trampolines por ISA. Sigue `HttpServer_start` y `symbol:__joss_http_dispatch` hasta el despacho sintetizado en IR.
- `symbol:Socket_listen` enlaza `__joss_socket_endpoint` de std/net/listener.joss. Revisar los adaptadores de SO y comprobar el enlace a la dirección solicitada. El optimizador debe conservar esta dependencia aunque el único llamador sea el adaptador.
- `symbol:joss_ws_run_loop` conduce al manejo de WebSocket. Verifica la transferencia de la conexión y el orden de callbacks.
- `symbol:__joss_string_byte_at` afecta la lectura por bytes del decodificador JSON. Compara offsets, bytes cero y centinelas.

El recorrido lee AST Go y Joss de producción en `pkg`, `cmd` y `std`, incluidos archivos de otros destinos. Conserva funciones de backend y JIT, emisión directa, construcción de llamadas IR, símbolos sintéticos, entradas TEXT y referencias literales. Los nombres calculados se registran en `dynamic` cuando se detectan. Las llamadas indirectas y aliases requieren inspección. La ausencia de una arista nunca basta para borrar una función.

`privileges` registra importaciones Go de unsafe y paquetes de plugins, bloques unsafe de funciones y métodos Joss, fachadas y llamadas estáticas a Plugin y declaraciones extern. Las entradas extern conservan biblioteca y ABI. El inventario no otorga autorización. Se conserva la compatibilidad de módulos .jp con su cargador, las firmas extern existentes y los controles del analizador sobre unsafe. La ejecución de aplicaciones sigue fuera del intérprete de plugins. Quedan fuera aplicaciones externas, pruebas y binarios de terceros.

## Selección de instrucciones

`go_selection` cuenta sitios de llamada en Go, incluidos los planes invocados mediante el campo `registers` de la imagen. El método `fail` registra errores y solo se incluye como dependencia. El inventario relaciona cada sitio con su método de `registerWriter`, sigue los métodos del constructor pasados como argumentos y registra los destinos de llamadas mediante parámetros `func(string)` de ese escritor. Los saltos condicionales a símbolos externos también forman parte de las referencias. Las etiquetas locales que empiezan por punto quedan fuera.

Estos recuentos dependen del alcance del análisis estático. Un aumento al ampliar el detector puede reflejar rutas preexistentes. Los alias del propio escritor y las llamadas a través de interfaces necesitan revisión manual.

## Enlaces del runtime

La herramienta solicita al IR todas las entradas de colecciones, valores, conversión a texto, división, temporizadores, reloj y sockets. Registra las etiquetas que publica cada función verificada y contrasta el archivo de origen con el AST de la biblioteca estándar. Por ejemplo, la llamada a `joss_box_value` de `native:selectWordInstruction` llega a `std/mem/box.joss:__joss_box_value`. Las variantes con `binding` igual a `runtime` documentan ese enlace. Las marcadas `missing-decimal-error` solo informan del error cuando el IR directo carece de biblioteca decimal.

Esta consulta no ejecuta código nativo. Cada entrada con propietario detectado se considera parcial hasta revisar la evidencia por destino. Los recuentos incluyen adaptadores externos, funciones de Go y símbolos públicos de una misma implementación. No representan porcentajes de migración.

## Control de cambios

- El estado inicial es `pending`. La correspondencia literal con un propietario Joss indica `partial`. Revisa manualmente `migration/native-review.json` para corregir familias o registrar estados `partial`, `migrated`, `verified` y `retired` con evidencia. Conserva las entradas retiradas para impedir que reaparezcan declaraciones o referencias estáticas.
- `migration/native-emission-limits.json` fija los recuentos por función de llamadas a primitivas de emisión y entradas TEXT. El generador falla si sobran o faltan. Al retirar una ruta, reduce el límite correspondiente tras revisar el diff. La guardia no verifica la semántica de los bytes ni detecta sustituciones que conservan los recuentos.
- `migration/native-reference.json` fija revisión, entorno, comando de construcción y SHA-256 del compilador de referencia, del corpus y de la entrada mínima. Para reproducirlo extrae esa revisión con `git archive` en un directorio independiente, compila allí con el comando registrado, copia `tools/nativeinventory/testdata/probe.joss` como `probe.joss` y ejecuta `reference.exe run probe.joss`, `reference.exe build probe.joss` y `build/probe.exe`. Compara por separado stdout, stderr y código de salida de ambas ejecuciones. Solo se observó esta sonda en Windows amd64. Los hashes del corpus identifican archivos de la revisión congelada.
