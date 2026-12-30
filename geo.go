package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

// Place is where a hop is thought to be. Without coordinates it is a country only, and is not drawn.
type Place struct {
	Name string  `json:"name"`
	Lat  float64 `json:"lat,omitempty"`
	Lon  float64 `json:"lon,omitempty"`
	By   string  `json:"by"` // "name": written in the name of the router; "geoip": from the database; "ixp": its address is one of an Internet exchange; "time": it answers together with the hop before
}

type cityRecord struct {
	City struct {
		Names struct {
			En string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"city"`
	Country struct {
		Names struct {
			En string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"country"`
	Location struct {
		Lat    *float64 `maxminddb:"latitude"`
		Lon    *float64 `maxminddb:"longitude"`
		Radius int      `maxminddb:"accuracy_radius"`
	} `maxminddb:"location"`
}

type asRecord struct {
	N   uint32 `maxminddb:"autonomous_system_number"`
	Org string `maxminddb:"autonomous_system_organization"`
}

// geoData is replaced as a whole when the files change
type geoData struct {
	city, asn *maxminddb.Reader
	names     map[string]string // AS number to name
	ixps      map[netip.Prefix]ixp
	stamp     string
}

var geo atomic.Pointer[geoData]

func geoStamp() (s string) {
	for _, f := range []string{config.GeoCity, config.GeoASN, filepath.Join(config.DataDir, "net.json"), filepath.Join(config.DataDir, "ixp.json")} {
		if i, err := os.Stat(f); err == nil {
			s += i.ModTime().String() + strconv.FormatInt(i.Size(), 10)
		}
	}
	return
}

// openGeo reads a whole file in memory: a file written again in place would kill a program that has it mapped. One that is
// half written or broken is left alone, and the one before stays.
func openGeo(file string, old *maxminddb.Reader) *maxminddb.Reader {
	if file == "" {
		return nil
	}
	b, err := os.ReadFile(file)
	if err == nil {
		var r *maxminddb.Reader
		if r, err = maxminddb.OpenBytes(b); err == nil {
			return r
		}
	}
	log.Printf("%s is not used: %v", file, err)
	return old
}

// loadGeo: without the files everything else works, places and names are only missing
func loadGeo() {
	g := &geoData{names: map[string]string{ourAS: config.Site.Name}, stamp: geoStamp()}
	if old := geo.Load(); old != nil && old.stamp == g.stamp {
		return
	}
	old := geo.Load()
	if old == nil {
		old = &geoData{}
	}
	g.city, g.asn = openGeo(config.GeoCity, old.city), openGeo(config.GeoASN, old.asn)
	if g.asn != nil {
		for n := range g.asn.Networks() {
			var r asRecord
			if n.Decode(&r) == nil && r.Org != "" {
				g.names[strconv.FormatUint(uint64(r.N), 10)] = r.Org
			}
		}
	}
	var known map[string]string // as the networks call themselves on PeeringDB: better than the registry, where it is there
	if readData("net.json", &known) {
		maps.Copy(g.names, known)
	} else if old.ixps != nil {
		maps.Copy(g.names, old.names) // a file half written does not take away the names we had
	}
	if g.ixps = readIXPs(); g.ixps == nil {
		g.ixps = old.ixps
	}
	g.names[ourAS] = config.Site.Name
	log.Printf("Names of %d networks, %d peering networks of exchanges, places from GeoIP: %t", len(g.names), len(g.ixps), g.city != nil)
	geo.Store(g)
}

func watchGeo() {
	for range time.Tick(time.Hour) {
		loadGeo()
	}
}

const kmPerMs = 100 // light runs 200 km in a millisecond of fibre, and has to come back

// degrees rounds to a town, not a street. Zero is left out of the JSON and would read as "no place": Greenwich and the equator
// are moved by a kilometre.
func degrees(v float64) float64 {
	if v = math.Round(v*10) / 10; v == 0 {
		return 0.01
	}
	return v
}

func distance(aLat, aLon, bLat, bLon float64) float64 {
	const r = math.Pi / 180
	h := math.Pow(math.Sin((bLat-aLat)*r/2), 2) + math.Cos(aLat*r)*math.Cos(bLat*r)*math.Pow(math.Sin((bLon-aLon)*r/2), 2)
	return 2 * 6371 * math.Asin(math.Min(1, math.Sqrt(h)))
}

type town struct {
	name     string
	lat, lon float64
}

// towns: the short names that the large networks write in the names of their routers. Short names that are also words of the
// trade (man, core, lab, san) are left out.
var towns = func() map[string]town {
	m := map[string]town{}
	for _, t := range []struct {
		codes string
		town
	}{
		{"zrh zch zur zurich swissix", town{"Zurich, Switzerland", 47.37, 8.54}}, {"gva genf geneva", town{"Geneva, Switzerland", 46.2, 6.14}},
		{"mil mxp mlan milan milano mlanit minap mix-it", town{"Milan, Italy", 45.46, 9.19}}, {"rom fco rome roma", town{"Rome, Italy", 41.9, 12.5}}, {"trn", town{"Turin, Italy", 45.07, 7.69}},
		{"fra ffm frnkge frankfurt", town{"Frankfurt, Germany", 50.11, 8.68}}, {"muc mnch munich", town{"Munich, Germany", 48.14, 11.58}}, {"dus dssdge dusseldorf", town{"Düsseldorf, Germany", 51.23, 6.78}},
		{"ber berlin", town{"Berlin, Germany", 52.52, 13.4}}, {"ham hbg hamburg", town{"Hamburg, Germany", 53.55, 10}}, {"str stuttgart", town{"Stuttgart, Germany", 48.78, 9.18}},
		{"ams adm amstnl amsterdam", town{"Amsterdam, Netherlands", 52.37, 4.9}}, {"bru brussels", town{"Brussels, Belgium", 50.85, 4.35}},
		{"lon ldn lhr londen london", town{"London, United Kingdom", 51.51, -0.13}}, {"dub dublin", town{"Dublin, Ireland", 53.35, -6.26}},
		{"par prs cdg parsfr paris", town{"Paris, France", 48.86, 2.35}}, {"mrs mars marsfr marseille", town{"Marseille, France", 43.3, 5.37}}, {"lys lyon", town{"Lyon, France", 45.76, 4.84}},
		{"mad mdrdsp madrid", town{"Madrid, Spain", 40.42, -3.7}}, {"bcn barcelona", town{"Barcelona, Spain", 41.39, 2.17}}, {"lis lisbon", town{"Lisbon, Portugal", 38.72, -9.14}},
		{"vie vienna wien", town{"Vienna, Austria", 48.21, 16.37}}, {"prg prague", town{"Prague, Czechia", 50.08, 14.44}}, {"bud budapest", town{"Budapest, Hungary", 47.5, 19.04}},
		{"waw warsaw", town{"Warsaw, Poland", 52.23, 21.01}}, {"cph kbn copenhagen", town{"Copenhagen, Denmark", 55.68, 12.57}}, {"sto arn stockholm", town{"Stockholm, Sweden", 59.33, 18.07}},
		{"osl oslo", town{"Oslo, Norway", 59.91, 10.75}}, {"hel helsinki", town{"Helsinki, Finland", 60.17, 24.94}}, {"otp bucharest", town{"Bucharest, Romania", 44.43, 26.1}}, {"sof sofia", town{"Sofia, Bulgaria", 42.7, 23.32}},
		{"ath athens", town{"Athens, Greece", 37.98, 23.73}}, {"ist istanbul", town{"Istanbul, Türkiye", 41.01, 28.98}},
		{"nyc nyk ewr jfk nycmny newyork", town{"New York, United States", 40.71, -74.01}}, {"iad ash asbnva ashburn", town{"Ashburn, United States", 39.04, -77.49}}, {"ord chi chcgil chicago", town{"Chicago, United States", 41.88, -87.63}},
		{"dfw dls dllstx dallas", town{"Dallas, United States", 32.78, -96.8}}, {"atl atlnga atlanta", town{"Atlanta, United States", 33.75, -84.39}}, {"mia miamfl miami", town{"Miami, United States", 25.76, -80.19}},
		{"lax lsanca losangeles", town{"Los Angeles, United States", 34.05, -118.24}}, {"sjc sjo snjsca sanjose", town{"San Jose, United States", 37.34, -121.89}}, {"pao paloalto", town{"Palo Alto, United States", 37.44, -122.14}},
		{"sea sttlwa seattle", town{"Seattle, United States", 47.61, -122.33}}, {"den denver", town{"Denver, United States", 39.74, -104.99}}, {"bos boston", town{"Boston, United States", 42.36, -71.06}},
		{"yyz toronto", town{"Toronto, Canada", 43.65, -79.38}}, {"yul montreal", town{"Montreal, Canada", 45.5, -73.57}}, {"gru saopaulo", town{"São Paulo, Brazil", -23.55, -46.63}},
		{"tyo nrt tokyjp tokyo", town{"Tokyo, Japan", 35.68, 139.69}}, {"osa osakjp osaka", town{"Osaka, Japan", 34.69, 135.5}}, {"hkg newthk hongkong", town{"Hong Kong", 22.32, 114.17}},
		{"sin sng sngpsi singapore", town{"Singapore", 1.35, 103.82}}, {"syd sydnau sydney", town{"Sydney, Australia", -33.87, 151.21}}, {"bom mumbai", town{"Mumbai, India", 19.08, 72.88}}, {"dxb dubai", town{"Dubai, United Arab Emirates", 25.2, 55.27}},
		{"jnb johannesburg", town{"Johannesburg, South Africa", -26.2, 28.05}},
	} {
		for _, c := range strings.Fields(t.codes) {
			m[c] = t.town
		}
	}
	return m
}()

var codeRe = regexp.MustCompile(`^([a-z]{3,})(\d{0,3})$`)

// alsoWords: codes that are also words or other names. They count only with a number, and never as the first label.
var alsoWords = map[string]bool{"mars": true, "ist": true, "str": true, "sto": true, "par": true, "den": true, "ham": true, "bud": true, "sin": true, "sea": true,
	"ash": true, "mil": true, "ber": true, "lis": true, "pao": true, "ord": true, "mad": true, "bos": true, "hel": true, "rom": true, "sof": true, "chi": true, "osa": true, "lon": true, "ath": true}

// townOf reads the town in the name of a router. The last two labels are the domain of its owner and say nothing.
func townOf(host string) (town, bool) {
	l := strings.Split(strings.ToLower(strings.TrimSuffix(host, ".")), ".")
	if len(l) < 3 {
		return town{}, false
	}
	for k, label := range l[:len(l)-2] {
		if t, ok := towns[label]; ok && !alsoWords[label] {
			return t, true
		}
		for _, w := range strings.FieldsFunc(label, func(r rune) bool { return r == '-' || r == '_' }) {
			if m := codeRe.FindStringSubmatch(w); m != nil {
				if t, ok := towns[m[1]]; ok && (!alsoWords[m[1]] || k > 0 && m[2] != "") {
					return t, true
				}
			}
		}
	}
	return town{}, false
}

// exchangeOf: our own routers at the Internet exchanges, by their names: <router>.<label>.<site.domain>, with the label in site.exchanges
func exchangeOf(host string) string {
	host, ok := strings.CutSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), "."+config.Site.Domain)
	if _, label, two := strings.Cut(host, "."); ok && two && config.Site.Domain != "" {
		return config.Site.Exchanges[label]
	}
	return ""
}

