# Extracción ZIP nativa

En una copia temporal limpia de este directorio, ejecutar `joss build main.joss -o check` y el binario generado. Debe imprimir `ZIP OK`. La prueba escribe carpetas temporales. Usar una copia nueva para repetirla.

El lector admite ZIP32 de un solo volumen con nombres ASCII y entradas almacenadas o DEFLATE. Requiere un destino nuevo con padre existente. Rechaza archivos cifrados, rutas inseguras, enlaces y CRC incorrecto. El máximo es 4096 entradas, 128 MiB por archivo y 512 MiB acumulados. Si falla, el llamador debe descartar el destino parcial. Para limitar una importación a nombres concretos usar `JossZipArchive::extractSelected` con una lista no vacía.
