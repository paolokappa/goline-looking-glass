package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTowns(t *testing.T) {
	for h, want := range map[string]string{
		"be2813.ccr41.fra03.atlas.example.net": "Frankfurt, Germany", "ae-1.r20.frnkge13.de.bb.example.net": "Frankfurt, Germany", "zch-b1-link.ip.example.net": "Zurich, Switzerland",
		"r1.mix-it.example.net": "Milan, Italy", "core1.zrh-ix.example.net": "Zurich, Switzerland", "dns.google": "", "fra.example.com": "Frankfurt, Germany", "host.fra.com": "", "mars.example.net": "", "sto01.example.net": "", "router.ist.utl.pt": "", "a.den-haag.example.net": "", "be1.par04.example.net": "Paris, France", "ae1.sto01.example.net": "Stockholm, Sweden", "": "",
	} {
		if g, _ := townOf(h); g.name != want {
			t.Errorf("%s: %q, want %q", h, g.name, want)
		}
	}
}

// testSite: an example network in Zurich, with a few invented lines of PeeringDB
func testSite(t *testing.T) {
	old := config
	t.Cleanup(func() { config = old; geo.Store(nil) })
	config.Site = exampleSite()
	config.DataDir = t.TempDir()
	for name, text := range map[string]string{
		"net.json": `{"64500":"Alpine Transit","64496":"another name"}`,
		"ixp.json": `{"8.8.4.0/24":["Example IX","Frankfurt","Germany",50.11,8.68]}`,
	} {
		if err := os.WriteFile(filepath.Join(config.DataDir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	geo.Store(nil)
	loadGeo()
}

func exampleSite() SiteConfig {
	lat, lon := 47.38, 8.54
	return SiteConfig{ASN: 64496, Name: "Example Networks", Domain: "example.net", URL: "https://www.example.net", City: "Zurich", Country: "Switzerland",
		Lat: &lat, Lon: &lon, Contact: "noc@example.net", Exchanges: map[string]string{"zrh-ix": "Example IX"}}
}

func TestLocate(t *testing.T) {
	testSite(t)
	for _, ip := range []string{"", "10.0.0.1", "fe80::1", "x"} {
		if g := locate(Hop{IP: ip, RTT: []float64{1}}); g.Place != nil || g.AS != "" {
			t.Errorf("%q: %+v", ip, g)
		}
	}
	if g := locate(Hop{IP: "8.8.4.4", RTT: []float64{12}}); g.IX != "Example IX" || g.Place == nil || g.Place.By != "ixp" || g.Place.Name != "Frankfurt, Germany" {
		t.Errorf("at an exchange: %+v %+v", g, g.Place)
	}
	if g := locate(Hop{IP: "1.1.1.1", Host: "x.tyo1.example.org", RTT: []float64{6}}); g.Place != nil || g.Within != 600 {
		t.Errorf("a name that lies: %+v", g)
	}
	ours := Hop{IP: "1.0.0.1", AS: "64496", Host: "core1.zrh-ix.example.net", RTT: []float64{4.2}}
	var w tracer
	if a, b := w.locate(t.Context(), ours), w.locate(t.Context(), Hop{IP: "8.8.8.8", Host: "dns.google", RTT: []float64{5}}); a.IX != "Example IX" || a.ASName != "Example Networks" || b.Place == nil || b.Place.Name != "Zurich, Switzerland" || b.Place.By != "time" || a.Place.By != "name" {
		t.Errorf("through the exchange: %+v %+v", a, b)
	}
	if b := w.locate(t.Context(), Hop{IP: "8.8.8.8", Host: "dns.google", RTT: []float64{9}}); b.Place != nil || b.Within != 900 {
		t.Errorf("too late to be there: %+v", b)
	}
	locate(Hop{IP: "1.1.1.1"}) // no time: must not fail
	if n := asNames(PeerResult{Peers: []*Peer{{AS: "64500"}, {AS: "999999999"}}}); len(n) != 1 || n["64500"] != "Alpine Transit" {
		t.Errorf("names: %v", n)
	}
	w = tracer{}
	w.locate(t.Context(), ours)
	for i, ms := range []float64{6, 7.9} { // each two milliseconds after the one before: only the first is there
		if h := w.locate(t.Context(), Hop{IP: "8.8.8.8", Host: "dns.google", RTT: []float64{ms}}); (h.Place != nil) != (i == 0) {
			t.Errorf("%v ms: %+v", ms, h.Place)
		}
	}
	if h := w.locate(t.Context(), Hop{IP: "8.8.8.8", AS: "15169", Host: "core1.zrh-ix.example.net", RTT: []float64{9}}); h.IX != "" {
		t.Errorf("a stranger with our name: %+v", h)
	}
	if degrees(0.03) == 0 || degrees(-0.04) == 0 || degrees(47.38) != 47.4 {
		t.Error("degrees")
	}
}

// The MaxMind files cannot be here: GEO_CITY=….mmdb GEO_ASN=….mmdb go test ./... tries them.
func TestGeoIP(t *testing.T) {
	testSite(t)
	config.GeoCity, config.GeoASN = os.Getenv("GEO_CITY"), os.Getenv("GEO_ASN")
	if config.GeoCity == "" || config.GeoASN == "" {
		t.Skip("no database")
	}
	loadGeo()
	if g := locate(Hop{IP: "8.8.8.8", Host: "dns.google", RTT: []float64{9, 4.98}}); g.Place != nil || g.Within != 500 || g.AS != "15169" || !strings.HasPrefix(g.ASName, "G") {
		t.Errorf("8.8.8.8 at 5 ms: %+v", g)
	}
	if g := locate(Hop{IP: "193.0.6.139", RTT: []float64{15}}); g.Place == nil || !strings.Contains(g.Place.Name, "Netherlands") || g.Place.By != "geoip" {
		t.Errorf("Amsterdam: %+v", g)
	}
	bad := t.TempDir() + "/x"
	os.WriteFile(bad, []byte("broken"), 0o600)
	good := geo.Load().city
	config.GeoCity = bad
	loadGeo()
	if geo.Load().city != good {
		t.Error("a broken file took the place of the good one")
	}
}

func TestData(t *testing.T) {
	testSite(t)
	if g := geo.Load(); g.names["64496"] != "Example Networks" || len(g.ixps) != 1 {
		t.Errorf("%+v", g)
	}
	os.WriteFile(filepath.Join(config.DataDir, "net.json"), []byte(`{"64500":"Alp`), 0o600) // half written
	loadGeo()
	if n := geo.Load().names["64500"]; n != "Alpine Transit" {
		t.Errorf("a broken file took the names away: %q", n)
	}
	config.DataDir = t.TempDir() // nothing there: everything else must work
	geo.Store(nil)
	loadGeo()
	if g := locate(Hop{IP: "8.8.4.4", Host: "ae1.fra02.example.org", RTT: []float64{12}}); g.IX != "" || g.Place == nil || g.Place.Name != "Frankfurt, Germany" {
		t.Errorf("without data: %+v", g)
	}
}

func TestHidden(t *testing.T) {
	config.HiddenPeers = []netip.Addr{netip.MustParseAddr("192.0.2.130"), netip.MustParseAddr("192.0.2.140"), netip.MustParseAddr("2001:db8::130"), netip.MustParseAddr("2001:db8:1::140")}
	defer func() { config.HiddenPeers = nil }()
	for _, f := range [][2]string{{"summary", "ne-sum"}, {"summary", "ne-sum6"}, {"summary", "mx-sum"}, {"bgp", "ne-bgp"}, {"bgp", "ne-bgp6"}, {"bgp", "mx-bgp"}, {"unicast neighbors", "ne-unicast-neighbors"}, {"unicast neighbors", "mx-unicast-neighbors"}} {
		b, _ := os.ReadFile("testdata/" + f[1] + ".txt")
		text, h := "", hider{on: true}
		for _, l := range strings.Split(string(b), "\n") {
			if x, ok := h.text(l); ok {
				text += x + "\n"
			}
		}
		a := &answer{parser: newParser(f[0], "")}
		for _, l := range strings.Split(string(b), "\n") {
			a.line(strings.TrimSpace(l))
		}
		one, _ := json.Marshal(a.result())
		state := a.outcome(false, strings.HasPrefix(f[1], "mx")) // as the handlers do: result, state, result
		if two, _ := json.Marshal(a.result()); string(one) != string(two) || state != "" {
			t.Errorf("%s: the result changes when it is asked again (%q)", f[1], state)
		}
		res, _ := feed(t, f[0], f[1])
		if f[0] == "bgp" && strings.Count(text, "\n") < strings.Count(string(b), "\n")/2 {
			t.Errorf("%s: too much hidden", f[1])
		}
		if f[0] == "bgp" {
			res += text
		}
		if f[0] == "summary" {
			res += text
			if !strings.Contains(text, "Peer ") || !strings.Contains(text, "64496") {
				t.Errorf("%s: too much hidden", f[1])
			}
		}
		for _, x := range config.HiddenPeers {
			if strings.Contains(res, x.String()+"\"") || strings.Contains(strings.ToLower(res), x.String()+" ") || strings.Contains(strings.ToLower(res), x.String()+"\n") || strings.Contains(strings.ToLower(res), x.String()+")") {
				t.Errorf("%s: %s is still there", f[1], x)
			}
		}
		if !strings.Contains(res, "192.0.2.3") && !strings.Contains(strings.ToLower(res), "2001:db8::3") {
			t.Errorf("%s: the others are gone", f[1])
		}
	}
}

func TestPTRCache(t *testing.T) {
	old, n := ptrAsk, 0
	defer func() { ptrAsk, ptrCache = old, map[netip.Addr]ptrName{} }()
	ptrCache = map[netip.Addr]ptrName{}
	ptrAsk = func(_ context.Context, ip string) ([]string, error) {
		n++
		switch ip {
		case "8.8.8.8":
			return []string{"dns.google."}, nil
		case "8.8.4.4":
			return []string{"<img src=x>."}, nil
		}
		return nil, errors.New("no name")
	}
	for range 3 {
		if g := nameOf(t.Context(), "8.8.8.8"); g != "dns.google" {
			t.Errorf("%q", g)
		}
		if g := nameOf(t.Context(), "8.8.4.4") + nameOf(t.Context(), "9.9.9.9") + nameOf(t.Context(), "10.0.0.1"); g != "" {
			t.Errorf("%q", g)
		}
	}
	if n != 3 {
		t.Errorf("%d questions to the DNS, want 3", n)
	}
	a := netip.MustParseAddr("8.8.8.8")
	ptrCache[a] = ptrName{"old.example.net", time.Now().Add(-time.Second)}
	if g := nameOf(t.Context(), "8.8.8.8"); g != "dns.google" || n != 4 {
		t.Errorf("expired: %q after %d", g, n)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if nameOf(gone, "1.1.1.1"); len(ptrCache) != 3 {
		t.Errorf("a visitor who left was remembered: %d", len(ptrCache))
	}
	for a := netip.MustParseAddr("11.0.0.0"); len(ptrCache) < ptrMax; a = a.Next() {
		ptrCache[a] = ptrName{}
	}
	if nameOf(t.Context(), "1.0.0.1"); len(ptrCache) != ptrMax {
		t.Errorf("%d names kept", len(ptrCache))
	}
}
