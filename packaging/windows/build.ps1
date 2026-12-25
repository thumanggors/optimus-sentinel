<#
Builds dist\OptimusSentinel-Setup-<version>.exe. Works in Windows PowerShell 5.1.

  powershell -ExecutionPolicy Bypass -File packaging\windows\build.ps1 -Version 0.1.2

It stops at the first failure, and changes no file that git tracks. The installer is
only compiled here, never started.
#>
param(
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$Iscc # path of ISCC.exe, if it is not in one of the usual folders
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2

# The numbers also go into version resources, which have 16 bits for each.
if ($Version -notmatch '^(0|[1-9]\d{0,4})\.(0|[1-9]\d{0,4})\.(0|[1-9]\d{0,4})$' -or
    @($Version.Split('.') | Where-Object { [int]$_ -gt 65535 }).Count) {
    throw "Versi harus berbentuk x.y.z, misalnya 0.1.2, dengan angka sampai 65535."
}

$root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$dist = Join-Path $root 'dist'
$build = Join-Path $dist 'installer' # only files of this script
$winres = Join-Path $build 'winres'
$setup = Join-Path $dist "OptimusSentinel-Setup-$Version.exe"
$goWinres = 'github.com/tc-hib/go-winres@v0.3.3'

function Find-Iscc {
    if ($Iscc) {
        if (Test-Path -LiteralPath $Iscc -PathType Leaf) { return (Resolve-Path -LiteralPath $Iscc).Path }
        throw "ISCC.exe tidak ada di $Iscc."
    }
    $folders = @("$env:LOCALAPPDATA\Programs", $env:ProgramFiles, ${env:ProgramFiles(x86)})
    foreach ($folder in $folders) {
        $path = "$folder\Inno Setup 7\ISCC.exe"
        if ($folder -and (Test-Path -LiteralPath $path -PathType Leaf)) { return $path }
    }
    throw 'Inno Setup 7 tidak ditemukan. Pasang dari https://jrsoftware.org, atau sebutkan lokasinya dengan -Iscc <path ISCC.exe>.'
}

function Invoke-Step([string]$Title, [scriptblock]$Command) {
    Write-Host "== $Title"
    $global:LASTEXITCODE = 0
    & $Command
    if ($LASTEXITCODE -ne 0) { throw "$Title gagal dengan kode $LASTEXITCODE." }
}

$compiler = Find-Iscc
$variables = 'CGO_ENABLED', 'GOOS', 'GOARCH', 'GOFLAGS'
$before = @{}
foreach ($name in $variables) { $before[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
Push-Location -LiteralPath $root
try {
    # An installer from an earlier run must not pass for the result of this one.
    if (Test-Path -LiteralPath $setup) { Remove-Item -LiteralPath $setup }
    if (Test-Path -LiteralPath $build) { Remove-Item -LiteralPath $build -Recurse }
    New-Item -ItemType Directory -Force -Path $winres | Out-Null

    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:GOFLAGS = ''

    # The dashboard comes first: the Go programs contain it.
    Invoke-Step 'npm ci' { npm.cmd --prefix web ci }
    Invoke-Step 'Pemeriksaan tipe web' { npm.cmd --prefix web run typecheck }
    Invoke-Step 'Tes web' { npm.cmd --prefix web test }
    Invoke-Step 'Build web' { npm.cmd --prefix web run build }
    Invoke-Step 'go vet' { go vet ./... }
    Invoke-Step 'go test' { go test ./... }

    $flags = "-X optimus-sentinel/internal/version.Version=$Version"
    $service = Join-Path $build 'sentineld.exe'
    $app = Join-Path $build 'sentinel.exe'
    Invoke-Step 'Build sentineld.exe' { go build -trimpath -ldflags $flags -o $service ./cmd/sentineld }
    Invoke-Step 'Build sentinel.exe' { go build -trimpath -ldflags "$flags -H windowsgui" -o $app ./cmd/sentinel }

    # The resources in the .syso file, which is under version control, have a fixed version.
    Copy-Item -Path 'cmd\sentinel\winres\*.png' -Destination $winres
    $json = [IO.File]::ReadAllText((Join-Path $root 'cmd\sentinel\winres\winres.json'))
    $json = $json -replace '("(?:version|file_version|product_version)"\s*:\s*)"[^"]*"', "`$1`"$Version.0`""
    $json = $json -replace '("(?:FileVersion|ProductVersion)"\s*:\s*)"[^"]*"', "`$1`"$Version`""
    [IO.File]::WriteAllText((Join-Path $winres 'winres.json'), $json)
    Invoke-Step 'Informasi versi sentinel.exe' { go run $goWinres patch --in (Join-Path $winres 'winres.json') --no-backup $app }

    # The service has a console and no window, so it only gets the version.
    $resource = ($json | ConvertFrom-Json).RT_VERSION
    $text = $resource.'#1'.'0000'.info.'0421'
    $text.FileDescription = 'Optimus Sentinel Service'
    $text.InternalName = 'sentineld'
    $text.OriginalFilename = 'sentineld.exe'
    $text.Comments = 'Service pemantau kondisi drive'
    [IO.File]::WriteAllText((Join-Path $winres 'sentineld.json'), (@{ RT_VERSION = $resource } | ConvertTo-Json -Depth 10))
    Invoke-Step 'Informasi versi sentineld.exe' { go run $goWinres patch --in (Join-Path $winres 'sentineld.json') --no-backup $service }

    Invoke-Step 'Teks lisensi' { go run ./internal/licenses --out (Join-Path $build 'LISENSI-PIHAK-KETIGA.txt') }

    foreach ($program in $service, $app) {
        $global:LASTEXITCODE = $null
        $told = (& $program --version | Out-String).Trim()
        if ($LASTEXITCODE -ne 0) { throw "$program --version gagal dengan kode '$LASTEXITCODE'." }
        if ($told -ne $Version) { throw "$program menyebut versi '$told', bukan $Version." }
        $info = (Get-Item -LiteralPath $program).VersionInfo
        if ($info.FileVersion -ne $Version -or $info.FileVersionRaw -ne [version]"$Version.0" -or
            $info.OriginalFilename -ne (Split-Path -Leaf $program)) {
            throw "Informasi versi $program salah: $($info.FileVersion), $($info.FileVersionRaw), $($info.OriginalFilename)."
        }
    }

    Invoke-Step 'Inno Setup' {
        & $compiler "/DAppVersion=$Version" "/DBuildDir=$build" "/O$dist" (Join-Path $PSScriptRoot 'setup.iss')
    }
    if (-not (Test-Path -LiteralPath $setup)) { throw "$setup tidak dibuat." }
    Write-Host ''
    Write-Host "Installer: $setup"
    Write-Host "SHA-256:   $((Get-FileHash -LiteralPath $setup -Algorithm SHA256).Hash)"
}
finally {
    Pop-Location
    foreach ($name in $variables) { [Environment]::SetEnvironmentVariable($name, $before[$name], 'Process') }
}
