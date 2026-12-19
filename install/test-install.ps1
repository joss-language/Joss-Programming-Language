$ErrorActionPreference = 'Stop'
$env:JOSS_INSTALLER_SKIP_MENU = '1'
. (Join-Path $PSScriptRoot 'remote-install.ps1')
function Test-Administrator { return $true }
function Get-Process { return $null }
function Add-ToPath { return $true }
$root = New-Item -ItemType Directory -Path (Join-Path $PSScriptRoot ('.test-' + [guid]::NewGuid().ToString('N')))
if ($root.Parent.FullName -ne $PSScriptRoot -or $root.Name -notmatch '^\.test-[a-f0-9]{32}$') { throw 'Invalid test directory' }
try {
    $InstallDir = Join-Path $root.FullName 'installed'
    $TempDir = Join-Path $root.FullName 'runtime'
    $LegacySdkInstallDir = Join-Path $InstallDir 'sdk'
    $LogFile = Join-Path $root.FullName 'install.log'
    New-Item -ItemType Directory -Path $TempDir | Out-Null
    Set-Content (Join-Path $TempDir 'joss.exe') 'native'
    if (!(Install-JosSecurity)) { throw 'Native installation failed' }
    if ((Get-Content (Join-Path $InstallDir 'joss.exe')) -ne 'native') { throw 'Wrong binary' }
    if (Test-Path (Join-Path $InstallDir 'runners')) { throw 'Unexpected runners' }
    New-Item -ItemType Directory -Path (Join-Path $TempDir 'runners') | Out-Null
    Set-Content (Join-Path $TempDir 'runners/old.exe') 'legacy'
    if (!(Install-JosSecurity) -or !(Test-Path (Join-Path $InstallDir 'runners/old.exe'))) { throw 'Legacy installation failed' }
    $TempDir = Join-Path $root.FullName 'missing'
    New-Item -ItemType Directory -Path $TempDir | Out-Null
    if (Install-JosSecurity) { throw 'Accepted missing binary' }
    if ((Get-Content (Join-Path $InstallDir 'joss.exe')) -ne 'native') { throw 'Lost original binary' }
} finally {
    # Remove only known fixtures and empty directories. Never recurse.
    foreach ($file in 'installed/runners/old.exe', 'installed/joss.exe', 'runtime/runners/old.exe', 'runtime/joss.exe', 'install.log') {
        $path = Join-Path $root.FullName $file
        if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path }
    }
    foreach ($dir in 'installed/runners', 'runtime/runners', 'installed', 'runtime', 'missing') {
        $path = Join-Path $root.FullName $dir
        if (Test-Path -LiteralPath $path -PathType Container) { [IO.Directory]::Delete($path, $false) }
    }
    [IO.Directory]::Delete($root.FullName, $false)
}
