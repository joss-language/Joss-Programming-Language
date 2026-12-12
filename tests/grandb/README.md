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

Los runners también ejecutan el contrato de consultas con prefijo y el de copia
por lotes. El primero cubre los métodos públicos del constructor de consultas
junto con el contrato principal. El segundo comprueba decimales exactos,
binarios con bytes NUL y el tratamiento distinto de BLOB vacío y NULL.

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
negativo, un booleano, texto UTF-8, un decimal exacto, valores binarios y `null`. El contrato
principal se ejecuta por el camino normal de GranDB. El runner verifica
autenticación completa con cache fría y módulo RSA público configurado,
rechazo cuando el módulo falta o es inválido, y autenticación rápida sin módulo
al reutilizar el caché de MySQL.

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
y AOT, incluidas la reversión de una transacción, la recuperación después de
un error SQL, los tipos numéricos y BYTEA en formatos hex y escape. También comprueba el tratamiento de barras inversas y de literales que continúan en la línea siguiente según `standard_conforming_strings`.
Para verificar GranDB con SQL Server Developer 2022, ejecuta el runner después
de aceptar sus términos y establecer GRANDB_ACCEPT_MSSQL_EULA=Y. El laboratorio
crea una base temporal y usa DB_ENCRYPT=disable en loopback.

~~~powershell
pwsh -File tests/grandb/run-sqlserver-contract.ps1 -Joss .\joss.exe
~~~

SQLSERVER_GRANDB_JIT_AOT_OK confirma RPC con bindings, valores decimales,
Unicode, binarios, fechas y transacciones. También ejecuta dos veces
joss migrate en un proyecto temporal con el alias mssqlserver y comprueba
que la tabla y el registro de la migración existan.
Las pruebas TLS directas usan los archivos `mysql-tls-driver.joss`,
`postgres-tls-driver.joss` y `sqlserver-tls-driver.joss`. Configura
`DB_HOST`, `DB_USER`, `DB_PASS`, `DB_NAME` y `DB_SSLROOTCERT` con el
servidor y la CA del laboratorio. Usa `DB_SSLMODE=verify-full` para MySQL y
PostgreSQL y `DB_ENCRYPT=verify-full` para SQL Server. Ejecuta cada archivo
con `joss run` y `joss build`. En Linux, asigna a `TMPDIR` un directorio
vacío para `joss run` y comprueba que no se cree `joss-jit-cache`.
Repite con un nombre ajeno al certificado y con otra CA del laboratorio.
Los dos deben producir un error de validación del certificado.

Para probar el lector SQLite de imágenes inmutables en JIT y AOT, usa:

~~~powershell
pwsh -File tests/grandb/run-sqlite-reader.ps1 -Joss .\joss.exe
~~~

El runner genera la imagen con SQLite de referencia. El lector verifica
sqlite_schema, los nombres y tipos declarados de columnas, el alias rowid,
el árbol B de la tabla, valores UTF-8 y binarios,
páginas de desbordamiento y el rechazo de una página incompleta. También
inspecciona el ejecutable AOT para comprobar que carece de imports de SQLite.
La prueba TestDifferential_SQLiteImageWriter compara las imágenes generadas
en JIT y AOT, inspecciona el binario AOT y valida los archivos con
PRAGMA integrity_check y consultas de SQLite.

El test `TestDifferential_SQLiteWALReplay` usa un WAL de SQLite real y verifica que JIT y AOT devuelvan los datos confirmados aunque el WAL contenga páginas de una transacción abierta.

El test `TestDifferential_SQLiteRollbackJournalReplay` captura una base y su journal mientras SQLite tiene páginas sin confirmar en disco. JIT y AOT deben reconstruir los bytes anteriores a la transacción y rechazar un registro con checksum inválido.

Al terminar, ejecuta `docker compose -f tests/grandb/compose.yaml --profile sqlserver down`
para detener el proyecto de pruebas.
