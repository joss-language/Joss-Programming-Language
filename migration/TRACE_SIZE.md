# Tamaño del código nativo de Joss-Red

Se midió Windows AMD64 en una copia aislada del proyecto con 239 rutas, cuatro plugins y configuración de prueba. El control usa el compilador de `ceefe9f2`. El candidato comparte las secuencias de traza de tareas y permite saltar al manejador local de una excepción cuando la función conserva los temporales en la pila.

| Medida en bytes | Ejecutable existente | Control aislado | Candidato aislado |
|---|---:|---:|---:|
| Archivo PE | 8 516 096 | 8 510 976 | 7 064 064 |
| Código .text | 4 223 488 | 4 223 488 | 2 777 600 |
| Constantes y recursos .rdata | 4 288 000 | 4 282 880 | 4 281 856 |
| Datos .data | 4 096 | 4 096 | 4 096 |

Las columnas incluyen el relleno de sección. Las cabeceras ocupan otros 512 bytes. El control y el candidato usaron las mismas fuentes de aplicación y los mismos recursos. El ejecutable existente sirve de referencia de tamaño. Los archivos difieren por configuración, revisión y datos de compilación. Sin un artefacto histórico y su fuente exacta no se puede atribuir todo el crecimiento desde los 4 MB recordados.

## Distribución de .text en el control

Se instrumentó temporalmente el emisor de AMD64 para registrar el desplazamiento al entrar y salir de cada función, además de registrar por separado el tamaño emitido por las operaciones de traza. El perfil corresponde al control aislado.

| Origen | Bytes |
|---|---:|
| Biblioteca estándar | 2 031 766 |
| Aplicación en app | 1 084 827 |
| Vistas compiladas | 658 540 |
| Otras funciones sin archivo de origen | 374 099 |
| Plugins | 61 788 |
| main.joss | 533 |
| Soporte externo a las 1 685 funciones | 11 847 |
| Relleno final | 88 |

La biblioteca incluye 560 369 bytes de base de datos, 520 156 de autenticación y 297 814 de HTTP. El despachador HTTP generado ocupa 155 272 bytes. El acceso a recursos incrustados ocupa 28 924 bytes de código. Los contenidos de esos recursos se contabilizan aparte en .rdata.

Las 13 980 inserciones de marcos de traza ocupan 1 034 520 bytes. Las 12 884 retiradas ocupan 644 200 bytes. Estas cifras ya están incluidas en las filas anteriores. Como los lanzamientos de excepciones también registran un marco, hay más inserciones que retiradas.

## Comprobaciones

- Comparar con `joss build main.joss --target windows-amd64` sobre la misma copia. Usar el tamaño bruto de las secciones PE. La reducción medida es de 1 445 888 bytes de código y 1 446 912 bytes del archivo.
- Ejecutar `go test ./pkg/backend/native -run TestSharedTraceSize -count=1` para verificar que 128 sitios de llamada usan las rutinas compartidas en AMD64 y ARM64. Las aplicaciones sin tareas conservan la secuencia directa.
- Ejecutar `go test ./tests/native -run 'StackTrace|ExceptionLoops|LocalCatchAndRethrow|ExceptionFramesStayOnTheirOwningThread'` para contrastar lanzamientos, recursión, valores devueltos y aislamiento entre tareas.
- En Windows se verificaron respuestas HTTP 200 para /blog, /blog/test-cover y /images/cover.png en servidor y AOT, con la imagen de 74 411 bytes idéntica al archivo. Esta prueba funcional no mide el rendimiento HTTP bajo carga.
