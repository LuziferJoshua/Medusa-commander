package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func psHead() string {
	return "$ErrorActionPreference='SilentlyContinue'\n$sh=New-Object -ComObject Shell.Application\n$pc=$sh.Namespace(17)\n"
}

// psNavigate baut PS-Code, der ab $pc zum Ordner der Segmente navigiert ($f).
func psNavigate(dev string, segs []string) string {
	var b strings.Builder
	b.WriteString("$dn=" + psQuote(mtpNow(dev)) + "; if($mtpnow){ $dn=$mtpnow }\n$f=$null\nforeach($i in $pc.Items()){ if($i.Name -eq $dn){ $f=$i.GetFolder; break } }\nif($f -eq $null){ exit 1 }\n")
	for _, s := range segs {
		b.WriteString("$n=$null; foreach($i in $f.Items()){ if($i.Name -eq " + psQuote(s) + "){ $n=$i.GetFolder; break } }; if($n -eq $null){ exit 1 }; $f=$n\n")
	}
	return b.String()
}

// psStillThere prüft am Ende des Skripts, ob das Gerät noch antwortet. Hat es sich
// zwischendurch getrennt, liefert Windows nur noch leere Ordner – ohne diese
// Prüfung sähe das wie „fertig“ aus.
func psStillThere(dev string, segs []string) string {
	return psNavigate(dev, segs[:1]) + "if($f.Items().Count -eq 0){ exit 1 }\n"
}

// a.mtpPull sichert MTP-Dateien/Ordner auf den PC – Datei für Datei, Ordner am
// Ziel nachgebaut (die Windows-Shell spricht MTP zuverlässig an).
func (a *app) mtpPull(src []source, target string) {
	dst := a.abs(target)
	if !a.cfg.AutoCopy {
		if in, ok := a.input("Sichern vom Gerät (MTP)", fmt.Sprintf("%d Einträge sichern nach:", len(src)), dst); ok {
			dst = a.abs(in)
		} else {
			return
		}
	}
	if !a.phoneTo(dst) {
		return
	}
	whole, gone := false, false
	a.busy("Sichern vom Gerät (MTP)", func(stop func() bool, show func(string)) error {
		// Ist es nicht da, trotzdem starten, wenn klar ist, was kopiert werden soll:
		// Dann wartet das Kopierfenster und startet das Handy alle 30 s neu.
		a.mtpReady(mtpDeviceName(src[0].path), stop, show)
		if gone = stop(); gone {
			return nil
		}
		src = mtpExpand(src)
		whole = mtpWhole(src)
		return nil
	})
	if gone {
		return
	}
	if len(src) == 0 {
		a.message("Sichern vom Gerät (MTP)", "Kein Speicher sichtbar. Bitte am Handy entsperren und\n„Dateiübertragung (MTP)“ wählen.")
		return
	}
	dev := mtpDeviceName(src[0].path)
	jobs := mtpPullJobs(dev, src, dst)
	a.mtpCopyJobs("Sichern vom Gerät (MTP)", dev, src, whole, jobs)
}

// mtpPullJobs fasst Einträge aus demselben Ordner zusammen: Ihn einzulesen kann
// Minuten dauern, das soll nicht für jede Datei neu geschehen. Gleiche Namen aus
// verschiedenen Ordnern (★-Ansichten) bekommen den Ordner angehängt.
func mtpPullJobs(dev string, src []source, dst string) (jobs []mtpJob) {
	src = slices.Clone(src)
	slices.SortStableFunc(src, func(a, b source) int { return strings.Compare(a.path, b.path) })
	var order []string
	by, used := map[string][][2]string{}, map[string]bool{}
	for _, s := range src {
		segs := mtpSegments(s.path)
		n := len(segs) - 1
		item, parent := segs[n], strings.Join(segs[:n], "/")
		name := item
		for k := 1; used[strings.ToLower(name)]; k++ {
			ext := filepath.Ext(item)
			if name = strings.TrimSuffix(item, ext) + " (" + segs[max(n-1, 0)]; k > 1 {
				name += " " + strconv.Itoa(k)
			}
			name += ")" + ext
		}
		used[strings.ToLower(name)] = true
		if by[parent] == nil {
			order = append(order, parent)
		}
		by[parent] = append(by[parent], [2]string{item, name})
	}
	for _, parent := range order {
		var segs []string
		if parent != "" {
			segs = strings.Split(parent, "/")
		}
		l := by[parent]
		var w strings.Builder
		w.WriteString("$todo=[Collections.Hashtable]::new([StringComparer]::Ordinal)\n")
		for _, e := range l {
			w.WriteString("$todo[" + psQuote(e[0]) + "]=Fit " + psQuote(dst) + " " + psQuote(e[1]) + " 200\n")
		}
		// Nach einem Neustart: Was fertig ist, gar nicht erst suchen.
		w.WriteString("foreach($n in @($todo.Keys)){ if($ok.ContainsKey($todo[$n]) -or $full.ContainsKey($todo[$n])){ $todo.Remove($n) } }\nif($todo.Count -eq 0){ exit 0 }\n")
		pick := `$its=[Collections.ArrayList]@(); $any=$false
foreach($i in $f.Items()){ $any=$true; $n=[string]$i.Name; if($todo.ContainsKey($n)){ [void]$its.Add([pscustomobject]@{I=$i;P=$todo[$n]}); $todo.Remove($n); if($todo.Count -eq 0){ break } } }
if(-not $any){ exit 1 }
foreach($i in $its){ CopyTree $i.I $i.P }
RunPlan
`
		j := mtpJob{name: l[0][0], dst: dst}
		all := append(slices.Clone(segs), l[0][0])
		still := psStillThere(dev, all)
		if len(segs) == 0 {
			if len(l) == 1 {
				j.full = l[0][0]
			}
			pick += "if($todo.Count -gt 0){ exit 1 }\n"
		} else { // Handy antwortet, Datei fehlt: seit dem Einlesen gelöscht
			still += "foreach($n in $todo.Keys){ Write-Output (\"V \" + (B64 $todo[$n])) }\n"
		}
		j.script = psHead() + mtpCopyTreeFunc() + w.String() + psNavigate(dev, segs) + psAt(segs) + pick + still
		jobs = append(jobs, j)
	}
	return jobs
}

