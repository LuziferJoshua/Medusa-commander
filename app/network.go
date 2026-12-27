package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"medusa2/tcl"
)

// Netzwerk: Computer im eigenen Netz suchen, ihre Freigaben zeigen und öffnen.
// Danach ist eine Freigabe ein ganz normaler Ordner (\\Rechner\Freigabe) –
// kopieren geht in beide Richtungen.

type netHost struct{ ip, name string }

// title: „BUERO-PC  (192.168.1.20)“
func (h netHost) title() string {
	if h.name == "" {
		return h.ip
	}
	return h.name + "  (" + h.ip + ")"
}

type netShare struct{ name, note string }

type netRange struct {
	own  net.IP
	mask net.IPMask
}

// netRanges ermittelt eigene IP-Adressen und Subnetzmasken aller aktiven
// Netzwerkkarten.
func netRanges() []netRange {
	out := simRanges()
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if ip := n.IP.To4(); ip != nil && ip.IsPrivate() {
				out = append(out, netRange{ip, n.Mask})
			}
		}
	}
	return out
}

// hosts: alle Adressen des Subnetzes ohne die eigene. Bei sehr großen Netzen
// (mehr als 1024 Adressen) nur der Bereich rund um die eigene Adresse.
func (r netRange) hosts() []string {
	ones, _ := r.mask.Size()
	if ones < 22 {
		ones = 24
	}
	own := binary.BigEndian.Uint32(r.own.To4())
	size := uint32(1) << (32 - ones)
	first := own &^ (size - 1)
	var out []string
	for i := uint32(1); i+1 < size; i++ {
		if first+i != own {
			ip := make(net.IP, 4)
			binary.BigEndian.PutUint32(ip, first+i)
			out = append(out, ip.String())
		}
	}
	return out
}

const smbPort = "445"

// netScan prüft alle Adressen gleichzeitig (128 auf einmal), ob dort ein
// Computer Dateien freigibt (Anschluss 445), und fragt die Namen ab.
func netScan(ips []string, port string, stop func() bool, progress func(done, found int)) []netHost {
	var (
		mu    sync.Mutex
		found []netHost
		done  atomic.Int32
		wg    sync.WaitGroup
	)
	work := make(chan string)
	for range 128 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range work {
				if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, port), 700*time.Millisecond); err == nil {
					c.Close()
					h := netHost{ip, netName(ip)}
					mu.Lock()
					found = append(found, h)
					mu.Unlock()
				}
				n := int(done.Add(1))
				mu.Lock()
				f := len(found)
				mu.Unlock()
				progress(n, f)
			}
		}()
	}
	for _, ip := range ips {
		if stop() {
			break
		}
		work <- ip
	}
	close(work)
	wg.Wait()
	slices.SortFunc(found, func(a, b netHost) int {
		return slices.Compare(net.ParseIP(a.ip).To16(), net.ParseIP(b.ip).To16())
	})
	return found
}

