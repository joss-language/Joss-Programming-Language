# HTTP y WebSocket

Desde esta carpeta, ejecuta `joss run main.joss`. Si usas el compilador de prueba en Windows, abre PowerShell y ejecuta lo siguiente.

```powershell
$env:HOST = "127.0.0.1"
$env:PORT = "8080"
..\..\build\joss-web-alpha.exe run main.joss
```

Abre [la ruta HTTP](http://127.0.0.1:8080/ready) en el navegador. La respuesta esperada es `ready`. En la consola del navegador de esa misma página, abre una conexión y envía un mensaje.

```javascript
const chat = new WebSocket("ws://127.0.0.1:8080/chat/prueba")
chat.onmessage = event => console.log(event.data)
chat.onopen = () => chat.send("hola")
```

El primer mensaje devuelve `prueba:1:hola`. Envía otro con `chat.send("otro")` para recibir `prueba:2:otro`. Cada conexión mantiene su propio contador. Cierra la conexión con `chat.close()` y detén el servidor con Ctrl+C.
