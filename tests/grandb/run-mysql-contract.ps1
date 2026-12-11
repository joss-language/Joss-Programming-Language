param(
    [string]$Joss = "joss",
    [string]$Target = "",
    [switch]$KeepServices
)

$ErrorActionPreference = "Stop"
$docker = Get-Command docker -ErrorAction SilentlyContinue
if ($null -eq $docker) { throw "Docker CLI is required for the MySQL contract runner" }
$repo = (Resolve-Path (Join-Path $PSScriptRoot "../..")).Path
$compose = Join-Path $repo "tests/grandb/compose.yaml"
$project = "grandb-contract-" + ([guid]::NewGuid().ToString("N").Substring(0, 12))
$savedEnv = @{}
foreach ($name in @("GRANDB_TEST_PASSWORD", "DB", "DB_HOST", "DB_NAME", "DB_USER", "DB_PASS", "DB_DATABASE")) {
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
    Invoke-Compose @("up", "-d", "--wait", "mysql")
    $port = Read-Compose @("port", "mysql", "3306")
    $port = ($port -split ":")[-1]

    $env:DB = "mysql"
    $env:DB_HOST = "127.0.0.1:$port"
    $env:DB_NAME = "joss_grandb_test"
    $env:DB_USER = "joss_test"
    $env:DB_PASS = $password
    $env:DB_DATABASE = $env:DB_NAME

    $outDir = Join-Path $env:TEMP ("joss-grandb-aot-" + $project)
    New-Item -ItemType Directory -Force -Path $outDir | Out-Null
    $extension = if ($env:OS -eq "Windows_NT") { ".exe" } else { "" }
    $coldSource = Join-Path $repo "tests/grandb/mysql-cold-auth.joss"
    $coldBinary = Join-Path $outDir ("mysql-cold-auth" + $extension)
    $coldBuild = @("build", $coldSource)
    if (-not [string]::IsNullOrWhiteSpace($Target)) { $coldBuild += "--target=$Target" }
    Invoke-Joss @("run", $coldSource) "MYSQL_COLD_AUTH_REJECTED"
    Invoke-Joss ($coldBuild + @("-o", $coldBinary)) ""
    Invoke-Binary $coldBinary "MYSQL_COLD_AUTH_REJECTED"

    # Prime caching_sha2_password through the official client. This is a local
    # disposable handshake only; the password is never written to the output.
    & docker compose -p $project -f $compose exec -T -e "MYSQL_PWD=$password" mysql mysql -h mysql -u joss_test -D joss_grandb_test --get-server-public-key -Nse "SELECT 1" 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "MySQL disposable authentication warm-up failed" }

    $sources = @(
        @{ Path = (Join-Path $repo "tests/grandb/contract.joss"); Marker = "GRANDB_NATIVE_OK"; Name = "contract" },
        @{ Path = (Join-Path $repo "tests/grandb/mysql-prepared.joss"); Marker = "MYSQL_PREPARED_WIRE_OK"; Name = "mysql-prepared" }
    )
    foreach ($case in $sources) {
        Invoke-Joss @("run", $case.Path) $case.Marker
    }

    foreach ($case in $sources) {
        $binary = Join-Path $outDir ($case.Name + $extension)
        $buildArgs = @("build", $case.Path)
        if (-not [string]::IsNullOrWhiteSpace($Target)) { $buildArgs += "--target=$Target" }
        $buildArgs += @("-o", $binary)
        Invoke-Joss $buildArgs ""
        if (-not (Test-Path -LiteralPath $binary)) { throw "AOT binary was not created: $($case.Name)" }
        Invoke-Binary $binary $case.Marker
    }
    Write-Host "MYSQL_GRANDB_JIT_AOT_OK"
}
finally {
    if (-not $KeepServices -and $null -ne $docker) {
        & docker compose -p $project -f $compose down --volumes --remove-orphans 2>$null | Out-Null
    }
    foreach ($name in $savedEnv.Keys) {
        if ($null -eq $savedEnv[$name]) {
            Remove-Item ("Env:" + $name) -ErrorAction SilentlyContinue
        } else {
            Set-Item ("Env:" + $name) $savedEnv[$name]
        }
    }
}
