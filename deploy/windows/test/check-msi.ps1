# Checks the Windows installer sources without installing anything (CI, job agent-windows):
#   1. agent.wxs builds only as an x64 package, and the built MSI's tables say so;
#   2. the MDM and License Server MSIs stop an upgrade when the backup before it fails;
#   3. no MSI restarts the machine by itself, and a repair stops the services before the files;
#   4. an MDM upgrade keeps the installed version's package for Rollback, for administrators only,
#      and never through a link;
#   5. the MDM backup role's password works inside its URL, on new and on existing installs;
#   6. an MSI rollback stops the failed version's services and starts the installed version
#      again, and only reports success once that version answers ready with its own version.
#   7. before InstallFiles the updater state folder is locked to SYSTEM/Administrators (a link
#      is refused); recovery.ps1 ships in the package and the installer copies it beside
#      ProgramData with a SYSTEM startup task; recovery.ps1 keeps a healthy version, repairs at
#      most once per run from the registered product's cached package, and stops when unsure.
# Needs the WiX v4 tool (dotnet tool install --global wix --version 4.0.5) on PATH.
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSScriptRoot))
$script:fails = 0
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output ('ok   {0} = {1}' -f $label, $actual) }
    else { Write-Output ('FAIL {0} = {1} (want {2})' -f $label, $actual, $expected); $script:fails++ }
}
function Com($object, [string]$member, [object[]]$arguments, [string]$kind = 'InvokeMethod') {
    return $object.GetType().InvokeMember($member, $kind, $null, $object, $arguments)
}
function Column($db, [string]$sql) {
    $view = Com $db 'OpenView' @($sql)
    Com $view 'Execute' $null | Out-Null
    while ($record = Com $view 'Fetch' $null) { Com $record 'StringData' @(1) 'GetProperty' }
    Com $view 'Close' $null | Out-Null
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ('cdx-msi-check-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Path (Join-Path $tmp 'installer') | Out-Null
try {
    # --- agent MSI: the tables only, so a placeholder stands in for the exe -------------------
    Copy-Item (Join-Path $root 'agent-windows/installer/agent.wxs') (Join-Path $tmp 'installer')
    Set-Content -Path (Join-Path $tmp 'cendoryx-agent-windows.exe') -Value 'placeholder'
    Push-Location (Join-Path $tmp 'installer')
    try {
        $ErrorActionPreference = 'Continue'
        $x86 = (& wix build agent.wxs -o x86.msi 2>&1) -join "`n"
        Check 'agent.wxs refuses a build without -arch x64' ($LASTEXITCODE -ne 0 -and $x86 -match 'x64 package') True
        $built = (& wix build -arch x64 agent.wxs -o agent.msi 2>&1) -join "`n"
        $ErrorActionPreference = 'Stop'
        if ($LASTEXITCODE -ne 0) { throw "wix build -arch x64 failed: $built" }
    } finally { Pop-Location; $ErrorActionPreference = 'Stop' }

    $installer = New-Object -ComObject WindowsInstaller.Installer
    $msi = [string](Join-Path $tmp 'installer/agent.msi')
    $summary = Com $installer 'SummaryInformation' @($msi, 0) 'GetProperty'
    Check 'agent MSI template' (Com $summary 'Property' @(7) 'GetProperty') 'x64;1033'
    $db = Com $installer 'OpenDatabase' @($msi, 0)
    $attributes = @(Column $db 'SELECT `Attributes` FROM `Component`')
    Check 'every agent component is 64-bit' (@($attributes | Where-Object { -not ([int]$_ -band 256) }).Count) 0
    $ids = @(Column $db 'SELECT `ComponentId` FROM `Component`')
    Check 'the 32-bit component GUID is not reused' ($ids -contains '{63B94A6D-1B22-4E2D-9A6E-2F0A41C0D2B7}') False
    Check 'UpgradeCode unchanged' (Column $db "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='UpgradeCode'") '{688C0EA6-0FDE-4F5A-85DB-3B7804A476DD}'
    function Seq([string]$action) { [int](Column $db "SELECT ``Sequence`` FROM ``InstallExecuteSequence`` WHERE ``Action``='$action'") }
    $rep = Seq 'RemoveExistingProducts'
    Check 'old product removed inside the transaction, before the new one' ($rep -gt (Seq 'InstallInitialize') -and $rep -lt (Seq 'ProcessComponents')) True
    Check 'agent MSI never restarts by itself' (Column $db "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='REBOOT'") 'ReallySuppress'
    Check 'agent service stops and starts around a repair' ([int](Column $db 'SELECT `Event` FROM `ServiceControl`') -band 3) 3
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db)

    # --- server MSIs: the tables, built with placeholders for every file ----------------------
    $ErrorActionPreference = 'Continue'
    foreach ($ext in 'WixToolset.Util.wixext', 'WixToolset.UI.wixext') { & wix extension add -g "$ext/4.0.5" 2>&1 | Out-Null }
    $ErrorActionPreference = 'Stop'
    $stage = Join-Path $tmp 'stage'
    New-Item -ItemType Directory -Path $stage | Out-Null
    Set-Content (Join-Path $tmp 'files.wxs') '<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs"><Fragment><ComponentGroup Id="GeneratedFiles" /></Fragment></Wix>'
    $idPkgMsi = $null
    $packages = @(
        @{ Wxs = 'cendoryx-server.wxs'; Ui = 'ui.wxs'; Script = 'setup.ps1' }
        @{ Wxs = 'cendoryx-license-server.wxs'; Ui = 'ls-ui.wxs'; Script = 'setup-license-server.ps1' }
    )
    foreach ($package in $packages) {
        $name = $package.Wxs
        $source = Join-Path $root "deploy/windows/$name"
        foreach ($m in [regex]::Matches((Get-Content -Raw $source), 'Source="\$\(var\.Stage\)\\([^"]+)"')) {
            Set-Content -Path (Join-Path $stage $m.Groups[1].Value) -Value 'placeholder'
        }
        $out = [string](Join-Path $tmp "$name.msi")
        if ($name -eq 'cendoryx-server.wxs') { $idPkgMsi = $out }
        $ErrorActionPreference = 'Continue'
        $built = (& wix build -arch x64 -ext WixToolset.Util.wixext -ext WixToolset.UI.wixext -d Version=0.4.0 -d "Stage=$stage" -d "CaDll=$stage\VERSION" `
                $source (Join-Path $root "deploy/windows/$($package.Ui)") (Join-Path $tmp 'files.wxs') -o $out 2>&1) -join "`n"
        $ErrorActionPreference = 'Stop'
        if ($LASTEXITCODE -ne 0) { throw "wix build $name failed: $built" }
        $db = Com $installer 'OpenDatabase' @($out, 0)
        function Value([string]$sql) { [string](Column $db $sql) }
        function Condition([string]$action) { Value "SELECT ``Condition`` FROM ``InstallExecuteSequence`` WHERE ``Action``='$action'" }
        Check "$name never restarts by itself" (Value "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='REBOOT'") 'ReallySuppress'
        Check "$name always rewrites its unversioned files (a rollback-restored exe must not be skipped)" (Value "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='REINSTALLMODE'") 'amus'
        $actions = @(Column $db 'SELECT `Action` FROM `InstallExecuteSequence`')
        Check "$name schedules no restart" (@($actions -match 'Reboot').Count) 0
        $stop = Seq 'RunRepairStop'
        Check "$name repair stops the services before the files" ($stop -gt (Seq 'InstallInitialize') -and $stop -lt (Seq 'InstallFiles')) True
        Check "$name repair stop only on repair" (Condition 'RunRepairStop') 'Installed AND NOT (REMOVE~="ALL")'
        Check "$name repair starts them again" ((Condition 'RunSetup') -eq 'NOT (REMOVE~="ALL")' -and (Seq 'RunSetup') -gt (Seq 'InstallFiles')) True
        Check "$name failed repair starts them again" ((Condition 'RunRollbackStart') -eq '(WIX_UPGRADE_DETECTED OR Installed) AND NOT (REMOVE~="ALL")' -and (Seq 'RunRollbackStart') -lt $stop) True
        Check "$name failed repair does not uninstall" (Condition 'RunInstallRollback') 'NOT Installed AND NOT WIX_UPGRADE_DETECTED AND NOT (REMOVE~="ALL")'
        # The stop command is only parsed here: running it would stop this machine's services.
        $line = Value "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunRepairStop'"
        $command = [regex]::Match($line, '-Command "(.*)"$').Groups[1].Value
        $errors = $null
        [void][Management.Automation.Language.Parser]::ParseInput($command, [ref]$null, [ref]$errors)
        Check "$name repair stop command parses" ($command -ne '' -and -not $errors) True
        # MSI drops braces that hold a [Property], which would break the script block.
        Check "$name repair stop braces keep their text" ($command -notmatch '\{[^}]*\[') True
        $services = @([regex]::Matches((Get-Content -Raw (Join-Path $root "deploy/windows/$($package.Script)")), "(?m)^\`$(?:Pg|Updater)?Service = '([^']+)'") | ForEach-Object { $_.Groups[1].Value })
        $stopped = [regex]::Match($command, '^Stop-Service (.*?) -Force').Groups[1].Value -split ', '
        Check "$name repair stop names every service of $($package.Script)" (@($services | Where-Object { $stopped -notcontains $_ }).Count -eq 0 -and $services.Count -eq 3) True
        # A failed upgrade may still run the failed version's services from memory, and they hold
        # the executables Windows Installer has to restore. RunRollbackStop is scheduled after
        # InstallFiles so it runs on rollback before the files are restored; RunRollbackStart is
        # scheduled before it, so it runs after the restore and starts the installed version.
        # The database is never stopped.
        $seqStop = Seq 'RunRollbackStop'
        Check "$name rollback stop runs before the files are restored" ((Condition 'RunRollbackStop') -eq '(WIX_UPGRADE_DETECTED OR Installed) AND NOT (REMOVE~="ALL")' -and $seqStop -gt (Seq 'InstallFiles') -and $seqStop -lt (Seq 'RunSetup') -and (Seq 'RunRollbackStart') -lt $seqStop) True
        $line = Value "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunRollbackStop'"
        $command = [regex]::Match($line, '-Command "(.*)"$').Groups[1].Value
        $errors = $null
        [void][Management.Automation.Language.Parser]::ParseInput($command, [ref]$null, [ref]$errors)
        $stopLine = 'Stop-Service ' + $services[2] + ', ' + $services[1] + ' -Force'
        Check "$name rollback stop command parses" ($command -ne '' -and -not $errors) True
        Check "$name rollback stop braces keep their text" ($command -notmatch '\{[^}]*\[') True
        Check "$name rollback stop names the failed version's two services, not the database" ($command.StartsWith($stopLine) -and -not $command.Contains($services[0])) True
        $line = Value "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunRollbackStart'"
        Check "$name rollback start runs the installed script in start mode" ($line -match ('(?s)-File "\[INSTALLFOLDER\]' + [regex]::Escape($package.Script) + '" -Mode start$')) True
        # K10 boot recovery: the updater state folder is locked before InstallFiles (MSI code,
        # so an installed setup script from an older release cannot break it), and recovery.ps1
        # ships in the package so the installer can copy it beside ProgramData.
        Check "$name locks the updater state after the backup and before InstallFiles" ((Seq 'RunLockState') -gt (Seq 'RunPreUpgrade') -and (Seq 'RunLockState') -lt (Seq 'InstallFiles') -and (Seq 'InstallInitialize') -lt (Seq 'RunLockState')) True
        Check "$name locks the updater state on install, upgrade and repair, not removal" (Condition 'RunLockState') 'NOT (REMOVE~="ALL")'
        # Deferred WixQuietExec return=check has Type 3073 (ignore is 3137): a refused state
        # folder stops the installation before anything is replaced.
        Check "$name lock state action is checked (a refused folder stops the install)" ([string](Value "SELECT ``Type`` FROM ``CustomAction`` WHERE ``Action``='RunLockState'")) ([string](Value "SELECT ``Type`` FROM ``CustomAction`` WHERE ``Action``='RunSetup'")) True
        $line = Value "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunLockState'"
        $command = [regex]::Match($line, '-Command "(.*)"$').Groups[1].Value
        Check "$name lock state runs as MSI code in Windows PowerShell" (($command.Contains('ErrorActionPreference')) -and (-not ($command -match '-File ')) -and ($command -match 'New-Item -ItemType Directory -Force -Path')) True
        $errors = $null
        [void][Management.Automation.Language.Parser]::ParseInput($command, [ref]$null, [ref]$errors)
        Check "$name lock state command parses" ($command -ne '' -and -not $errors) True
        Check "$name lock state command has no MSI property brackets" ($command -notmatch '\[') True
        Check "$name lock state command refuses links and limits the state folder to SYSTEM/Admin" ($command -match 'ReparsePoint' -and $command.Contains('O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)')) True
        Check "$name lock state command is not the installed script (older releases lack the mode)" (-not ($command -match '-File ')) True
        Check "$name package ships recovery.ps1" (@(Column $db "SELECT ``FileName`` FROM ``File`` WHERE ``FileName``='recovery.ps1'").Count) 1
        $srcText = Get-Content -Raw (Join-Path $root "deploy/windows/$($package.Script)")
        Check "$name installer copies recovery.ps1 to ProgramData durably and registers a SYSTEM startup task" ([bool]($srcText -match '(?s)function EnsureRecoveryTask \{.*?\$dst = Join-Path \$RecoveryDir ''recovery\.ps1''.*?\[IO\.File\]::Replace\(\$tmp, \$dst, \[NullString\]::Value\).*?New-ScheduledTaskTrigger -AtStartup.*?UserId ''SYSTEM''.*?Register-ScheduledTask -TaskName \$RecoveryTask')) True
        Check "$name install and restore register the boot recovery task" ([regex]::Matches($srcText, '(?s)(EnsureRetentionTask\s+)?EnsureRecoveryTask\s+Start-Service \$Service').Count) 2
        # Uninstall must be the function that removes the SYSTEM recovery task and its copy: an
        # unrelated function (e.g. EnsureFirewall, called on install/upgrade/restore) must not,
        # or every upgrade deletes the boot task and its recovery.ps1. Structural scope first,
        # then behavior in the function harness below.
        $ast = [Management.Automation.Language.Parser]::ParseInput($srcText, [ref]$null, [ref]$null)
        function FnText([string]$fn) {
            $f = $ast.Find({ param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq $fn }, $true)
            if ($f) { return $f.Extent.Text } else { return '' }
        }
        $uninstallFn = FnText 'DoUninstall'
        $firewallFn = FnText 'EnsureFirewall'
        Check "$name DoUninstall removes the boot recovery task and its copy" ($uninstallFn -match '(?s)(?m)^\s*Unregister-ScheduledTask -TaskName \$RecoveryTask' -and $uninstallFn -match '(?s)(?m)^\s*Remove-Item -LiteralPath \$RecoveryDir') True
        Check "$name EnsureFirewall does not remove the boot recovery task or its copy" (-not ($firewallFn -match '\$RecoveryTask|\$RecoveryDir')) True
        $touching = @('DoInstall', 'DoRestore', 'DoPreUpgrade', 'DoRollbackStart') | Where-Object { $t = FnText $_; $t -and ($t -match '\$RecoveryTask|\$RecoveryDir') }
        Check "$name install/restore/preupgrade/start never touch the boot recovery task or its copy" (@($touching).Count) 0
        # The boot recovery task, MSI lock action and updater must agree on the state folder.
        # The lock command is "$r = Join-Path $env:ProgramData 'Root'; $d = Join-Path $r 'updater-state'";
        # the setup script has "$Root = Join-Path $env:ProgramData 'Root'" and "$StateDir = Join-Path $Root 'updater-state'".
        # $line loses the wxs line (a SetProperty can span lines); read the raw wxs for the lock command.
        $wxsText = Get-Content -Raw (Join-Path $root "deploy/windows/$name")
        $lockCmd = [regex]::Match($wxsText, '(?s)<SetProperty Id="RunLockState".*?Value="([^"]*)"').Groups[1].Value
        $lockData = @([regex]::Matches($lockCmd, 'Join-Path \$env:ProgramData ''([^'']+)''') | ForEach-Object { $_.Groups[1].Value } | Select-Object -First 1) + @([regex]::Match($lockCmd, 'Join-Path \$r ''([^'']+)''').Groups[1].Value)
        $taskState = [regex]::Match($srcText, '\$StateDir\s*=\s*Join-Path \$Root ''([^'']+)''').Groups[1].Value
        $rootChild = [regex]::Match($srcText, '\$Root\s*=\s*Join-Path \$env:ProgramData ''([^'']+)''').Groups[1].Value
        Check "$name boot task reads the state folder locked before InstallFiles" ($rootChild -ne '' -and $taskState -ne '' -and (($lockData -join '/') -eq "$rootChild/$taskState")) True
        if ($package.Script -eq 'setup-license-server.ps1') {
            Check "$name updater writes CENDORYX_UPDATER_STATE_DIR equal to the recovery StateDir" ([bool]($srcText -match '(?s)CENDORYX_UPDATER_STATE_DIR=\$StateDir')) True
        }
        if ($package.Script -eq 'setup.ps1') {
            Check "$name lock state folder is the updater default StateDir (ProgramData/Cendoryx/updater-state)" (($lockData -join '/') -eq 'Cendoryx/updater-state') True
        }
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($db)
    }

    # --- Test-MsiIdentity: exactly one [bool] from the real Windows Installer COM ------------
    # The built fixture MSI stands in as the cached package. Its identity is read here
    # independently with COM; Test-MsiIdentity must answer one [bool] for a matching package and
    # for each mismatching field, and must error on a file that is not an MSI (the caller turns
    # that into a refusal before any repair record is written). An array result (the old COM
    # null leak) fails here and is refused by the caller below.
    $idMsi = $idPkgMsi
    $idInst = New-Object -ComObject WindowsInstaller.Installer
    $idDb = Com $idInst 'OpenDatabase' @($idMsi, 0)
    $idUc = [string](Column $idDb "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='UpgradeCode'")
    $idPc = [string](Column $idDb "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='ProductCode'")
    $idVer = [string](Column $idDb "SELECT ``Value`` FROM ``Property`` WHERE ``Property``='ProductVersion'")
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($idDb)
    $idSi = Com $idInst 'SummaryInformation' @($idMsi, 0) 'GetProperty'
    $idRev = ([string](Com $idSi 'Property' @(9) 'GetProperty')).Trim('{}').ToUpperInvariant()
    function PackedGuid([string]$g) {
        $h = ($g -replace '[{}\-]', '').ToUpperInvariant()
        $a = -join ($h.Substring(0, 8).ToCharArray()[7..0])
        $b = -join ($h.Substring(8, 4).ToCharArray()[3..0])
        $c = -join ($h.Substring(12, 4).ToCharArray()[3..0])
        $t = ''
        for ($i = 16; $i -lt 32; $i += 2) { $t += [string]$h[$i + 1] + [string]$h[$i] }
        return $a + $b + $c + $t
    }
    $idBundle = PackedGuid $idPc
    $idPkg = PackedGuid ('{' + $idRev + '}')
    Set-Content (Join-Path $tmp 'identity-test.ps1') @'
param($Script, $Msi, $TestUpgradeCode, $TestBundleId, $TestVersion, $TestPackageCode)
. $Script
try {
    # TestUpgradeCode (not UpgradeCode): dot-sourcing recovery.ps1 resets its own $UpgradeCode param.
    $r = @(Test-MsiIdentity $Msi $TestUpgradeCode $TestBundleId $TestVersion $TestPackageCode)
    $val = if ($r.Count -eq 1 -and $r[0] -is [bool]) { [string]$r[0] } else { '-' }
    $kinds = ($r | ForEach-Object { if ($null -eq $_) { 'null' } else { $_.GetType().Name } }) -join ','
    "count=$($r.Count) bool=$val kinds=$kinds"
} catch { "error=$($_.Exception.Message)" }
'@
    $inert = Join-Path $tmp 'inert-package.msi'
    Set-Content -Path $inert -Value 'inert fixture, not an msi' -NoNewline
    $shellExe = (Get-Process -Id $PID).Path
    $idCases = @(
        @{ Name = 'matching identity is one true boolean'; Msi = $idMsi; Uc = $idUc; Bid = $idBundle; Ver = $idVer; Pkg = $idPkg; Want = 'count=1 bool=True kinds=Boolean' },
        @{ Name = 'wrong version is one false boolean'; Msi = $idMsi; Uc = $idUc; Bid = $idBundle; Ver = '9.9.9'; Pkg = $idPkg; Want = 'count=1 bool=False kinds=Boolean' },
        @{ Name = 'wrong package revision is one false boolean'; Msi = $idMsi; Uc = $idUc; Bid = $idBundle; Ver = $idVer; Pkg = 'AABBCCDDEEFF00112233445566778899'; Want = 'count=1 bool=False kinds=Boolean' },
        @{ Name = 'wrong product code is one false boolean'; Msi = $idMsi; Uc = $idUc; Bid = '00000000000000000000000000000000'; Ver = $idVer; Pkg = $idPkg; Want = 'count=1 bool=False kinds=Boolean' },
        @{ Name = 'wrong upgrade code is one false boolean'; Msi = $idMsi; Uc = '{00000000-0000-0000-0000-000000000000}'; Bid = $idBundle; Ver = $idVer; Pkg = $idPkg; Want = 'count=1 bool=False kinds=Boolean' },
        @{ Name = 'not an MSI is an error, not a boolean'; Msi = $inert; Uc = $idUc; Bid = $idBundle; Ver = $idVer; Pkg = $idPkg; Want = 'error' }
    )
    foreach ($c in $idCases) {
        $out = (& $shellExe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'identity-test.ps1') -Script (Join-Path $root 'deploy/windows/recovery.ps1') -Msi $c.Msi -TestUpgradeCode $c.Uc -TestBundleId $c.Bid -TestVersion $c.Ver -TestPackageCode $c.Pkg) -join "`n"
        $got = if ($c.Want -eq 'error') { if ($out -match '^error=') { 'error' } else { $out } } else { $out }
        Check "identity: $($c.Name)" $got $c.Want
    }


    # --- server MSIs: a failed pre-upgrade backup stops the upgrade ---------------------------
    foreach ($name in 'cendoryx-server.wxs', 'cendoryx-license-server.wxs') {
        [xml]$wxs = Get-Content -Raw (Join-Path $root "deploy/windows/$name")
        $ca = $wxs.SelectNodes("//*[local-name()='CustomAction'][@Id='RunPreUpgrade']")
        Check "$name RunPreUpgrade return code" $ca[0].Return 'check'
        $step = $wxs.SelectNodes("//*[local-name()='Custom'][@Action='RunPreUpgrade']")
        Check "$name RunPreUpgrade only on upgrade" $step[0].Condition 'WIX_UPGRADE_DETECTED AND NOT (REMOVE~="ALL")'
    }

    # The MDM command line itself, run against a stand-in setup.ps1: its exit code and message.
    [xml]$wxs = Get-Content -Raw (Join-Path $root 'deploy/windows/cendoryx-server.wxs')
    $line = $wxs.SelectNodes("//*[local-name()='SetProperty'][@Id='RunPreUpgrade']")[0].Value
    $app = Join-Path $tmp 'Program Files\Cendoryx'
    $log = Join-Path $tmp 'Cendoryx\logs\setup.log'
    New-Item -ItemType Directory -Force -Path $app, (Split-Path -Parent $log) | Out-Null
    $line = $line.Replace('[System64Folder]', [Environment]::SystemDirectory + '\').Replace('[INSTALLFOLDER]', "$app\")
    if ($line -notmatch '^"([^"]+)"\s+(.*)$') { throw "unexpected RunPreUpgrade command line: $line" }
    $exe = $Matches[1]; $arguments = $Matches[2]
    $programData = $env:ProgramData
    try {
        $env:ProgramData = $tmp
        foreach ($rc in 0, 1) {
            Set-Content -Path (Join-Path $app 'setup.ps1') -Value "param([string]`$Mode) exit $rc"
            $p = Start-Process -FilePath $exe -ArgumentList $arguments -Wait -PassThru -NoNewWindow -RedirectStandardOutput (Join-Path $tmp 'out.txt')
            Check "pre-upgrade command exit code when setup.ps1 exits $rc" $p.ExitCode $rc
            Check "stop message logged when setup.ps1 exits $rc" ([bool]((Test-Path $log) -and (Select-String -Path $log -Pattern 'update was stopped' -Quiet))) ([bool]$rc)
        }
    } finally { $env:ProgramData = $programData }

    # --- MDM: the upgrade keeps the installed version's package for Rollback --------------------
    # The command as Windows Installer itself formats it, so a property inside braces or a stray
    # square bracket shows. HKLM is swapped for a throwaway key: nothing installed is read.
    $msiPath = [string](Join-Path $tmp 'cendoryx-server.wxs.msi')   # built above, Version 0.4.0
    $session = Com $installer 'OpenPackage' @($msiPath, 1)
    foreach ($p in @{ INSTALLFOLDER = "$app\"; System64Folder = [Environment]::SystemDirectory + '\' }.GetEnumerator()) {
        [void]$session.GetType().InvokeMember('Property', 'SetProperty', $null, $session, @($p.Key, $p.Value))
    }
    $db = Com $session 'Database' $null 'GetProperty'
    $record = Com $installer 'CreateRecord' @(1)
    [void]$record.GetType().InvokeMember('StringData', 'SetProperty', $null, $record, @(0, [string](Column $db "SELECT ``Target`` FROM ``CustomAction`` WHERE ``Action``='SetRunPreUpgrade'")))
    $formatted = [string](Com $session 'FormatRecord' @($record))
    foreach ($o in $record, $db, $session) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($o) }
    # Stand-ins for what an unelevated test cannot touch: the Windows Installer records (a key
    # under HKCU), Windows\Installer (a folder here) and the owner of the locked cache (this
    # user instead of Administrators). The rights themselves are really set.
    $records = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Installer\'
    $lock = 'O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)'
    [xml]$server = Get-Content -Raw (Join-Path $root 'deploy/windows/cendoryx-server.wxs')
    $hex = ([guid]$server.Wix.Package.UpgradeCode).ToString('N').ToUpper()
    function Reversed([string]$text) { $c = $text.ToCharArray(); [array]::Reverse($c); -join $c }
    $packed = (Reversed $hex.Substring(0, 8)) + (Reversed $hex.Substring(8, 4)) + (Reversed $hex.Substring(12, 4))
    for ($i = 16; $i -lt 32; $i += 2) { $packed += Reversed $hex.Substring($i, 2) }
    Check 'the command looks the product up by its UpgradeCode' ($formatted.Contains("UpgradeCodes\$packed")) True
    Check 'the command locks the cache to SYSTEM and Administrators' ($formatted.Contains($lock)) True
    $key = 'HKCU:\Software\CendoryxMsiCheck-' + [guid]::NewGuid().ToString('N')
    $me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    if ($formatted -notmatch '^"([^"]+)"\s+(.*)$') { throw "unexpected formatted command line: $formatted" }
    $exe = $Matches[1]
    $arguments = $Matches[2].Replace($records, "$key\").Replace('$env:SystemRoot', "'$tmp\Windows'")
    $data = Join-Path $tmp 'Cendoryx\data'
    $cache = Join-Path $data 'updater-cache'
    $elsewhere = Join-Path $tmp 'elsewhere'
    $windows = Join-Path $tmp 'Windows\Installer'
    New-Item -ItemType Directory -Force -Path $windows | Out-Null
    $package = Join-Path $windows '1a2b3c.msi'
    Set-Content $package 'the installed package' -NoNewline
    function Product([string]$id, [string]$version, [string]$local, [bool]$ours = $true, [string]$name = 'Cendoryx Server') {
        $k = "$key\UserData\S-1-5-18\Products\$id\InstallProperties"
        New-Item -Path $k -Force | Out-Null
        foreach ($v in @{ DisplayName = $name; DisplayVersion = $version; LocalPackage = $local }.GetEnumerator()) {
            Set-ItemProperty -Path $k -Name $v.Key -Value $v.Value
        }
        if ($ours) {
            if (-not (Test-Path "$key\UpgradeCodes\$packed")) { New-Item -Path "$key\UpgradeCodes\$packed" -Force | Out-Null }
            Set-ItemProperty -Path "$key\UpgradeCodes\$packed" -Name $id -Value ''
        }
    }
    # Removes a link without ever going through it.
    function Unlink([string]$path) {
        $item = Get-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
        if ($item -and ($item.Attributes -match 'ReparsePoint')) { $item.Delete() }
    }
    function Files([string]$folder) {
        foreach ($v in '0.2.0', '0.3.0', '0.4.0') { Set-Content (Join-Path $folder "cendoryx-server-$v-x64.msi") "old $v" -NoNewline }
        Set-Content (Join-Path $folder 'mine.msi') 'mine' -NoNewline
    }
    function Snapshot([string]$folder) {
        $list = Get-ChildItem -LiteralPath $folder -Force -Recurse | Sort-Object FullName | ForEach-Object {
            if ($_.PSIsContainer) { $_.FullName } else { $_.FullName + '=' + (Get-Content -Raw -LiteralPath $_.FullName) }
        }
        return (@($list) + (Get-Acl -LiteralPath $folder).Sddl) -join ';'
    }
    function Upgrade([string]$installed, [int]$backup = 0, [scriptblock]$plant = $null, [string]$sddl = "O:${me}D:PAI(A;OICI;FA;;;$me)(A;OICI;FA;;;SY)") {
        Unlink (Join-Path $cache 'cendoryx-server-0.3.0-x64.msi'); Unlink $cache; Unlink $data
        Remove-Item -Recurse -Force $data, $elsewhere -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force -Path $cache, $elsewhere | Out-Null
        Files $cache
        Set-Content (Join-Path $app 'VERSION') $installed -NoNewline
        Set-Content -Path (Join-Path $app 'setup.ps1') -Value "param([string]`$Mode) exit $backup"
        Set-Content -Path $log -Value ''
        if ($plant) { & $plant }
        $script:before = Snapshot $elsewhere
        $line = $arguments.Replace($lock, $sddl)
        $p = Start-Process -FilePath $exe -ArgumentList $line -PassThru -NoNewWindow -RedirectStandardOutput (Join-Path $tmp 'out.txt')
        $null = $p.Handle   # Windows PowerShell 5.1 loses the exit code without it
        if (-not $p.WaitForExit(120000)) { $p.Kill(); throw 'the RunPreUpgrade command did not end' }
        return $p.ExitCode
    }
    function Cached { (@(Get-ChildItem -LiteralPath $cache -Force | Sort-Object Name | ForEach-Object Name) -join ' ') }
    function Skipped([string]$label, [int]$code, [string]$expected) {
        Check "${label}: the upgrade goes on" $code 0
        Check "${label}: the cache is left alone" (Cached) $expected
        Check "${label}: logged" ([bool](Select-String -Path $log -Pattern 'Rollback will not be offered' -Quiet)) True
    }
    $all = 'cendoryx-server-0.2.0-x64.msi cendoryx-server-0.3.0-x64.msi cendoryx-server-0.4.0-x64.msi mine.msi'
    $programData = $env:ProgramData
    try {
        $env:ProgramData = $tmp
        Product 'B' '0.3.0' $package
        Product 'A' '0.3.0' (Join-Path $windows 'other-product.msi') $false 'Cendoryx License Server'

        $open = {
            $acl = Get-Acl -LiteralPath $cache
            $acl.AddAccessRule((New-Object Security.AccessControl.FileSystemAccessRule('Everyone', 'Modify', 'ContainerInherit, ObjectInherit', 'None', 'Allow')))
            Set-Acl -LiteralPath $cache -AclObject $acl
        }
        Check 'upgrade exit code' (Upgrade '0.3.0' 0 $open) 0
        Check 'only the installed and the new version stay' (Cached) 'cendoryx-server-0.3.0-x64.msi cendoryx-server-0.4.0-x64.msi mine.msi'
        Check 'the kept package is the Windows Installer copy' ((Get-FileHash (Join-Path $cache 'cendoryx-server-0.3.0-x64.msi')).Hash) ((Get-FileHash $package).Hash)
        $rights = (Get-Acl -LiteralPath $cache).Sddl
        Check 'a right planted on the cache is gone' ($rights -match ';WD\)') False
        Check 'the cache no longer inherits' ((Get-Acl -LiteralPath $cache).AreAccessRulesProtected) True

        Check 'a failed backup exit code' (Upgrade '0.3.0' 1) 1
        Check 'a failed backup leaves the cache' (Cached) $all
        Check 'same version exit code' (Upgrade '0.4.0') 0
        Check 'the same version leaves the cache' (Cached) $all

        $code = Upgrade '0.3.0' 0 { Remove-Item -Recurse -Force $cache; Files $elsewhere; New-Item -ItemType Junction -Path $cache -Target $elsewhere | Out-Null }
        Check 'updater-cache is a link: the upgrade goes on' $code 0
        Check 'updater-cache is a link: its target is untouched' (Snapshot $elsewhere) $before
        $code = Upgrade '0.3.0' 0 {
            Remove-Item -Recurse -Force $data
            New-Item -ItemType Directory -Path (Join-Path $elsewhere 'updater-cache') | Out-Null
            Files (Join-Path $elsewhere 'updater-cache')
            New-Item -ItemType Junction -Path $data -Target $elsewhere | Out-Null
        }
        Check 'data is a link: the upgrade goes on' $code 0
        Check 'data is a link: its target is untouched' (Snapshot $elsewhere) $before
        $code = Upgrade '0.3.0' 0 {
            Remove-Item (Join-Path $cache 'cendoryx-server-0.3.0-x64.msi')
            New-Item -ItemType Junction -Path (Join-Path $cache 'cendoryx-server-0.3.0-x64.msi') -Target $elsewhere | Out-Null
        }
        Check 'a link under the package name: the upgrade goes on' $code 0
        Check 'a link under the package name: its target is untouched' (Snapshot $elsewhere) $before

        Skipped 'the rights cannot be set' (Upgrade '0.3.0' 0 $null 'not a descriptor') $all
        Skipped 'VERSION is not a version' (Upgrade '0.3.0\..\x') $all
        Product 'B' '0.3.0' (Join-Path $tmp 'out.txt')
        Skipped 'a package outside Windows\Installer' (Upgrade '0.3.0') $all
        Product 'B' '0.3.0' (Join-Path $windows 'gone.msi')
        Skipped 'a missing package' (Upgrade '0.3.0') $all
        Remove-Item "$key\UpgradeCodes" -Recurse
        Product 'B' '0.3.0' $package $false
        Skipped 'a product with another UpgradeCode' (Upgrade '0.3.0') $all
        Product 'B' '0.3.0' $package
        # A destination that cannot be replaced stands for any failed copy.
        $script:held = $null
        $code = Upgrade '0.3.0' 0 { $script:held = [IO.File]::Open((Join-Path $cache 'cendoryx-server-0.3.0-x64.msi'), 'Open', 'Read', 'None') }
        $script:held.Dispose()
        Skipped 'a failed copy' $code $all
    } finally {
        $env:ProgramData = $programData
        Unlink (Join-Path $cache 'cendoryx-server-0.3.0-x64.msi'); Unlink $cache; Unlink $data
        Remove-Item -Recurse -Force $key -ErrorAction SilentlyContinue
    }

    # Its rights in setup.ps1: icacls /setowner needs elevation, so the calls are recorded.
    # A link planted by the service goes, and what it points at stays.
    Set-Content (Join-Path $tmp 'acl.ps1') @'
param($Script)
. $Script
function Exec([string]$file, [string[]]$arguments) { "$file $($arguments -join ' ')" | Add-Content (Join-Path $Root 'icacls.txt') }
$elsewhere = Join-Path $Root 'elsewhere'
$cache = Join-Path $DataDir 'updater-cache'
New-Item -ItemType Directory -Force -Path $elsewhere, $DataDir | Out-Null
Set-Content (Join-Path $elsewhere 'keep.txt') 'x'
New-Item -ItemType Junction -Path $cache -Target $elsewhere | Out-Null
SecureMsiCache
"link=$([bool]((Get-Item $cache -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) target=$(Test-Path (Join-Path $elsewhere 'keep.txt'))"
Set-Content (Join-Path $cache 'a.msi') 'x'
New-Item -ItemType Junction -Path (Join-Path $cache 'b.msi') -Target $elsewhere | Out-Null
SecureMsiCache
"inner=$(Test-Path (Join-Path $cache 'b.msi')) target=$(Test-Path (Join-Path $elsewhere 'keep.txt'))"
Get-Content (Join-Path $Root 'icacls.txt')
'@
    $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'acl-root'
    try { $acl = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'acl.ps1') -Script (Join-Path $root 'deploy\windows\setup.ps1')) -join "`n" }
    finally { Remove-Item Env:CENDORYX_SETUP_TEST_ROOT }
    Check 'a planted link is replaced, its target kept' ($acl -match 'link=False target=True') True
    Check 'a link inside the cache goes, its target kept' ($acl -match 'inner=False target=True') True
    Check 'rights planted on the folder are reset first' ($acl -match 'updater-cache /reset /L\n[^\n]*updater-cache /inheritance:r') True
    Check 'the cache is for SYSTEM and Administrators only' ($acl -match 'updater-cache /inheritance:r /grant:r \*S-1-5-18:\(OI\)\(CI\)F /grant:r \*S-1-5-32-544:\(OI\)\(CI\)F(\n|$)') True
    Check 'files already there lose their own rights' ($acl -match 'updater-cache\\\* /reset') True
    Check 'no rights change walks into a folder' ($acl -match ' /T( |\n|$)') False
    Check 'SecureFiles secures the cache' ([bool]((Get-Content -Raw (Join-Path $root 'deploy/windows/setup.ps1')) -match '(?s)function SecureFiles \{.*?\n    SecureMsiCache\r?\n')) True

    # The backup role's password goes into a URL, where '/' ends the host part. A new install
    # makes one without; an install that holds one is repaired when setup.ps1 runs over it.
    Set-Content (Join-Path $tmp 'backup.ps1') @'
param($Script)
. $Script
$App = Join-Path $Root 'app'
New-Item -ItemType Directory -Force -Path (Join-Path $App 'migrations') | Out-Null
function Psql { }
function Scalar { '1' }
function PsqlPassword { }
$pwFile = Join-Path $Root 'backup-role.pw'
$bad = 0
foreach ($i in 1..20) {
    Remove-Item $pwFile -ErrorAction SilentlyContinue
    Migrate 'x' | Out-Null
    if ((Get-Content $pwFile -Raw) -notmatch '^[A-Za-z0-9]{32}$') { $bad++ }
}
"fresh=$bad"
foreach ($case in @{ Name = 'upgrade'; Role = 'ab/cd+ef=gh'; Conf = 'ab/cd+ef=gh' }, @{ Name = 'restore'; Role = 'thisServer1'; Conf = 'ab/otherServer=' }) {
    [IO.File]::WriteAllText($pwFile, $case.Role)
    [IO.File]::WriteAllText($Conf, "CENDORYX_DATABASE_URL=postgres://cendoryx_app:apppw@127.0.0.1:$PgPort/cendoryx?sslmode=disable`r`nCENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup:$($case.Conf)@127.0.0.1:$PgPort/cendoryx?sslmode=disable`r`nCENDORYX_MASTER_KEY=a/b+c=`r`n")
    & icacls.exe $Conf /grant '*S-1-1-0:(R)' | Out-Null
    SyncBootstrap | Out-Null
    $text = Get-Content -Raw $Conf
    $url = [regex]::Match($text, '(?m)^CENDORYX_BACKUP_DATABASE_URL=(\S+)').Groups[1].Value
    $ok = $false
    try { $u = [uri]$url; $ok = ([uri]::UnescapeDataString($u.UserInfo) -ceq "cendoryx_backup:$($case.Role)") -and $u.Host -eq '127.0.0.1' } catch { }
    $other = $text.Contains('CENDORYX_MASTER_KEY=a/b+c=') -and $text.Contains('cendoryx_app:apppw@')
    $left = Test-Path ($Conf + '.new')
    $rights = (Get-Acl $Conf).Sddl.Contains(';WD)')
    "$($case.Name)=$ok other=$other leftover=$left rights=$rights"
}
'@
    $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'backup-root'
    New-Item -ItemType Directory -Force -Path $env:CENDORYX_SETUP_TEST_ROOT | Out-Null
    try { $pw = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'backup.ps1') -Script (Join-Path $root 'deploy\windows\setup.ps1')) -join "`n" }
    finally { Remove-Item Env:CENDORYX_SETUP_TEST_ROOT }
    Check 'new backup role passwords are URL safe' ($pw -match 'fresh=0(\n|$)') True
    foreach ($case in 'upgrade', 'restore') {
        Check "${case}: the backup URL holds the role's password, encoded; the rest and the file's rights stay" ($pw -match "$case=True other=True leftover=False rights=True") True
    }

    # A failing backup now stops the upgrade, so it must not fail by itself: an empty data
    # folder, in a fresh Windows PowerShell 5.1 as the MSI starts it.
    $zip = Join-Path $tmp 'empty-data.zip'
    $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'setup-root'
    try {
        $ErrorActionPreference = 'Continue'
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -Command ". '$root\deploy\windows\setup.ps1'; CompressDataDir '$zip'" 2>&1 | Out-Null
    } finally { $ErrorActionPreference = 'Stop'; Remove-Item Env:CENDORYX_SETUP_TEST_ROOT }
    Check 'the backup handles an empty data folder' (Test-Path $zip) True

    # A password with quotes or backslashes is masked in every form psql may quote it back.
    Set-Content (Join-Path $tmp 'mask.ps1') @'
