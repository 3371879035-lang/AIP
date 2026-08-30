[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$RepositoryRoot,

    [Parameter(Mandatory = $true)]
    [string]$ExperimentRoot,

    [string]$GoExecutable = "go"
)

$ErrorActionPreference = "Stop"
$expectedCommit = "34af76be31668b40a710e98e44c50a82ab9ff333"
$repository = (Resolve-Path -LiteralPath $RepositoryRoot).Path
$experiment = [System.IO.Path]::GetFullPath($ExperimentRoot)
$worktree = Join-Path $experiment "upstream-reasonix-v1.19.5"
$binaryDir = Join-Path $experiment "bin"
$binary = Join-Path $binaryDir "reasonix-v1.19.5.exe"

if ($worktree.StartsWith($repository, [System.StringComparison]::OrdinalIgnoreCase)) {
    throw "The upstream worktree must be outside the AIP source repository."
}

New-Item -ItemType Directory -Force -Path $experiment, $binaryDir | Out-Null
$tagCommit = (& git -C $repository rev-list -n 1 v1.19.5).Trim()
if ($LASTEXITCODE -ne 0 -or $tagCommit -ne $expectedCommit) {
    throw "v1.19.5 does not resolve to the expected upstream commit."
}

if (Test-Path -LiteralPath $worktree) {
    $head = (& git -C $worktree rev-parse HEAD).Trim()
    $dirty = (& git -C $worktree status --porcelain).Trim()
    if ($head -ne $expectedCommit -or $dirty) {
        throw "Existing upstream worktree is not the clean v1.19.5 commit."
    }
} else {
    & git -C $repository worktree add --detach $worktree $expectedCommit
    if ($LASTEXITCODE -ne 0) {
        throw "Could not create the isolated upstream worktree."
    }
}

Push-Location -LiteralPath $worktree
try {
    & $GoExecutable build -trimpath -o $binary ./cmd/reasonix
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $binary)) {
        throw "Could not build the isolated upstream Reasonix binary."
    }
} finally {
    Pop-Location
}

$hash = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash.ToLowerInvariant()
$manifest = [ordered]@{
    version = "aip.reasonix-baseline/v1"
    tag = "v1.19.5"
    commit = $expectedCommit
    binary = $binary
    sha256 = $hash
    built_at = [DateTime]::UtcNow.ToString("o")
}
$manifest | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $experiment "reasonix-baseline-manifest.json") -Encoding utf8
$manifest | ConvertTo-Json -Depth 4
