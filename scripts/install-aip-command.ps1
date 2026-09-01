[CmdletBinding()]
param(
    [string]$Source,
    [string]$DesktopSource,
    [string]$BinDirectory = (Join-Path $env:LOCALAPPDATA "AIP\bin"),
    [string]$InstallDirectory = (Join-Path $env:LOCALAPPDATA "Programs\AIP"),
    [string]$CommandShimDirectory = (Join-Path $env:LOCALAPPDATA "Microsoft\WindowsApps"),
    [string]$DesktopDirectory = [Environment]::GetFolderPath("Desktop"),
    [string]$StartMenuDirectory = [Environment]::GetFolderPath("Programs"),
    [switch]$SkipPathUpdate,
    [switch]$SkipDesktopInstall,
    [switch]$SkipCommandShim
)

$ErrorActionPreference = "Stop"

if ([string]::IsNullOrWhiteSpace($Source)) {
    $Source = Join-Path $PSScriptRoot "cli\aip.exe"
}
if ([string]::IsNullOrWhiteSpace($DesktopSource)) {
    $DesktopSource = Join-Path $PSScriptRoot "AIP.exe"
}

function Normalize-PathEntry([string]$Value) {
    if ([string]::IsNullOrWhiteSpace($Value)) {
        return ""
    }

    $expanded = [Environment]::ExpandEnvironmentVariables($Value.Trim().Trim('"'))
    try {
        return [IO.Path]::GetFullPath($expanded).TrimEnd('\', '/')
    } catch {
        return $expanded.TrimEnd('\', '/')
    }
}

function Test-PathEntry([string[]]$Entries, [string]$Candidate) {
    $normalizedCandidate = Normalize-PathEntry $Candidate
    return @($Entries | Where-Object {
        (Normalize-PathEntry $_) -ieq $normalizedCandidate
    }).Count -gt 0
}

function Notify-EnvironmentChange {
    if ($env:OS -ne "Windows_NT") {
        return
    }

    if ($null -eq ("AIP.EnvironmentChangeNotifier" -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

namespace AIP {
    public static class EnvironmentChangeNotifier {
        [DllImport("user32.dll", CharSet = CharSet.Auto, SetLastError = true)]
        public static extern IntPtr SendMessageTimeout(
            IntPtr hWnd,
            uint message,
            IntPtr wParam,
            string lParam,
            uint flags,
            uint timeout,
            out IntPtr result);
    }
}
'@
    }

    $result = [IntPtr]::Zero
    [void][AIP.EnvironmentChangeNotifier]::SendMessageTimeout(
        [IntPtr]0xffff,
        0x001A,
        [IntPtr]::Zero,
        "Environment",
        0x0002,
        5000,
        [ref]$result
    )
}

function Set-AIPShortcut([string]$ShortcutPath, [string]$TargetPath) {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $ShortcutPath) | Out-Null
    $shell = New-Object -ComObject WScript.Shell
    try {
        $shortcut = $shell.CreateShortcut($ShortcutPath)
        try {
            $shortcut.TargetPath = $TargetPath
            $shortcut.WorkingDirectory = Split-Path -Parent $TargetPath
            $shortcut.IconLocation = "$TargetPath,0"
            $shortcut.Description = "AIP Human-AI Collaborative Coding Tool"
            $shortcut.Save()
        } finally {
            if ($null -ne $shortcut) {
                [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($shortcut)
            }
        }
    } finally {
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($shell)
    }
}

function Install-AIPImmediateCommand([string]$CommandPath, [string]$TargetPath) {
    $markerPath = "$CommandPath.aip-managed"
    if ((Test-Path -LiteralPath $CommandPath -PathType Leaf) -and -not (Test-Path -LiteralPath $markerPath -PathType Leaf)) {
        throw "Refusing to overwrite an unrelated executable at '$CommandPath'."
    }

    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $CommandPath) | Out-Null
    Copy-Item -LiteralPath $TargetPath -Destination $CommandPath -Force
    $hash = (Get-FileHash -LiteralPath $CommandPath -Algorithm SHA256).Hash.ToLowerInvariant()
    @(
        "AIP_IMMEDIATE_COMMAND_V2"
        "target=$TargetPath"
        "sha256=$hash"
    ) | Set-Content -LiteralPath $markerPath -Encoding ascii

    $legacyShim = [IO.Path]::ChangeExtension($CommandPath, ".cmd")
    if (Test-Path -LiteralPath $legacyShim -PathType Leaf) {
        $legacyContent = Get-Content -LiteralPath $legacyShim -Raw
        if ($legacyContent -match "AIP_COMMAND_SHIM_V1") {
            Remove-Item -LiteralPath $legacyShim -Force
        }
    }
}

$sourcePath = [IO.Path]::GetFullPath($Source)
if (-not (Test-Path -LiteralPath $sourcePath -PathType Leaf)) {
    throw "AIP CLI was not found at '$sourcePath'. Run this script from an extracted AIP portable package or pass -Source."
}

$binPath = [IO.Path]::GetFullPath($BinDirectory)
New-Item -ItemType Directory -Force -Path $binPath | Out-Null
$destination = Join-Path $binPath "aip.exe"

if ((Normalize-PathEntry $sourcePath) -ine (Normalize-PathEntry $destination)) {
    Copy-Item -LiteralPath $sourcePath -Destination $destination -Force
}

if (-not $SkipPathUpdate) {
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $segments = @($userPath -split ";" | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if (-not (Test-PathEntry $segments $binPath)) {
        $segments += $binPath
        [Environment]::SetEnvironmentVariable("Path", ($segments -join ";"), "User")
    }

    $processSegments = @($env:Path -split ";" | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if (-not (Test-PathEntry $processSegments $binPath)) {
        $env:Path = (@($processSegments) + $binPath) -join ";"
    }

    Notify-EnvironmentChange
}

$installedDesktop = $null
if (-not $SkipDesktopInstall) {
    $desktopSourcePath = [IO.Path]::GetFullPath($DesktopSource)
    if (-not (Test-Path -LiteralPath $desktopSourcePath -PathType Leaf)) {
        throw "AIP desktop application was not found at '$desktopSourcePath'. Run this script from an extracted AIP portable package or pass -DesktopSource."
    }

    $installPath = [IO.Path]::GetFullPath($InstallDirectory)
    New-Item -ItemType Directory -Force -Path $installPath | Out-Null
    $installedDesktop = Join-Path $installPath "AIP.exe"
    if ((Normalize-PathEntry $desktopSourcePath) -ine (Normalize-PathEntry $installedDesktop)) {
        Copy-Item -LiteralPath $desktopSourcePath -Destination $installedDesktop -Force
    }

    Set-AIPShortcut (Join-Path $DesktopDirectory "AIP.lnk") $installedDesktop
    Set-AIPShortcut (Join-Path $StartMenuDirectory "AIP.lnk") $installedDesktop
}

$commandShim = $null
if (-not $SkipCommandShim) {
    $commandShim = Join-Path ([IO.Path]::GetFullPath($CommandShimDirectory)) "aip.exe"
    Install-AIPImmediateCommand $commandShim $destination
}

Write-Host "AIP command installed: $destination"
if ($null -ne $installedDesktop) {
    Write-Host "AIP desktop installed: $installedDesktop"
    Write-Host "Desktop and Start menu shortcuts created."
}
if ($null -ne $commandShim) {
    Write-Host "AIP immediate executable installed: $commandShim"
}
if ($SkipPathUpdate) {
    Write-Host "User PATH was not changed because -SkipPathUpdate was supplied."
} else {
    Write-Host "Run now: aip help"
}
