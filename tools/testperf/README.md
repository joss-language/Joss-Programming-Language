# Rendimiento de la biblioteca estándar

La suite normal ejecuta dos controles complementarios.

* `go test ./std -run LoopScan -v` recorre el AST de todos los módulos embebidos, incluidos los específicos de cada plataforma. Compara las llamadas que pueden recorrer una cadena dentro de un bucle con `std/testdata/loop_scans.txt`. Una coincidencia puede ser legítima si el texto tiene longitud acotada. Revisa el cambio antes de regenerar el inventario con `go test ./std -run TestStdLoopScans -update-loop-scans`. El inventario registra llamadas directas y no mide su coste.
* `go test ./tests/native -run TestNativeTextScaling -count=1 -v` descubre funciones de texto y JSON por su firma y nombre en la biblioteca. Compara dos lotes de volumen parecido, con 64 entradas de 1 KiB y 4 de 16 KiB. Falla si el lote de entradas grandes supera cuatro veces la CPU del pequeño más 50 ms de tolerancia para el reloj. La compilación se mide aparte del cuerpo de las funciones. No se envían entradas sintéticas a operaciones de archivos, red o bases de datos.

## Historial de la suite completa

En una terminal Bash con `set -o pipefail`, ejecuta `go test -count=1 -json ./... | go run ./tools/testperf timings.json`. Usa un archivo distinto por sistema y arquitectura. Contiene nombres y tiempos de pruebas y subpruebas aprobadas, sin sus salidas. Una suite fallida no reemplaza el historial.

CI guarda hasta cinco tiempos por prueba en la caché de la rama principal. Tras tres ejecuciones previas, avisa si una prueba tarda más del doble de su mediana y al menos medio segundo adicional. Una caché vacía inicia el historial. El tiempo incluye compilación, E/S y planificación. Repite una alerta de forma aislada antes de atribuirla a una función. Las pruebas que ejercitan varias funciones dan un tiempo conjunto.
