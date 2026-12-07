<#
.SYNOPSIS
    Builds and installs the cardinal container runtime on Windows.

.DESCRIPTION
    Channels:
      stable  The tagged release $Version from the main branch (default).
              Requires -SourceCommit: the 40-character commit that the tag
              points to. The build is refused if the checkout does not match.
      dev     The latest commit of the develop branch. It is updated more
              often than stable and may contain unreleased changes. A specific
              develop commit can be pinned with -SourceCommit.

    When -Channel is omitted and the console is interactive, the script asks
    which channel to use. Without an interactive console it uses stable.

.EXAMPLE
    .\install.ps1 -Channel stable -SourceCommit <40-hex commit of v2.4.15>

.EXAMPLE
    .\install.ps1 -Channel dev
#>
param(
    [string]$InstallDir = "$env:USERPROFILE\.cardinal\bin",
    [string]$GoVersion = "1.26.11",
    [ValidateSet("stable", "dev")][string]$Channel,
    [ValidatePattern('^v[0-9]+\.[0-9]+\.[0-9]+$')][string]$Version = "v2.4.15",
    [ValidatePattern('^[A-Za-z0-9][A-Za-z0-9._/-]*$')][string]$Branch = "develop",
    [ValidatePattern('^[0-9a-fA-F]{40}$')][string]$SourceCommit,
    [ValidatePattern('^[0-9a-fA-F]{64}$')][string]$GoMSISHA256,
    [switch]$NoPath
)

# Exit early on any error so partial installs leave a clean state.
$ErrorActionPreference = "Stop"

$RepoUrl = "https://github.com/animesao/cardinal.git"

$Host.UI.RawUI.ForegroundColor = "Green"
Write-Host "[cardinal] cardinal - Simple Container Runtime Installer"
$Host.UI.RawUI.ForegroundColor = "White"
Write-Host ""

$CardinalDir = "$env:USERPROFILE\.cardinal"
$BinPath = "$InstallDir\cardinal.exe"

$Host.UI.RawUI.ForegroundColor = "Green"
Write-Host "[cardinal] Installing to: $BinPath"
$Host.UI.RawUI.ForegroundColor = "White"

function Refresh-Path {
    $env:Path = [Environment]::GetEnvironmentVariable("Path", "Machine") + ";" + [Environment]::GetEnvironmentVariable("Path", "User")
}

function Fail {
    param([string]$Message)
    Write-Host "[cardinal] $Message" -ForegroundColor Red
    exit 1
}

function Resolve-Channel {
    if ($Channel) { return $Channel }

    $interactive = $true
    try { $interactive = -not [Console]::IsInputRedirected } catch { $interactive = $false }
    if (-not $interactive) { return "stable" }

    Write-Host "[cardinal] Choose an update channel:"
    Write-Host "  1) stable - tagged release from the main branch (recommended)"
    Write-Host "  2) dev    - develop branch; updated more often, may be unstable"
    $answer = (Read-Host "[cardinal] Enter 1 or 2 [1]").Trim()
    switch ($answer) {
        ""      { return "stable" }
        "1"     { return "stable" }
        "2"     { return "dev" }
        default { Fail "Unknown choice '$answer'. Enter 1 or 2." }
    }
}

