# Laboratorio local de GranDB

Docker Compose inicia MySQL y PostgreSQL con bases desechables y asigna puertos
disponibles en `127.0.0.1`. Para probar SQLite, usa un archivo temporal por
ejecución y el cliente `sqlite3` de referencia para verificar su integridad.

```powershell
$env:GRANDB_TEST_PASSWORD = 'Joss-Test-' + [guid]::NewGuid().ToString('N') + '!'
docker compose -f tests/grandb/compose.yaml up -d --wait
docker compose -f tests/grandb/compose.yaml port mysql 3306
docker compose -f tests/grandb/compose.yaml port postgres 5432
```

MySQL y PostgreSQL exponen `joss_grandb_test` al usuario `joss_test`. Usa una
contraseña generada para este laboratorio. Cada parada del servicio descarta
los datos del motor.

Para agregar SQL Server Developer, revisa su licencia y define
`GRANDB_ACCEPT_MSSQL_EULA=Y` si aceptas sus términos.

```powershell
docker compose -f tests/grandb/compose.yaml --profile sqlserver up -d --wait
docker compose -f tests/grandb/compose.yaml port sqlserver 1433
```

`contract.joss` verifica que la conexión sea real y prueba CRUD, filtro booleano,
recuento, decimal exacto, `NULL`, UTF-8 y valores con apóstrofes. Con las
variables `DB`, `DB_HOST`, `DB_USER`, `DB_PASS` y `DB_NAME` del laboratorio,
ejecútalo con `joss run` y `joss build`. Para SQLite, usa `DB=sqlite` y apunta
`DB_DATABASE` a un archivo de prueba.

Para ejecutar el contrato completo contra MySQL real, en JIT y AOT, con un
proyecto Compose aislado y contraseña efímera (no se imprime), usa:

```powershell
pwsh -File tests/grandb/run-mysql-contract.ps1 -Joss .\joss.exe
```

El runner ejecuta ambos contratos en JIT y AOT usando el destino local que
resuelva `joss build` por defecto; no fija una arquitectura. Puedes pasar
`-Target linux-amd64` (o el destino soportado que corresponda) explícitamente.
El proyecto Compose se elimina al finalizar y sólo deja la salida
`MYSQL_GRANDB_JIT_AOT_OK`. Usa `-KeepServices` únicamente para inspección local
del contenedor efímero. Las variables del proceso se restauran al terminar.

`mysql-prepared.joss` prueba las tramas `COM_STMT_*` directamente contra MySQL
con el mismo entorno de prueba. Verifica que el servidor reciba un entero
negativo, un booleano, texto UTF-8, un decimal exacto y `null`. El contrato
principal aún se ejecuta por el camino normal de GranDB.

Para ejecutar los contratos con PostgreSQL 17 y SCRAM-SHA-256, usa el runner
local. El contenedor escucha en loopback y el laboratorio fija DB_SSLMODE=disable.
El flujo normal de GranDB convierte los marcadores ? de las consultas preparadas
a marcadores PostgreSQL. Dentro de una consulta preparada, usa ?? para el
operador literal ?. También puedes usar marcadores $1, $2, etc., en una
consulta preparada que no combine estilos.

~~~powershell
pwsh -File tests/grandb/run-postgres-contract.ps1 -Joss .\joss.exe
~~~

El resultado POSTGRES_GRANDB_JIT_AOT_OK exige que ambos contratos pasen en JIT
y AOT, incluidas la reversión de una transacción y la recuperación después de
un error SQL.
Para verificar GranDB con SQL Server Developer 2022, ejecuta el runner después
de aceptar sus términos y establecer GRANDB_ACCEPT_MSSQL_EULA=Y. El laboratorio
crea una base temporal y usa DB_ENCRYPT=disable en loopback.

~~~powershell
pwsh -File tests/grandb/run-sqlserver-contract.ps1 -Joss .\joss.exe
~~~

SQLSERVER_GRANDB_JIT_AOT_OK confirma el uso de RPC con bindings, los valores
decimales y Unicode, las transacciones y la recuperación tras un error SQL.
Para probar el lector SQLite de imágenes inmutables en JIT y AOT, usa:

~~~powershell
pwsh -File tests/grandb/run-sqlite-reader.ps1 -Joss .\joss.exe
~~~

El runner genera la imagen con SQLite de referencia. El lector verifica
sqlite_schema, el árbol B de una tabla con rowid, valores UTF-8 y binarios,
páginas de desbordamiento y el rechazo de una página incompleta. También
inspecciona el ejecutable AOT para comprobar que carece de imports de SQLite.
La prueba TestDifferential_SQLiteImageWriter compara las imágenes generadas
en JIT y AOT, inspecciona el binario AOT y valida los archivos con
PRAGMA integrity_check y consultas de SQLite.
Al terminar, ejecuta `docker compose -f tests/grandb/compose.yaml --profile sqlserver down`
para detener el proyecto de pruebas.
