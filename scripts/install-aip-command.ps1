[CmdletBinding()]
param(
    [string]$Source = (Join-Path $PSScriptRoot "cli\aip.exe"),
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

Write-Host "AIP command installed: $destination"
if ($SkipPathUpdate) {
    Write-Host "User PATH was not changed because -SkipPathUpdate was supplied."
} else {
    Write-Host "Open a new PowerShell window and run: aip help"
}