type ixp struct {
	name string
	town
}

// readData reads a file of config.DataDir. One that is missing is not an error: the program works without.
func readData(name string, into any) bool {
	b, err := os.ReadFile(filepath.Join(config.DataDir, name))
	if err == nil {
		err = json.Unmarshal(b, into)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("%s is not used: %v", name, err)
	}
	return err == nil
}

// readIXPs: the peering networks of the Internet exchanges and where these are, from PeeringDB (tools/peeringdb.py makes the file)
func readIXPs() map[netip.Prefix]ixp {
	var l map[netip.Prefix][5]any
	if !readData("ixp.json", &l) {
		return nil
	}
	m := make(map[netip.Prefix]ixp, len(l))
	for p, v := range l {
		str := func(i int) string { s, _ := v[i].(string); return s }
		num := func(i int) float64 { f, _ := v[i].(float64); return f }
		m[p.Masked()] = ixp{str(0), town{strings.TrimPrefix(str(1)+", "+str(2), ", "), num(3), num(4)}}
	}
	return m
}

func (g *geoData) ixpOf(ip netip.Addr) (ixp, bool) {
	from, to := 30, 16
	if ip.Is6() {
		from, to = 127, 32
	}
	for b := from; b >= to; b-- {
		p, _ := ip.Prefix(b)
		if x, ok := g.ixps[p]; ok {
			return x, true
		}
	}
	return ixp{}, false
}