param($Script)
. $Script
$pw = "Zq'7\kW9"
$script:Secrets += $pw
$doubled = $pw.Replace("'", "''")
SanitizeLog "LINE 1: ...ASSWORD E'$($doubled.Replace('\', '\\'))' x; '$doubled'; raw $pw; ALTER ROLE r PASSWORD 'Zq''other'; end"
'@
    foreach ($name in 'setup.ps1', 'setup-license-server.ps1') {
        $env:CENDORYX_SETUP_TEST_ROOT = Join-Path $tmp 'setup-root'
        $env:CENDORYX_LS_TEST_ROOT = Join-Path $tmp 'ls-root'
        try { $masked = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'mask.ps1') -Script (Join-Path $root "deploy\windows\$name")) -join "`n" }
        finally { Remove-Item Env:CENDORYX_SETUP_TEST_ROOT, Env:CENDORYX_LS_TEST_ROOT }
        Check "$name masks a password with quotes" ($masked -match 'end$' -and $masked -notmatch 'Zq|kW9|other') True
    }

    # --- MSI rollback (-Mode start): the failed version's services do not stay running --------
    # The services are a table, the server's HTTP answers are canned, and Start-Sleep does not
    # wait, so the unhealthy and never-ready cases run in a moment. Nothing installed is touched.
    Set-Content (Join-Path $tmp 'rollback.ps1') @'
