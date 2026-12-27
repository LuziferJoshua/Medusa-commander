//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// MTP-Geräte können immer nur EINE Sache gleichzeitig. Darum wird jeder
// Shell-Zugriff serialisiert (mtpMu) und die Anzeige gecacht, damit das Blättern
// flüssig bleibt und das Gerät nicht bei jedem Neuzeichnen abgefragt wird.
var (
	mtpDevCache      []driveInfo
	mtpDevAt         time.Time
	mtpDevRefreshing bool
	mtpLook          phoneLook
	mtpDevWait       = 6 * time.Second // nach einem Hänger länger
	mtpDevNote       string
	mtpListMu        sync.Mutex
	mtpListCache     = map[string]mtpCacheEntry{}
)

type mtpCacheEntry struct {
	at   time.Time
	list []mtpEntry
}

// ps führt ein PowerShell-Skript aus (serialisiert, mit Zeitlimit).
func ps(script string) ([]byte, error) { return psTimeout(script, 40*time.Second) }

func psTimeout(script string, d time.Duration) ([]byte, error) {
	mtpMu.Lock()
	defer mtpMu.Unlock()
	return psRun(script, d)
}

// psBack ist ps für Nebenabfragen (Laufwerksliste, Auffrischen): Läuft eine Kopie
// mit dem Handy, bleiben sie aus – es verträgt nur einen Zugriff gleichzeitig.
func psBack(script string) ([]byte, error) {
	mtpMu.Lock()
	defer mtpMu.Unlock()
	if mtpCopying.Load() {
		return nil, errors.New("Handy ist mit einer Kopie beschäftigt")
	}
	return psRun(script, 40*time.Second)
}

func psRun(script string, d time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	args, tidy := psShort([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script})
	defer tidy()
	cmd := exec.CommandContext(ctx, "powershell", args...)
	hideCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	type result struct {
		out []byte
		err error
	}
	res := make(chan result, 1)
	go func() {
		out, err := cmd.Output()
		res <- result{out, err}
	}()
	select {
	case r := <-res:
		if ctx.Err() != nil && r.err != nil {
			return r.out, errMtpHang
		}
		return r.out, r.err
	case <-time.After(d + 5*time.Second): // lässt sich nicht einmal beenden: hängt im USB-Treiber
		return nil, errMtpHang
	}
}

var errMtpHang = errors.New("Windows bekommt vom Handy keine Antwort (Zeit abgelaufen)")

// usbReenumerate meldet das Gerät per PnP neu an (Disable + Enable) – wie Aus-
// und wieder Anstecken, ohne das Kabel anzufassen. Braucht Administratorrechte
// (Medusa läuft erhöht).
func usbReenumerate(deviceName string) error {
	e := usbReenumFast(deviceName)
	if e == nil || e == errUsbBusy {
		return e
	}
	devLog("Schneller Reset ging nicht (%v), nehme den Weg über PowerShell", e)
	q := psQuote("*" + deviceName + "*")
	script := "$d = Get-PnpDevice -PresentOnly -ErrorAction SilentlyContinue | " +
		"Where-Object { $_.FriendlyName -like " + q + " } | Select-Object -First 1\n" +
		"if($d -eq $null){ [Console]::Error.WriteLine('NOTFOUND'); exit 1 }\n" +
		"Disable-PnpDevice -InstanceId $d.InstanceId -Confirm:$false -ErrorAction Stop\n" +
		"Start-Sleep -Milliseconds 900\n" +
		"for($k=0; $k -lt 6; $k++){ try{ Enable-PnpDevice -InstanceId $d.InstanceId -Confirm:$false -ErrorAction Stop; break }catch{ if($k -eq 5){ throw }; Start-Sleep -Milliseconds 700 } }\n"
	out, err := psTimeout(script, 30*time.Second)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(bytes.TrimSpace(ee.Stderr)) > 0 { // den echten Grund nennen
			if s := strings.TrimSpace(string(ee.Stderr)); !strings.Contains(s, "NOTFOUND") {
				return errors.New(s)
			}
			return errUsbNotFound
		}
		return err
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		return fmt.Errorf("%s", firstLine(s))
	}
	return nil
}

const psSeen = `$ErrorActionPreference='SilentlyContinue'
$s=New-Object -ComObject Shell.Application
$pc=$s.Namespace(17)
$o=@()
foreach($i in $pc.Items()){ if(($i.Path -notmatch '^[A-Za-z]:') -and $i.IsFolder){ $o+=[PSCustomObject]@{ n=$i.Name; p=[string]$i.Path } } }
ConvertTo-Json -Compress @($o)`

// mtpSeenNow fragt frisch, welche tragbaren Geräte Windows zeigt.
func mtpSeenNow() ([]mtpSeen, error) {
	out, err := psTimeout(psSeen, 12*time.Second)
	if err != nil {
		return nil, err
	}
	return parseSeen(out), nil
}

