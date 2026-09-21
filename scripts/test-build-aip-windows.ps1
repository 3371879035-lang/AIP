$ErrorActionPreference = 'Stop'
$Root = Join-Path ([IO.Path]::GetTempPath()) ('aip-build-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Root | Out-Null
$PreviousGo = $env:AIP_GO
$PreviousFailure = $env:AIP_TEST_BUILD_FAILURE
$FakeGo = Join-Path $Root 'go.ps1'
@'
$OutputIndex = [array]::IndexOf($args, '-o')
$Target = $args[$OutputIndex + 1]
if ($env:AIP_TEST_BUILD_FAILURE -eq 'cli' -and $Target.EndsWith('bin\aip.exe')) { exit 42 }
if ($env:AIP_TEST_BUILD_FAILURE -eq 'desktop' -and $Target.EndsWith('AIP.exe') -and !$Target.EndsWith('bin\aip.exe')) { exit 43 }
if (!$Target.EndsWith('bin\aip.exe') -and !($args -contains 'production')) { throw 'Desktop must use the production build tag' }
[IO.File]::WriteAllText($Target, 'test binary')
exit 0
'@ | Set-Content -LiteralPath $FakeGo -Encoding utf8NoBOM
try {
    $env:AIP_GO = $FakeGo
    foreach ($Failure in @('cli', 'desktop')) {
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
    $Rejected = $false
    try { & (Join-Path $PSScriptRoot 'build-aip-windows.ps1') -Version 'test' -OutputRoot $Output | Out-Null }
    catch { $Rejected = $true }
    if (!$Rejected) { throw 'Build script reused an old output directory' }
    $Fixture = Join-Path $Root 'source'
    New-Item -ItemType Directory -Force -Path (Join-Path $Fixture 'scripts'), (Join-Path $Fixture 'desktop') | Out-Null
    $BuildScript = Join-Path $Fixture 'scripts\build-aip-windows.ps1'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'build-aip-windows.ps1') -Destination $BuildScript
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
    $Resolved = [IO.Path]::GetFullPath($Root)
    if (!$Resolved.StartsWith([IO.Path]::GetFullPath([IO.Path]::GetTempPath()), [StringComparison]::OrdinalIgnoreCase) -or
        !(Split-Path -Leaf $Resolved).StartsWith('aip-build-test-')) { throw 'Unexpected test cleanup path' }
    Remove-Item -LiteralPath $Resolved -Recurse -Force
}
