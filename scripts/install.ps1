$ErrorActionPreference = "Stop"

$RepoSlug = "Omeraydognn/AgentSync"
$InstallDir = Join-Path $env:LOCALAPPDATA "AgentSync\bin"
$OrigDir = (Get-Location).Path
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("agentsync-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

try {
    $Asset = "agentsync_windows_amd64.zip"
    $DownloadUrl = "https://github.com/$RepoSlug/releases/latest/download/$Asset"
    $ZipPath = Join-Path $TmpDir $Asset
    $ExeDest = Join-Path $InstallDir "agentsync.exe"

    $Downloaded = $false
    Write-Host "Installing AgentSync (windows/amd64)..."
    try {
        Invoke-WebRequest -Uri $DownloadUrl -OutFile $ZipPath -UseBasicParsing
        Expand-Archive -Path $ZipPath -DestinationPath $TmpDir -Force
        $Extracted = Join-Path $TmpDir "agentsync.exe"
        if (Test-Path $Extracted) {
            Move-Item -Path $Extracted -Destination $ExeDest -Force
            $Downloaded = $true
            Write-Host "Downloaded pre-built binary (no Go required)."
        }
    } catch {
        $Downloaded = $false
    }

    if (-not $Downloaded) {
        if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
            throw "Pre-built binary not found yet and Go 1.24+ is not installed. Install Go from https://go.dev/dl/ or check https://github.com/$RepoSlug/releases"
        }
        Write-Host "Building AgentSync from source..."
        $SrcDir = Join-Path $TmpDir "src"
        git clone --depth 1 --quiet "https://github.com/$RepoSlug.git" $SrcDir
        Push-Location $SrcDir
        try {
            go build -trimpath -ldflags="-s -w" -o $ExeDest ./cmd/agentsync
        } finally {
            Pop-Location
        }
    }

    # Add InstallDir to User PATH if missing.
    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if ($UserPath -notlike "*$InstallDir*") {
        $NewPath = if ([string]::IsNullOrWhiteSpace($UserPath)) { $InstallDir } else { "$UserPath;$InstallDir" }
        [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
        $env:Path = "$env:Path;$InstallDir"
        Write-Host "Added $InstallDir to your User PATH."
    }

    & $ExeDest version

    # If run inside a git repository, automatically initialize AgentSync!
    if ((Test-Path (Join-Path $OrigDir ".git")) -or (git -C $OrigDir rev-parse --is-inside-work-tree 2>$null)) {
        Write-Host ""
        Write-Host "Git repository detected in $OrigDir — configuring your AI agents automatically..."
        & $ExeDest init --dir $OrigDir
    } else {
        Write-Host ""
        Write-Host "Next: cd into any git repository and run:  agentsync init"
    }
} finally {
    Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
