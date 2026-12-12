param(
    [string]$Joss = "joss",
    [string]$Target = "",
    [switch]$KeepServices
)

$ErrorActionPreference = "Stop"
$docker = Get-Command docker -ErrorAction SilentlyContinue
if ($null -eq $docker) { throw "Docker CLI is required for the PostgreSQL contract runner" }
$repo = (Resolve-Path (Join-Path $PSScriptRoot "../..")).Path
$compose = Join-Path $repo "tests/grandb/compose.yaml"
$project = "grandb-postgres-" + ([guid]::NewGuid().ToString("N").Substring(0, 12))
$savedEnv = @{}
foreach ($name in @("GRANDB_TEST_PASSWORD", "DB", "DB_HOST", "DB_NAME", "DB_USER", "DB_PASS", "DB_DATABASE", "PREFIX", "DB_PREFIX", "DB_SSLMODE")) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
}
$password = $savedEnv["GRANDB_TEST_PASSWORD"]
if ([string]::IsNullOrWhiteSpace($password)) { $password = "Joss-Test-" + ([guid]::NewGuid().ToString("N")) + "!" }
$env:GRANDB_TEST_PASSWORD = $password

function Invoke-Compose([string[]]$Arguments) {
    & docker compose -p $project -f $compose @Arguments
    if ($LASTEXITCODE -ne 0) { throw "docker compose failed ($LASTEXITCODE)" }
}
function Read-Compose([string[]]$Arguments) {
    $value = (& docker compose -p $project -f $compose @Arguments 2>$null | Out-String).Trim()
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
    Invoke-Compose @("up", "-d", "--wait", "postgres")
    $port = Read-Compose @("port", "postgres", "5432")
    $port = ($port -split ":")[-1]
    $env:DB = "postgres"
    $env:DB_HOST = "127.0.0.1:$port"
    $env:DB_NAME = "joss_grandb_test"
    $env:DB_USER = "joss_test"
    $env:DB_PASS = $password
    $env:DB_DATABASE = $env:DB_NAME
    $env:DB_PREFIX = ""
    $env:DB_SSLMODE = "disable"
    $binaryPath = Join-Path $env:TEMP ("grandb-postgres-bytea-" + $project + ".bin")
    [IO.File]::WriteAllBytes($binaryPath, [byte[]](0, 92, 127, 128, 255))
    $env:JOSS_GRANDB_BINARY_FILE = $binaryPath

    $sources = @(
        @{ Path = (Join-Path $repo "tests/grandb/contract.joss"); Marker = "GRANDB_NATIVE_OK"; Name = "contract" },
        @{ Path = (Join-Path $repo "tests/grandb/postgres-prepared.joss"); Marker = "POSTGRES_PREPARED_OK"; Name = "postgres-prepared" },
        @{ Path = (Join-Path $repo "tests/grandb/query-builder.joss"); Marker = "GRANDB_QUERY_BUILDER_OK"; Name = "query-builder"; Prefix = "orm_" },
        @{ Path = (Join-Path $repo "tests/grandb/copy-pages.joss"); Marker = "GRANDB_COPY_PAGES_OK"; Name = "copy-pages" }
    )
    foreach ($case in $sources) {
        $env:PREFIX = [string]$case.Prefix
        Invoke-Joss @("run", $case.Path) $case.Marker
    }

    $outDir = Join-Path $env:TEMP ("joss-grandb-postgres-aot-" + $project)
    New-Item -ItemType Directory -Force -Path $outDir | Out-Null
    foreach ($case in $sources) {
        $env:PREFIX = [string]$case.Prefix
        $extension = if ($env:OS -eq "Windows_NT") { ".exe" } else { "" }
        $binary = Join-Path $outDir ($case.Name + $extension)
        $buildArgs = @("build", $case.Path)
        if (-not [string]::IsNullOrWhiteSpace($Target)) { $buildArgs += "--target=$Target" }
        $buildArgs += @("-o", $binary)
        Invoke-Joss $buildArgs ""
        if (-not (Test-Path -LiteralPath $binary)) { throw "AOT binary was not created: $($case.Name)" }
        Invoke-Binary $binary $case.Marker
    }
    Write-Host "POSTGRES_GRANDB_JIT_AOT_OK"
}
finally {
    if (-not $KeepServices -and $null -ne $docker) {
        & docker compose -p $project -f $compose down --volumes --remove-orphans 2>$null | Out-Null
    }
    foreach ($name in $savedEnv.Keys) {
        if ($null -eq $savedEnv[$name]) { Remove-Item ("Env:" + $name) -ErrorAction SilentlyContinue }
        else { Set-Item ("Env:" + $name) $savedEnv[$name] }
    }
}