// mtpExpand ersetzt das Gerät selbst (ohne Speicher im Pfad) durch seine
// Speicher – „GANZES MEDIUM KOPIEREN“ kann auch auf dieser Ebene stehen.
func mtpExpand(src []source) []source {
	var out []source
	for _, s := range src {
		if len(mtpSegments(s.path)) > 0 {
			out = append(out, s)
			continue
		}
		list, _ := mtpList(s.path)
		for _, m := range list {
			if m.dir {
				out = append(out, source{path: mtpJoin(s.path, m.name)})
			}
		}
	}
	return out
}

// mtpWhole: wird der ganze Speicher kopiert (als Ganzes oder alles markiert)?
func mtpWhole(src []source) bool {
	for _, s := range src {
		switch segs := mtpSegments(s.path); len(segs) {
		case 1:
		case 2:
			root := mtpPrefix + mtpDeviceName(s.path) + `\` + segs[0]
			if list, err := mtpList(root); err != nil || len(list) != len(src) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// a.mtpPush überträgt lokale Dateien/Ordner aufs MTP-Gerät (Datei für Datei).
func (a *app) mtpPush(src []source, target string) {
	if !a.cfg.AutoCopy {
		if a.choose("Aufs Gerät (MTP)", fmt.Sprintf("%d Einträge aufs Gerät übertragen?", len(src)), false, "Übertragen", "Abbrechen") != 0 {
			return
		}
	}
	mtpCopying.Store(true)
	defer mtpCopying.Store(false)
	defer a.powerCopy(sourcePaths(src), nil)()
	err := a.busyWarn("Aufs Gerät übertragen (MTP) ...", "⚠ Gerät jetzt NICHT im Explorer oder anderswo öffnen!", func(stop func() bool, show func(string)) error {
		for _, s := range src {
			if stop() {
				return errCancelled
			}
			script := a.cfg.mtpPace() + psHead() + psNavigate(mtpDeviceName(target), mtpSegments(target)) +
				mtpPushTreeFunc() +
				"PushTree " + psQuote(s.path) + " $f\n"
			if e := a.streamCmd(stop, show, psExe(), append(psArgs(), script)...); e != nil {
				return fmt.Errorf("MTP-Übertragen: %w", e)
			}
		}
		return nil
	})
	mtpInvalidate(target)
	phoneDirty(target)
	a.reload()
	a.fault(err)
}

const copyFlags = "(4 -bor 16 -bor 512 -bor 1024)" // kein Dialog, Ja-zu-allen, keine Fehler-UI

// mtpCopyTreeFunc: rekursives Kopieren vom Gerät. Meldungen an Medusa (Pfade in
// Base64, damit Umlaute sicher ankommen):
//
//	O <Ordner>          Ordner wird gelesen
//	F <Zielpfad> [<Umweg>]  Datei beginnt, ggf. zuerst mit kurzem Pfad
//	D <Byte>            Datei fertig (Größe auf dem PC)
//	S <Byte> <Zielpfad> war schon da, übersprungen
//	E <Pfad>, B <n> <Ordner>, T <Bytes> <Pfad>, Z <ms> <ms>
//	                    Ordner am Stück: erwartete Dateien, Beginn, fertige, Ende
//	W <ist> <soll>      Auswahl für „am Stück“ passte nicht, es geht einzeln weiter
//	G <Ordner>          Ordner samt Unterordnern fertig
//	N <Ordner>          Ordner lässt sich nicht öffnen
//	X <Name>            ließ sich nicht kopieren
//	U <Datei> <Platz> [<Name>]  „Dateien sortieren“: Platz am Ziel, „-“ = bleibt weg,
//	                    Name: so hieße sie, wenn er frei wäre
//	I <Byte> <Platz> <Datei>  „Dateien sortieren“: liegt schon gleich groß als <Datei> da
//	Y 1, Y 0 <Byte> <n>  Fahrplan: Größen werden gelesen, Summe bisher, n Dateien ohne
//	Y 2 <n> <ms>        Größen lesen dauert zu lange, für den Rest abgeschaltet
//	L <Ordner>          Zielordner angelegt
//	Q 1, Q 0            leere Datei: Größe am Gerät wird erfragt, Antwort ist da
//	C <Zielpfad>        gibt es schon – Größe am Gerät wird verglichen
//
// Der Größenvergleich ist die einzige Größenabfrage. Gibt das Gerät keine Größe
// heraus (oder bei Dateien über 4 GB die falsche), gilt die vorhandene Datei als
// fertig – angefangene löscht Medusa selbst. Hängt das Gerät dabei, schaltet
// Medusa die Abfrage für den Rest ab ($nosize).
//
// Es wird NICHTS am Gerät aufsummiert: Menge und Tempo misst Medusa an den
// Dateien, die auf dem PC ankommen. Fertig ist eine Datei, wenn die Shell sie
// nicht mehr zum Schreiben offen hält und sie nicht mehr wächst.
func psAt(parent []string) string { return "$at=" + psQuote(strings.Join(parent, "/")) + "\n" }

// fullOf: Wird ein ganzer Speicher kopiert, ist danach sein ganzes Verzeichnis bekannt.
func fullOf(segs []string) string {
	if len(segs) == 1 {
		return segs[0]
	}
	return ""
}

func mtpCopyTreeFunc() string {
	return `function B64($s){ [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes([string]$s)) }
# Windows kopiert vom Handy nur, wenn der ganze Zielpfad unter 260 Zeichen bleibt,
# sonst passiert ohne Meldung nichts. Zu lange Namen behalten die vordere Hälfte
# und ein kurzes Kürzel, damit sich ähnliche Dateien nicht überschreiben.
function Fit($dir,$name,$most){
 $sep=[string][IO.Path]::DirectorySeparatorChar
 $d=$dir.TrimEnd($sep); $p=$d+$sep+$name
 if($name.Length -le 120 -and $p.Length -le $most){ return $p }
 if($p.Length -lt 248 -and ([IO.File]::Exists($p) -or [IO.Directory]::Exists($p))){ return $p }   # früher schon so kopiert
 $x=''; $b=$name; $i=$name.LastIndexOf('.'); if($most -ge 240 -and $i -gt 0 -and $name.Length-$i -le 10){ $x=$name.Substring($i); $b=$name.Substring(0,$i) }
 $n=[Math]::Min([int][Math]::Ceiling($b.Length/2),$most-$d.Length-$x.Length-6); if($n -lt 8){ $n=8 }; if($n -gt $b.Length){ $n=$b.Length }
 if([char]::IsHighSurrogate($b[$n-1])){ $n-- }
 $h=[BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash([Text.Encoding]::UTF8.GetBytes($name)),0,2).Replace('-','').ToLower()
 return $d+$sep+$b.Substring(0,$n).TrimEnd(' ','.')+'~'+$h+$x
}
# Kurzer Ordner für den Umweg, möglichst auf demselben Laufwerk.
function ShortDir($near){
 if($script:sdir){ return $script:sdir }
 $c=@(); try{ $c+=[IO.Path]::GetPathRoot($near) }catch{}; $c+=$env:PUBLIC; $c+=[IO.Path]::GetTempPath()
 foreach($r in $c){ if(-not $r){ continue }; $t=[IO.Path]::Combine($r,'~medusa'+$PID); try{ foreach($o in [IO.Directory]::GetDirectories($r,'~medusa*')){ if([IO.Path]::GetFileName($o) -match '^~medusa\d*$' -and ([DateTime]::UtcNow-[IO.Directory]::GetLastWriteTimeUtc($o)).TotalDays -gt 1){ [IO.Directory]::Delete($o,$true) } }; [void][IO.Directory]::CreateDirectory($t); $q=[IO.Path]::Combine($t,'x'); [IO.File]::WriteAllText($q,'x'); [IO.File]::Delete($q); $script:sdir=$t; return $t }catch{} }
 return $null
}
function Unlocked($p){ try{ $h=[IO.File]::Open($p,'Open','Read','Read'); $h.Close(); return $true }catch{ return $false } }
$ok=@{}; $full=@{}; $su=[Collections.ArrayList]@(); $taken=@{}; $twin=@{}   # $twin: Platz → Datei, die vielleicht schon dieselbe ist
# „Dateien sortieren“: $spot Kennung → Platz am Ziel, $way Ordner und Name → Platz
$spot=[Collections.Hashtable]::new([StringComparer]::Ordinal); $way=[Collections.Hashtable]::new([StringComparer]::Ordinal); $was=[Collections.Hashtable]::new([StringComparer]::Ordinal)
function PathOf($dir,$n){ if($sort){ return $way[$script:cl+'|'+$n] }; return (Fit $dir $n 240) }
if($known){ foreach($l in [IO.File]::ReadAllLines($known)){ if($l[0] -eq 'D'){ $full[$l.Substring(1)]=1 } elseif($l[0] -eq 'W'){ $t=$l.IndexOf([char]9); $was[$l.Substring(1,$t-1)]=$l.Substring($t+1) } elseif($l[0] -eq 'M'){ $t=$l.IndexOf([char]9); $q=$l.Substring($t+1); $spot[$l.Substring(1,$t-1)]=$q; if($q){ $taken[$q.ToLowerInvariant()]=1 } } else { $ok[$l.Substring(1)]=1 } } }
# Was über die Ordner am Handy schon bekannt ist (phoneLists), $at: Ordner am
# Handy, in dem der Eintrag für CopyTree liegt ($null = unbekannt)
$lists=[Collections.Hashtable]::new([StringComparer]::Ordinal); $ks=@{}
if($klist){ $kc=$null; foreach($l in [IO.File]::ReadAllLines($klist)){ if($l[0] -eq 'P'){ $kc=[Collections.ArrayList]@(); $lists[$l.Substring(1)]=$kc } else { [void]$kc.Add($l) } } }
function Names($end,$at,$n){ $l="J $end "+(B64 $at); if($n.Count -gt 0){ $l+=' '+(B64 ($n.ToArray() -join [string][char]10)) }; Write-Output $l; $n.Clear() }
# Goal: Zielordner einer Datei nach den Regeln in mediasel.go, '' = bleibt weg.
function Goal([string]$n,$local,$mode){
 if(-not $mode -or $mode -eq 'm'){ return $local }
 $x=''; $i=$n.LastIndexOf('.'); if($i -ge 0){ $x=$n.Substring($i).ToLowerInvariant() }
 if($x -match '^\.([rz][0-9][0-9]|[0-9][0-9][0-9])$'){ $x='.rar' }   # Teil eines Archivs
 $h=$null
 if($mevery.ContainsKey($x)){ $h=$mevery[$x] }
 elseif($mode -eq 'd' -and $mdown.ContainsKey($x)){ $h=$mdown[$x] }
 elseif(($mode -eq 'f' -or ($mode -eq 'd' -and -not $mrest)) -and -not $mx.ContainsKey($x)){ $h='' }
 if($h -eq $null){ return $local }
 if($h -eq ''){ return '' }
 return ($h+$local.Substring($mroot.Length))
}
# Have: Liegt vom Ordner $key samt Unterordnern alles schon am Ziel? Sammelt in
# $hv, was da ist. Nur ganz sichere Fälle: Liste bekannt, Größe bekannt und gleich.
function Have($key,$local,$mode,$rel){
 $kl=$lists[$key]; if($kl -eq $null){ return $false }
 foreach($e in $kl){
  if($e[0] -eq 'F'){
   $t=$e.IndexOf([char]9); $n=$e.Substring($t+1); $to=Goal $n $local $mode; if($to -eq ''){ continue }
   $p=Fit $to $n 240; if($sort){ $q=$p; $p=$spot[$q]; if($p -eq $null){ $p=$was[$q] }; if($p -eq $null){ return $false }; if($p -eq ''){ continue } }; if($script:ok.ContainsKey($p)){ continue }
   $z=[int64]$e.Substring(1,$t-1); if($z -le 0 -or -not [IO.File]::Exists($p) -or ([IO.FileInfo]$p).Length -ne $z){ return $false }
   [void]$script:hv.Add([string]$z+' '+(B64 $p))
  }
 }
 if(-not $mode){ [void]$script:hd.Add($local) }
 foreach($e in $kl){
  if($e[0] -eq 'D'){
   $n=$e.Substring(1); $cr=$null; $cm=$null
   if($mode){ $cr=$n; if($rel){ $cr=$rel+'/'+$n }; $cm=MediaSub $mode $cr; if($cm -eq 's'){ continue } }
   if(-not (Have ($key+'/'+$n) (Fit $local $n 200) $cm $cr)){ return $false }
  }
 }
 return $true
}
# Mit $phase (erster Durchgang) wird erst alles gelesen, dann kopiert RunPlan
# Ordner für Ordner aus dem Gelesenen, ohne einen Ordner noch einmal zu öffnen.
# Nach einem Neustart gelten die alten Verweise nicht mehr: Dann liest und
# kopiert CopyTree abwechselnd und lässt nach der Liste aus, was fertig ist.
$queue=$null; if($phase){ $queue=[Collections.ArrayList]@() }
function CopyDir($q){
 $script:cl=$q.L
 if($q.F.Count -gt 0){ CopyFiles $q.G $q.F $q.L $q.P }
 foreach($to in @($q.H.Keys | Sort-Object)){ CopyFiles $q.G $q.H[$to] $to $true }
}
function RunPlan(){
 $qq=$script:queue; $script:queue=$null; if($qq -eq $null){ return }
 $nd=0; $nf=0
 foreach($q in $qq){
  if($q.E){ continue }
  $nd++; $nf+=$q.C
  if($q.F.Count -gt 0){ [void][IO.Directory]::CreateDirectory($q.L) }
  foreach($to in $q.H.Keys){ [void][IO.Directory]::CreateDirectory($to); if(-not $sort){ Write-Output ("L "+(B64 $to)) } }
 }
 Write-Output ("P $nd $nf $szs $szu")
 for($qi=0; $qi -lt $qq.Count; $qi++){
  $q=$qq[$qi]; $qq[$qi]=$null
  if($q.E){ Write-Output ("G " + (B64 $q.E)); continue }
  Write-Output ("A " + $q.C + " " + (B64 $q.N) + " " + (B64 $q.K)); CopyDir $q
 }
}
# Größe vorab, beim Fahrplan: eine Frage nach der anderen, $szs = Summe, $szu = ohne
# Antwort. Dauert es zu lange oder kommt nichts, bleibt es für den Rest dabei.
$szs=[int64]0; $szn=0; $szu=0; $szt=[Diagnostics.Stopwatch]::new()
function SizeUp($c,$p){
 $z=$ks[$p]
 if(-not $z -and -not $nosum){
  $v=$szt.ElapsedMilliseconds; $szt.Start(); try{ $z=[int64]$c.ExtendedProperty('System.Size') }catch{ $z=0 }; $szt.Stop()
  $script:szn++; $t=$szt.ElapsedMilliseconds
  if($t-$v -gt 3000 -or ($szn -ge 50 -and $t/$szn -gt 60) -or $t -gt 240000 -or ($szn -eq 30 -and $szu -ge 29)){ $script:nosum=$true; [void]$su.Add('Y 2 '+$szn+' '+$t) }
  if($z -gt 0 -and $z -lt 4294967295){ $ks[$p]=$z }
 }
 if($z -gt 0 -and $z -lt 4294967295){ $script:szs+=$z } else { $script:szu++ }
}
$unread=0; $nread=0; $badall=0; $direct=0; $oks=0; $sel=192; if(-not $base){ $base=1 }; if(-not $max){ $max=$base }
# Dateien eines Ordners: neue in Portionen von höchstens $max an Windows geben,
# alles Übrige einzeln. Nie alles auf einmal: Windows rechnet vorher jede Datei
# durch und hängt, wenn das Handy eine davon nicht beschreibt.
function CopyFiles($g,$files,$dir,$part){   # $part: nur ein Teil der Dateien des Ordners
 if($script:vmax -and -not $script:insplit){   # gemessene Werte: Videos mit ihren eigenen
  $fa=[Collections.ArrayList]@(); $fv=[Collections.ArrayList]@()
  foreach($c in $files){ if([string]$c.Name -match '\.(mp4|m4v|mkv|mov|avi|3gp|webm|mpg|mpeg|ts|mts)$'){ [void]$fv.Add($c) } else { [void]$fa.Add($c) } }
  if($fv.Count -gt 0){
   $script:insplit=$true
   if($fa.Count -gt 0){ CopyFiles $g $fa $dir $true }
   $sv=@($script:base,$script:max,$script:wait,$script:delay)
   $script:base=$vmax; $script:max=[Math]::Min($vmax,$sv[0]); if($sv[1] -ge $sv[0]){ $script:max=$vmax }; $script:wait=$vwait; $script:delay=$vdelay
   CopyFiles $g $fv $dir ($part -or $fa.Count -gt 0)
   $script:base=$sv[0]; $script:max=$sv[1]; $script:wait=$sv[2]; $script:delay=$sv[3]; $script:insplit=$false
   return
  }
 }
 $paths=[Collections.ArrayList]@(); $names=[Collections.ArrayList]@()
 foreach($c in $files){
  $p=PathOf $dir $c.Name
  if(-not $p.EndsWith([string]$c.Name,[StringComparison]::Ordinal)){ continue }   # gekürzter Name: geht nur einzeln
  if(-not $script:ok.ContainsKey($p) -and -not [IO.File]::Exists($p) -and -not $twin.ContainsKey($p) -and -not ($skip -contains (B64 $p))){ [void]$paths.Add($p); [void]$names.Add([string]$c.Name) }
 }
 if($script:oks -ge 100){ $script:max=$base }   # nach einem Hänger lief es wieder gut
 $m=[int]$script:max
 if($paths.Count -ge 2 -and $m -ge 2 -and -not $nobatch){
  [void][IO.Directory]::CreateDirectory($dir)
  if(-not $part -and $paths.Count -eq $files.Count -and $paths.Count -le $m){ CopyBatch $g $dir $paths '*' }
  else{ # namentlich, in Portionen
   $pp=[Collections.ArrayList]@(); $nn=[Collections.ArrayList]@()
   for($i=0; $i -lt $paths.Count; $i++){
    if(-not $names[$i].Contains(';')){ [void]$pp.Add($paths[$i]); [void]$nn.Add($names[$i]) }
    if($pp.Count -ge $m -or ($i -eq $paths.Count-1 -and $pp.Count -ge 2)){
     if(-not $script:nospec){ CopyBatch $g $dir $pp ($nn -join ';') }
     $pp=[Collections.ArrayList]@(); $nn=[Collections.ArrayList]@()
    }
   }
  }
 }
 foreach($c in $files){ $p=PathOf $dir $c.Name; if(-not $script:ok.ContainsKey($p)){ CopyTree $c $p } }
}
function CopyBatch($g,$dir,$paths,$spec){
 $t1=[DateTime]::UtcNow
 foreach($fl in $script:sel,192,64){   # nur Dateien, mit bzw. ohne versteckte
  $x=$g.Items(); $x.Filter($fl,$spec); $k=[int]$x.Count
  if($k -eq $paths.Count){ $script:sel=$fl; break }
 }
 $pre=[int]([DateTime]::UtcNow-$t1).TotalMilliseconds
 if($pre -gt 150*$paths.Count -and $spec -ne '*'){ $script:nospec=$true }   # Auswählen dauert länger als einzeln kopieren
 if($k -ne $paths.Count){   # Auswahl stimmt nicht: lieber einzeln
  Write-Output ("W " + $k + " " + $paths.Count)
  if($spec -ne '*'){ $script:nospec=$true } else { $script:badall++; if($script:badall -ge 3){ $script:nobatch=$true } }
  return
 }
 foreach($p in $paths){ Write-Output ("E " + (B64 $p)) }
 Write-Output ("B " + $paths.Count + " " + (B64 $dir))
 $t0=[DateTime]::UtcNow
 $d=$sh.Namespace($dir); $d.CopyHere($x,` + copyFlags + `)
 $took=[int]([DateTime]::UtcNow-$t0).TotalMilliseconds
 # Kehrt CopyHere erst nach dem Kopieren zurück, ist jetzt (fast) alles da.
 # Sonst kopiert Windows im Hintergrund weiter: dann warten; ob nichts mehr
 # kommt, entscheidet Medusa.
 $sync=$null; $sz=@{}; $fin=@{}; $q=0; $qz=1500; if($wait){ $qz=8000 }
 while($true){
  $have=0; $chg=$false
  foreach($p in $paths){
   if($fin.ContainsKey($p)){ $have++; continue }
   if(-not [IO.File]::Exists($p)){ continue }
   $have++; $s=[int64]([IO.FileInfo]$p).Length
   if(-not $sz.ContainsKey($p) -or $sz[$p] -ne $s){ $sz[$p]=$s; $chg=$true; continue }
   $e=5000; if($sync){ $e=400 }
   if(($s -gt 0 -or $q -ge $e) -and (Unlocked $p)){ $fin[$p]=$s }
  }
  if($flag -and [IO.File]::Exists($flag)){ [IO.File]::Delete($flag); $sync=$true; $q=0 }   # eine Datei abgelehnt: Rest einzeln
  if($sync -eq $null){ $sync=($have*2 -ge $paths.Count); if($sync){ $script:direct=3 } }
  if($chg){ $q=0 } else { $q+=100 }
  if($fin.Count -eq $paths.Count){ break }
  if($sync -and $fin.Count -eq $have -and $q -ge $qz){ break }
  Start-Sleep -Milliseconds 100
 }
 foreach($p in $paths){ if($fin.ContainsKey($p)){ $script:ok[$p]=1; Write-Output ("T " + $fin[$p] + " " + (B64 $p)) } }
 $script:oks+=$fin.Count
 Write-Output ("Z " + $took + " " + $pre)
}
function CopyTree($it,$local,$mode,$rel){   # $mode/$rel: Auswahl „Nur Medien“, siehe mediasel.go
 if($it.IsFolder){
  if($script:full.ContainsKey($local)){ return }   # in diesem Vorgang schon ganz kopiert
  $up=$script:at; $key=$null; if($up -ne $null){ $key=[string]$it.Name; if($up){ $key=$up+'/'+$key } }
  if($key -and $lists.Count -gt 0){
   $script:hv=[Collections.ArrayList]@(); $script:hd=[Collections.ArrayList]@()
   if(Have $key $local $mode $rel){
    foreach($d in $script:hd){ [void][IO.Directory]::CreateDirectory($d); Write-Output ("L "+(B64 $d)) }
    foreach($h in $script:hv){ Write-Output ("S " + $h) }
    Write-Output ("H " + $script:hv.Count + " " + (B64 $key)); Write-Output ("G " + (B64 $local)); return
   }
  }
  if($skip -contains (B64 $local)){ $script:unread++; Write-Output ("N " + (B64 $it.Name)); return }   # hing beim Einlesen: erst alles andere
  $u=$script:unread; $rt=[DateTime]::UtcNow
  Write-Output ("O " + (B64 $it.Name) + " " + (B64 $local))
  if(-not $mode){ [void][IO.Directory]::CreateDirectory($local) }
  $g=$it.GetFolder; $all=$null; if($g -ne $null){ $all=$g.Items() }
  if($all -eq $null){ $script:unread++; Write-Output ("N " + (B64 $it.Name)); return }
  $files=[Collections.ArrayList]@(); $dirs=[Collections.ArrayList]@(); $homes=@{}; $hn=0; $ms=@{}; $left=$false; $dn=0; $ya=$false; $kt=[DateTime]::UtcNow; $nm=B64 $it.Name
  $jn=[Collections.ArrayList]@()
  foreach($c in $all){
   $cn=[string]$c.Name
   if($c.IsFolder){
    if($key){ [void]$jn.Add('D'+$cn) }
    if($mode){ $cr=$cn; if($rel){ $cr=$rel+'/'+$cn }; $cm=MediaSub $mode $cr; if($cm -eq 's'){ continue }; $ms[$cn]=$cm }
    [void]$dirs.Add($c)
   } else {
    if($key){ [void]$jn.Add('F'+$cn) }
    $to=Goal $cn $local $mode; if($to -eq ''){ $left=$true; continue }
    $p=Fit $to $cn 240
    if($sort){ $p=Spot $p $cn; if($p -eq ''){ $left=$true; continue }; $way[$local+'|'+$cn]=$p; $to=[IO.Path]::GetDirectoryName($p) }
    if($to -ceq $local){ [void]$files.Add($c) }
    else {
     $left=$true; $hn++
     if(-not $homes.ContainsKey($to)){ $homes[$to]=[Collections.ArrayList]@() }
     [void]$homes[$to].Add($c)
    }
    if($script:ok.Count -and $script:ok.ContainsKey($p)){ $dn++ }
    elseif($script:queue -ne $null){ if(-not $ya){ $ya=$true; if(-not $nosum){ Write-Output 'Y 1' } }; SizeUp $c $p }
   }
   if($jn.Count -ge 400){ Names 0 $key $jn }
   $kn=[DateTime]::UtcNow; if(($kn-$kt).TotalMilliseconds -ge 500){ $kt=$kn; Write-Output ("K 0 " + ($files.Count+$hn) + " " + $dirs.Count + " " + $dn + " " + $nm) }   # Zwischenstand
  }
  if($key){
   Names 1 $key $jn
   $kl=$lists[$key]; if($kl){ foreach($e in $kl){ if($e[0] -eq 'F' -and $e[1] -ne '-'){ $t=$e.IndexOf([char]9); $n=$e.Substring($t+1); $to=Goal $n $local $mode; if($to -ne ''){ $p=Fit $to $n 240; if($sort){ $p=$spot[$p] }; if($p){ $ks[$p]=[int64]$e.Substring(1,$t-1) } } } } }   # Größen, die niemand mehr erfragen muss
  }
  if($su.Count -gt 0){ foreach($x in $su.ToArray()){ Write-Output $x }; $su.Clear() }
  if($ya){ Write-Output ("Y 0 " + $szs + " " + $szu) }
  Write-Output ("K 1 " + ($files.Count+$hn) + " " + $dirs.Count + " " + $dn + " " + $nm)
  $q=[pscustomobject]@{G=$g;F=$files;H=$homes;L=$local;P=$left;N=[string]$it.Name;K=$key;C=($files.Count+$hn-$dn);E=$null}
  if($script:queue -eq $null){ CopyDir $q } elseif($q.C -gt 0){ [void]$script:queue.Add($q) }
  if($script:queue -ne $null -or $q.C -eq 0){   # Atempause fürs Handy, alle 25 Ordner eine längere
   $script:nread++; $z=[Math]::Min(5000,[Math]::Max(200,([DateTime]::UtcNow-$rt).TotalMilliseconds/10)); if($script:nread % 25 -eq 0){ $z=[Math]::Max(3000,$z) }
   Start-Sleep -Milliseconds ([int]$z)
  }
  if($key){ $script:at=$key }
  foreach($c in $dirs){
   $cr=$null; $cm=$null; if($mode){ $cm=$ms[[string]$c.Name]; $cr=$c.Name; if($rel){ $cr=$rel+'/'+$c.Name } }
   CopyTree $c (Fit $local $c.Name 200) $cm $cr
  }
  $script:at=$up
  if($u -eq $script:unread){ if($script:queue -eq $null){ Write-Output ("G " + (B64 $local)) } else { [void]$script:queue.Add([pscustomobject]@{E=$local}) } }
  return
 }
 if($skip -contains (B64 $local)){ return }
 $dir=[IO.Path]::GetDirectoryName($local); [void][IO.Directory]::CreateDirectory($dir)
 if([IO.File]::Exists($local)){
  $ls=[int64]([IO.FileInfo]$local).Length
  $rs=[int64]0
  if($ls -gt 0 -and $ks[$local] -eq $ls){ Write-Output ("S " + $ls + " " + (B64 $local)); return }   # Größe schon bekannt
  if(-not $nosize){ Write-Output ("C " + (B64 $local)); try{ $rs=[int64]$it.ExtendedProperty('System.Size') }catch{} }
  if($rs -le 0 -or $rs -eq 4294967295 -or ($ls -band 4294967295) -eq ($rs -band 4294967295)){ Write-Output ("S " + $ls + " " + (B64 $local)); return }
  [IO.File]::Delete($local)
 }
 $w=$twin[$local]
 if($w -and [IO.File]::Exists($w)){   # gibt es schon: gleich groß = fertig
  $ls=[int64]([IO.FileInfo]$w).Length; $rs=[int64]0; if($ks[$local]){ $rs=$ks[$local] }
  if($rs -le 0 -and -not $nosize){ Write-Output ("C " + (B64 $w)); try{ $rs=[int64]$it.ExtendedProperty('System.Size') }catch{} }
  if($rs -gt 0 -and $rs -ne 4294967295 -and ($ls -band 4294967295) -eq ($rs -band 4294967295) -and -not (ZeroEnd $w)){ $script:ok[$w]=1; Write-Output ("I " + $ls + " " + (B64 $local) + " " + (B64 $w)); return }
 }
 $final=$null; $nm=[string]$it.Name
 if(-not $local.EndsWith($nm,[StringComparison]::Ordinal)){   # Name wurde gekürzt: erst in einen kurzen Ordner, dann umbenennen
  $t=ShortDir $local; if($t){ $final=$local; $dir=$t; $local=[IO.Path]::Combine($t,$nm); try{ [IO.File]::Delete($local) }catch{} }
 }
 if($flag){ [IO.File]::Delete($flag) }
 if($final){ Write-Output ("F " + (B64 $final) + " " + (B64 $local)) } else { Write-Output ("F " + (B64 $local)) }
 $d=$sh.Namespace($dir); $d.CopyHere($it,` + copyFlags + `)
 # Merken, ob Windows erst nach dem Kopieren zurückkehrt: Dann ist eine leere
 # Datei wirklich leer und muss nicht lange beobachtet werden.
 # Hat sich das 20-mal hintereinander bestätigt, entfällt die Gegenprobe: Bei
 # Dateien von 30 KB dauerte sie so lange wie das Schreiben.
 $sure=$false
 if([IO.File]::Exists($local)){ if(([IO.FileInfo]$local).Length -gt 0){ if(Unlocked $local){ $script:direct++; $sure=($script:direct -gt 20) } else { $script:direct=-1000 } } } else { $script:direct=-1000 }
 $e=50; if($script:direct -ge 3){ $e=4 }
 # „Kopiervorgang abwarten“ ($wait): Der nächste Auftrag geht erst raus, wenn
 # dieser sicher erledigt ist, sonst sammeln sie sich in Windows an. Eine leere
 # Datei gilt nur dann als fertig, wenn sie auch am Handy leer ist.
 $ask=($wait -and -not $nosize); if($ask){ $e=[Math]::Min($e,10) } elseif($wait -and $e -gt 4){ $e=150 }
 $need=1; if($wait -and $script:direct -lt 3){ $need=2 }
 $n=0; $last=[int64]-1; $stab=0; $ms=20
 while($true){
  if([IO.File]::Exists($local)){
   $sz=[int64]([IO.FileInfo]$local).Length
   if($sure -and $sz -gt 0){ $last=$sz; break }
   # Leere Datei: Windows legt sie gerade an. Nicht anfassen – ein Öffnen in
   # diesem Moment könnte das Hineinschreiben verhindern.
   if($sz -eq $last -and ($sz -eq 0 -or (Unlocked $local))){ $stab++ } else { $stab=0 }
   $last=$sz
   if($sz -ge 4194304){ $ms=80; if($stab -ge 3){ break } }   # große Datei: gründlich
   elseif($sz -gt 0){ if($stab -ge $need){ break } }              # kleine: einmal gegenprüfen genügt
   else { # leer: könnte noch wachsen
    $ms=100
    if($stab -ge $e -and (Unlocked $local)){
     if(-not $ask){ break }
     $ask=$false; $rs=[int64]-1; Write-Output 'Q 1'
     try{ $v=$it.ExtendedProperty('System.Size'); if($v -ne $null){ $rs=[int64]$v } }catch{}
     Write-Output 'Q 0'
     if($rs -eq 0){ break }
     if($rs -gt 0){ $e=[int]::MaxValue } else { $e=150 }   # da kommt noch etwas; unbekannt: lange zusehen
    }
   }
  } else { $n+=$ms; $ms=80; if($n -ge 1800000){ break } }
  # Windows hat diese Datei mit einer Meldung abgelehnt, Medusa hat sie geschlossen.
  if($flag -and [IO.File]::Exists($flag)){
   $ms=300; if($wait){ $ms=1000 }; Start-Sleep -Milliseconds $ms; [IO.File]::Delete($flag)
   if(-not [IO.File]::Exists($local) -or ([IO.FileInfo]$local).Length -eq 0){ try{ [IO.File]::Delete($local) }catch{}; $last=-1; break }
  }   # Geduld: ob nichts mehr kommt, entscheidet Medusa
  Start-Sleep -Milliseconds $ms
 }
 if($final -and $last -ge 0){
  try{ $wt=[IO.File]::GetLastWriteTimeUtc($local); [IO.File]::Move($local,$final); [IO.File]::SetLastWriteTimeUtc($final,$wt) }catch{ $last=-1; try{ [IO.File]::Delete($local) }catch{} }
 }
 if($final){ try{ [IO.Directory]::Delete($script:sdir) }catch{}; $script:sdir=$null }   # nur, wenn er leer ist
 if($last -ge 0){ $script:oks++; Write-Output ("D " + $last) } else { Write-Output ("X " + (B64 $it.Name)) }
 if($wait){ $ms=100; if($script:direct -ge 3){ $ms=20 }; Start-Sleep -Milliseconds $ms } elseif($delay -gt 0){ Start-Sleep -Milliseconds $delay }
}
`
}

// mtpSpaceScript: Kapazität/frei des Speichers name im Geräteordner $f.
func mtpSpaceScript(name string) string {
	return `$it=$null; foreach($i in $f.Items()){ if($i.Name -eq ` + psQuote(name) + `){ $it=$i; break } }
if($it -eq $null){ exit 1 }
foreach($o in @($it,$it.GetFolder.Self)){
 $c=$o.ExtendedProperty('System.Capacity'); $r=$o.ExtendedProperty('System.FreeSpace')
 if($c -and $r -ne $null){ Write-Output ("R " + [string][uint64]$c + " " + [string][uint64]$r); exit 0 }
}
$t=''; $l=''
for($k=0; $k -lt 12; $k++){
 $h=[string]$f.GetDetailsOf($null,$k)
 if($h -match 'Frei|Free'){ $l=$f.GetDetailsOf($it,$k) } elseif($h -match 'Gesamt|Total|Kapaz|Capacity'){ $t=$f.GetDetailsOf($it,$k) }
}
Write-Output ("T " + $t + "|" + $l)
`
}

func mtpPushTreeFunc() string {
	return `# Liest Windows die Datei am PC noch? Solange läuft der Auftrag: Am Handy steht
# der Name schon da, bevor der Inhalt übertragen ist.
function Busy($p){ try{ $h=[IO.File]::Open($p,'Open','Read','None'); $h.Close(); return $false }catch{ return ($_.Exception.GetBaseException() -is [IO.IOException]) } }
function PushTree($local,$mf){
 $it=Get-Item -LiteralPath $local
 if($it.PSIsContainer){
  $sub=$null; foreach($x in $mf.Items()){ if($x.Name -eq $it.Name){ $sub=$x.GetFolder; break } }
  if($sub -eq $null){ $mf.NewFolder($it.Name); foreach($x in $mf.Items()){ if($x.Name -eq $it.Name){ $sub=$x.GetFolder; break } } }
  if($sub -eq $null){ return }
  foreach($c in Get-ChildItem -LiteralPath $local){ PushTree $c.FullName $sub }
 } else {
  $exists=$false; foreach($x in $mf.Items()){ if($x.Name -eq $it.Name){ $exists=$true; break } }
  if($exists){ return }
  Write-Output ("> " + $it.Name)
  $mf.CopyHere($local,` + copyFlags + `)
  $n=0; while($n -lt 6000){ $ok=$false; foreach($x in $mf.Items()){ if($x.Name -eq $it.Name){ $ok=$true; break } }; if($ok){ break }; Start-Sleep -Milliseconds 100; $n++ }
  if($wait){ $k=0; $n=0; while($k -lt 3 -and $n -lt 36000){ if(Busy $local){ $k=0 } else { $k++ }; Start-Sleep -Milliseconds 100; $n++ } } elseif($delay -gt 0){ Start-Sleep -Milliseconds $delay }
 }
}
`
}

func psExe() string { return "powershell" }
func psArgs() []string {
	return []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command"}
}
