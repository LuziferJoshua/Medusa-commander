# Medusa Commander: Treiber aus diesem Ordner einrichten.
# Alle sind angehakt, jeder lässt sich abwählen. Läuft ab Windows 7.
param([switch]$Liste)

$here = Split-Path -Parent $MyInvocation.MyCommand.Path

# Liest eine .inf-Datei und gibt Geräteart, Hersteller, Version und das erste Gerät zurück.
function Read-Inf($path) {
    $bytes = [IO.File]::ReadAllBytes($path)
    if ($bytes.Length -gt 1 -and $bytes[0] -eq 0xFF -and $bytes[1] -eq 0xFE) { $enc = [Text.Encoding]::Unicode }
    elseif ($bytes.Length -gt 2 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB) { $enc = [Text.Encoding]::UTF8 }
    else {
        $enc = New-Object Text.UTF8Encoding($false, $true)
        try { [void]$enc.GetString($bytes) } catch { $enc = [Text.Encoding]::GetEncoding(28591) }
    }
    $sect = ''; $all = @{}; $names = @{}
    foreach ($line in ($enc.GetString($bytes) -split "`r?`n")) {
        $l = $line.Trim([char[]]@(' ', "`t", [char]0xFEFF))
        if ($l -eq '' -or $l[0] -eq ';') { continue }
        if ($l[0] -eq '[') { $sect = ($l.Substring(1) -split '\]')[0].Trim().ToLower(); if (-not $all.ContainsKey($sect)) { $all[$sect] = New-Object Collections.ArrayList }; continue }
        if (-not $all.ContainsKey($sect)) { continue }
        [void]$all[$sect].Add($l)
        if ($sect -eq 'strings' -and $l -match '^([^=]+)=\s*(?:"([^"]*)"|([^;]*))') { $names[$matches[1].Trim().ToLower()] = ('' + $matches[2] + $matches[3]).Trim() }
    }
    function Plain($t) {
        $t = ($t -split ';')[0].Trim().Trim('"')
        if ($t -match '^%([^%]+)%$') { $k = $matches[1].ToLower(); if ($names.ContainsKey($k)) { return $names[$k] } }
        return $t
    }
    $r = @{ Class = ''; Provider = ''; Version = ''; Device = ''; Count = 0; CatalogFile = '' }
    foreach ($l in @($all['version'])) {
        if ($l -match '^\s*(Class|Provider|DriverVer)\s*=\s*(.+)$') {
            $k = $matches[1]; $v = Plain $matches[2]
            if ($k -eq 'DriverVer') { $r.Version = ($v -split ',')[-1].Trim() } else { $r[$k] = $v }
        }
    }
    foreach ($l in @($all['manufacturer'])) {
        if (-not $l) { continue }
        $right = ($l -split '=', 2)[-1]
        $parts = @(($right -split ';')[0] -split ',' | ForEach-Object { $_.Trim().ToLower() })
        $sects = @($parts[0]); for ($i = 1; $i -lt $parts.Count; $i++) { $sects += ($parts[0] + '.' + $parts[$i]) }
        $seen = @{}
        foreach ($s in $sects) {
            foreach ($d in @($all[$s])) {
                if (-not $d -or $d -notmatch '=') { continue }
                $n = Plain (($d -split '=', 2)[0])
                if ($n -and -not $seen.ContainsKey($n)) { $seen[$n] = 1; $r.Count++; if (-not $r.Device) { $r.Device = $n } }
            }
        }
    }
    return $r
}

$classes = @{ net = 'Netzwerk'; display = 'Grafik'; media = 'Audio'; printer = 'Drucker'; usb = 'USB'; usbdevice = 'USB'; hdc = 'Laufwerke'; scsiadapter = 'Laufwerke'; diskdrive = 'Laufwerke'
    system = 'Chipsatz und System'; bluetooth = 'Bluetooth'; image = 'Kamera und Scanner'; camera = 'Kamera und Scanner'; mouse = 'Maus und Tastatur'; keyboard = 'Maus und Tastatur'; hidclass = 'Maus und Tastatur'
    monitor = 'Monitor'; ports = 'Anschlüsse'; firmware = 'Firmware'; extension = 'Erweiterungen'; softwarecomponent = 'Erweiterungen'; audioprocessingobject = 'Audio' }

# Sucht alle Treiber: erst die Pakete (.inf), dann einzelne Setup-Dateien.
function Find-Drivers($dir) {
    $out = New-Object Collections.ArrayList
    $packs = @{}
    Get-ChildItem -LiteralPath $dir -Recurse -Filter *.inf -ErrorAction SilentlyContinue | Where-Object { -not $_.PSIsContainer -and $_.Name -ne 'autorun.inf' } | ForEach-Object {
        $packs[$_.DirectoryName] = 1
        try { $i = Read-Inf $_.FullName } catch { return }
        if (-not $i.Class -and -not $i.Device) { return }
        $c = $classes[('' + $i.Class).ToLower()]; if (-not $c) { $c = $i.Class }; if (-not $c) { $c = 'Andere' }
        $t = $i.Device; if (-not $t) { $t = $_.Name }
        if ($i.Count -gt 1) { $t += ' und ' + ($i.Count - 1) + ' weitere' }
        [void]$out.Add((New-Object PSObject -Property @{ Text = ('{0}: {1}  ({2} {3})  {4}' -f $c, $t, $i.Provider, $i.Version, $_.Name); Path = $_.FullName; Setup = $false }))
    }
    Get-ChildItem -LiteralPath $dir -ErrorAction SilentlyContinue | Where-Object { -not $_.PSIsContainer -and ($_.Extension -eq '.exe' -or $_.Extension -eq '.msi') } | ForEach-Object {
        [void]$out.Add((New-Object PSObject -Property @{ Text = 'Setup-Programm: ' + $_.Name; Path = $_.FullName; Setup = $true }))
    }
    return @($out | Sort-Object Setup, Text)
}