// ptrCache remembers the names of the hops, and which have none: the same routers come back in most traceroutes
type ptrName struct {
	name  string
	until time.Time
}

const (
	ptrMax   = 20000
	ptrKnown = 6 * time.Hour
	ptrNone  = 10 * time.Minute // no name, or no answer in time: asked again soon
)

var (
	ptrMu    sync.Mutex
	ptrCache = map[netip.Addr]ptrName{}
	ptrAsk   = net.DefaultResolver.LookupAddr
)

// nameOf gives the name of a hop from the DNS: some VRP routers give addresses only
func nameOf(ctx context.Context, ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !isPublic(a) {
		return ""
	}
	ptrMu.Lock()
	c, ok := ptrCache[a]
	ptrMu.Unlock()
	if ok && time.Now().Before(c.until) {
		return c.name
	}
	qctx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	l, err := ptrAsk(qctx, ip)
	if ctx.Err() != nil {
		return "" // the visitor went away: this says nothing about the name
	}
	c = ptrName{until: time.Now().Add(ptrNone)}
	if err == nil && len(l) > 0 {
		if n := strings.TrimSuffix(l[0], "."); len(n) <= 253 && hostnameRegex.MatchString(n) {
			c = ptrName{n, time.Now().Add(ptrKnown)}
		}
	}
	ptrMu.Lock()
	defer ptrMu.Unlock()
	if _, there := ptrCache[a]; !there && len(ptrCache) >= ptrMax {
		for k := range ptrCache { // any one leaves: the map cannot grow without end
			delete(ptrCache, k)
			break
		}
	}
	ptrCache[a] = c
	return c.name
}

