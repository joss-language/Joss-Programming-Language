# ABI de Joss Native

La interfaz binaria define cómo el código máquina generado por `joss build` pasa argumentos y resultados entre funciones Joss, primitivas del runtime e imports del sistema.

Las llamadas a servicios como HTTP y GranDB se resuelven a funciones de la biblioteca estándar. Las operaciones de plataforma usan primitivas del backend y llamadas `extern` con la convención del destino. Las pruebas de AOT y de FFI ejercitan ambas rutas.

La memoria cruda interna de `JossOS` usa las primitivas de memoria de ambos backends. Joss conserva el tamaño de cada bloque para liberar o redimensionar la reserva. Si falla una ampliación, el bloque anterior sigue siendo válido. Las operaciones de copia y puesta a cero se emiten como código máquina.

El puente Go/CGO del antiguo empaquetador se retiró junto con sus micromódulos. El puente de callbacks de `pkg/jit` en Windows AMD64 pertenece al proceso que ejecuta el JIT.
