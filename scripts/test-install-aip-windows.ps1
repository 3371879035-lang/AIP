$ErrorActionPreference = "Stop"
$Root = Join-Path ([System.IO.Path]::GetTempPath()) ("aip-install-test-" + [guid]::NewGuid().ToString("N"))
$InstallRoot = Join-Path $Root "install"
$CliAlias = Join-Path $Root "path\aip.exe"
$Shortcut = Join-Path $Root "Desktop\AIP.lnk"

function New-TestCandidate([string]$Version, [string]$Revision, [string]$Marker) {
    $Candidate = Join-Path $Root $Version
    New-Item -ItemType Directory -Force -Path (Join-Path $Candidate "bin") | Out-Null
    Set-Content -LiteralPath (Join-Path $Candidate "AIP.exe") -Value "desktop-$Marker" -NoNewline
    Set-Content -LiteralPath (Join-Path $Candidate "bin\aip.exe") -Value "cli-$Marker" -NoNewline
    $Files = @("AIP.exe", "bin/aip.exe") | ForEach-Object {
        $Path = Join-Path $Candidate $_
        [ordered]@{ name = $_; size = (Get-Item -LiteralPath $Path).Length; sha256 = (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
    }
    [ordered]@{
        product = "AIP"; version = $Version; revision = $Revision; platform = "windows-amd64"
        entries = [ordered]@{ desktop = "AIP.exe"; cli = "bin/aip.exe" }; files = $Files
    } | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $Candidate "manifest.json") -Encoding utf8NoBOM
    return $Candidate
}

try {
    $First = New-TestCandidate "v1.0.0-test.1" "1111111111111111111111111111111111111111" "one"
    & (Join-Path $PSScriptRoot "install-aip-windows.ps1") -CandidateRoot $First -InstallRoot $InstallRoot -CliAlias $CliAlias -ShortcutPath $Shortcut -UpdateUserPath:$false | Out-Null
    $Second = New-TestCandidate "v1.0.0-test.2" "2222222222222222222222222222222222222222" "two"
    & (Join-Path $PSScriptRoot "install-aip-windows.ps1") -CandidateRoot $Second -InstallRoot $InstallRoot -CliAlias $CliAlias -ShortcutPath $Shortcut -UpdateUserPath:$false | Out-Null

    $Current = Get-Content -LiteralPath (Join-Path $InstallRoot "current.json") -Raw | ConvertFrom-Json
    if ($Current.version -ne "v1.0.0-test.2" -or (Get-Content -LiteralPath $CliAlias -Raw) -ne "cli-two") {
        throw "current install does not select the second candidate"
    }
    $Backups = @(Get-ChildItem -LiteralPath (Join-Path $InstallRoot "backups") -File -Recurse)
    if ($Backups.Count -lt 3) { throw "previous aliases were not preserved" }
    $Link = (New-Object -ComObject WScript.Shell).CreateShortcut($Shortcut)
    if ($Link.TargetPath -ne (Join-Path $InstallRoot "AIP.exe")) { throw "shortcut does not target the AIP alias" }
    Write-Output "AIP install upgrade test passed"
} finally {
    if (Test-Path -LiteralPath $Root) {
        $Resolved = (Resolve-Path -LiteralPath $Root).Path
        $TempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath()).TrimEnd('\') + '\'
        if (!$Resolved.StartsWith($TempRoot, [System.StringComparison]::OrdinalIgnoreCase) -or
            (Split-Path -Leaf $Resolved) -notmatch '^aip-install-test-[a-f0-9]{32}$') {
            throw "Refusing to remove an unexpected test directory: $Resolved"
        }
        Remove-Item -LiteralPath $Resolved -Recurse -Force
    }
}
