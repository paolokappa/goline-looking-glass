package main

// The words of the two routers (Huawei VRP, Juniper Junos) turned into data, so that the page draws and never reads text.
// A line that is not understood is left out: a picture may be poorer than the answer of the router, never different from it.

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

type Hop struct {
	N      int       `json:"n"`
	Host   string    `json:"host,omitempty"`
	IP     string    `json:"ip,omitempty"`
	AS     string    `json:"as,omitempty"`
	RTT    []float64 `json:"rtt"`
	ASName string    `json:"asName,omitempty"`
	Place  *Place    `json:"place,omitempty"`
	IX     string    `json:"ix,omitempty"`     // the exchange where this router of ours is
	Within int       `json:"within,omitempty"` // no place known: km from us at most, from the time of the answer
}

type Reply struct {
	Seq int      `json:"seq"`
	MS  *float64 `json:"ms"` // null: no answer in time
}

type PingResult struct {
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	Avg      float64 `json:"avg"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
}

type TraceResult struct {
	Hops    int  `json:"hops"`
	Reached bool `json:"reached"`
	Stopped bool `json:"stopped,omitempty"` // too many silent hops in a row
}

type PathGroup struct {
	Path      []string `json:"path"`
	Best      bool     `json:"best"`
	Routes    int      `json:"routes"`
	LocalPref string   `json:"localPref,omitempty"`
	RPKI      string   `json:"rpki,omitempty"`
}

type PrefixRoutes struct {
	Prefix string       `json:"prefix"`
	Routes int          `json:"routes"`
	Paths  []*PathGroup `json:"paths"`
}

type RouteResult struct {
	Prefixes []*PrefixRoutes `json:"prefixes"`
	Total    int             `json:"total"` // prefixes found
	More     bool            `json:"more"`  // the count was stopped: there are more
	Cut      bool            `json:"cut"`
}

type Peer struct {
	IP          string `json:"ip"`
	AS          string `json:"as"`
	Description string `json:"description,omitempty"`
	Internal    bool   `json:"internal"`
	Up          bool   `json:"up"`
	State       string `json:"state"`
	Since       string `json:"since,omitempty"`
	Received    *int   `json:"received"` // null: the router did not say
	Active      *int   `json:"active,omitempty"`
	Advertised  *int   `json:"advertised,omitempty"`
}

type PeerResult struct {
	Peers []*Peer `json:"peers"`
}

type Announced struct {
	Prefix string   `json:"prefix"`
	Path   []string `json:"path"`
	RPKI   string   `json:"rpki,omitempty"`
}

type AnnouncedResult struct {
	Total  int         `json:"total"` // as the router says; -1 when it did not and the list is cut
	Routes []Announced `json:"routes"`
	Cut    bool        `json:"cut"`
}

const (
	maxPrefixes  = 300
	maxAnnounced = 300
	maxCounted   = 5000
)

// parser reads one answer. line returns something to show at once, or nil; full says that more lines would add nothing.
type parser interface {
	line(string) any
	full() bool
	result() any
}

func newParser(query, addr string) parser {
	switch query {
	case "trace":
		return &traceParser{}
	case "ping":
		return &pingParser{}
	case "bgp":
		return &routeParser{seen: map[string]*PrefixRoutes{}}
	case "summary":
		return &summaryParser{}
	case "unicast neighbors":
		return &neighborParser{}
	case "advertised-routes":
		return &announcedParser{total: -1}
	}
	return nil
}

func isAddr(s string) bool { _, err := netip.ParseAddr(s); return err == nil }
func atoi(s string) int    { n, _ := strconv.Atoi(s); return n }
func ptr[T any](v T) *T    { return &v }
func rpki(s string) string {
	switch s {
	case "valid", "V":
		return "valid"
	case "invalid", "I":
		return "invalid"
	case "unknown", "N":
		return "not found"
	}
	return ""
}

// asPath splits "64500 64506 15169 I" or "64496 64501 {1 2} 64510i"; the origin letter leaves
var asToken = regexp.MustCompile(`^[\d{},\[\]()]+$`)

func asPath(s string) (path []string, ok bool) {
	path = []string{}
	f := strings.Fields(s)
	for i, w := range f {
		if i == len(f)-1 {
			w = strings.TrimRight(w, "iIeE?")
			if w == "" {
				break
			}
		}
		if !asToken.MatchString(w) {
			return nil, false
		}
		path = append(path, w)
	}
	return path, true
}

// ---- traceroute
type traceParser struct {
	silent int // hops in a row without an answer
	hops   []Hop
	dest   string
	flag   bool // the last hop answered that it cannot go on (!H, !N, …)
}

var (
	hopRe    = regexp.MustCompile(`^(\d{1,2})\s+(.+)$`)
	timeRe   = regexp.MustCompile(`^<?(\d+(?:\.\d+)?)(ms)?$`)
	nameIPRe = regexp.MustCompile(`(\S+)\s+\(([0-9a-fA-F.:]+)\)`)
	hopASRe  = regexp.MustCompile(`\[AS\s*(\d+)`)
	destRe   = regexp.MustCompile(`^trace\s?route\S* to .*?\(\s*([0-9a-fA-F.:]+)\s*\)`)
)

func (p *traceParser) line(l string) any {
	if m := destRe.FindStringSubmatch(l); m != nil && p.dest == "" {
		p.dest = m[1]
	}
	m := hopRe.FindStringSubmatch(l)
	if m == nil {
		return nil
	}
	h := Hop{N: atoi(m[1]), RTT: []float64{}}
	if h.N != len(p.hops)+1 {
		return nil // not a hop: hops are numbered one after the other
	}
	// whole words only, never the name of a router: whoever writes the reverse DNS could choose the time shown
	f, flag := strings.Fields(m[2]), false
	for i, w := range f {
		flag = flag || strings.HasPrefix(w, "!")
		t := timeRe.FindStringSubmatch(w)
		if t == nil || i+1 < len(f) && strings.HasPrefix(f[i+1], "(") || t[2] == "" && (i+1 == len(f) || f[i+1] != "ms") {
			continue
		}
		if v, err := strconv.ParseFloat(t[1], 64); err == nil {
			h.RTT = append(h.RTT, v)
		}
	}
	p.flag = flag
	if len(h.RTT) == 0 && strings.Trim(m[2], "* ") != "" {
		return nil
	}
	if n := nameIPRe.FindStringSubmatch(m[2]); n != nil && isAddr(n[2]) {
		h.IP = n[2]
		if n[1] != n[2] {
			h.Host = n[1]
		}
	} else {
		for _, w := range strings.Fields(m[2]) {
			if isAddr(w) {
				h.IP = w
				break
			}
		}
	}
	if a := hopASRe.FindStringSubmatch(m[2]); a != nil && a[1] != "0" {
		h.AS = a[1]
	}
	p.hops = append(p.hops, h)
	if p.silent++; len(h.RTT) > 0 {
		p.silent = 0
	}
	return h
}

// full: whoever hides the last part of the way hides all of it, and each silent hop costs six seconds of a session of the router
func (p *traceParser) full() bool { return p.silent >= maxSilent }

const maxSilent = 6

func (p *traceParser) result() any {
	n := len(p.hops)
	return TraceResult{Hops: n, Stopped: p.full(), Reached: n > 0 && len(p.hops[n-1].RTT) > 0 && !p.flag && sameAddr(p.hops[n-1].IP, p.dest)}
}

func sameAddr(a, b string) bool {
	x, e1 := netip.ParseAddr(a)
	y, e2 := netip.ParseAddr(b)
	return e1 == nil && e2 == nil && x.Unmap() == y.Unmap()
}

// ---- ping
type pingParser struct {
	r  PingResult
	ms []float64
	n  int
}

var (
	replyRe = regexp.MustCompile(`time[=<]\s*([\d.]+)\s*ms`)
	jSentRe = regexp.MustCompile(`^(\d+) packets? transmitted, (\d+) packets? received`)
	hSentRe = regexp.MustCompile(`^(\d+) packet\(s\) (transmitted|received)`)
)

func (p *pingParser) line(l string) any {
	if m := replyRe.FindStringSubmatch(l); m != nil {
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return nil
		}
		p.n++
		p.ms = append(p.ms, v)
		return Reply{Seq: p.n, MS: &v}
	}
	if strings.HasPrefix(strings.ToLower(l), "request time out") {
		p.n++
		return Reply{Seq: p.n}
	}
	if m := jSentRe.FindStringSubmatch(l); m != nil {
		p.r.Sent, p.r.Received = atoi(m[1]), atoi(m[2])
	} else if m := hSentRe.FindStringSubmatch(l); m != nil {
		if m[2] == "transmitted" {
			p.r.Sent = atoi(m[1])
		} else {
			p.r.Received = atoi(m[1])
		}
	}
	return nil
}
func (p *pingParser) full() bool { return false }
func (p *pingParser) result() any {
	r := p.r // a copy: the parser is asked for its result more than once
	for i, v := range p.ms {
		r.Avg += v / float64(len(p.ms))
		if i == 0 || v < r.Min {
			r.Min = v
		}
		r.Max = max(r.Max, v)
	}
	return r
}

// ---- a route
type routeParser struct {
	seen  map[string]*PrefixRoutes
	order []*PrefixRoutes
	cur   *PrefixRoutes
	total int
	best  bool
	pref  string
	cut   bool
}

var (
	jPrefixRe = regexp.MustCompile(`^([0-9a-fA-F.:]+/\d+)(\s|$)`)
	jRouteRe  = regexp.MustCompile(`([*+-]?)\[([\w-]+)/-?\d+(?:/-?\d+)?\]`)
	jPrefRe   = regexp.MustCompile(`localpref (\d+)`)
	jPathRe   = regexp.MustCompile(`^AS path:\s*([^,]*)(?:,.*?validation-state:\s*(\w+))?`)
	hEntryRe  = regexp.MustCompile(`^BGP routing table entry information of (\S+):$`)
	hPathRe   = regexp.MustCompile(`^AS-path ([^,]*), origin (.*)$`)
)

func (p *routeParser) prefix(s string) {
	if p.cur = p.seen[s]; p.cur != nil {
		return
	}
	p.total++
	p.cur = &PrefixRoutes{Prefix: s, Paths: []*PathGroup{}}
	p.seen[s] = p.cur
	if len(p.order) < maxPrefixes {
		p.order = append(p.order, p.cur)
	} else {
		p.cut = true
	}
}

func (p *routeParser) add(path []string, best bool, pref, state string) {
	if p.cur == nil {
		return
	}
	p.cur.Routes++
	key := strings.Join(path, " ")
	for _, g := range p.cur.Paths {
		if strings.Join(g.Path, " ") == key {
			g.Routes++
			if best {
				g.Best, g.LocalPref = true, pref
			}
			return
		}
	}
	p.cur.Paths = append(p.cur.Paths, &PathGroup{Path: path, Best: best, Routes: 1, LocalPref: pref, RPKI: state})
}

func (p *routeParser) line(l string) any {
	if m := hEntryRe.FindStringSubmatch(l); m != nil {
		p.prefix(strings.ToLower(m[1]))
		return nil
	}
	if m := hPathRe.FindStringSubmatch(l); m != nil {
		path, ok := []string{}, true
		if m[1] != "Nil" {
			path, ok = asPath(m[1])
		}
		if ok {
			pref := ""
			if x := jPrefRe.FindStringSubmatch(m[2]); x != nil {
				pref = x[1]
			}
			p.add(path, strings.Contains(m[2], ", best,") || strings.HasSuffix(m[2], ", best"), pref, "")
		}
		return nil
	}
	if m := jPrefixRe.FindStringSubmatch(l); m != nil {
		p.prefix(strings.ToLower(m[1]))
	}
	if m := jRouteRe.FindStringSubmatch(l); m != nil {
		p.best, p.pref = m[1] == "*" || m[1] == "+", "" // both are active
		if x := jPrefRe.FindStringSubmatch(l); x != nil {
			p.pref = x[1]
		}
		if m[2] != "BGP" { // our own static, direct or aggregate route has no AS path line
			p.add([]string{}, p.best, "", "")
		}
		return nil
	}
	if m := jPathRe.FindStringSubmatch(l); m != nil {
		if path, ok := asPath(m[1]); ok {
			p.add(path, p.best, p.pref, rpki(m[2]))
			p.best, p.pref = false, "" // the next route speaks for itself
		}
	}
	return nil
}
func (p *routeParser) full() bool { return p.total > maxCounted }
func (p *routeParser) result() any {
	list := p.order
	if list == nil {
		list = []*PrefixRoutes{}
	}
	return RouteResult{Prefixes: list, Total: min(p.total, maxCounted), More: p.full(), Cut: p.cut}
}

// ---- sessions in short
type summaryParser struct {
	peers []*Peer
	cur   *Peer
}

var (
	hPeerRe  = regexp.MustCompile(`^(\S+)\s+4\s+(\d+)\s+\d+\s+\d+\s+\d+\s+(\S+)\s+([A-Z]\w+)(?:\(\w+\))?(?:\s+(\d+))?$`)
	jPeerRe  = regexp.MustCompile(`^(\S+)\s+(\d+)\s+\d+\s+\d+\s+\d+\s+\d+\s+(.+?)\s+(Establ|Active|Idle|Connect|OpenSent|OpenConfirm)\b`)
	jTableRe = regexp.MustCompile(`^inet6?\.0:\s*(\d+)/(\d+)/\d+/\d+`)
	hUpRe    = regexp.MustCompile(`^0*(\d+)h(\d+)m`)
)

// since makes "0550h48m" and "3w1d 22:48:23" alike: "22d 22h"
func since(s string) string {
	if m := hUpRe.FindStringSubmatch(s); m != nil {
		h := atoi(m[1])
		if h >= 24 {
			return strconv.Itoa(h/24) + "d " + strconv.Itoa(h%24) + "h"
		}
		return strconv.Itoa(h) + "h " + strconv.Itoa(atoi(m[2])) + "m"
	}
	if m := jUpRe.FindStringSubmatch(s); m != nil {
		d, h := atoi(m[1])*7+atoi(m[2]), atoi(m[3])
		if d > 0 {
			return strconv.Itoa(d) + "d " + strconv.Itoa(h) + "h"
		}
		if m[5] != "" || h > 0 {
			return strconv.Itoa(h) + "h " + strconv.Itoa(atoi(m[4])) + "m"
		}
	}
	return s
}

var jUpRe = regexp.MustCompile(`^(?:(\d+)w)?(?:(\d+)d)?\s*(\d+):(\d+)(:\d+)?$`)

func state(s string) (string, bool) {
	if strings.HasPrefix(s, "Establ") {
		return "Established", true
	}
	return s, false
}

func (p *summaryParser) line(l string) any {
	if m := hPeerRe.FindStringSubmatch(l); m != nil && isAddr(m[1]) {
		n := &Peer{IP: strings.ToLower(m[1]), AS: m[2], Since: since(m[3])}
		n.State, n.Up = state(m[4])
		if m[5] != "" {
			n.Received = ptr(atoi(m[5]))
		}
		p.peers = append(p.peers, n)
	} else if m := jPeerRe.FindStringSubmatch(l); m != nil && isAddr(m[1]) {
		p.cur = &Peer{IP: m[1], AS: m[2], Since: since(m[3])}
		p.cur.State, p.cur.Up = state(m[4])
		p.peers = append(p.peers, p.cur)
	} else if m := jTableRe.FindStringSubmatch(l); m != nil && p.cur != nil {
		if p.cur.Received == nil {
			p.cur.Received, p.cur.Active = new(int), new(int)
		}
		*p.cur.Active += atoi(m[1])
		*p.cur.Received += atoi(m[2])
	}
	return nil
}
func (p *summaryParser) full() bool  { return false }
func (p *summaryParser) result() any { return peerResult(p.peers) }

var ourAS string // site.asn, as text

func peerResult(l []*Peer) PeerResult {
	shown := make([]*Peer, 0, len(l)) // a new list: the parser is asked for its result more than once
	for _, p := range l {
		if !isHidden(p.IP) {
			p.Internal = p.AS == ourAS
			shown = append(shown, p)
		}
	}
	return PeerResult{Peers: shown}
}

// ---- sessions in detail. Only what is listed here leaves the server: policy names, authentication and errors do not.
type neighborParser struct {
	peers []*Peer
	cur   *Peer
}

var (
	hNeighRe = regexp.MustCompile(`^BGP Peer is (\S+?),\s+remote AS (\d+)`)
	hDescRe  = regexp.MustCompile(`^Peer's description: "(.*)"$`)
	hStateRe = regexp.MustCompile(`^BGP current state: (\w+)(?:, Up for (\S+))?`)
	hCountRe = regexp.MustCompile(`^(Received total routes|Received active routes total|Advertised total routes):\s*(\d+)$`)
	jNeighRe = regexp.MustCompile(`^Peer: ([0-9a-fA-F.:]+)(?:\+\d+)?\s+AS (\d+)`)
	jDescRe  = regexp.MustCompile(`^Description: (.*)$`)
	jStateRe = regexp.MustCompile(`^Type: \w+\s+State: (\w+)`)
	jSinceRe = regexp.MustCompile(`^Up/Down Time\s*:\s*(.+)$`)
	jCountRe = regexp.MustCompile(`^(Active|Received|Advertised) prefixes:\s+(\d+)$`)
)

func (p *neighborParser) line(l string) any {
	for _, re := range []*regexp.Regexp{hNeighRe, jNeighRe} {
		if m := re.FindStringSubmatch(l); m != nil {
			p.cur = nil
			if isAddr(m[1]) {
				p.cur = &Peer{IP: strings.ToLower(m[1]), AS: m[2]}
				p.peers = append(p.peers, p.cur)
			}
			return nil
		}
	}
	c := p.cur
	if c == nil {
		return nil
	}
	add := func(where **int, n string) {
		if *where == nil {
			*where = new(int)
		}
		**where += atoi(n) // Junos counts each table apart
	}
	if m := hDescRe.FindStringSubmatch(l); m != nil {
		c.Description = m[1]
	} else if m := jDescRe.FindStringSubmatch(l); m != nil {
		c.Description = m[1]
	} else if m := hStateRe.FindStringSubmatch(l); m != nil {
		c.State, c.Up = state(m[1])
		c.Since = sinceLong(m[2])
	} else if m := jStateRe.FindStringSubmatch(l); m != nil {
		c.State, c.Up = state(m[1])
	} else if m := jSinceRe.FindStringSubmatch(l); m != nil {
		c.Since = since(m[1])
	} else if m := hCountRe.FindStringSubmatch(l); m != nil {
		switch m[1] {
		case "Received total routes":
			add(&c.Received, m[2])
		case "Received active routes total":
			add(&c.Active, m[2])
		default:
			add(&c.Advertised, m[2])
		}
	} else if m := jCountRe.FindStringSubmatch(l); m != nil {
		switch m[1] {
		case "Received":
			add(&c.Received, m[2])
		case "Active":
			add(&c.Active, m[2])
		default:
			add(&c.Advertised, m[2])
		}
	}
	return nil
}

var hLongRe = regexp.MustCompile(`^(?:0*(\d+)d)?0*(\d+)h0*(\d+)m`)

func sinceLong(s string) string {
	m := hLongRe.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	if m[1] != "" && m[1] != "0" {
		return m[1] + "d " + m[2] + "h"
	}
	return m[2] + "h " + m[3] + "m"
}
func (p *neighborParser) full() bool  { return false }
func (p *neighborParser) result() any { return peerResult(p.peers) }

// ---- what we announce
type announcedParser struct {
	open        bool // a VRP IPv6 route takes several rows: its path is still to come
	total, rows int
	routes      []Announced
}

var (
	hTotalRe = regexp.MustCompile(`^Total Number of Routes: (\d+)$`)
	annRe    = regexp.MustCompile(`^\*[>dxahisS]*\s+(?:([VIN])\s+)?([0-9a-fA-F.:]+/\d+)\s+(.*)$`)
	ann6Re   = regexp.MustCompile(`^\*[>dxahisS]*\s+(?:([VIN])\s+)?Network\s*:\s*(\S+)\s+PrefixLen\s*:\s*(\d+)$`)
	path6Re  = regexp.MustCompile(`^Path/Ogn\s*:\s*(.*)$`)
	hTailRe  = regexp.MustCompile(`\s\d+\s{2,}([\d{},\s]*[ie?])$`) // PrefVal, then the path
	jTailRe  = regexp.MustCompile(`\s([\d{},\s\[\]]*[IE?])$`)
)

func (p *announcedParser) line(l string) any {
	if m := hTotalRe.FindStringSubmatch(l); m != nil {
		p.total = atoi(m[1])
		return nil
	}
	if m := path6Re.FindStringSubmatch(l); m != nil && p.open {
		p.open = false
		if path, ok := asPath(m[1]); ok {
			p.routes[len(p.routes)-1].Path = path
		}
		return nil
	}
	if m := ann6Re.FindStringSubmatch(l); m != nil && isAddr(m[2]) {
		p.rows++
		if p.open = len(p.routes) < maxAnnounced; p.open {
			p.routes = append(p.routes, Announced{Prefix: strings.ToLower(m[2]) + "/" + m[3], RPKI: rpki(m[1]), Path: []string{}})
		}
		return nil
	}
	m := annRe.FindStringSubmatch(l)
	if m == nil {
		return nil
	}
	p.rows++
	if len(p.routes) >= maxAnnounced {
		return nil
	}
	a := Announced{Prefix: strings.ToLower(m[2]), RPKI: rpki(m[1]), Path: []string{}}
	if t := hTailRe.FindStringSubmatch(m[3]); t != nil {
		a.Path, _ = asPath(t[1])
	} else if strings.HasPrefix(m[3], "Self") || p.total < 0 {
		a.Path = junosTail(m[3])
	}
	if a.Path == nil {
		a.Path = []string{}
	}
	p.routes = append(p.routes, a)
	return nil
}

// junosTail: "Self  0  100  64500 64506 I": nexthop, then MED and local preference in fixed columns, then the path after wide spaces
func junosTail(s string) []string {
	i := strings.LastIndex(s, "   ")
	if i < 0 {
		return nil
	}
	p, _ := asPath(strings.TrimSpace(s[i:]))
	return p
}
func (p *announcedParser) full() bool {
	return p.rows > maxAnnounced && p.total >= 0 || p.rows > maxCounted
}
func (p *announcedParser) result() any {
	r := AnnouncedResult{Total: p.total, Routes: p.routes, Cut: p.rows > len(p.routes)}
	if r.Routes == nil {
		r.Routes = []Announced{}
	}
	if p.total < 0 && p.rows <= maxCounted {
		r.Total = p.rows
	}
	return r
}

// ---- was there an answer? "nothing" may be said only when the router said it, or when all it wrote was understood
const (
	answerNone   = "none"   // the router has nothing for this question
	answerUnread = "unread" // it wrote something else: an error, a form that we do not know
)

var (
	saysNoneRe = regexp.MustCompile(`^(Info: The (network|peer) does not exist\.?|Total Number of Routes: 0)$`)
	noiseRe    = regexp.MustCompile(`^(\S*inet6?\.0: \d+ destinations|\+ = Active Route|Prefix\s+Nexthop|BGP [Ll]ocal router ID|Local AS number|Status codes:|h - history|Origin : i|RPKI validation|Total Number of Routes: )`)
)

type answer struct {
	parser
	none    bool
	unknown string // the first line that means nothing to us
}

func (a *answer) line(l string) any {
	if saysNoneRe.MatchString(l) {
		a.none = true
	} else if a.unknown == "" && !noiseRe.MatchString(l) {
		a.unknown = l
	}
	return a.parser.line(l)
}

// outcome is empty when there is something to draw. silent: a router that wrote nothing and ended well has nothing (Junos)
func (a *answer) outcome(failed, silent bool) string {
	n, rest := 0, false
	switch r := a.result().(type) {
	case TraceResult:
		n = r.Hops
	case PingResult:
		n = r.Sent
	case RouteResult:
		n = r.Total
	case PeerResult:
		n = len(r.Peers)
	case AnnouncedResult:
		n, rest = len(r.Routes), r.Total > 0
	}
	switch {
	case n > 0:
		return ""
	case failed || rest:
		return answerUnread
	case a.none || silent && a.unknown == "":
		return answerNone
	}
	return answerUnread
}
