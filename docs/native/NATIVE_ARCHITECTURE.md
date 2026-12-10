# Arquitectura de Joss AOT

El compilador de arranque carga y analiza el proyecto, construye el IR y emite un ejecutable PE, ELF o Mach-O para el destino seleccionado.

## Semántica y servicios

`joss run` y `joss build` comparten el pipeline semántico. Las implementaciones que ejecutan HTTP, GranDB y Storage en AOT viven en `std/http`, `std/database` y `std/storage`. El backend materializa el código y las primitivas de plataforma que consumen.

## Servicios y assets del ejecutable

El backend emite los servicios alcanzables desde el programa. HTTP consulta el resolutor de assets sintetizado por el lowering. Los contratos de arquitectura comprueban la ausencia de un intérprete Go y de los marcadores del empaquetador anterior en el binario resultante.
