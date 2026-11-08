$ErrorActionPreference = "Stop"
$Root = Join-Path ([System.IO.Path]::GetTempPath()) ("aip-install-test-" + [guid]::NewGuid().ToString("N"))
$InstallRoot = Join-Path $Root "install"
$CliAlias = Join-Path $Root "path\aip.exe"
$Shortcut = Join-Path $Root "Desktop\AIP.lnk"
$ProductHome = Join-Path $Root 'product-home'
$DesktopProcess = $null

function New-TestCandidate([string]$Version, [string]$Revision, [string]$Marker, [bool]$Worker = $false, [string]$DesktopExecutable = '') {
    $Candidate = Join-Path $Root $Version
    New-Item -ItemType Directory -Force -Path (Join-Path $Candidate "bin") | Out-Null
    if ($DesktopExecutable) { Copy-Item -LiteralPath $DesktopExecutable -Destination (Join-Path $Candidate 'AIP.exe') }
    else { Set-Content -LiteralPath (Join-Path $Candidate "AIP.exe") -Value "desktop-$Marker" -NoNewline }
    Set-Content -LiteralPath (Join-Path $Candidate "bin\aip.exe") -Value "cli-$Marker" -NoNewline
    $Names = @('AIP.exe', 'bin/aip.exe')
    $Entries = [ordered]@{desktop='AIP.exe';cli='bin/aip.exe'}
    if ($Worker) {
        Set-Content -LiteralPath (Join-Path $Candidate 'bin\aip-execution.exe') -Value "worker-$Marker" -NoNewline
        $Names += 'bin/aip-execution.exe'
        $Entries.worker = 'bin/aip-execution.exe'
    }
    $Files = $Names | ForEach-Object {
        $Path = Join-Path $Candidate $_
        [ordered]@{ name = $_; size = (Get-Item -LiteralPath $Path).Length; sha256 = (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
    }
    [ordered]@{
        product = "AIP"; version = $Version; revision = $Revision; platform = "windows-amd64"
        entries = $Entries; files = $Files
    } | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $Candidate "manifest.json") -Encoding utf8NoBOM
    return $Candidate
}

try {
    $First = New-TestCandidate "v1.0.0-test.1" "1111111111111111111111111111111111111111" "one" $false (Join-Path $env:SystemRoot 'System32\cmd.exe')
    & (Join-Path $PSScriptRoot "install-aip-windows.ps1") -CandidateRoot $First -InstallRoot $InstallRoot -CliAlias $CliAlias -ShortcutPath $Shortcut -ProductHome $ProductHome -UpdateUserPath:$false | Out-Null
    # Keep a real executable image loaded, without a window, network or model.
    $DesktopProcess = [Diagnostics.Process]::new()
    $DesktopProcess.StartInfo.FileName = Join-Path $InstallRoot 'AIP.exe'
    $DesktopProcess.StartInfo.Arguments = '/d /q /k'
    $DesktopProcess.StartInfo.UseShellExecute = $false
    $DesktopProcess.StartInfo.CreateNoWindow = $true
    $DesktopProcess.StartInfo.RedirectStandardInput = $true
    $DesktopProcess.StartInfo.RedirectStandardOutput = $true
    $DesktopProcess.StartInfo.RedirectStandardError = $true
    if (!$DesktopProcess.Start() -or $DesktopProcess.HasExited) { throw 'Active desktop fixture did not start.' }
    $Second = New-TestCandidate "v1.0.0-test.2" "2222222222222222222222222222222222222222" "two" $true
    & (Join-Path $PSScriptRoot "install-aip-windows.ps1") -CandidateRoot $Second -InstallRoot $InstallRoot -CliAlias $CliAlias -ShortcutPath $Shortcut -ProductHome $ProductHome -UpdateUserPath:$false | Out-Null

    $Current = Get-Content -LiteralPath (Join-Path $InstallRoot "current.json") -Raw | ConvertFrom-Json
    if ($Current.version -ne "v1.0.0-test.2" -or (Get-Content -LiteralPath $CliAlias -Raw) -ne "cli-two") {
        throw "current install does not select the second candidate"
    }
    $Backups = @(Get-ChildItem -LiteralPath (Join-Path $InstallRoot "backups") -File -Recurse)
    if ($Backups.Count -lt 3) { throw "previous aliases were not preserved" }
    $Link = (New-Object -ComObject WScript.Shell).CreateShortcut($Shortcut)
    if ($Link.TargetPath -ne (Join-Path $InstallRoot "AIP.exe")) { throw "shortcut does not target the AIP alias" }
    $WorkerAlias = Join-Path $InstallRoot 'bin\aip-execution.exe'
    if ((Get-Content -LiteralPath $WorkerAlias -Raw) -ne 'worker-two') { throw 'Worker was not published with CLI/Desktop.' }
    $Third = New-TestCandidate 'v1.0.0-test.3' '3333333333333333333333333333333333333333' 'three' $true
    $StateRoot = Join-Path $ProductHome 'state'
    New-Item -ItemType Directory -Path $StateRoot | Out-Null
    $IdentityPath = Join-Path $StateRoot 'execution-identity.json'
    $Native = [ordered]@{Executable=(Join-Path $InstallRoot 'versions\old\bin\aip-execution.exe');Username='fixture';Domain='fixture';SID='S-1-5-21-1-2-3-1001';CacheRoot=(Join-Path $Root 'cache');PasswordProtected='fixture-ciphertext-not-a-real-password'}
    $Native | ConvertTo-Json | Set-Content -LiteralPath $IdentityPath -Encoding utf8NoBOM
    $OriginalIdentityHash = (Get-FileHash -LiteralPath $IdentityPath -Algorithm SHA256).Hash
    $Acl = Get-Acl -LiteralPath $IdentityPath
    $Acl.SetAccessRuleProtection($true,$false)
    $Owner = [Security.Principal.WindowsIdentity]::GetCurrent().User
    $Acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($Owner,[Security.AccessControl.FileSystemRights]::FullControl,[Security.AccessControl.AccessControlType]::Allow))
    Set-Acl -LiteralPath $IdentityPath -AclObject $Acl
    $OriginalIdentitySddl = (Get-Acl -LiteralPath $IdentityPath).Sddl
    & (Join-Path $PSScriptRoot 'install-aip-windows.ps1') -CandidateRoot $Third -InstallRoot $InstallRoot -CliAlias $CliAlias -ShortcutPath $Shortcut -ProductHome $ProductHome -UpdateUserPath:$false | Out-Null
    if ((Get-Content -LiteralPath $WorkerAlias -Raw) -ne 'worker-three') { throw 'Worker alias did not upgrade.' }
    $WorkerBackups = @(Get-ChildItem -LiteralPath (Join-Path $InstallRoot 'backups') -Filter 'aip-execution.exe' -File -Recurse)
    if ($WorkerBackups.Count -ne 1 -or (Get-Content -LiteralPath $WorkerBackups[0].FullName -Raw) -ne 'worker-two') { throw 'Prior worker was not preserved.' }
    $UpdatedIdentity = Get-Content -LiteralPath $IdentityPath -Raw | ConvertFrom-Json
    if ($UpdatedIdentity.Executable -ne $WorkerAlias) { throw 'Execution identity still starts an old worker after upgrade.' }
    foreach($Name in @('Username','Domain','SID','CacheRoot','PasswordProtected')) {
        if($UpdatedIdentity.$Name -ne $Native[$Name]) { throw 'Upgrade changed provisioned identity facts.' }
    }
    if((Get-Acl -LiteralPath $IdentityPath).Sddl -ne $OriginalIdentitySddl) { throw 'Upgrade broadened identity configuration ACL.' }
    $IdentityBackups = @(Get-ChildItem -LiteralPath $StateRoot -Filter 'execution-identity.backup-*.json')
    if($IdentityBackups.Count -ne 1 -or (Get-FileHash -LiteralPath $IdentityBackups[0].FullName -Algorithm SHA256).Hash -ne $OriginalIdentityHash -or (Get-Acl -LiteralPath $IdentityBackups[0].FullName).Sddl -ne $OriginalIdentitySddl) {throw 'Protected identity rollback file was not preserved.'}
    $Fourth = New-TestCandidate 'v1.0.0-test.4' '4444444444444444444444444444444444444444' 'four' $true
    $UpdatedIdentity | Add-Member -NotePropertyName Password -NotePropertyValue 'fictional-invalid-plaintext'
    $UpdatedIdentity | ConvertTo-Json | Set-Content -LiteralPath $IdentityPath -Encoding utf8NoBOM
    $Rejected = $false
    try {
        & (Join-Path $PSScriptRoot 'install-aip-windows.ps1') -CandidateRoot $Fourth -InstallRoot $InstallRoot -CliAlias $CliAlias -ShortcutPath $Shortcut -ProductHome $ProductHome -UpdateUserPath:$false | Out-Null
    } catch {
        $Rejected = $_.Exception.Message -eq 'Execution identity must not contain a plaintext password.'
    }
    if(-not $Rejected -or (Get-Content -LiteralPath $WorkerAlias -Raw) -ne 'worker-three' -or (Get-Content -LiteralPath (Join-Path $InstallRoot 'current.json') -Raw | ConvertFrom-Json).version -ne 'v1.0.0-test.3') {throw 'Invalid identity configuration did not stop before publication.'}
    Write-Output "AIP install upgrade test passed"
} finally {
    if ($null -ne $DesktopProcess) {
        if (!$DesktopProcess.HasExited) {
            $DesktopProcess.StandardInput.WriteLine('exit')
            if (!$DesktopProcess.WaitForExit(5000)) { $DesktopProcess.Kill() }
        }
        $DesktopProcess.Dispose()
    }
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