// tracer follows one traceroute. Through an exchange the next network is a cable away: an address with no known place that
// answers within two milliseconds of the hop before is there too, wherever the database registers it.
type tracer struct {
	dns  time.Duration // spent waiting for names: a trace holds a session of the router
	last *Place
	rtt  float64
}

func (t *tracer) locate(ctx context.Context, h Hop) Hop {
	if h.Host == "" && t.dns < 3*time.Second {
		at := time.Now()
		h.Host = nameOf(ctx, h.IP)
		t.dns += time.Since(at)
	}
	h = locate(h)
	if len(h.RTT) == 0 {
		return h
	}
	rtt := slices.Min(h.RTT)
	if h.Place == nil && h.Within > 0 && t.last != nil && math.Abs(rtt-t.rtt) <= 2 {
		p := *t.last
		p.By = "time"
		h.Place, h.Within = &p, 0
	}
	if h.Place != nil && h.Place.Lat != 0 && h.Place.By != "time" {
		t.last, t.rtt = h.Place, rtt // only a place known by itself: the others would drift away one after the other
	}
	return h
}

// locate adds the network and the place of a hop. A place that light could not have reached in the time measured is not said:
// addresses announced from many places (8.8.8.8) and those registered elsewhere are not where the database puts them.
func locate(h Hop) Hop {
	ip, err := netip.ParseAddr(h.IP)
	g := geo.Load()
	if err != nil || g == nil || !isPublic(ip) {
		return h
	}
	if g.asn != nil && h.AS == "" {
		var r asRecord
		if g.asn.Lookup(ip).Decode(&r) == nil && r.N != 0 {
			h.AS = strconv.FormatUint(uint64(r.N), 10)
		}
	}
	h.ASName = g.names[h.AS]
	if h.AS == ourAS { // whoever writes a reverse DNS could use our names
		h.IX = exchangeOf(h.Host)
	}
	x, atIXP := g.ixpOf(ip)
	if atIXP {
		h.IX = x.name
	}
	if len(h.RTT) == 0 {
		return h
	}
	reach := slices.Min(h.RTT) * kmPerMs
	possible := func(lat, lon, slack float64) bool {
		return distance(*config.Site.Lat, *config.Site.Lon, lat, lon) <= reach+slack
	}
	if t, ok := townOf(h.Host); ok && possible(t.lat, t.lon, 0) {
		h.Place = &Place{t.name, degrees(t.lat), degrees(t.lon), "name"}
		return h
	}
	if atIXP && possible(x.lat, x.lon, 0) {
		h.Place = &Place{x.town.name, degrees(x.lat), degrees(x.lon), "ixp"}
		return h
	}
	var r cityRecord
	if g.city != nil && g.city.Lookup(ip).Decode(&r) == nil && r.Location.Lat != nil && r.Location.Lon != nil {
		if l := r.Location; possible(*l.Lat, *l.Lon, float64(min(l.Radius, 50))) {
			if city, country := r.City.Names.En, r.Country.Names.En; city != "" && l.Radius <= 200 {
				h.Place = &Place{strings.TrimSuffix(city+", "+country, ", "), degrees(*l.Lat), degrees(*l.Lon), "geoip"}
				return h
			} else if country != "" {
				h.Place = &Place{Name: country, By: "geoip"}
				return h
			}
		}
	}
	if reach <= 3000 {
		h.Within = int(math.Ceil(math.Max(reach, 50)/50) * 50)
	}
	return h
}

