package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func feed(t *testing.T, query, file string) (string, []any) {
	b, err := os.ReadFile("testdata/" + file + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	p := newParser(query, "")
	var live []any
	for _, l := range strings.Split(string(b), "\n") {
		if x := p.line(strings.TrimSpace(l)); x != nil {
			live = append(live, x)
		}
		if p.full() {
			break
		}
	}
	j, _ := json.Marshal(p.result())
	if again, _ := json.Marshal(p.result()); string(again) != string(j) { // the handlers ask for it more than once
		t.Errorf("%s: the result changes when it is asked again", file)
	}
	return string(j), live
}

// The files in testdata are invented: they have the form of the answers of the routers, with addresses and networks kept for documentation.
func TestAnswers(t *testing.T) {
	for _, c := range []struct {
		q, f string
		live int
		want []string
	}{
		{"trace", "ne-trace", 4, []string{`"hops":4,"reached":true`}}, {"trace", "mx-trace", 4, []string{`"hops":4,"reached":true`}}, {"trace", "mx-trace6", 4, []string{`"hops":4`}},
		{"ping", "ne-ping", 5, []string{`"sent":5,"received":5,"avg":6,`}}, {"ping", "mx-ping", 5, []string{`"sent":5,"received":5`, `"min":6,"max":8.25`}},
		{"bgp", "ne-bgp", 0, []string{`"prefix":"203.0.113.0/24","routes":8`, `"path":["64510"],"best":true`, `"total":1`}},
		{"bgp", "mx-bgp", 0, []string{`"routes":6`, `{"path":["64510"],"best":true,"routes":3,"localPref":"300","rpki":"valid"}`, `"path":["64505","64510"],"best":false`}},
		{"bgp", "mx-bgp-ip", 0, []string{`"prefix":"8.8.8.0/24","routes":6`, `["64506","64507","15169"]`}},
		{"bgp", "ne-bgp6", 0, []string{`"prefix":"2001:db8::/32","routes":1`, `"path":[],"best":true`}}, {"bgp", "ne-bgp-none", 0, []string{`"prefixes":[],"total":0,"more":false`}},
		{"summary", "ne-sum", 0, []string{`"ip":"198.51.100.1","as":"64500","internal":false,"up":true,"state":"Established","since":"100d 4h","received":950000`}},
		{"summary", "ne-sum6", 0, []string{`"ip":"2001:db8::5","as":"64496","internal":true`}}, {"summary", "mx-sum", 0, []string{`"ip":"198.51.100.21","as":"64504"`, `"since":"2d 7h","received":948000,"active":700`}},
		{"unicast neighbors", "ne-unicast-neighbors", 0, []string{`"description":"AS64500_Alpine_Transit"`, `"since":"100d 4h","received":950100,"active":3300,"advertised":1`}},
		{"unicast neighbors", "mx-unicast-neighbors", 0, []string{`"ip":"198.51.100.21","as":"64504","description":"Danube Telecom AS64504 IPv4"`, `"since":"2d 7h","received":948100,"active":700,"advertised":1`}},
		{"advertised-routes", "ne-advertised-routes", 0, []string{`"total":950000`, `{"prefix":"0.0.0.0/0","path":["64496","64500"],"rpki":"not found"}`, `{"prefix":"198.18.0.0/24","path":["64496","64510"]}`, `"rpki":"valid"`, `"cut":true`}},
		{"advertised-routes", "mx-advertised-routes", 0, []string{`{"total":1,"routes":[{"prefix":"192.0.2.0/24","path":[]}],"cut":false}`}},
		{"advertised-routes", "ne-advertised-routes6", 0, []string{`{"total":1,"routes":[{"prefix":"2001:db8::/32","path":["64496"]}],"cut":false}`}},
		{"advertised-routes", "ne-advertised-routes6-full", 0, []string{`"total":200000`, `{"prefix":"::/0","path":["64496","64500"],"rpki":"not found"}`, `{"prefix":"2001:db8:900::/40","path":["64496","64501","64502","64511","64511","64511"]}`}},
		{"advertised-routes", "mx-advertised-routes6", 0, []string{`{"total":1,"routes":[{"prefix":"2001:db8::/32","path":[]}],"cut":false}`}},
	} {
		got, live := feed(t, c.q, c.f)
		if len(live) != c.live {
			t.Errorf("%s: %d live items, want %d", c.f, len(live), c.live)
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %s in\n%.900s", c.f, w, got)
			}
		}
	}
	for _, f := range []string{"ne-unicast-neighbors", "mx-unicast-neighbors"} {
		got, _ := feed(t, "unicast neighbors", f)
		for _, bad := range []string{"MD5", "Import", "_IN", "REJECT", "AuthKey", "Hold Timer"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s: %s must not leave the server", f, bad)
			}
		}
		t.Logf("%s: %d sessions", f, strings.Count(got, `"ip"`))
	}
}

