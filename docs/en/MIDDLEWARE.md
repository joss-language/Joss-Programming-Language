# Middleware

[Index](README.md) · Before: [controllers](CONTROLADORES.md) · After: [server](SERVIDOR.md)

A middleware checks or transforms a request before calling the controller. For example, you can redirect someone who is not logged in. Register it with a closure and apply it while defining routes. The following snippet requires DashboardController and a /login path.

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

Register each middleware in `routes.joss` or `api.joss` before starting the server. The closure can receive the name or take no arguments. Registering the same name twice replaces the previous closure. Built-in names such as `auth` and `guest` take precedence.

Return `true` or finish without a value to continue. An HTTP response stops the chain before the controller runs. Missing middleware or an invalid result such as `false` causes an explicit request error.

`middleware($name)` adds the name to the registered routes after the call; `end()` removes the last name. `group($name, func() { ... })` executes a closure while that middleware is active. The first argument of `group` is a middleware name, not a URL prefix.

Middlewares are executed for dispatched HTTP requests. The WebSocket upgrade occurs before the normal HTTP middleware; explicitly authenticates those connections.