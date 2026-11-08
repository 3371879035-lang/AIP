param(
    [Parameter(Mandatory = $true)][string]$CandidateRoot,
    [string]$InstallRoot = (Join-Path $env:LOCALAPPDATA "Programs\AIP"),
    [string]$CliAlias = (Join-Path $env:LOCALAPPDATA "Microsoft\WindowsApps\aip.exe"),
    [string]$ShortcutPath = (Join-Path ([Environment]::GetFolderPath("Desktop")) "AIP.lnk"),
    [string]$ProductHome = $(if ($env:AIP_HOME) { $env:AIP_HOME } else { Join-Path $env:APPDATA 'AIP' }),
    [bool]$UpdateUserPath = $true
)

$ErrorActionPreference = "Stop"
$CandidateRoot = [System.IO.Path]::GetFullPath($CandidateRoot)
$InstallRoot = [System.IO.Path]::GetFullPath($InstallRoot)
$CliAlias = [System.IO.Path]::GetFullPath($CliAlias)
$ShortcutPath = [System.IO.Path]::GetFullPath($ShortcutPath)
$ProductHome = [System.IO.Path]::GetFullPath($ProductHome)
$IdentityPath = Join-Path $ProductHome 'state\execution-identity.json'

$ManifestPath = Join-Path $CandidateRoot "manifest.json"
if (!(Test-Path -LiteralPath $ManifestPath)) { throw "AIP candidate manifest is missing: $ManifestPath" }
$Manifest = Get-Content -LiteralPath $ManifestPath -Raw | ConvertFrom-Json
if ($Manifest.product -ne "AIP" -or !$Manifest.version -or !$Manifest.revision) {
    throw "AIP candidate manifest has no product, version, or revision identity"
}

foreach ($File in $Manifest.files) {
    $Path = Join-Path $CandidateRoot ([string]$File.name)
    if (!(Test-Path -LiteralPath $Path)) { throw "AIP candidate file is missing: $($File.name)" }
    $Hash = (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Hash -ne ([string]$File.sha256).ToLowerInvariant()) { throw "AIP candidate hash mismatch: $($File.name)" }
}

$NativeConfiguration = $null
if (Test-Path -LiteralPath $IdentityPath) {
    if (-not $Manifest.entries.worker) { throw 'This candidate cannot retain the configured execution identity.' }
    $NativeConfiguration = Get-Content -LiteralPath $IdentityPath -Raw -Encoding UTF8 | ConvertFrom-Json
    foreach($Name in @('Executable','Username','Domain','SID','CacheRoot','PasswordProtected')) {
        if($NativeConfiguration.$Name -isnot [string] -or -not $NativeConfiguration.$Name) { throw 'Existing execution identity configuration is incomplete.' }
    }
    if($NativeConfiguration.PSObject.Properties.Name -contains 'Password') { throw 'Execution identity must not contain a plaintext password.' }
    $IdentityHash = (Get-FileHash -LiteralPath $IdentityPath -Algorithm SHA256).Hash
    $IdentityAcl = Get-Acl -LiteralPath $IdentityPath
}

$Identity = "{0}-{1}" -f ([string]$Manifest.version), ([string]$Manifest.revision).Substring(0, [Math]::Min(12, ([string]$Manifest.revision).Length))
$VersionsRoot = Join-Path $InstallRoot "versions"
$BackupsRoot = Join-Path $InstallRoot "backups"
$VersionRoot = Join-Path $VersionsRoot $Identity
New-Item -ItemType Directory -Force -Path $VersionsRoot, $BackupsRoot | Out-Null

if (!(Test-Path -LiteralPath $VersionRoot)) {
    $Staging = Join-Path $VersionsRoot (".staging-" + [guid]::NewGuid().ToString("N"))
    Copy-Item -LiteralPath $CandidateRoot -Destination $Staging -Recurse
    Move-Item -LiteralPath $Staging -Destination $VersionRoot
} else {
    $InstalledManifest = Join-Path $VersionRoot "manifest.json"
    if (!(Test-Path -LiteralPath $InstalledManifest) -or
        (Get-FileHash -LiteralPath $InstalledManifest -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $ManifestPath -Algorithm SHA256).Hash) {
        throw "A different candidate already uses install identity $Identity"
    }
}

$Timestamp = Get-Date -Format "yyyyMMdd-HHmmssfff"
$BackupRoot = Join-Path $BackupsRoot $Timestamp

function Backup-ExistingFile([string]$Path, [string]$Name) {
    if (Test-Path -LiteralPath $Path) {
        New-Item -ItemType Directory -Force -Path $BackupRoot | Out-Null
        Copy-Item -LiteralPath $Path -Destination (Join-Path $BackupRoot $Name) -Force
    }
}

