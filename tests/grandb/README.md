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

`contract.joss` verifica que la conexión sea real y prueba CRUD, filtro booleano
y recuento. Con las variables `DB`, `DB_HOST`, `DB_USER`, `DB_PASS` y `DB_NAME`
del laboratorio, ejecútalo con `joss run` y `joss build`. Para SQLite, usa
`DB=sqlite` y apunta `DB_DATABASE` a un archivo de prueba.

`mysql-prepared.joss` prueba las tramas `COM_STMT_*` directamente contra MySQL
con el mismo entorno de prueba. Verifica que el servidor reciba un entero
negativo, un booleano, texto UTF-8, un decimal exacto y `null`. El contrato
principal aún se ejecuta por el camino normal de GranDB.

Al terminar, ejecuta `docker compose -f tests/grandb/compose.yaml --profile sqlserver down`
para detener el proyecto de pruebas.