// netName fragt den Rechnernamen ab: erst direkt beim Rechner (NetBIOS), dann
// beim Router (DNS). "" = kein Name.
func netName(ip string) string {
	if n := nbName(ip); n != "" {
		return n
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	if names, err := net.DefaultResolver.LookupAddr(ctx, ip); err == nil && len(names) > 0 {
		n, _, _ := strings.Cut(names[0], ".")
		return strings.ToUpper(n)
	}
	return ""
}

func nbName(ip string) string {
	c, err := net.DialTimeout("udp", net.JoinHostPort(ip, "137"), time.Second)
	if err != nil {
		return ""
	}
	defer c.Close()
	// NBSTAT-Anfrage für den Namen „*“
	q := append([]byte{0x4d, 0x45, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0x20, 'C', 'K'}, []byte(strings.Repeat("A", 30))...)
	q = append(q, 0, 0, 0x21, 0, 1)
	c.SetDeadline(time.Now().Add(800 * time.Millisecond))
	if _, err := c.Write(q); err != nil {
		return ""
	}
	b := make([]byte, 1024)
	n, err := c.Read(b)
	if err != nil {
		return ""
	}
	return parseNbstat(b[:n])
}

// parseNbstat: Rechnername aus der NetBIOS-Antwort (Eintrag mit Endung 0x00, der
// kein Gruppenname ist).
func parseNbstat(b []byte) string {
	const head = 56 // Kopf (12) + Name (34) + Typ/Klasse/Dauer/Länge (10)
	if len(b) <= head {
		return ""
	}
	for i, p := 0, head+1; i < int(b[head]) && p+18 <= len(b); i, p = i+1, p+18 {
		if b[p+15] == 0 && b[p+16]&0x80 == 0 {
			return strings.TrimSpace(string(b[p : p+15]))
		}
	}
	return ""
}

var errNetLogin = errors.New("Anmeldung nötig")

// netPath: ein gemerkter Netzwerkpfad. Das Kennwort steht nicht hier, sondern
// verschlüsselt in der Windows-Anmeldeinformationsverwaltung.
type netPath struct{ Host, Name, Share string }

func (n netPath) host() netHost { return netHost{n.Host, n.Name} }

// key: unter diesem Namen ist die Anmeldung gespeichert – der Rechnername, weil
// sich die Adresse per DHCP ändern kann.
func (h netHost) key() string {
	if h.name != "" {
		return strings.ToUpper(h.name)
	}
	return strings.ToUpper(h.ip)
}

func (a *app) netRemember(h netHost, share string) {
	n := netPath{h.ip, h.name, share}
	a.cfg.NetPaths = slices.DeleteFunc(a.cfg.NetPaths, func(o netPath) bool {
		return o.host().key() == h.key() && strings.EqualFold(o.Share, share)
	})
	a.cfg.NetPaths = append([]netPath{n}, a.cfg.NetPaths...)
	a.cfg.save()
}

// netForget vergisst einen Pfad und, wenn es der letzte dieses Rechners war,
// auch die Anmeldung.
func (a *app) netForget(k int) {
	h := a.cfg.NetPaths[k].host()
	a.cfg.NetPaths = slices.Delete(slices.Clone(a.cfg.NetPaths), k, k+1)
	a.cfg.save()
	if !slices.ContainsFunc(a.cfg.NetPaths, func(o netPath) bool { return o.host().key() == h.key() }) {
		credDelete(h.key())
	}
}

func netReachable(host string) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, smbPort), 1500*time.Millisecond)
	if err == nil {
		c.Close()
	}
	return err == nil
}

// netLocate findet einen gemerkten Rechner wieder, auch wenn der Router ihm eine
// andere Adresse gegeben hat. Unter der alten Adresse kann inzwischen ein anderer
// Rechner stehen – dem darf Medusa das Kennwort nicht schicken.
func netLocate(h netHost) (netHost, bool) {
	if netReachable(h.ip) {
		if h.name == "" {
			return h, true
		}
		if n := netName(h.ip); n == "" || strings.EqualFold(n, h.name) {
			return h, true
		}
	}
	if h.name != "" && netReachable(h.name) {
		return netHost{h.name, h.name}, true
	}
	return h, false
}

