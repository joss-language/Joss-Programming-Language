# Middleware

[Índice](README.md) · Antes: [controladores](CONTROLADORES.md) · Después: [servidor](SERVIDOR.md)

Un middleware comprueba o transforma una petición antes de llamar al controlador. Por ejemplo, puede redirigir a quien no haya iniciado sesión. Regístralo con una closure y aplícalo mientras se definen rutas. El siguiente fragmento requiere DashboardController y una ruta /login.

<!-- joss-check: DashboardController y /login -->
```joss
Router::registerMiddleware("dashboardAccess", func(string $name) {
    (!Auth::check()) ? {
        return Response::redirect("/login")
    } : {}
})

Router::middleware("dashboardAccess")
Router::get("/dashboard", "DashboardController@index")
Router::end()
```

En `routes.joss` o `api.joss`, registra cada middleware antes de iniciar el servidor. La closure puede recibir el nombre o no tomar argumentos. Si registras el mismo nombre dos veces, se usa la última closure. Los nombres integrados, como `auth` y `guest`, tienen prioridad.

Devuelve `true` o termina sin valor para continuar. Una respuesta HTTP detiene la cadena antes del controlador. Si falta un middleware o devuelve un resultado inválido, como `false`, la petición falla con un error explícito.

`middleware($name)` agrega el nombre a las rutas registradas después de la llamada; `end()` retira el último nombre. `group($name, func() { ... })` ejecuta una closure mientras ese middleware está activo. El primer argumento de `group` es un nombre de middleware, no un prefijo URL.

Los middlewares se ejecutan para peticiones HTTP despachadas. El upgrade WebSocket ocurre antes del middleware HTTP normal; autentica explícitamente esas conexiones.
