param(
    [string]$Joss = "joss",
    [string]$Target = "",
    [switch]$KeepDatabase
)

$ErrorActionPreference = "Stop"
$cli = (Get-Command $Joss -CommandType Application).Source
$repo = (Resolve-Path (Join-Path $PSScriptRoot "../..")).Path
$seed = Join-Path $repo "tests/grandb/sqlite-reader-seed.joss"
$reader = Join-Path $repo "tests/grandb/sqlite-reader.joss"
$temp = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).Path.TrimEnd([IO.Path]::DirectorySeparatorChar)
$work = Join-Path $temp ("joss-sqlite-reader-" + ([guid]::NewGuid().ToString("N")))
$image = Join-Path $work "reader.sqlite"
$outDir = Join-Path $work "aot"
New-Item -ItemType Directory -Force -Path $work, $outDir | Out-Null

$savedEnv = @{}
foreach ($name in @("JOSS_SQLITE_IMAGE", "DB", "DB_CONNECTION", "DB_DATABASE", "DB_PATH")) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
}

function Invoke-Joss([string[]]$Arguments, [string]$Expected) {
    $output = (& $cli @Arguments 2>&1 | Out-String)
    if ($LASTEXITCODE -ne 0 -or ($Expected -ne "" -and $output -notmatch [regex]::Escape($Expected))) {
        throw "Joss SQLite reader contract failed: $($Arguments -join ' ')`n$output"
    }
    Write-Host "PASS: $($Arguments -join ' ')"
}

function Invoke-Binary([string]$Path, [string]$Expected) {
    $output = (& $Path 2>&1 | Out-String)
    if ($LASTEXITCODE -ne 0 -or ($Expected -ne "" -and $output -notmatch [regex]::Escape($Expected))) {
        throw "Native SQLite reader failed: $Path`n$output"
    }
    Write-Host "PASS: $Path"
}

function Assert-NoSQLiteDependency([string]$Path) {
    $contents = [Text.Encoding]::GetEncoding(28591).GetString([IO.File]::ReadAllBytes($Path))
    $library = [regex]::Match($contents, '(?i)(?:win)?sqlite3\.dll|libsqlite3\.(?:so|dylib)')
    if ($library.Success) {
        throw "Native reader contains the SQLite library name $($library.Value)"
    }
    $ldd = Get-Command ldd -ErrorAction SilentlyContinue
    if ($null -ne $ldd) {
        $deps = (& ldd $Path 2>$null | Out-String)
        if ($deps -match "(?i)(libsqlite3|winsqlite3)") { throw "Native reader has a SQLite dynamic dependency according to ldd" }
    }
    $otool = Get-Command otool -ErrorAction SilentlyContinue
    if ($null -ne $otool) {
        $deps = (& otool -L $Path 2>$null | Out-String)
        if ($deps -match "(?i)(libsqlite3|winsqlite3)") { throw "Native reader has a SQLite dynamic dependency according to otool" }
    }
    Write-Host "PASS: no SQLite dynamic dependency in $Path"
}

Push-Location -LiteralPath $work
try {
    if (-not (Test-Path -LiteralPath $seed)) { throw "Missing SQLite seed fixture: $seed" }
    if (-not (Test-Path -LiteralPath $reader)) { throw "Missing SQLite reader fixture: $reader" }

    # Seed exclusively through the existing SQLite reference driver.
    $env:DB = "sqlite"
    $env:DB_CONNECTION = "sqlite"
    $env:DB_DATABASE = $image
    $env:DB_PATH = $image
    Invoke-Joss @("run", $seed) "SQLITE_SEED_OK"
    if (-not (Test-Path -LiteralPath $image)) { throw "SQLite seed did not create $image" }

    # The pure reader discovers the image through this variable and receives no
    # DB settings, so a SQLite runtime loader cannot be reached accidentally.
    Remove-Item Env:DB, Env:DB_CONNECTION, Env:DB_DATABASE, Env:DB_PATH -ErrorAction SilentlyContinue
    $env:JOSS_SQLITE_IMAGE = $image
    Invoke-Joss @("run", $reader) "SQLITE_READER_OK"

    $extension = if ($env:OS -eq "Windows_NT") { ".exe" } else { "" }
    $binary = Join-Path $outDir ("sqlite-reader" + $extension)
    $buildArgs = @("build", $reader)
    if (-not [string]::IsNullOrWhiteSpace($Target)) { $buildArgs += "--target=$Target" }
    $buildArgs += @("-o", $binary)
    Invoke-Joss $buildArgs ""
    if (-not (Test-Path -LiteralPath $binary)) { throw "AOT SQLite reader was not created" }
    Assert-NoSQLiteDependency $binary
    Invoke-Binary $binary "SQLITE_READER_OK"
    Write-Host "SQLITE_READER_JIT_AOT_OK"
}
finally {
    foreach ($name in $savedEnv.Keys) {
        if ($null -eq $savedEnv[$name]) { Remove-Item ("Env:" + $name) -ErrorAction SilentlyContinue }
        else { Set-Item ("Env:" + $name) $savedEnv[$name] }
    }
    Pop-Location
    if (-not $KeepDatabase) {
        $target = (Resolve-Path -LiteralPath $work).Path
        $prefix = $temp + [IO.Path]::DirectorySeparatorChar
        if ($target -ne $work -or -not $target.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
            throw "Unexpected SQLite test cleanup path: $target"
        }
        $redirected = Get-ChildItem -LiteralPath $target -Recurse -Force |
            Where-Object { ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 } |
            Select-Object -First 1
        if ($redirected -or ((Get-Item -LiteralPath $target).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw "SQLite test directory contains a filesystem redirection"
        }
        Remove-Item -LiteralPath $target -Recurse -Force
    }
}