// uncParts: „\\Rechner\Freigabe\Ordner“ -> Rechner und Freigabe.
func uncParts(path string) (host, share string, ok bool) {
	if lxIs(path) || !strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `\\?\`) {
		return "", "", false
	}
	p := strings.SplitN(path[2:], `\`, 3)
	if len(p) < 2 || p[0] == "" || p[1] == "" {
		return "", "", false
	}
	return p[0], p[1], true
}

// netHostOf: der gemerkte oder gefundene Rechner zu einer Adresse.
func (a *app) netHostOf(host string) netHost {
	for _, n := range a.cfg.NetPaths {
		if strings.EqualFold(n.Host, host) || strings.EqualFold(n.Name, host) {
			return netHost{host, n.Name}
		}
	}
	for _, h := range a.netHosts {
		if strings.EqualFold(h.ip, host) || strings.EqualFold(h.name, host) {
			return netHost{host, h.name}
		}
	}
	return netHost{ip: host}
}

// netStart bereitet beim Programmstart einen Netzwerkpfad vor: meldet mit den
// gespeicherten Daten an, ohne zu fragen. false = gerade nicht erreichbar.
func (a *app) netStart(path string) bool {
	host, share, ok := uncParts(path)
	if !ok {
		return true
	}
	h, ok := netLocate(a.netHostOf(host))
	if !ok || h.ip != host {
		return false
	}
	root := `\\` + host + `\` + share
	err := netTry(root)
	if errors.Is(err, errNetLogin) {
		if u, p, ok := credLoad(h.key()); ok {
			err = netConnect(root, u, p)
		}
	}
	return err == nil
}

// netRetry: Ein Netzwerkpfad ließ sich nicht öffnen. Fehlt nur die Anmeldung,
// meldet Medusa an (gespeichert oder mit Rückfrage). true = noch einmal versuchen.
func (a *app) netRetry(path string) bool {
	host, share, ok := uncParts(path)
	if !ok {
		return false
	}
	root := `\\` + host + `\` + share
	return errors.Is(netTry(root), errNetLogin) && a.netLogin(a.netHostOf(host), root, true)
}

// network: der Netzwerk-Knopf der Spalte i. Gemerkte Pfade stehen oben und
// öffnen sofort; gesucht wird nur, wenn es noch keine gibt oder auf Wunsch.
func (a *app) network(i int) {
	manual := false // gleich zur Eingabe der Adresse
	if len(a.netHosts) == 0 && len(a.cfg.NetPaths) == 0 {
		ok := false
		if ok, manual = a.netSearch(); !ok {
			return
		}
	}
	sel := 0
	for {
		if manual {
			manual = false
			s, ok := a.input("Netzwerk", "IP-Adresse oder Name des Computers:", "")
			if s = strings.Trim(strings.TrimSpace(s), `\/`); ok && s != "" && a.netOpen(i, a.netHostOf(s)) {
				return
			}
			if len(a.netHosts) == 0 && len(a.cfg.NetPaths) == 0 {
				return
			}
		}
		known := a.cfg.NetPaths
		var items []string
		for _, n := range known {
			items = append(items, " ★ "+n.Share+" auf "+n.host().title()+" ")
		}
		for _, h := range a.netHosts {
			items = append(items, " "+h.title()+" ")
		}
		search := " Computer im Netzwerk suchen "
		if len(a.netHosts) > 0 {
			search = " Neu suchen "
		}
		n0 := len(items)
		items = append(items, search, " Adresse oder Namen selbst eingeben ... ")
		drop := -1
		hint := "Enter = öffnen   Esc = zurück"
		if len(known) > 0 {
			hint = "Enter = öffnen   Entf = ★ vergessen   Esc = zurück"
		}
		n := a.list("Netzwerk", hint, items, min(sel, len(items)-1), func(k *tcl.EventKey, s int) bool {
			if k.Key() == tcl.KeyDelete && s < len(known) {
				drop = s
				return true
			}
			return false
		})
		switch {
		case drop >= 0:
			sel = drop
			if a.choose("Netzwerk", "„"+known[drop].Share+" auf "+known[drop].host().title()+"“ vergessen?\n(mit gespeicherter Anmeldung, wenn es der letzte Pfad dieses Computers ist)", false, "Vergessen", "Behalten") == 0 {
				a.netForget(drop)
			}
		case n < 0:
			return
		case n < len(known):
			sel = n
			if a.netOpenKnown(i, known[n]) {
				return
			}
		case n == n0:
			_, manual = a.netSearch()
			sel = len(a.cfg.NetPaths)
		case n == n0+1:
			manual = true
		default:
			sel = n
			if a.netOpen(i, a.netHosts[n-len(known)]) {
				return
			}
		}
	}
}

// netOpenKnown öffnet einen gemerkten Pfad, ohne Umweg über die Freigabenliste.
func (a *app) netOpenKnown(i int, n netPath) bool {
	h, ok := n.host(), false
	a.busy("Netzwerk", func(stop func() bool, show func(string)) error {
		show("Verbinde mit " + h.title() + " ...")
		h, ok = netLocate(h)
		return nil
	})
	if !ok {
		a.message("Netzwerk", h.title()+" ist gerade nicht erreichbar.\n\nIst der Computer an und im selben Netz?")
		return false
	}
	return a.netOpenShare(i, h, n.Share)
}

// netSearch durchsucht das eigene Netz. ok=false: abgebrochen; manual: der
// Benutzer will die Adresse selbst eingeben.
func (a *app) netSearch() (ok, manual bool) {
	rs := netRanges()
	if len(rs) == 0 {
		m := a.choose("Netzwerk", "Kein Heim- oder Firmennetz gefunden (keine eigene Adresse darin).", false, "Adresse selbst eingeben", "Schließen") == 0
		return m, m
	}
	seen := map[string]bool{}
	var ips, own []string
	for _, r := range rs {
		own = append(own, r.own.String()+" / "+net.IP(r.mask).String())
		for _, ip := range r.hosts() {
			if !seen[ip] {
				seen[ip] = true
				ips = append(ips, ip)
			}
		}
	}
	for _, r := range rs {
		ips = slices.DeleteFunc(ips, func(s string) bool { return s == r.own.String() })
	}
	var found []netHost
	err := a.busyLive("", "", 70, 3, nil, func(stop func() bool, show func(string, []string)) error {
		found = netScan(ips, smbPort, stop, func(done, f int) {
			show("Netzwerk durchsuchen", []string{"Eigene Adresse / Maske: " + strings.Join(own, ", "),
				fmt.Sprintf("%d von %d Adressen geprüft", done, len(ips)), fmt.Sprintf("%d Computer gefunden", f)})
		})
		if stop() {
			return errCancelled
		}
		return nil
	})
	if err != nil {
		return false, false
	}
	a.netHosts = found
	if len(found) == 0 {
		m := a.choose("Netzwerk", "Kein Computer mit Dateifreigabe gefunden.\n\nAuf dem anderen Computer muss die Datei- und Druckerfreigabe an sein\n(Netzwerk als „Privat“ eingestellt).", false, "Adresse selbst eingeben", "Schließen") == 0
		return m, m
	}
	return true, false
}

// netOpen zeigt die Freigaben eines Computers und öffnet die gewählte in Spalte i.
func (a *app) netOpen(i int, h netHost) bool {
	var shares []netShare
	for auto := true; ; auto = false {
		err := a.busy("Netzwerk", func(stop func() bool, show func(string)) error {
			show("Verbinde mit " + h.title() + " ...")
			var e error
			shares, e = netShares(h.ip)
			return e
		})
		if errors.Is(err, errNetLogin) {
			if a.netLogin(h, `\\`+h.ip+`\IPC$`, auto) {
				continue
			}
			return false
		}
		if err != nil {
			a.fault(err)
			return false
		}
		break
	}
	if len(shares) == 0 {
		a.message(h.title(), "Dieser Computer gibt keine Ordner frei.")
		return false
	}
	items := make([]string, len(shares))
	for k, s := range shares {
		items[k] = " " + fit(s.name, 24) + " " + s.note + " "
	}
	n := a.list(h.title(), "Enter = öffnen   Esc = zurück", items, 0, nil)
	if n < 0 {
		return false
	}
	return a.netOpenShare(i, h, shares[n].name)
}

// netOpenShare öffnet eine Freigabe in Spalte i und merkt sie sich.
func (a *app) netOpenShare(i int, h netHost, share string) bool {
	path := `\\` + h.ip + `\` + share
	for auto := true; ; auto = false {
		var err error
		a.busy("Netzwerk", func(stop func() bool, show func(string)) error {
			show("Öffne " + path + " ...")
			err = netTry(path)
			return nil
		})
		if errors.Is(err, errNetLogin) {
			if a.netLogin(h, path, auto) {
				continue
			}
			return false
		}
		if err != nil {
			a.fault(err)
			return false
		}
		a.netRemember(h, share)
		a.act = i
		a.enter(a.p[i], netEnterPath(path), "")
		return true
	}
}

// netLogin meldet an: mit auto zuerst (einmal) mit der gespeicherten Anmeldung,
// sonst fragt es nach Benutzername und Kennwort und speichert beides, sobald es
// gestimmt hat. false = abgebrochen.
func (a *app) netLogin(h netHost, path string, auto bool) bool {
	connect := func(user, pass string) (err error) {
		a.busy("Netzwerk", func(stop func() bool, show func(string)) error {
			show("Melde an bei " + h.title() + " ...")
			err = netConnect(path, user, pass)
			return nil
		})
		return err
	}
	name := a.netUser
	if u, p, ok := credLoad(h.key()); ok {
		if auto && connect(u, p) == nil {
			return true
		}
		name = u
	}
	for {
		user, ok := a.input("Anmelden an "+h.title(), "Benutzername (auf dem anderen Computer):", name)
		if !ok {
			return false
		}
		pass, ok := a.inputSecret("Anmelden an "+h.title(), "Kennwort von "+user+" (wird gespeichert):")
		if !ok {
			return false
		}
		a.netUser, name = user, user
		err := connect(user, pass)
		if err == nil {
			if e := credSave(h.key(), user, pass); e != nil {
				a.message("Netzwerk", "Angemeldet. Speichern ließ sich die Anmeldung aber nicht:\n"+e.Error())
			}
			return true
		}
		a.fault(err)
	}
}
