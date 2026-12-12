param(
    [string]$Joss = "joss",
    [string]$Target = "",
    [switch]$KeepServices
)

$ErrorActionPreference = "Stop"
$Joss = (Get-Command $Joss -CommandType Application -ErrorAction Stop).Path
$docker = Get-Command docker -ErrorAction SilentlyContinue
if ($null -eq $docker) { throw "Docker CLI is required for the SQL Server contract runner" }
$repo = (Resolve-Path (Join-Path $PSScriptRoot "../..")).Path
$compose = Join-Path $repo "tests/grandb/compose.yaml"
$fixture = Join-Path $repo "tests/grandb/sqlserver-prepared.joss"
$project = "grandb-sqlserver-" + ([guid]::NewGuid().ToString("N").Substring(0, 12))
$savedEnv = @{}
foreach ($name in @("GRANDB_ACCEPT_MSSQL_EULA", "JOSS_GRANDB_BINARY_FILE", "GRANDB_TEST_PASSWORD", "DB", "DB_HOST", "DB_NAME", "DB_USER", "DB_PASS", "DB_DATABASE", "PREFIX", "DB_PREFIX", "DB_ENCRYPT")) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
}
if ($savedEnv["GRANDB_ACCEPT_MSSQL_EULA"] -ne "Y") {
    throw "Set GRANDB_ACCEPT_MSSQL_EULA=Y after accepting SQL Server Developer terms"
}
$password = $savedEnv["GRANDB_TEST_PASSWORD"]
if ([string]::IsNullOrWhiteSpace($password)) { $password = "Joss-Test-" + ([guid]::NewGuid().ToString("N")) + "!" }
$env:GRANDB_TEST_PASSWORD = $password
$env:GRANDB_ACCEPT_MSSQL_EULA = "Y"

function Invoke-Compose([string[]]$Arguments) {
    & docker compose -p $project -f $compose --profile sqlserver @Arguments
    if ($LASTEXITCODE -ne 0) { throw "docker compose failed ($LASTEXITCODE)" }
}
function Read-Compose([string[]]$Arguments) {
    $value = (& docker compose -p $project -f $compose --profile sqlserver @Arguments 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($value)) { throw "docker compose query failed" }
    return $value
}
function Invoke-Joss([string[]]$Arguments, [string]$Expected) {
    $output = (& $Joss @Arguments 2>&1 | Out-String)
    if ($LASTEXITCODE -ne 0 -or ($Expected -ne "" -and $output -notmatch [regex]::Escape($Expected))) {
        throw "Joss contract failed: $($Arguments -join ' ')`n$output"
    }
    Write-Host "PASS: $($Arguments -join ' ')"
}
function Invoke-Binary([string]$Path, [string]$Expected) {
    $output = (& $Path 2>&1 | Out-String)
    if ($LASTEXITCODE -ne 0 -or ($Expected -ne "" -and $output -notmatch [regex]::Escape($Expected))) {
        throw "Native contract failed: $Path`n$output"
    }
    Write-Host "PASS: $Path"
}