function Publish-File([string]$Source, [string]$Destination) {
    $Parent = Split-Path -Parent $Destination
    New-Item -ItemType Directory -Force -Path $Parent | Out-Null
    $Temporary = Join-Path $Parent (".aip-" + [guid]::NewGuid().ToString("N") + ".tmp")
    Copy-Item -LiteralPath $Source -Destination $Temporary -Force
    if (Test-Path -LiteralPath $Destination) {
        [IO.File]::Replace($Temporary, $Destination, [NullString]::Value, $false)
    } else {
        Move-Item -LiteralPath $Temporary -Destination $Destination
    }
}

$DesktopSource = Join-Path $VersionRoot ([string]$Manifest.entries.desktop)
$CliSource = Join-Path $VersionRoot ([string]$Manifest.entries.cli)
$DesktopAlias = Join-Path $InstallRoot "AIP.exe"
$BinAlias = Join-Path $InstallRoot "bin\aip.exe"

Backup-ExistingFile $DesktopAlias "AIP.exe"
Backup-ExistingFile $BinAlias "aip-bin.exe"
Backup-ExistingFile $CliAlias "aip-path.exe"
Backup-ExistingFile $ShortcutPath "AIP.lnk"

Publish-File $DesktopSource $DesktopAlias
Publish-File $CliSource $BinAlias
Publish-File $CliSource $CliAlias
if ($Manifest.entries.worker) {
    $WorkerAlias = Join-Path $InstallRoot 'bin\aip-execution.exe'
    Backup-ExistingFile $WorkerAlias 'aip-execution.exe'
    Publish-File (Join-Path $VersionRoot ([string]$Manifest.entries.worker)) $WorkerAlias
    if ($null -ne $NativeConfiguration) {
        $NativeConfiguration.Executable = $WorkerAlias
        $IdentityParent = Split-Path -Parent $IdentityPath
        $TemporaryIdentity = Join-Path $IdentityParent ('.execution-identity-' + [guid]::NewGuid().ToString('N') + '.tmp')
        $IdentityBackup = Join-Path $IdentityParent ('execution-identity.backup-' + $Timestamp + '.json')
        try {
            [IO.File]::WriteAllText($TemporaryIdentity, '', [Text.UTF8Encoding]::new($false))
            Set-Acl -LiteralPath $TemporaryIdentity -AclObject $IdentityAcl
            [IO.File]::WriteAllText($TemporaryIdentity, ($NativeConfiguration | ConvertTo-Json -Depth 8), [Text.UTF8Encoding]::new($false))
            if((Get-FileHash -LiteralPath $IdentityPath -Algorithm SHA256).Hash -ne $IdentityHash) {throw 'Execution identity changed during installation.'}
            [IO.File]::Replace($TemporaryIdentity, $IdentityPath, $IdentityBackup, $false)
        } finally {
            if(Test-Path -LiteralPath $TemporaryIdentity) {Remove-Item -LiteralPath $TemporaryIdentity -Force}
        }
    }
}

$ShortcutParent = Split-Path -Parent $ShortcutPath
New-Item -ItemType Directory -Force -Path $ShortcutParent | Out-Null
$Shell = New-Object -ComObject WScript.Shell
$Shortcut = $Shell.CreateShortcut($ShortcutPath)
$Shortcut.TargetPath = $DesktopAlias
$Shortcut.WorkingDirectory = $InstallRoot
$Shortcut.IconLocation = "$DesktopAlias,0"
$Shortcut.Save()

if ($UpdateUserPath) {
    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $Entries = @($UserPath -split ";" | Where-Object { $_ })
    if (!($Entries | Where-Object { [string]::Equals($_, (Split-Path -Parent $BinAlias), [System.StringComparison]::OrdinalIgnoreCase) })) {
        [Environment]::SetEnvironmentVariable("Path", ((Split-Path -Parent $BinAlias) + ";" + $UserPath).TrimEnd(";"), "User")
    }
}

$Current = [ordered]@{
    schemaVersion = 1
    product = "AIP"
    version = [string]$Manifest.version
    revision = [string]$Manifest.revision
    activeDir = [System.IO.Path]::GetRelativePath($InstallRoot, $VersionRoot).Replace("\", "/")
    desktop = "AIP.exe"
    cli = "bin/aip.exe"
    candidateManifestSha256 = (Get-FileHash -LiteralPath $ManifestPath -Algorithm SHA256).Hash.ToLowerInvariant()
}
$Current | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $InstallRoot "current.json") -Encoding utf8NoBOM
$Current