param($Script, [string]$State, [int]$ListenAt)
$ErrorActionPreference = 'Stop'
. $Script
$App = Join-Path $Root 'app'
New-Item -ItemType Directory -Force -Path $App | Out-Null
Set-Content -Path (Join-Path $App 'VERSION') -Value '0.6.0-uji' -NoNewline
if ($Script -like '*license-server*') { $line = "CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:$ListenAt" } else { $line = "CENDORYX_LISTEN_ADDR=0.0.0.0:$ListenAt" }
Set-Content -Path $Conf -Value $line
$script:svc = @{ $PgService = 'Running'; $Service = 'Running'; $UpdaterService = 'Running' }
$script:ready = $true
$script:serving = '0.6.0-uji'
$script:afterReady = $true
$script:afterServing = '0.6.0-uji'
switch ($State) {
    'unhealthy' { $script:ready = $false; $script:serving = '0.6.1-uji' }
    'mismatch' { $script:ready = $false; $script:serving = '0.6.1-uji'; $script:afterReady = $true; $script:afterServing = '0.6.1-uji' }
    'notready' { $script:ready = $false; $script:serving = '0.6.1-uji'; $script:afterReady = $false }
    'stopped' { $script:svc[$Service] = 'Stopped'; $script:svc[$UpdaterService] = 'Stopped'; $script:ready = $false; $script:serving = '0.6.1-uji' }
    'pgstopped' { $script:svc[$PgService] = 'Stopped'; $script:svc[$Service] = 'Stopped'; $script:svc[$UpdaterService] = 'Stopped'; $script:ready = $false; $script:serving = '0.6.1-uji' }
}
$script:calls = New-Object Collections.ArrayList
$script:waited = $false
function Get-Service { param([string]$Name) if ($script:svc.ContainsKey($Name)) { [pscustomobject]@{ Name = $Name; Status = $script:svc[$Name] } } }
function Stop-Service { param([string]$Name, [switch]$Force) [void]$script:calls.Add("stop $Name"); $script:svc[$Name] = 'Stopped' }
function Start-Service { param([string]$Name) [void]$script:calls.Add("start $Name"); $script:svc[$Name] = 'Running'; if ($Name -eq $Service) { $script:ready = $script:afterReady; $script:serving = $script:afterServing } }
function WaitPostgres { $script:waited = $true }
function Start-Sleep { param($Seconds) }
function Invoke-WebRequest {
    param([Parameter(Position = 0)][string]$Uri, [switch]$UseBasicParsing, [int]$TimeoutSec)
    if (-not $script:ready) { throw 'The remote server returned an error: (503) Service Unavailable.' }
    if ($Uri -like '*/readyz') { return [pscustomobject]@{ StatusCode = 200; Content = '{"status":"ready"}' } }
    if ($Uri -like '*/v1/version') { return [pscustomobject]@{ StatusCode = 200; Content = ('{"version":"' + $script:serving + '"}') } }
    throw "unexpected request $Uri"
}
$script:failure = ''
try { DoRollbackStart } catch { $script:failure = $_.Exception.Message }
"calls=$($script:calls -join ',')"
"waited=$($script:waited)"
"error=$($script:failure)"
"svc=$Service|$PgService|$UpdaterService"
"log=$((Get-Content -Path $LogFile -ErrorAction SilentlyContinue) -join ' | ')"
'@
    foreach ($case in @(@{ Script = 'setup.ps1'; Env = 'CENDORYX_SETUP_TEST_ROOT'; Port = 18080; Tag = 'MDM' }, @{ Script = 'setup-license-server.ps1'; Env = 'CENDORYX_LS_TEST_ROOT'; Port = 18081; Tag = 'License Server' })) {
        $text = Get-Content -Raw (Join-Path $root "deploy/windows/$($case.Script)")
        Check "$($case.Tag): start mode runs the rollback check" ([bool]($text -match '(?m)^\s*''start'' \{ DoRollbackStart \}\s*$')) True
        $rbRoot = Join-Path $tmp ('rollback-' + $case.Tag.Replace(' ', ''))
        New-Item -ItemType Directory -Force -Path $rbRoot | Out-Null
        foreach ($state in 'unhealthy', 'healthy', 'stopped', 'pgstopped', 'mismatch', 'notready') {
            Remove-Item (Join-Path $rbRoot 'logs\setup.log') -Force -ErrorAction SilentlyContinue
            Set-Item -Path "Env:$($case.Env)" -Value $rbRoot
            try { $out = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'rollback.ps1') -Script (Join-Path $root "deploy/windows/$($case.Script)") -State $state -ListenAt $case.Port) -join "`n" }
            finally { Remove-Item "Env:$($case.Env)" }
            $calls = [regex]::Match($out, '(?m)^calls=(.*)$').Groups[1].Value
            $waited = [regex]::Match($out, '(?m)^waited=(.*)$').Groups[1].Value
            $errorText = [regex]::Match($out, '(?m)^error=(.*)$').Groups[1].Value
            $logText = [regex]::Match($out, '(?m)^log=(.*)$').Groups[1].Value
            $svc, $pg, $upd = ([regex]::Match($out, '(?m)^svc=(.*)$').Groups[1].Value -split '\|')
            $restart = "stop $upd,stop $svc,start $svc,start $upd"
            $who = 'Cendoryx'; if ($case.Tag -ne 'MDM') { $who = 'License Server' }
            $okLine = "rollback: $who 0.6.0-uji is answering on port $($case.Port)"
            $label = "$($case.Tag): rollback $state"
            switch ($state) {
                'unhealthy' {
                    Check "$label stops the failed services and starts the installed version" $calls $restart
                    Check "$label verifies health and version before reporting recovery" ($errorText -eq '' -and $logText -match [regex]::Escape($okLine)) True
                }
                'healthy' {
                    Check "$label leaves a healthy installed version alone" $calls ''
                    Check "$label reports the running version" ($errorText -eq '' -and $logText -match [regex]::Escape($okLine)) True
                }
                'stopped' {
                    Check "$label starts services a failed migration left stopped" $calls "start $svc,start $upd"
                    Check "$label reports the running version" ($errorText -eq '' -and $logText -match [regex]::Escape($okLine)) True
                }
                'pgstopped' {
                    Check "$label starts the database before the services" $calls "start $pg,start $svc,start $upd"
                    Check "$label waits for the database and reports the version" ($waited -eq 'True' -and $errorText -eq '' -and $logText -match [regex]::Escape($okLine)) True
                }
                'mismatch' {
                    Check "$label does not report another version as recovered" ($calls -eq $restart -and $errorText -match 'reports version 0\.6\.1-uji, but 0\.6\.0-uji is installed' -and $logText -notmatch 'answering') True
                }
                'notready' {
                    Check "$label fails when the restored server never answers ready" ($calls -eq $restart -and $errorText -match "is not ready after the restart" -and $logText -match 'ERROR rollback: .*is not ready after the restart') True
                }
            }
        }
    }
    # --- Boot recovery (recovery.ps1): verdicts, bounded wait, at-most-once repair -----------
    # Dot-sourced with the real functions; only the Windows callers a non-elevated test cannot
    # use are hooked (service status, ready probe, msiexec repair, MSI idle, and trusting the
    # test user as the owner of the scratch state folder, the way Administrators owns the real
    # one). The package lookup uses a scratch registry root. Nothing installed is touched.
    $rec = Join-Path $root 'deploy/windows/recovery.ps1'
    $recText = Get-Content -Raw $rec
    $errors = $null
    [void][Management.Automation.Language.Parser]::ParseFile($rec, [ref]$null, [ref]$errors)
    Check 'recovery.ps1 parses' (-not $errors) True
    Check 'recovery.ps1 holds the mutex the updater waits on' ($recText.Contains('Global\CendoryxUpdaterState') -and (Get-Content -Raw (Join-Path $root 'server/internal/updater/state_lock_windows.go')).Contains('Global\CendoryxUpdaterState')) True
    Check 'recovery.ps1 waits for Windows Installer before acting' ($recText.Contains('Global\_MSIExecute') -and $recText.Contains('if (-not (Wait-MsiIdle $MsiWaitSeconds))')) True
    Check 'recovery.ps1 records the repair before running msiexec /fa' ([bool]($recText -match '(?s)Write-DurableFile \(Join-Path \$StateDir ''recovery-repair\.json''\).*\n\s*Write-RecoveryLog \$Root \("run \{0\}: repairing.*\n\s*\$code = Invoke-MsiRepair')) True
    Check 'recovery.ps1 never restores a database or deletes data' (-not ($recText -match 'pg_restore|restoreDB|DROP DATABASE|Remove-Item[^\n]*\\data')) True

    Set-Content (Join-Path $tmp 'recovery-test.ps1') @'
