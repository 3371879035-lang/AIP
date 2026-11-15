$ErrorActionPreference = 'Stop'
$Root = Join-Path ([IO.Path]::GetTempPath()) ('aip-build-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Root | Out-Null
$PreviousGo = $env:AIP_GO
$PreviousFailure = $env:AIP_TEST_BUILD_FAILURE
$PreviousElectron = $env:AIP_ELECTRON_ROOT
$SourceRoot = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$FakeGo = Join-Path $Root 'go.ps1'
@'
$OutputIndex = [array]::IndexOf($args, '-o')
$Target = $args[$OutputIndex + 1]
$Package = $args[-1].Replace('\', '/')
if ($Target.EndsWith('bin\aip.exe')) {
    if (!$Package.EndsWith('/cmd/aip')) { throw "Unexpected CLI package: $Package" }
} elseif ($Target.EndsWith('AIP.exe')) {
    if ($Package -ne './cmd/aip-desktop') { throw "Unexpected desktop package: $Package" }
} elseif ($Target.EndsWith('bin\aip-execution.exe')) {
    if (!$Package.EndsWith('/cmd/aip-execution')) { throw "Unexpected worker package: $Package" }
} else { throw "Unexpected binary: $Target" }
if ($env:AIP_TEST_BUILD_FAILURE -eq 'cli' -and $Target.EndsWith('bin\aip.exe')) { exit 42 }
if ($env:AIP_TEST_BUILD_FAILURE -eq 'desktop' -and $Target.EndsWith('AIP.exe') -and !$Target.EndsWith('bin\aip.exe')) { exit 43 }
if ($env:AIP_TEST_BUILD_FAILURE -eq 'worker' -and $Target.EndsWith('bin\aip-execution.exe')) { exit 44 }
if ($Target.EndsWith('AIP.exe') -and !$Target.EndsWith('bin\aip.exe') -and !($args -contains 'production')) { throw 'Desktop must use the production build tag' }
[IO.File]::WriteAllText($Target, 'test binary')
exit 0
'@ | Set-Content -LiteralPath $FakeGo -Encoding utf8NoBOM
try {
    $env:AIP_GO = $FakeGo
    $env:AIP_ELECTRON_ROOT = Join-Path $Root 'electron'
    New-Item -ItemType Directory -Path $env:AIP_ELECTRON_ROOT | Out-Null
    [IO.File]::WriteAllText((Join-Path $env:AIP_ELECTRON_ROOT 'electron.exe'), 'test runtime')
    [IO.File]::WriteAllText((Join-Path $env:AIP_ELECTRON_ROOT 'version'), '44.0.0')
    foreach ($Failure in @('cli', 'desktop', 'worker')) {
        $env:AIP_TEST_BUILD_FAILURE = $Failure
        $Output = Join-Path $Root $Failure
        $Rejected = $false
        try { & (Join-Path $PSScriptRoot 'build-aip-windows.ps1') -Version 'test' -OutputRoot $Output | Out-Null }
        catch { $Rejected = $true }
        if (!$Rejected) { throw "Build script accepted a failed $Failure compilation" }
        if (Test-Path -LiteralPath (Join-Path $Output 'manifest.json')) { throw 'Failed compilation published a manifest' }
    }
    $env:AIP_TEST_BUILD_FAILURE = ''
    $Output = Join-Path $Root 'success'
    & (Join-Path $PSScriptRoot 'build-aip-windows.ps1') -Version 'test' -OutputRoot $Output | Out-Null
    $Manifest = Get-Content -LiteralPath (Join-Path $Output 'manifest.json') -Raw | ConvertFrom-Json
    if ($Manifest.files.Count -lt 2) { throw 'Successful build has no binary manifest' }
    if ($Manifest.product -ne 'AIP' -or $Manifest.version -ne 'test' -or
        $Manifest.entries.cli -ne 'bin/aip.exe' -or $Manifest.entries.desktop -ne 'AIP.exe' -or $Manifest.entries.worker -ne 'bin/aip-execution.exe') {
        throw 'Manifest does not identify the AIP product entry points'
    }
    foreach ($File in $Manifest.files) {
        $Path = Join-Path $Output $File.name
        if ((Get-Item -LiteralPath $Path).Length -ne $File.size -or
            (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $File.sha256) {
            throw "Manifest does not match packaged file: $($File.name)"
        }
    }
    foreach ($Name in @('desktop/AIPDesktop.exe', 'desktop/resources/app/main.cjs', 'desktop/resources/app/preload.cjs', 'desktop/resources/app/host.cjs', 'desktop/resources/app/frontend/index.html')) {
        if (!(Test-Path -LiteralPath (Join-Path $Output $Name))) { throw "Missing desktop resource: $Name" }
    }
    $Rejected = $false
    try { & (Join-Path $PSScriptRoot 'build-aip-windows.ps1') -Version 'test' -OutputRoot $Output | Out-Null }
    catch { $Rejected = $true }
    if (!$Rejected) { throw 'Build script reused an old output directory' }
    $Fixture = Join-Path $Root 'source'
    New-Item -ItemType Directory -Force -Path (Join-Path $Fixture 'scripts'), (Join-Path $Fixture 'desktop') | Out-Null
    $BuildScript = Join-Path $Fixture 'scripts\build-aip-windows.ps1'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'build-aip-windows.ps1') -Destination $BuildScript
    Copy-Item -LiteralPath (Join-Path $SourceRoot 'desktop\electron') -Destination (Join-Path $Fixture 'desktop\electron') -Recurse
    $FrontendParent = Join-Path $Fixture 'desktop\cmd\aip-desktop\frontend'
    New-Item -ItemType Directory -Force -Path $FrontendParent | Out-Null
    Copy-Item -LiteralPath (Join-Path $SourceRoot 'desktop\cmd\aip-desktop\frontend\dist') -Destination $FrontendParent -Recurse
    git -C $Fixture init -q
    git -C $Fixture add scripts/build-aip-windows.ps1
    git -C $Fixture -c user.name=Test -c user.email=test@example.invalid commit -qm baseline
    if ($LASTEXITCODE -ne 0) { throw 'Cannot create source provenance fixture' }
    [IO.File]::WriteAllText((Join-Path $Fixture 'untracked.go'), 'package main')
    $Output = Join-Path $Root 'untracked-source'
    & $BuildScript -Version 'test' -OutputRoot $Output | Out-Null
    $Manifest = Get-Content -LiteralPath (Join-Path $Output 'manifest.json') -Raw | ConvertFrom-Json
    if (!$Manifest.revision.EndsWith('+dirty')) { throw 'Untracked source was incorrectly labeled clean' }
    Write-Output 'AIP build failure and production-package tests passed'
} finally {
    $env:AIP_GO = $PreviousGo
    $env:AIP_TEST_BUILD_FAILURE = $PreviousFailure
    $env:AIP_ELECTRON_ROOT = $PreviousElectron
    $Resolved = [IO.Path]::GetFullPath($Root)
    if (!$Resolved.StartsWith([IO.Path]::GetFullPath([IO.Path]::GetTempPath()), [StringComparison]::OrdinalIgnoreCase) -or
        !(Split-Path -Leaf $Resolved).StartsWith('aip-build-test-')) { throw 'Unexpected test cleanup path' }
    Remove-Item -LiteralPath $Resolved -Recurse -Force
}
