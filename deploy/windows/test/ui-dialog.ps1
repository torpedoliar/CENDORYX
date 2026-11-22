# Drives the MSI's network dialog with UI Automation (pilot plan Task 8). The dialogs run
# before the UAC prompt, so this needs no administrator rights and installs nothing: it stops
# at the Ready page and cancels.
#
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File deploy\windows\test\ui-dialog.ps1 -Msi release\cendoryx-server-0.2.0-x64.msi
#
# Checks: the dialog opens with ports this machine can use (a default that Windows reserved is
# replaced), a reserved or taken port and the same port twice are refused with a message that
# names the problem and a free port, and valid ports lead to the Ready page.
param([Parameter(Mandatory = $true)][string]$Msi)
$ErrorActionPreference = 'Stop'
# MSI dialogs expose little to UI Automation, so this talks to the windows directly:
# top-level windows of the msiexec process, their Button/Edit/Static children, BM_CLICK,
# WM_SETTEXT (the edit control's change notification updates the MSI property) and WM_GETTEXT.
Add-Type -TypeDefinition @"
using System; using System.Collections.Generic; using System.Runtime.InteropServices; using System.Text;
public static class MsiUi {
    delegate bool EnumProc(IntPtr h, IntPtr l);
    [DllImport("user32.dll")] static extern bool EnumWindows(EnumProc f, IntPtr l);
    [DllImport("user32.dll")] static extern bool EnumChildWindows(IntPtr p, EnumProc f, IntPtr l);
    [DllImport("user32.dll")] static extern int GetWindowThreadProcessId(IntPtr h, out int pid);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern int GetClassName(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessage(IntPtr h, int msg, IntPtr w, StringBuilder l);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] static extern IntPtr SendMessage(IntPtr h, int msg, IntPtr w, string l);
    [DllImport("user32.dll")] static extern IntPtr SendMessage(IntPtr h, int msg, IntPtr w, IntPtr l);
    [DllImport("user32.dll")] static extern bool IsWindowEnabled(IntPtr h);
    public static IntPtr[] Windows(int pid) {
        var r = new List<IntPtr>();
        EnumWindows((h, l) => { int p; GetWindowThreadProcessId(h, out p); if (p == pid && IsWindowVisible(h)) r.Add(h); return true; }, IntPtr.Zero);
        return r.ToArray();
    }
    public static IntPtr[] Children(IntPtr parent, string cls) {
        var r = new List<IntPtr>();
        EnumChildWindows(parent, (h, l) => { var sb = new StringBuilder(64); GetClassName(h, sb, 64); if (IsWindowVisible(h) && sb.ToString().StartsWith(cls, StringComparison.OrdinalIgnoreCase)) r.Add(h); return true; }, IntPtr.Zero);
        return r.ToArray();
    }
    public static string Text(IntPtr h) { var sb = new StringBuilder(4096); SendMessage(h, 0x000D, (IntPtr)4096, sb); return sb.ToString(); }
    public static void SetText(IntPtr h, string s) { SendMessage(h, 0x0007, IntPtr.Zero, IntPtr.Zero); SendMessage(h, 0x000C, IntPtr.Zero, s); }
    public static void Click(IntPtr h) { SendMessage(h, 0x00F5, IntPtr.Zero, IntPtr.Zero); }
    public static bool Enabled(IntPtr h) { return IsWindowEnabled(h); }
}
"@
$Msi = (Resolve-Path $Msi).Path
$log = Join-Path (Split-Path $Msi -Parent) 'msi-ui.log'
$script:fails = 0
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output "ok   $label = $actual" } else { Write-Output "FAIL $label = $actual (want $expected)"; $script:fails++ }
}
function CheckTrue([string]$label, [bool]$cond, [string]$detail) {
    if ($cond) { Write-Output "ok   $label ($detail)" } else { Write-Output "FAIL $label ($detail)"; $script:fails++ }
}
function WaitFor([scriptblock]$probe, [string]$what, [int]$seconds = 30) {
    for ($i = 0; $i -lt $seconds * 4; $i++) {
        $r = & $probe
        if ($r) { return $r }
        Start-Sleep -Milliseconds 250
    }
    throw "timed out waiting for $what"
}
function Buttons($dlg) { return @([MsiUi]::Children($dlg, 'Button')) }
function ButtonNamed($dlg, [string]$name) { return @(Buttons $dlg | Where-Object { ([MsiUi]::Text($_) -replace '&', '') -eq $name -and [MsiUi]::Enabled($_) }) | Select-Object -First 1 }
function Click($dlg, [string]$name) {
    $b = ButtonNamed $dlg $name
    if (-not $b) { throw "no enabled button '$name'" }
    [MsiUi]::Click($b)
    Start-Sleep -Milliseconds 400
}
# MSI draws Edit controls as RichEdit20W.
function Edits($dlg) { return @([MsiUi]::Children($dlg, 'RichEdit')) }
function SetEdit($edit, [string]$value) { [MsiUi]::SetText($edit, $value); Start-Sleep -Milliseconds 150 }
function EditValue($edit) { return [MsiUi]::Text($edit) }
function Dialogs([int]$processId) { return @([MsiUi]::Windows($processId)) }
function Texts($dlg) { return (@([MsiUi]::Children($dlg, 'Static')) | ForEach-Object { [MsiUi]::Text($_) } | Where-Object { $_ }) -join ' | ' }
function ErrorBox([int]$processId) { return @(Dialogs $processId | Where-Object { @(Edits $_).Count -eq 0 -and (ButtonNamed $_ 'OK') -and (Texts $_) -match 'port|Port|address' }) | Select-Object -First 1 }
function NetworkPage([int]$processId) { return @(Dialogs $processId | Where-Object { @(Edits $_).Count -eq 3 }) | Select-Object -First 1 }
function PageWith([int]$processId, [string]$button) { return @(Dialogs $processId | Where-Object { ButtonNamed $_ $button }) | Select-Object -First 1 }
$proc = Start-Process msiexec.exe -ArgumentList "/i `"$Msi`" /l*v `"$log`"" -PassThru
try {
    $welcome = WaitFor { PageWith $proc.Id 'Next' } 'the welcome page' 60
    Click $welcome 'Next'
    $net = WaitFor { NetworkPage $proc.Id } 'the network page'
    $e = Edits $net
    $dash = EditValue $e[0]; $agent = EditValue $e[1]
    Write-Output "network page opened with dashboard $dash, devices $agent, proxy '$(EditValue $e[2])'"
    # What this machine allows, decided independently of the installer's own code.
    function Usable([int]$port) {
        if (@([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners() | Where-Object { $_.Port -eq $port }).Count) { return $false }
        $s = New-Object Net.Sockets.Socket([Net.Sockets.AddressFamily]::InterNetwork, [Net.Sockets.SocketType]::Stream, [Net.Sockets.ProtocolType]::Tcp)
        try { $s.ExclusiveAddressUse = $true; $s.Bind((New-Object Net.IPEndPoint([Net.IPAddress]::Any, $port))); return $true } catch { return $false } finally { $s.Close() }
    }
    CheckTrue 'the dialog opens with a usable dashboard port' (Usable ([int]$dash)) "$dash; 8080 usable here: $(Usable 8080)"
    CheckTrue 'the dialog opens with a usable device port' (Usable ([int]$agent)) "$agent; 8443 usable here: $(Usable 8443)"

    # A port Windows reserved (or, on a machine without reservations, one another program holds).
    $blocker = $null
    $bad = 0
    foreach ($line in (& netsh.exe int ipv4 show excludedportrange protocol=tcp)) {
        if ($bad -eq 0 -and $line -match '^\s*(\d+)\s+(\d+)\s*$' -and [int]$Matches[2] -gt [int]$Matches[1]) { $bad = [int]$Matches[1] + 1 }
    }
    if ($bad -eq 0) { $blocker = New-Object Net.Sockets.TcpListener([Net.IPAddress]::Any, 0); $blocker.Start(); $bad = $blocker.LocalEndpoint.Port }
    SetEdit $e[0] "$bad"
    Click $net 'Next'
    $box = WaitFor { ErrorBox $proc.Id } 'the port error message'
    $msg = Texts $box
    Write-Output "     message: $msg"
    CheckTrue 'an unusable dashboard port is refused with the reason and a free port' ($msg -match "Dashboard port $bad (is reserved by Windows \(Hyper-V, WSL or Docker\)|is already used by another program)\. Port \d+ is free\.") $msg
    Click $box 'OK'
    if ($blocker) { $blocker.Stop() }

    SetEdit $e[0] "$agent"
    Click $net 'Next'
    $box = WaitFor { ErrorBox $proc.Id } 'the same-port message'
    $msg = Texts $box
    CheckTrue 'the same port twice is refused' ($msg -match 'must differ') $msg
    Click $box 'OK'

    SetEdit $e[0] 'abc'
    SetEdit $e[2] 'proxy.local'
    Click $net 'Next'
    $box = WaitFor { ErrorBox $proc.Id } 'the input message'
    $msg = Texts $box
    CheckTrue 'a port that is not a number and a proxy that is not an IPv4 address are refused' (($msg -match 'must be a number') -and ($msg -match 'IPv4 address')) $msg
    Click $box 'OK'

    SetEdit $e[0] "$dash"
    SetEdit $e[2] '10.0.0.2'
    Click $net 'Next'
    $ready = WaitFor { PageWith $proc.Id 'Install' } 'the Ready page'
    CheckTrue 'valid ports lead to the Ready page' ($null -ne $ready) "dashboard $dash, devices $agent"
    Click $ready 'Cancel'
    $confirm = WaitFor { PageWith $proc.Id 'Yes' } 'the cancel question'
    Click $confirm 'Yes'
    $done = WaitFor { PageWith $proc.Id 'Finish' } 'the cancelled page'
    Click $done 'Finish'
    if (-not $proc.WaitForExit(30000)) { throw 'msiexec did not exit after the cancel' }
    Check 'msiexec exit after cancel (1602 = user cancelled, nothing installed)' $proc.ExitCode 1602
    $logText = Get-Content $log -Encoding Unicode -Raw
    # Messages from a dialog's DoAction are not logged by Windows Installer; SuggestPorts runs in
    # the UI sequence and is.
    if ($dash -ne '8080') { CheckTrue 'the MSI log records why the default dashboard port was replaced' ($logText -match "SuggestPorts: dashboard 8080 -> $dash") '' }
} catch {
    Write-Output "FAIL aborted: $($_.Exception.Message)"
    $script:fails++
} finally {
    if (-not $proc.HasExited) { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue }
    Write-Output "failures: $script:fails"
}
exit $script:fails