func FuzzParsers(f *testing.F) {
	f.Add("1 1.1.1.1 4 ms")
	f.Add("*>   N 198.18.4.0/24 192.0.2.2 0 64496 64501i")
	f.Add("AS path: 64500 {1 2} I, validation-state: valid")
	f.Fuzz(func(t *testing.T, s string) {
		for q := range allowedQueries {
			p := newParser(q, "")
			for _, l := range strings.Split(s, "\n") {
				p.line(l)
				p.full()
			}
			if _, err := json.Marshal(p.result()); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func say(query string, silent, failed bool, lines ...string) (string, string) {
	a := &answer{parser: newParser(query, "")}
	for _, l := range lines {
		a.line(l)
	}
	j, _ := json.Marshal(a.result())
	return string(j), a.outcome(failed, silent)
}

func TestNothingIsSaidOnlyWhenTheRouterSaysIt(t *testing.T) {
	file := func(f string) []string {
		b, _ := os.ReadFile("testdata/" + f + ".txt")
		return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
	}
	for _, c := range []struct {
		q      string
		silent bool
		failed bool
		lines  []string
		want   string
	}{
		{"bgp", false, false, file("ne-bgp-none"), "none"}, {"bgp", false, false, file("ne-bgp-none6"), "none"}, {"bgp", true, false, file("mx-bgp-none"), "none"},
		{"advertised-routes", false, false, file("ne-advertised-routes-none"), "none"}, {"advertised-routes", true, false, file("mx-advertised-routes-none"), "none"},
		{"bgp", true, false, []string{"error: could not connect to rpd"}, "unread"}, {"bgp", false, false, []string{"Error: Too many parameters found at '^' position."}, "unread"},
		{"unicast neighbors", true, false, []string{"error: timeout"}, "unread"}, {"summary", false, false, nil, "unread"}, {"bgp", true, true, nil, "unread"},
		{"advertised-routes", false, false, []string{"Total Number of Routes: 2", "a form never seen"}, "unread"}, {"bgp", false, false, file("ne-bgp"), ""}, {"advertised-routes", false, false, file("ne-advertised-routes6"), ""},
	} {
		if got, out := say(c.q, c.silent, c.failed, c.lines...); out != c.want {
			t.Errorf("%s %.60q: %q, want %q (%.200s)", c.q, c.lines, out, c.want, got)
		}
	}
}

func TestFalseThings(t *testing.T) {
	has := func(got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %.400s", want, got)
		}
	}
	p := &traceParser{}
	p.line("traceroute to x.example.net (203.0.113.9), 30 hops max")
	for i, c := range [][2]string{{"ae1.msk01.example.net (192.0.2.1)  48.1 ms  47.9 ms  48.3 ms", "[48.1 47.9 48.3]"}, {"r2-5ms.example.net (192.0.2.2)  9 ms 8 ms *", "[9 8]"}, {"5ms (192.0.2.3)  9.5 ms", "[9.5]"}, {"203.0.113.9 4ms 5 ms <1 ms", "[4 5 1]"}} {
		h, _ := p.line(fmt.Sprint(i+1, "  ", c[0])).(Hop)
		has(fmt.Sprint(h.RTT), c[1])
	}
	has(fmt.Sprintf("%+v", p.result()), "Reached:true")
	p.line("5  203.0.113.9 (203.0.113.9)  1.1 ms !H")
	has(fmt.Sprintf("%+v", p.result()), "Reached:false")

	got, _ := say("bgp", true, false, "192.0.2.0/24        +[BGP/170] 1d 05:45:48, localpref 200", "AS path: 64500 I, validation-state: valid", "[BGP/170/-101] 3w1d, localpref 100", "AS path: 64501 I, validation-state: valid")
	has(got, `{"path":["64500"],"best":true,"routes":1,"localPref":"200","rpki":"valid"},{"path":["64501"],"best":false,"routes":1,"localPref":"100"`)

	many := make([]string, 0, 9000)
	for i := range 9000 {
		many = append(many, fmt.Sprintf("10.%d.%d.0/24 *[BGP/170] 1d, localpref 200", i/256, i%256))
	}
	got, _ = say("bgp", true, false, many...)
	has(got, `"total":5000,"more":true`)
}

func TestTraceStopsInTheSilence(t *testing.T) {
	p := newParser("trace", "")
	p.line("traceroute to 192.0.2.9(192.0.2.9), max hops: 64, packet length: 40")
	say := func(from, to int, what string) {
		for n := from; n <= to; n++ {
			if p.full() {
				t.Fatalf("stopped before hop %d", n)
			}
			p.line(strconv.Itoa(n) + " " + what)
		}
	}
	say(1, 5, "*  *  *")
	say(6, 6, "192.0.2.1 5 ms  5 ms  5 ms") // an answer starts the count again
	say(7, 12, "*  *  *")
	if r := p.result().(TraceResult); !p.full() || !r.Stopped || r.Reached || r.Hops != 12 {
		t.Errorf("after six silent hops: %+v", r)
	}
}