// mtpListQuick liest einen Ordner und gibt nach kurzer Zeit auf.
func mtpListQuick(path string) ([]mtpEntry, error) {
	return mtpListVia(func(s string) ([]byte, error) { return psTimeout(s, 12*time.Second) }, path, 2*time.Second)
}

// mtpForget verwirft alles Gemerkte über ein Gerät, auch die Laufwerksliste.
func mtpForget(dev string) {
	mtpListMu.Lock()
	for k := range mtpListCache {
		if d := strings.TrimPrefix(k, mtpPrefix); d == dev || strings.HasPrefix(d, dev+`\`) {
			delete(mtpListCache, k)
		}
	}
	mtpDevAt = time.Time{}
	mtpListMu.Unlock()
}

// mtpSpaceReal liest Kapazität und freien Platz eines MTP-Speichers DIREKT aus
// der Laufwerksinfo. Drei Wege, weil Geräte unterschiedlich antworten: am
// Eintrag, am geöffneten Ordner, zuletzt über die Textspalten des Explorers.
func mtpSpaceReal(path string) (used, capB int64, ok bool) {
	segs := mtpSegments(path)
	if len(segs) < 1 {
		return 0, 0, false
	}
	script := psHead() + "[Console]::OutputEncoding=[Text.Encoding]::UTF8\n" + psNavigate(mtpDeviceName(path), nil) + mtpSpaceScript(segs[0])
	out, err := psTimeout(script, 20*time.Second)
	devLog("Laufwerksinfo %s: %q err=%v", segs[0], strings.TrimSpace(string(out)), err)
	return parseSpace(string(out))
}

// mtpDevices liefert die angeschlossenen tragbaren Geräte (Handys/Tablets) als
// virtuelle Laufwerke. NICHT blockierend: liefert den Cache sofort und stößt bei
// Bedarf im Hintergrund eine Aktualisierung an (die Shell-Abfrage dauert etwas).
func mtpDevicesReal() []driveInfo {
	mtpListMu.Lock()
	d, fresh, busy := mtpDevCache, time.Since(mtpDevAt) < mtpDevWait, mtpDevRefreshing
	if !fresh && !busy && !mtpCopying.Load() && !mtpSetup.Load() && Focused.Load() { // während einer Kopie das Gerät in Ruhe lassen
		mtpDevRefreshing = true
		go func() {
			nodes := usbNodes()
			mtpListMu.Lock()
			if !mtpLook.want(time.Now(), nodes, len(mtpDevCache)) {
				mtpDevAt, mtpDevRefreshing = time.Now(), false
				mtpListMu.Unlock()
				return
			}
			mtpListMu.Unlock()
			mtpEnumerate()
		}()
	}
	mtpListMu.Unlock()
	return d
}

// mtpEnumNow fragt sofort ab und sagt, wie viele Laufwerke da sind.
func mtpEnumNow() (int, error) {
	mtpListMu.Lock()
	mtpListCache = map[string]mtpCacheEntry{}
	mtpDevRefreshing = true
	mtpListMu.Unlock()
	err := mtpEnumerate()
	return len(mtpDevices()), err
}

func mtpEnumerate() error {
	// Robust: NUR die Gerätenamen holen (nicht blockierend, verträgt gesperrte
	// Geräte). Die Speicher werden danach über die bewährte Ordner-Abfrage
	// ermittelt – so verschwindet kein Gerät, wenn eine Zusatzabfrage hakt.
	out, err := psBack(psSeen)
	var devs []driveInfo
	if err != nil { // nicht abfragbar (z. B. läuft gerade eine Kopie): alte Liste behalten
		mtpListMu.Lock()
		mtpDevAt, mtpDevRefreshing, mtpDevWait = time.Now(), false, 6*time.Second
		if err == errMtpHang {
			mtpDevWait = 45 * time.Second
		}
		mtpNoteLocked("nicht abfragbar: " + err.Error())
		mtpListMu.Unlock()
		return err
	}
	{
		seen := parseSeen(out)
		mtpRemember(seen)
		for _, d := range seen {
			name := d.name
			if name == "" {
				continue
			}
			storages, lerr := mtpListVia(psBack, mtpPrefix+name, time.Minute) // Speicher wechseln selten
			added := false
			if lerr == nil {
				for _, s := range storages {
					if s.dir {
						devs = append(devs, driveInfo{root: mtpPrefix + name + `\` + s.name,
							label: name + " · " + s.name, kind: "MTP"})
						added = true
					}
				}
			}
			if !added { // kein Speicher sichtbar (gesperrt/nicht freigegeben) -> Gerät selbst
				devs = append(devs, driveInfo{root: mtpPrefix + name, label: name, kind: "MTP"})
			}
		}
	}
	mtpListMu.Lock()
	mtpDevCache, mtpDevAt, mtpDevRefreshing, mtpDevWait = devs, time.Now(), false, 6*time.Second
	names := ""
	for _, d := range devs {
		names += " [" + d.label + "]"
	}
	mtpNoteLocked(fmt.Sprintf("%d%s", len(devs), names))
	mtpListMu.Unlock()
	return nil
}

func mtpNoteLocked(s string) { // nur Änderungen ins Protokoll
	if s != mtpDevNote {
		mtpDevNote = s
		devLog("MTP-Laufwerke in Windows: %s", s)
	}
}

// mtpList liest EINEN Ordner (stufenweise) und cacht das Ergebnis.
func mtpListReal(path string) ([]mtpEntry, error) { return mtpListVia(ps, path, 15*time.Second) }

// mtpListBack wie mtpListReal, aber nur wenn das Handy gerade nicht kopiert.
func mtpListBack(path string) ([]mtpEntry, error) {
	return mtpListVia(psBack, path, 15*time.Second)
}

func mtpListVia(ps func(string) ([]byte, error), path string, keep time.Duration) ([]mtpEntry, error) {
	mtpListMu.Lock()
	if c, ok := mtpListCache[path]; ok && time.Since(c.at) < keep && (len(c.list) > 0 || time.Since(c.at) < 6*time.Second) {
		l := c.list
		mtpListMu.Unlock()
		return l, nil
	}
	mtpListMu.Unlock()

	dev := mtpNow(mtpDeviceName(path))
	var segs strings.Builder
	for _, s := range mtpSegments(path) {
		if segs.Len() > 0 {
			segs.WriteByte(',')
		}
		segs.WriteString(psQuote(s))
	}
	script := `$ErrorActionPreference='SilentlyContinue'
$s=New-Object -ComObject Shell.Application
$pc=$s.Namespace(17)
$f=$null
foreach($i in $pc.Items()){ if($i.Name -eq ` + psQuote(dev) + `){ $f=$i.GetFolder; break } }
if($f -eq $null){ Write-Output '[]'; exit }
foreach($seg in @(` + segs.String() + `)){ $n=$null; foreach($i in $f.Items()){ if($i.Name -eq $seg){ $n=$i.GetFolder; break } }; if($n -eq $null){ Write-Output '[]'; exit }; $f=$n }
$r=@()
foreach($i in $f.Items()){ $dm=$i.ExtendedProperty('System.DateModified'); $ds=''; if($dm){ $ds=$dm.ToString('o') }; $r+=[PSCustomObject]@{ n=$i.Name; d=[bool]$i.IsFolder; s=[int64]($i.ExtendedProperty('System.Size')); m=$ds } }
ConvertTo-Json -Compress @($r)`
	out, err := ps(script)
	if err != nil {
		return nil, err
	}
	list := parseMtpEntries(out)
	mtpListMu.Lock()
	if len(mtpListCache) > 200 {
		mtpListCache = map[string]mtpCacheEntry{}
	}
	mtpListCache[path] = mtpCacheEntry{time.Now(), list}
	mtpListMu.Unlock()
	phonePut(path, list)
	return list, nil
}

// mtpInvalidate verwirft den Cache eines Pfades (nach Schreibvorgängen).
func mtpInvalidate(path string) {
	mtpListMu.Lock()
	delete(mtpListCache, path)
	mtpListMu.Unlock()
}

type mtpRaw struct {
	N string `json:"n"`
	D bool   `json:"d"`
	S int64  `json:"s"`
	M string `json:"m"`
}

func parseMtpEntries(b []byte) []mtpEntry {
	b = []byte(strings.TrimSpace(string(b)))
	if len(b) == 0 {
		return nil
	}
	var raws []mtpRaw
	if b[0] == '[' {
		json.Unmarshal(b, &raws)
	} else {
		var one mtpRaw
		if json.Unmarshal(b, &one) == nil {
			raws = []mtpRaw{one}
		}
	}
	out := make([]mtpEntry, 0, len(raws))
	for _, r := range raws {
		if r.N == "" {
			continue
		}
		e := mtpEntry{name: r.N, dir: r.D, size: r.S}
		if r.M != "" {
			if t, err := time.Parse(time.RFC3339, r.M); err == nil {
				e.mtime = t
			}
		}
		out = append(out, e)
	}
	return out
}

// mtpCached: ist dieser MTP-Ordner schon im Cache (dann kein Splash nötig)?
func mtpCached(path string) bool {
	mtpListMu.Lock()
	defer mtpListMu.Unlock()
	c, ok := mtpListCache[path]
	return ok && time.Since(c.at) < 15*time.Second
}