function Install-Go-MSI {
    param([string]$Version)
    if ([string]::IsNullOrWhiteSpace($GoMSISHA256)) {
        throw "GoMSISHA256 is required when downloading the Go MSI"
    }
    $goUrl = "https://go.dev/dl/go$Version.windows-amd64.msi"
    $goInstaller = "$env:TEMP\go-install-$Version.msi"
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
        Write-Host "[cardinal] Downloading Go $Version MSI..."
        Invoke-WebRequest -Uri $goUrl -OutFile $goInstaller -UseBasicParsing
        $ActualHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $goInstaller).Hash.ToLowerInvariant()
        if ($ActualHash -ne $GoMSISHA256.ToLowerInvariant()) {
            throw "Go MSI checksum mismatch: expected $GoMSISHA256, got $ActualHash"
        }
        Write-Host "[cardinal] Installing Go $Version (requires admin)..."
        $proc = Start-Process msiexec -ArgumentList "/i `"$goInstaller`" /quiet /norestart" -Wait -PassThru -NoNewWindow
        if ($proc.ExitCode -ne 0 -and $proc.ExitCode -ne 3010) {
            throw "MSI installer exited with code $($proc.ExitCode)"
        }
        Refresh-Path
        Remove-Item -Force $goInstaller -ErrorAction SilentlyContinue
    } catch {
        Write-Host "[cardinal] Go MSI installation failed: $_" -ForegroundColor Red
        Write-Host "[cardinal] Install Go manually from https://go.dev/dl/" -ForegroundColor Yellow
        exit 1
    }
}

# ---- Channel selection and checks ----
$Channel = Resolve-Channel

if ($Channel -eq "stable") {
    if (-not $SourceCommit) {
        Fail "The stable channel requires -SourceCommit: the 40-character commit that tag $Version points to. To build the develop branch without a pin, use -Channel dev."
    }
    $Ref = $Version
} else {
    $Ref = $Branch
}

$Host.UI.RawUI.ForegroundColor = "Yellow"
if ($Channel -eq "dev") {
    Write-Host "[cardinal] Channel: dev (branch '$Ref'). This build may contain unreleased changes."
} else {
    Write-Host "[cardinal] Channel: stable (tag $Ref from main)."
}
$Host.UI.RawUI.ForegroundColor = "White"

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $Host.UI.RawUI.ForegroundColor = "Yellow"
    Write-Host "[cardinal] Go not found. Installing Go $GoVersion..."
    $Host.UI.RawUI.ForegroundColor = "White"

    if (Get-Command winget -ErrorAction SilentlyContinue) {
        Write-Host "[cardinal] Installing Go via winget..."
        winget install --id GoLang.Go --exact --version $GoVersion --silent --accept-package-agreements --accept-source-agreements 2>&1 | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Host "[cardinal] winget failed (exit $LASTEXITCODE), falling back to MSI..." -ForegroundColor Yellow
            Install-Go-MSI -Version $GoVersion
        } else {
            Refresh-Path
        }
    } else {
        Install-Go-MSI -Version $GoVersion
    }

    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        Write-Host "[cardinal] Go was installed but not found in PATH." -ForegroundColor Yellow
        Write-Host "[cardinal] Restart your terminal or refresh PATH manually." -ForegroundColor Yellow
        exit 1
    }
    Write-Host "[cardinal] Go installed: $(go version)" -ForegroundColor Green
}

# ---- Clone repo ----
$TmpDir = "$env:TEMP\cardinal-build"
if (Test-Path $TmpDir) { Remove-Item -Recurse -Force $TmpDir }
Write-Host "[cardinal] Cloning cardinal repository ($Ref)..."
git clone --depth 1 --branch $Ref $RepoUrl $TmpDir 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) {
    Fail "Git clone failed!"
}

Set-Location $TmpDir
$ActualCommit = (git rev-parse HEAD).Trim()
if ($SourceCommit -and ($ActualCommit -ne $SourceCommit)) {
    Fail "Source commit mismatch: expected $SourceCommit, got $ActualCommit"
}
if ($Channel -eq "dev" -and -not $SourceCommit) {
    Write-Host "[cardinal] Building develop at $ActualCommit (not pinned; pass -SourceCommit to pin)." -ForegroundColor Yellow
}

# Binary version, same rule as scripts/version.sh and install.sh:
#   stable -> the release tag (v2.4.15)
#   dev    -> v<VERSION>-dev+<short commit> for the develop branch
if ($Channel -eq "dev") {
    $BaseVersion = (Get-Content -Raw -LiteralPath "VERSION").Trim()
    $BinVersion = "v$BaseVersion-dev+$($ActualCommit.Substring(0, 7))"
} else {
    $BinVersion = $Ref
}
Write-Host "[cardinal] Building cardinal $BinVersion..."
$env:CGO_ENABLED = "0"
go build -ldflags="-s -w -buildid= -X cardinal/cmd.version=$BinVersion" -o cardinal.exe .
if ($LASTEXITCODE -ne 0) {
    Fail "Build failed!"
}

if (-not (Test-Path $InstallDir)) {
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
}

Move-Item -Force cardinal.exe "$BinPath"
Write-Host "[cardinal] Binary installed to $BinPath" -ForegroundColor Green

Remove-Item -Recurse -Force $TmpDir -ErrorAction SilentlyContinue

if (-not $NoPath) {
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if ($userPath -notlike "*$InstallDir*") {
        [Environment]::SetEnvironmentVariable("Path", "$userPath;$InstallDir", "User")
        Write-Host "[cardinal] Added to PATH (user)" -ForegroundColor Yellow
        Write-Host "[cardinal] Restart terminal or run: `$env:Path += ';$InstallDir'" -ForegroundColor Yellow
    }
}

Write-Host ""
Write-Host "[cardinal] Installation complete! Channel: $Channel ($Ref @ $($ActualCommit.Substring(0, 12)))" -ForegroundColor Green
Write-Host ""
Write-Host "[cardinal] Quick start:"
Write-Host "[cardinal]   cardinal pull alpine"
Write-Host "[cardinal]   cardinal run --rm alpine echo hello"
Write-Host "[cardinal]   cardinal --help"
Write-Host ""
