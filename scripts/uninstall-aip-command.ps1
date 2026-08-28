[CmdletBinding()]
param(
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

function Remove-AIPShortcut([string]$ShortcutPath, [string]$ExpectedTarget) {
    if (-not (Test-Path -LiteralPath $ShortcutPath -PathType Leaf)) {
        return
    }

    $shell = New-Object -ComObject WScript.Shell
    try {
        $shortcut = $shell.CreateShortcut($ShortcutPath)
        try {
            if ((Normalize-PathEntry $shortcut.TargetPath) -ine (Normalize-PathEntry $ExpectedTarget)) {
                Write-Warning "Skipped unrelated shortcut: $ShortcutPath"
                return
            }
        } finally {
            if ($null -ne $shortcut) {
                [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($shortcut)
            }
        }
    } finally {
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($shell)
    }

    Remove-Item -LiteralPath $ShortcutPath -Force
}

$binPath = [IO.Path]::GetFullPath($BinDirectory)
$commandPath = Join-Path $binPath "aip.exe"
if (Test-Path -LiteralPath $commandPath -PathType Leaf) {
    Remove-Item -LiteralPath $commandPath -Force
}

if (-not $SkipCommandShim) {
    $commandShim = Join-Path ([IO.Path]::GetFullPath($CommandShimDirectory)) "aip.exe"
    $commandMarker = "$commandShim.aip-managed"
    if (Test-Path -LiteralPath $commandMarker -PathType Leaf) {
        if (Test-Path -LiteralPath $commandShim -PathType Leaf) {
            Remove-Item -LiteralPath $commandShim -Force
        }
        Remove-Item -LiteralPath $commandMarker -Force
    } elseif (Test-Path -LiteralPath $commandShim -PathType Leaf) {
        Write-Warning "Skipped unrelated executable: $commandShim"
    }

    $legacyShim = Join-Path ([IO.Path]::GetFullPath($CommandShimDirectory)) "aip.cmd"
    if (Test-Path -LiteralPath $legacyShim -PathType Leaf) {
        $content = Get-Content -LiteralPath $legacyShim -Raw
        if ($content -match "AIP_COMMAND_SHIM_V1") {
            Remove-Item -LiteralPath $legacyShim -Force
        } else {
            Write-Warning "Skipped unrelated command shim: $legacyShim"
        }
    }
}

if (-not $SkipDesktopInstall) {
    $installPath = [IO.Path]::GetFullPath($InstallDirectory)
    $installedDesktop = Join-Path $installPath "AIP.exe"
    Remove-AIPShortcut (Join-Path $DesktopDirectory "AIP.lnk") $installedDesktop
    Remove-AIPShortcut (Join-Path $StartMenuDirectory "AIP.lnk") $installedDesktop
    if (Test-Path -LiteralPath $installedDesktop -PathType Leaf) {
        Remove-Item -LiteralPath $installedDesktop -Force
    }
    if (Test-Path -LiteralPath $installPath -PathType Container) {
        Remove-Item -LiteralPath $installPath -Force -ErrorAction SilentlyContinue
    }
}

if (-not $SkipPathUpdate) {
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $segments = @($userPath -split ";" | Where-Object {
        -not [string]::IsNullOrWhiteSpace($_) -and ((Normalize-PathEntry $_) -ine (Normalize-PathEntry $binPath))
    })
    [Environment]::SetEnvironmentVariable("Path", ($segments -join ";"), "User")

    $processSegments = @($env:Path -split ";" | Where-Object {
        -not [string]::IsNullOrWhiteSpace($_) -and ((Normalize-PathEntry $_) -ine (Normalize-PathEntry $binPath))
    })
    $env:Path = $processSegments -join ";"

    Notify-EnvironmentChange
}

Write-Host "AIP command removed from: $binPath"
if (-not $SkipDesktopInstall) {
    Write-Host "AIP desktop application and shortcuts removed."
}
if ($SkipPathUpdate) {
    Write-Host "User PATH was not changed because -SkipPathUpdate was supplied."
} else {
    Write-Host "Only the AIP user PATH entry was removed. Existing reasonix commands were not changed."
}