try {
    if (-not (Test-Path -LiteralPath $fixture)) { throw "Missing SQL Server fixture: $fixture" }
    Invoke-Compose @("up", "-d", "--wait", "sqlserver")
    $port = Read-Compose @("port", "sqlserver", "1433")
    $port = ($port -split ":")[-1]

    # Create only the disposable database through the image's sqlcmd. The
    # password is passed through the container environment and never printed.
    $createDb = "IF DB_ID(N'joss_grandb_test') IS NULL CREATE DATABASE [joss_grandb_test];"
    & docker compose -p $project -f $compose --profile sqlserver exec -T sqlserver sh -c 'SQLCMDPASSWORD="$MSSQL_SA_PASSWORD" /opt/mssql-tools18/bin/sqlcmd -S localhost -U sa -C -b -Q "$1"' sh $createDb 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "SQL Server disposable database creation failed" }

    $env:DB = "sqlsrv"
    $env:DB_HOST = "127.0.0.1:$port"
    $env:DB_NAME = "joss_grandb_test"
    $env:DB_DATABASE = $env:DB_NAME
    $env:DB_PREFIX = ""
    $env:DB_USER = "sa"
    $env:DB_PASS = $password
    $env:DB_ENCRYPT = "disable"

    $outDir = Join-Path $env:TEMP ("joss-grandb-sqlserver-aot-" + $project)
    New-Item -ItemType Directory -Force -Path $outDir | Out-Null
    $env:JOSS_GRANDB_BINARY_FILE = Join-Path $outDir 'payload.bin'
    [IO.File]::WriteAllBytes($env:JOSS_GRANDB_BINARY_FILE, [byte[]]@(0, 1, 255, 0))
    $sources = @(
        @{ Path = $fixture; Marker = "SQLSERVER_GRANDB_OK"; Name = "sqlserver-prepared" },
        @{ Path = (Join-Path $repo "tests/grandb/contract.joss"); Marker = "GRANDB_NATIVE_OK"; Name = "contract" },
        @{ Path = (Join-Path $repo "tests/grandb/query-builder.joss"); Marker = "GRANDB_QUERY_BUILDER_OK"; Name = "query-builder"; Prefix = "orm_" },
        @{ Path = (Join-Path $repo "tests/grandb/copy-pages.joss"); Marker = "GRANDB_COPY_PAGES_OK"; Name = "copy-pages" }
    )
    $extension = if ($env:OS -eq "Windows_NT") { ".exe" } else { "" }
    foreach ($case in $sources) {
        $env:PREFIX = [string]$case.Prefix
        Invoke-Joss @("run", $case.Path) $case.Marker
        $binary = Join-Path $outDir ($case.Name + $extension)
        $buildArgs = @("build", $case.Path)
        if (-not [string]::IsNullOrWhiteSpace($Target)) { $buildArgs += "--target=$Target" }
        $buildArgs += @("-o", $binary)
        Invoke-Joss $buildArgs ""
        if (-not (Test-Path -LiteralPath $binary)) { throw "AOT binary was not created: $($case.Name)" }
        Invoke-Binary $binary $case.Marker
    }
    # Exercise the CLI with a newly configured project and SQL Server alias.
    $projectDir = Join-Path $outDir 'migration-project'
    $migrationDir = Join-Path $projectDir 'app/database/migrations'
    New-Item -ItemType Directory -Force -Path $migrationDir | Out-Null
    [IO.File]::WriteAllText((Join-Path $projectDir 'env.joss'), 'DB="mssqlserver"' + [char]10 + 'PREFIX="migration_contract_"' + [char]10)
    $migration = '20261211000000_create_probe.joss'
    [IO.File]::WriteAllText((Join-Path $migrationDir $migration), 'public class CreateProbe extends Migration {
    public func up(): void {
        Schema::create("probe", func(Blueprint $table): void {
            $table->id()
        })
    }
}
')
    $verify = Join-Path $projectDir 'verify.joss'
    [IO.File]::WriteAllText($verify, 'guard (Schema::hasTable("probe")) : {
    throw "SQL Server CLI did not create the migrated table"
}
array $rows = __joss_db_query("SELECT COUNT(*) AS total FROM migration_contract_migration WHERE migration = ?", ["20261211000000_create_probe.joss"])
guard (count($rows) == 1 && intval($rows [0] ["total"]) == 1) : {
    throw "SQL Server CLI did not record exactly one migration after two runs"
}
print("SQLSERVER_GRANDB_MIGRATE_OK")
')
    $previousDriver = $env:DB
    Push-Location $projectDir
    try {
        $env:DB = "mssqlserver"
        Invoke-Joss @("migrate") ""
        Invoke-Joss @("migrate") ""
        Invoke-Joss @("run", $verify) "SQLSERVER_GRANDB_MIGRATE_OK"
    } finally {
        $env:DB = $previousDriver
        Pop-Location
    }

    Write-Host "SQLSERVER_GRANDB_JIT_AOT_OK"
}
finally {
    # Teardown precedes environment restoration so no cleanup command observes
    # caller credentials or points at a non-disposable database.
    if (-not $KeepServices -and $null -ne $docker) {
        & docker compose -p $project -f $compose --profile sqlserver down --volumes --remove-orphans 2>$null | Out-Null
    }
    foreach ($name in $savedEnv.Keys) {
        if ($null -eq $savedEnv[$name]) { Remove-Item ("Env:" + $name) -ErrorAction SilentlyContinue }
        else { Set-Item ("Env:" + $name) $savedEnv[$name] }
    }
}