function Install-One($d) {
    if ($d.Setup) {
        $p = Start-Process -FilePath $d.Path -PassThru -Wait
        if ($p.ExitCode -eq 0) { return 'eingerichtet' }
        if ($p.ExitCode -eq 3010) { return 'eingerichtet, Neustart nötig' }
        return 'Setup beendet, Meldung ' + $p.ExitCode
    }
    $tool = Join-Path $env:windir 'System32\pnputil.exe'
    if ([Environment]::OSVersion.Version.Build -ge 14393) { $a = @('/add-driver', $d.Path, '/install') } else { $a = @('-i', '-a', $d.Path) }
    $text = & $tool $a 2>&1 | Out-String
    switch ($LASTEXITCODE) {
        0 { return 'eingerichtet' }
        259 { return 'bereitgelegt (Gerät nicht da oder Treiber schon aktuell)' }
        3010 { return 'eingerichtet, Neustart nötig' }
    }
    $last = @($text -split "`r?`n" | Where-Object { $_.Trim() })[-1]
    return 'nicht möglich: ' + $last
}

if ($Liste) { Find-Drivers $here | ForEach-Object { $_.Text }; exit 0 }

# Treiber einrichten darf nur ein Administrator: Windows fragt einmal nach.
$me = New-Object Security.Principal.WindowsPrincipal ([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    try { Start-Process powershell.exe -Verb RunAs -ArgumentList ('-NoProfile -ExecutionPolicy Bypass -STA -File "' + $MyInvocation.MyCommand.Path + '"') }
    catch { Write-Host 'Ohne Zustimmung als Administrator geht es nicht.'; exit 1 }
    exit 0
}

Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
[Windows.Forms.Application]::EnableVisualStyles()
$list = @(Find-Drivers $here)
if ($list.Count -eq 0) { [void][Windows.Forms.MessageBox]::Show('In diesem Ordner liegen keine Treiber.', 'Treiber installieren'); exit 0 }

$form = New-Object Windows.Forms.Form
$form.Text = 'Treiber installieren'
$form.Size = New-Object Drawing.Size(900, 640)
$form.MinimumSize = New-Object Drawing.Size(560, 360)
$form.StartPosition = 'CenterScreen'

$info = New-Object Windows.Forms.Label
$info.Dock = 'Top'; $info.Height = 58; $info.Padding = New-Object Windows.Forms.Padding(8)
$info.Text = "Alle Treiber sind angehakt. Was nicht mit soll, bitte abwählen.`nFür Geräte, die gerade nicht angeschlossen sind, legt Windows den Treiber bereit. Neuere Treiber ersetzt es nicht."

$box = New-Object Windows.Forms.CheckedListBox
$box.Dock = 'Fill'; $box.CheckOnClick = $true; $box.HorizontalScrollbar = $true; $box.IntegralHeight = $false
foreach ($d in $list) { [void]$box.Items.Add($d.Text, $true) }

$bar = New-Object Windows.Forms.FlowLayoutPanel
$bar.Dock = 'Bottom'; $bar.Height = 44; $bar.Padding = New-Object Windows.Forms.Padding(6)
$state = New-Object Windows.Forms.Label
$state.AutoSize = $true; $state.Margin = New-Object Windows.Forms.Padding(12, 8, 0, 0); $state.Text = '' + $list.Count + ' Treiber'
function New-Button($text, $width) { $b = New-Object Windows.Forms.Button; $b.Text = $text; $b.Width = $width; $b.Height = 28; return $b }
$go = New-Button 'Installieren' 120
$every = New-Button 'Alle' 70
$none = New-Button 'Keine' 70
$every.Add_Click({ for ($i = 0; $i -lt $box.Items.Count; $i++) { $box.SetItemChecked($i, $true) } })
$none.Add_Click({ for ($i = 0; $i -lt $box.Items.Count; $i++) { $box.SetItemChecked($i, $false) } })
$go.Add_Click({
    $pick = @($box.CheckedIndices | ForEach-Object { $_ })
    if ($pick.Count -eq 0) { return }
    $go.Enabled = $false; $every.Enabled = $false; $none.Enabled = $false; $box.Enabled = $false
    $n = 0; $bad = 0
    foreach ($i in $pick) {
        $n++; $state.Text = 'Treiber ' + $n + ' von ' + $pick.Count + ' ...'
        $box.TopIndex = [Math]::Max(0, $i - 5); [Windows.Forms.Application]::DoEvents()
        try { $r = Install-One $list[$i] } catch { $r = 'nicht möglich: ' + $_.Exception.Message }
        if ($r -like 'nicht*') { $bad++ }
        $box.Items[$i] = '[' + $r + ']  ' + $list[$i].Text
        [Windows.Forms.Application]::DoEvents()
    }
    $state.Text = 'Fertig: ' + ($n - $bad) + ' von ' + $n + '.'
    if ($bad) { $state.Text += ' ' + $bad + ' gingen nicht, meist weil sie für ein anderes Windows sind.' }
    $go.Enabled = $true; $every.Enabled = $true; $none.Enabled = $true; $box.Enabled = $true
})
$bar.Controls.AddRange(@($go, $every, $none, $state))
$form.Controls.Add($box); $form.Controls.Add($info); $form.Controls.Add($bar)
[void]$form.ShowDialog()
exit 0
