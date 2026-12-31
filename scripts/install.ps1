# Installs agentsync on Windows (x64) for the current user:
#   irm https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.ps1 | iex
# To also join a room, set the invite code first, inside your clone of the project:
#   $env:AGENTSYNC_CODE = "ASYNC-XXXX-XXXX-XXXX-XXXX"; irm .../install.ps1 | iex
$ErrorActionPreference = "Stop"

$Repo = "Omeraydognn/AgentSync"
$Base = "https://github.com/$Repo/releases/latest/download"
$Asset = "agentsync_windows_amd64.zip"
$InstallDir = Join-Path $env:LOCALAPPDATA "AgentSync\bin"
$Exe = Join-Path $InstallDir "agentsync.exe"
$Tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("agentsync-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $Tmp, $InstallDir | Out-Null

try {
    Write-Host "Installing agentsync (windows/amd64)..."
    $Zip = Join-Path $Tmp $Asset
    $Sums = Join-Path $Tmp "checksums.txt"
    Invoke-WebRequest -Uri "$Base/$Asset" -OutFile $Zip -UseBasicParsing
    Invoke-WebRequest -Uri "$Base/checksums.txt" -OutFile $Sums -UseBasicParsing

    $Line = Get-Content $Sums | Where-Object { $_ -match ("\s\*?" + [regex]::Escape($Asset) + "$") } | Select-Object -First 1
    $Got = (Get-FileHash -Algorithm SHA256 -Path $Zip).Hash
    if (-not $Line -or ($Line -split "\s+")[0] -ne $Got) {
        throw "The checksum of $Asset is wrong; nothing was installed."
    }

    Expand-Archive -Path $Zip -DestinationPath $Tmp -Force
    # Windows does not allow replacing a running program, but it allows renaming it.
    if (Test-Path $Exe) {
        Remove-Item "$Exe.old" -Force -ErrorAction SilentlyContinue
        Move-Item -Path $Exe -Destination "$Exe.old" -Force
    }
    Move-Item -Path (Join-Path $Tmp "agentsync.exe") -Destination $Exe -Force
    & $Exe version

    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if (($UserPath -split ";") -notcontains $InstallDir) {
        [Environment]::SetEnvironmentVariable("Path", (@($UserPath, $InstallDir) | Where-Object { $_ }) -join ";", "User")
        $env:Path = "$env:Path;$InstallDir"
        Write-Host "Added $InstallDir to your PATH."
    }

    Write-Host ""
    $InRepo = $false
    if (Get-Command git -ErrorAction SilentlyContinue) {
        $ErrorActionPreference = "Continue"
        git rev-parse --is-inside-work-tree 2>$null | Out-Null
        $InRepo = ($LASTEXITCODE -eq 0)
        $ErrorActionPreference = "Stop"
    }
    if ($env:AGENTSYNC_CODE) {
        & $Exe join $env:AGENTSYNC_CODE --binary $Exe
    } elseif ($InRepo) {
        & $Exe init --binary $Exe
    } else {
        Write-Host "Next, inside your project folder:"
        Write-Host "  Team lead:  agentsync create"
        Write-Host "  Teammates:  agentsync join <INVITE_CODE>"
    }
} finally {
    Remove-Item -Path $Tmp -Recurse -Force -ErrorAction SilentlyContinue
}