// asNames gives the names of the networks written in an answer
func asNames(result any) map[string]string {
	g := geo.Load()
	if g == nil {
		return nil
	}
	m := map[string]string{}
	add := func(l ...string) {
		for _, a := range l {
			if n := g.names[a]; n != "" {
				m[a] = n
			}
		}
	}
	switch r := result.(type) {
	case RouteResult:
		add(ourAS)
		for _, p := range r.Prefixes {
			for _, q := range p.Paths {
				add(q.Path...)
			}
		}
	case PeerResult:
		for _, p := range r.Peers {
			add(p.AS)
		}
	case AnnouncedResult:
		for _, p := range r.Routes {
			add(p.Path...)
		}
	}
	return m
}

// ---- sessions that are not shown (hiddenPeers in config.json): our own machines, of no use to a visitor
func isHidden(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	for _, h := range config.HiddenPeers {
		if h == a.Unmap() {
			return true
		}
	}
	return false
}

var (
	peerTableRe = regexp.MustCompile(`^\s*inet6?\.\d+:`)
	peerCountRe = regexp.MustCompile(`(?i)^\s*(Total number of peers|Groups: \d+ Peers:)`)
	peerSuchRe  = regexp.MustCompile(`(?i)(Advertised to such) \d+ (peers)`)
)

// hider drops from the words of the router the lines that name a hidden session, and the counts that would include it
type hider struct{ on, drop bool }

func (h *hider) text(l string) (string, bool) {
	if !h.on || len(config.HiddenPeers) == 0 {
		return l, true
	}
	if peerCountRe.MatchString(l) || h.drop && peerTableRe.MatchString(l) {
		return "", false
	}
	h.drop = slices.ContainsFunc(strings.FieldsFunc(l, func(r rune) bool { return strings.ContainsRune(" \t(),;[]", r) }), isHidden)
	return peerSuchRe.ReplaceAllString(l, "$1 $2"), !h.drop
}
