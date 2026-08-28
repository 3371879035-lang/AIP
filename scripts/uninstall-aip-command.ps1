[CmdletBinding()]
param(
    [string]$BinDirectory = (Join-Path $env:LOCALAPPDATA "AIP\bin"),
    [switch]$SkipPathUpdate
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

$binPath = [IO.Path]::GetFullPath($BinDirectory)
$commandPath = Join-Path $binPath "aip.exe"
if (Test-Path -LiteralPath $commandPath -PathType Leaf) {
    Remove-Item -LiteralPath $commandPath -Force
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
if ($SkipPathUpdate) {
    Write-Host "User PATH was not changed because -SkipPathUpdate was supplied."
} else {
    Write-Host "Only the AIP user PATH entry was removed. Existing reasonix commands were not changed."
}