param($Script, $ScenarioFile, $TestRoot)
$ErrorActionPreference = 'Stop'
$Scenario = Get-Content -Raw -LiteralPath $ScenarioFile | ConvertFrom-Json
. $Script
$Root = $TestRoot
$StateDir = Join-Path $Root 'updater-state'
$script:calls = New-Object Collections.ArrayList
$script:repairRan = $false
$script:svc = @{ 'CendoryxPostgreSQL' = $(if ($Scenario.PgStuck) { 'Stopped' } else { 'Running' }); 'Cendoryx' = 'Stopped' }
$script:repairCode = if ($Scenario.RepairCode) { [int]$Scenario.RepairCode } else { 0 }
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$script:RegId = 'CdxRecTest' + [guid]::NewGuid().ToString('N')
$script:InstallerRegRoot = 'HKCU:\Software\' + $script:RegId + '\'
$script:InstallerDir = Join-Path $Root 'Windows\Installer'
# Stand-ins a non-elevated host cannot make for real: a reparse-point entry and a package owned
# by another account. They shadow the cmdlets the recovery lookup calls; the real files stay.
$script:OrigOwnerSid = ${function:Get-OwnerSid}
if ($Scenario.ReparseCandidate -or $Scenario.ForeignCandidate) {
    function Get-ChildItem {
        param([string]$LiteralPath, [string]$Filter, [switch]$File, [switch]$Force)
        $list = @(Microsoft.PowerShell.Management\Get-ChildItem -LiteralPath $LiteralPath -Filter $Filter -Force | Where-Object { $_.PSIsContainer -eq $false })
        if ($Scenario.ReparseCandidate) { $list += [pscustomobject]@{ FullName = (Join-Path $LiteralPath '0reparse.msi'); Attributes = [IO.FileAttributes]'Archive, ReparsePoint' } }
        if ($Scenario.ForeignCandidate) { $list += [pscustomobject]@{ FullName = (Join-Path $LiteralPath '0foreign.msi'); Attributes = [IO.FileAttributes]'Archive' } }
        return @($list | Sort-Object FullName)
    }
}
if ($Scenario.ForeignCandidate) {
    function Get-OwnerSid([string]$Path) {
        if ((Split-Path -Leaf $Path) -eq '0foreign.msi') { return 'S-1-5-21-9999999999-1-2-3' }
        return (& $script:OrigOwnerSid $Path)
    }
}
$script:TestHooks = @{
    TrustedOwner = $me
    Identity = {
        param($p, $uc, $bid, $ver, $pc)
        if ($Scenario.BadPath -and $p -ne $Scenario.BadPath) { return (-not [bool]$Scenario.CandidateBadIdentity) }
        if ($Scenario.BadIdentity -and $p -eq $Scenario.BadPath) { return $false }
        if ($Scenario.BadPath -and $p -eq $Scenario.BadPath) { throw 'Windows Installer COM read failed' }
        switch ([string]$Scenario.IdentityResult) {
            'ambiguous' { return @($null, $null, $false) }
            'null' { return $null }
            'error' { throw 'Windows Installer COM read failed' }
            'false' { return $false }
            'true' { return $true }
        }
        return (-not [bool]$Scenario.BadIdentity)
    }
    GetService = { param($n) $script:svc[$n] }
    StartService = { param($n) [void]$script:calls.Add("start $n"); if (-not ($n -eq 'CendoryxPostgreSQL' -and $Scenario.PgStuck)) { $script:svc[$n] = 'Running' } }
    Ready = {
        param($r, $v)
        if ($script:repairRan -and $Scenario.AnswerAfterRepair) { return $Scenario.AnswerAfterRepair }
        if ($script:repairRan) { return '' }
        if ($Scenario.Live) { return $Scenario.Live }
        return ''
    }
    MsiRepair = {
        param($p, $l)
        $script:repairRan = $true
        [void]$script:calls.Add("repair $p")
        if ($Scenario.RepairRecordedBefore -ne $null) { [void]$script:calls.Add("recorded=" + (Test-Path (Join-Path $StateDir 'recovery-repair.json'))) }
        return $script:repairCode
    }
    MsiIdle = { [bool]$Scenario.MsiIdle }
}
if ($Scenario.Package) {
    $uc = $Scenario.UpgradeCode
    $pk = Join-Path $script:InstallerRegRoot ('UpgradeCodes\' + (Get-PackedGuid $uc))
    # The scratch registry is the test user's own hive, so the key gets its values with .NET
    # (Set-ItemProperty on a value name that is not a .NET property fails): its value *names*
    # are the packed ProductCodes.
    [Microsoft.Win32.Registry]::SetValue(('HKEY_CURRENT_USER\Software\' + $script:RegId + '\UpgradeCodes\' + (Get-PackedGuid $uc)), $Scenario.BundleId, '')
    $ip = Join-Path $script:InstallerRegRoot ('UserData\S-1-5-18\Products\' + $Scenario.BundleId + '\InstallProperties')
    New-Item -Path $ip -Force | Out-Null
    Set-ItemProperty -Path $ip -Name LocalPackage -Value $Scenario.Package
    Set-ItemProperty -Path $ip -Name DisplayVersion -Value $Scenario.DisplayVersion
    $cp = Join-Path $script:InstallerRegRoot ('Classes\Installer\Products\' + $Scenario.BundleId)
    New-Item -Path $cp -Force | Out-Null
    Set-ItemProperty -Path $cp -Name PackageCode -Value $Scenario.PackageCode
}
$conf = "CENDORYX_UPDATER_PRODUCT=cendoryx`r`nCENDORYX_UPDATER_READY_URL=http://127.0.0.1:18080/readyz`r`nCENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:18080/v1/version`r`nCENDORYX_UPDATER_TARGET_SERVICE=Cendoryx`r`n"
[IO.File]::WriteAllText((Join-Path $StateDir 'updater.conf.valid'), $conf)
$verdict = Invoke-Recovery -Root $Root -StateDir $StateDir -Service 'Cendoryx' -PgService 'CendoryxPostgreSQL' -UpdaterService 'CendoryxUpdater' -UpgradeCode $(if ($Scenario.UpgradeCode) { $Scenario.UpgradeCode } else { '{3F1C2B8E-6A0D-4C55-9E21-7B4D0F6A9C13}' }) -MsiWaitSeconds 1 -PgWaitSeconds 1 -ReadyWaitSeconds 1 -LockWaitSeconds 1 -RepairWaitSeconds 1
"verdict=$verdict"
"calls=$($script:calls -join ',')"
"state=$(Test-Path (Join-Path $StateDir 'updater-state.json'))"
"repair=$(Test-Path (Join-Path $StateDir 'recovery-repair.json'))"
"log=$((Get-Content -Path (Join-Path $Root 'logs\recovery.log') -ErrorAction SilentlyContinue) -join ' | ')"
'@
    $uc = '{3F1C2B8E-6A0D-4C55-9E21-7B4D0F6A9C13}'
    $bundleId = 'A9F7D98606D8D8D4E994A6E2D57CB00C'
    # Each scenario has its own TestRoot; the fake package sits in that root's Windows\Installer,
    # the folder the harness sets as $InstallerDir.
    $recTests = @(
        @{ Name = 'healthy target kept'; Live = '0.6.1-uji'; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'ok'; Calls = ''; State = 'True'; Repair = 'False' },
        @{ Name = 'healthy previous version kept'; Live = '0.6.0-uji'; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'rolled_back'; Calls = ''; State = 'True'; Repair = 'False' },
        @{ Name = 'previous version answers before install: nothing repaired'; Live = '0.6.0-uji'; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Phase = 'verify' },
        @{ Name = 'another version answers: stop'; Live = '0.5.0'; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False' },
        @{ Name = 'no version and no registered product: stop'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False' },
        @{ Name = 'repair already recorded for this run: do not repair again'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'True'; RepairRecord = $true },
        @{ Name = 'broken install: repair once from the registered package, then previous version answers'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'rolled_back'; Calls = 'repair PKG,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; AnswerAfterRepair = '0.6.0-uji' },
        @{ Name = 'PostgreSQL down after a cut: still checks the installed version and repairs once'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'rolled_back'; Calls = 'start CendoryxPostgreSQL,repair PKG,start CendoryxPostgreSQL,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; PgStuck = $true; AnswerAfterRepair = '0.6.0-uji' },
        @{ Name = 'broken install and repair fails: stop, do not start services'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = 'repair PKG'; State = 'True'; Repair = 'True'; Registered = $true; RepairCode = -1073741819 },
        @{ Name = 'registered package wrong identity: stop, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; BadRegistered = $true },
        @{ Name = 'registered package identity check ambiguous (array result): stop, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; IdentityResult = 'ambiguous' },
        @{ Name = 'registered package unreadable and no other cached package: stop, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; BadRegisteredError = $true },
        @{ Name = 'registered package identity check returns nothing: stop, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; IdentityResult = 'null' },
        @{ Name = 'registered package unreadable after a power cut: repair once from the one valid cached copy'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'ok'; Calls = 'repair 26dcf9.msi,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; BadRegisteredError = $true; Candidates = @('26dcf9.msi'); AnswerAfterRepair = '0.6.1-uji'; PackageCode = '' },
        @{ Name = 'registered package wrong identity: repair once from the one valid cached copy'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'ok'; Calls = 'repair 26dcf9.msi,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; BadRegistered = $true; Candidates = @('26dcf9.msi'); AnswerAfterRepair = '0.6.1-uji' },
        @{ Name = 'registered package unreadable and two valid cached copies: ambiguous, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; BadRegisteredError = $true; Candidates = @('26dcf9.msi', '86274.msi') },
        @{ Name = 'registered package unreadable: a cached copy with another identity is not used'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; BadRegisteredError = $true; Candidates = @('26dcf9.msi'); CandidateBadIdentity = $true },
        @{ Name = 'registered package unreadable: a reparse-point copy is skipped, the valid copy is used'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'ok'; Calls = 'repair 26dcf9.msi,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; BadRegisteredError = $true; Candidates = @('26dcf9.msi'); ReparseCandidate = $true; AnswerAfterRepair = '0.6.1-uji'; LogNeedle = 'repairing registered product 0\.6\.0 \(.*\) from .*26dcf9\.msi' },
        @{ Name = 'registered package unreadable: only a reparse-point copy is skipped, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; BadRegisteredError = $true; Candidates = @(); ReparseCandidate = $true },
        @{ Name = 'registered package unreadable: a copy owned by another account is skipped, the valid copy is used'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'ok'; Calls = 'repair 26dcf9.msi,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; BadRegisteredError = $true; Candidates = @('26dcf9.msi'); ForeignCandidate = $true; AnswerAfterRepair = '0.6.1-uji'; LogNeedle = 'repairing registered product 0\.6\.0 \(.*\) from .*26dcf9\.msi' },
        @{ Name = 'registered package unreadable: only a foreign-owned copy is skipped, no repair'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'help'; Calls = ''; State = 'True'; Repair = 'False'; Registered = $true; BadRegisteredError = $true; Candidates = @(); ForeignCandidate = $true },
        @{ Name = 'fallback log names the registered package reason and the cached copy used'; Live = ''; To = '0.6.1-uji'; From = '0.6.0-uji'; Want = 'ok'; Calls = 'repair 26dcf9.msi,start Cendoryx'; State = 'True'; Repair = 'True'; Registered = $true; BadRegisteredError = $true; Candidates = @('26dcf9.msi'); AnswerAfterRepair = '0.6.1-uji'; LogNeedle = 'fallback: the cached package .*cached\.msi could not be checked: Windows Installer COM read failed; using the one valid cached copy .*26dcf9\.msi' }
    )
    foreach ($t in $recTests) {
        $rr = Join-Path $tmp ('rec-' + ($t.Name -replace '[^a-z0-9]', ''))
        Remove-Item -Recurse -Force $rr -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force -Path (Join-Path $rr 'updater-state'), (Join-Path $rr 'logs') | Out-Null
        $testPhase = if ($t.Phase) { $t.Phase } else { 'install' }
        Set-Content -Path (Join-Path $rr 'updater-state\updater-state.json') -Value ('{"run_id":"r1","phase":"' + $testPhase + '","from_version":"' + $t.From + '","to_version":"' + $t.To + '","started_at":"2026-12-30T00:00:00Z"}')
        if ($t.RepairRecord) { Set-Content -Path (Join-Path $rr 'updater-state\recovery-repair.json') -Value '{"run_id":"r1","package":"x","revision":"X"}' }
        $scenario = [ordered]@{ Live = $t.Live; To = $t.To; From = $t.From; MsiIdle = $true }
        $fakePkg = ''
        if ($t.Registered) {
            $recInstaller = Join-Path $rr 'Windows\Installer'
            New-Item -ItemType Directory -Force -Path $recInstaller | Out-Null
            $fakePkg = Join-Path $recInstaller 'cached.msi'
            Set-Content -Path $fakePkg -Value 'not a real msi' -NoNewline
            $scenario.UpgradeCode = $uc; $scenario.BundleId = $bundleId; $scenario.Package = $fakePkg
            $scenario.DisplayVersion = '0.6.0'; $scenario.PackageCode = 'AABBCCDDEEFF00112233445566778899'
        }
        if ($t.Candidates) {
            foreach ($cand in $t.Candidates) { Set-Content -Path (Join-Path $recInstaller $cand) -Value 'other cached msi' -NoNewline }
            if ($t.CandidateBadIdentity) { $scenario.CandidateBadIdentity = $true }
        }
        if ($t.ReparseCandidate) { $scenario.ReparseCandidate = $true }
        if ($t.ForeignCandidate) { $scenario.ForeignCandidate = $true; $scenario.CandidateBadIdentity = $false }
        if ($t.BadRegistered) { $scenario.BadPath = $fakePkg; $scenario.BadIdentity = $true }
        if ($t.BadRegisteredError) { $scenario.BadPath = $fakePkg }
        if ($t.AnswerAfterRepair) { $scenario.AnswerAfterRepair = $t.AnswerAfterRepair }
        if ($t.RepairCode) { $scenario.RepairCode = $t.RepairCode }
        if ($t.IdentityResult) { $scenario.IdentityResult = $t.IdentityResult }
        if ($t.PgStuck) { $scenario.PgStuck = $true }
        $json = $scenario | ConvertTo-Json -Compress
        $scenarioFile = Join-Path $rr 'scenario.json'
        Set-Content -Path $scenarioFile -Value $json
        $out = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'recovery-test.ps1') -Script $rec -ScenarioFile $scenarioFile -TestRoot $rr) -join "`n"
        $verdict = [regex]::Match($out, '(?m)^verdict=(.*)$').Groups[1].Value
        $calls = [regex]::Match($out, '(?m)^calls=(.*)$').Groups[1].Value
        $stateLeft = [regex]::Match($out, '(?m)^state=(.*)$').Groups[1].Value
        $repairLeft = [regex]::Match($out, '(?m)^repair=(.*)$').Groups[1].Value
        $logText = [regex]::Match($out, '(?m)^log=(.*)$').Groups[1].Value
        $wantCalls = $t.Calls
        if ($fakePkg) {
            $wantCalls = $wantCalls.Replace('PKG', $fakePkg)
            if ($t.Candidates -and ($t.Candidates -contains '26dcf9.msi')) { $wantCalls = $wantCalls.Replace('repair 26dcf9.msi', 'repair ' + (Join-Path $recInstaller '26dcf9.msi')) }
        }
        Check "recovery: $($t.Name)" ("$verdict|$calls|$stateLeft|$repairLeft") ("$($t.Want)|$wantCalls|$($t.State)|$($t.Repair)")
        if ($t.LogNeedle) { Check "recovery: $($t.Name) logs the fallback copy used" ([bool]($logText -match $t.LogNeedle)) True }
        Remove-Item -Path ('HKCU:\Software\' + $script:RegId) -Recurse -Force -ErrorAction SilentlyContinue
        $verdictFile = Join-Path $rr 'updater-state\recovery.json'
        if ($t.Want -eq 'ok' -or $t.Want -eq 'rolled_back') {
            $vf = if (Test-Path $verdictFile) { Get-Content -Raw $verdictFile | ConvertFrom-Json } else { $null }
            $wantVer = if ($t.Want -eq 'ok') { '0.6.1-uji' } else { '0.6.0-uji' }
            Check "recovery: $($t.Name) leaves the verdict for the updater" ($vf -and $vf.run_id -eq 'r1' -and $vf.verdict -eq $t.Want -and $vf.version -eq $wantVer) True
        } else {
            Check "recovery: $($t.Name) leaves no healthy verdict" (Test-Path $verdictFile) False
        }
    }

    # --- Uninstall of the License Server: the boot recovery task and its copy are removed
    # only by DoUninstall (plain uninstall, no PURGE), and the customer data folder is not
    # touched. Runs DoUninstall with every Windows caller stubbed on a scratch $Root.
    Set-Content (Join-Path $tmp 'ls-uninstall.ps1') @'
param($Script, [string]$Scenario)
$ErrorActionPreference = 'Stop'
. $Script
$script:calls = New-Object Collections.ArrayList
function Get-Service { param($Name, $ErrorAction) return $null }
function Stop-Service { param($Name, [switch]$Force, $ErrorAction) }
function StopStrayPostgres { }
function Exec { param($file, [string[]]$arguments) [void]$script:calls.Add("$file $($arguments -join ' ')"); return @() }
function Get-NetFirewallRule { param($DisplayName, $ErrorAction) return @() }
function Remove-NetFirewallRule { }
function New-NetFirewallRule { param($DisplayName, $Direction, $Protocol, $LocalPort, $RemoteAddress, $Action) }
function Unregister-ScheduledTask {
    param($TaskName, [switch]$Confirm, $ErrorAction)
    [void]$script:calls.Add("unregister $TaskName")
}
function Register-ScheduledTask { param($TaskName, $Action, $Trigger, $Principal, $Settings, [switch]$Force) }
function New-ScheduledTaskAction { param($Execute, $Argument) $null }
function New-ScheduledTaskTrigger { param([switch]$AtStartup) $null }
function New-ScheduledTaskPrincipal { param($UserId, $LogonType, $RunLevel) $null }
function New-ScheduledTaskSettingsSet { param([switch]$AllowStartIfOnBatteries, [switch]$DontStopIfGoingOnBatteries, [switch]$StartWhenAvailable, $MultipleInstances, $ExecutionTimeLimit) $null }
# Data the customer has: must survive uninstall.
New-Item -ItemType Directory -Force -Path (Join-Path $DataDir 'releases'), (Join-Path $Root 'recovery'), (Join-Path $Root 'logs') | Out-Null
Set-Content -Path (Join-Path $DataDir 'licensed.bin') -Value 'customer-data' -NoNewline
Set-Content -Path (Join-Path $DataDir 'releases\rel.bin') -Value 'release' -NoNewline
Set-Content -Path (Join-Path $RecoveryDir 'recovery.ps1') -Value 'recovery-copy' -NoNewline
switch ($Scenario) {
    'uninstall' { DoUninstall }
    'uninstall-purge' { $script:Purge = $true; DoUninstall }
    'upgrade-prep' { EnsureFirewall; EnsureRecoveryTask }
    'restore-prep' { EnsureFirewall; EnsureRecoveryTask }
}
$taskRemoved = @($script:calls | Where-Object { $_ -eq "unregister $RecoveryTask" }).Count
$dirExists = Test-Path -LiteralPath (Join-Path $RecoveryDir 'recovery.ps1')
$dataExists = Test-Path -LiteralPath (Join-Path $DataDir 'licensed.bin')
$relExists = Test-Path -LiteralPath (Join-Path $DataDir 'releases\rel.bin')
"task=$taskRemoved dirLeft=$dirExists data=$dataExists release=$relExists calls=$($script:calls -join ';')"
'@
    foreach ($case in @(
            @{ Scenario = 'uninstall'; Task = 1; Dir = $false; Data = $true; Release = $true; Name = 'plain uninstall (no PURGE) removes the recovery task and its copy, keeps customer data' },
            @{ Scenario = 'upgrade-prep'; Task = 0; Dir = $true; Data = $true; Release = $true; Name = 'install/upgrade prep (EnsureFirewall + EnsureRecoveryTask) keeps the task and its copy' },
            @{ Scenario = 'restore-prep'; Task = 0; Dir = $true; Data = $true; Release = $true; Name = 'restore prep (EnsureFirewall + EnsureRecoveryTask) keeps the task and its copy' })) {
        $lsRoot = Join-Path $tmp ('ls-un-' + $case.Scenario)
        Remove-Item -Recurse -Force $lsRoot -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force -Path $lsRoot | Out-Null
        $env:CENDORYX_LS_TEST_ROOT = $lsRoot
        try { $out = (& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $tmp 'ls-uninstall.ps1') -Script (Join-Path $root 'deploy\windows\setup-license-server.ps1') -Scenario $case.Scenario) -join "`n" }
        finally { Remove-Item Env:CENDORYX_LS_TEST_ROOT }
        $m = [regex]::Match($out, 'task=(\d+) dirLeft=(\w+) data=(\w+) release=(\w+)')
        Check "License Server: $($case.Name)" ("$($m.Groups[1].Value)|$($m.Groups[2].Value)|$($m.Groups[3].Value)|$($m.Groups[4].Value)") ("$($case.Task)|$($case.Dir)|$($case.Data)|$($case.Release)")
    }
} finally {
    [GC]::Collect(); [GC]::WaitForPendingFinalizers()
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($script:fails) { Write-Output "$script:fails check(s) failed"; exit 1 }
Write-Output 'all installer source checks passed'
