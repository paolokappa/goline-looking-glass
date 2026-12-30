package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	config.Site = exampleSite()
	ourAS = "64496"
	os.Exit(m.Run())
}

func TestPageOfTheSite(t *testing.T) {
	b, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := exampleSite()
	page, err := fillPage(string(b), &s)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"<title>Looking Glass | Example Networks, AS64496</title>", "{as:'64496',city:'Zurich',contact:'noc@example.net',lat:47.38,lon:8.54}", `href="https://www.example.net"`} {
		if !strings.Contains(string(page), w) {
			t.Errorf("missing %s", w)
		}
	}
	if strings.Contains(string(page), "%%") {
		t.Error("a mark is still there")
	}
	if _, err := fillPage("%%OTHER%%", &s); err == nil {
		t.Error("an unknown mark was accepted")
	}
}

func TestSiteRefusesWhatCouldLeaveItsPlace(t *testing.T) {
	good := func(name string, change func(*SiteConfig)) {
		s := exampleSite()
		if change(&s); s.check() != nil {
			t.Errorf("%s: %v", name, s.check())
		}
	}
	good("accents", func(s *SiteConfig) { s.City, s.Name = "São Paulo", "Zürich Netze (AG), Nr. 1/2 + 3" })
	good("no exchanges", func(s *SiteConfig) { s.Domain, s.Exchanges = "", nil })
	good("zero", func(s *SiteConfig) { *s.Lat, *s.Lon = 0, 0 })
	bad := func(name string, change func(*SiteConfig)) {
		s := exampleSite()
		if change(&s); s.check() == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := fillPage("%%NAME%%", &s); err == nil {
			t.Errorf("%s: written in the page", name)
		}
	}
	for _, x := range []string{"", "<b>", "a\"b", "a'b", "a&b", `a\b`, "a\nb", "a`b", "%%CITY%%", "${x}", "a;b", "\u2028", strings.Repeat("a", 61)} {
		bad("name "+x, func(s *SiteConfig) { s.Name = x })
		bad("city "+x, func(s *SiteConfig) { s.City = x })
		bad("country "+x, func(s *SiteConfig) { s.Country = x })
		bad("url "+x, func(s *SiteConfig) { s.URL = "https://example.net/" + x + "'" })
		bad("contact "+x, func(s *SiteConfig) { s.Contact = x + "'@example.net" })
	}
	for _, u := range []string{"", "javascript:alert(1)", "//example.net", "example.net", "https://", "https://u:p@example.net/"} {
		bad("url "+u, func(s *SiteConfig) { s.URL = u })
	}
	bad("no number", func(s *SiteConfig) { s.ASN = 0 })
	bad("no position", func(s *SiteConfig) { s.Lat = nil })
	bad("off the Earth", func(s *SiteConfig) { *s.Lat = 91 })
	bad("exchanges without domain", func(s *SiteConfig) { s.Domain = "" })
}

func TestExampleConfig(t *testing.T) {
	old, as := config, ourAS
	defer func() { config, ourAS = old, as }()
	config = Config{}
	if err := loadConfig("config.example.json"); err != nil {
		t.Fatal(err)
	}
	for _, r := range config.Routers {
		if r.Connection.Password != "changeme!" {
			t.Error("the example must hold no password")
		}
	}
	f := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(f, []byte(`{"site":{"asn":64496}}`), 0o600)
	config = Config{}
	if err := loadConfig(f); err == nil {
		t.Error("half a site was accepted")
	}
}

func TestPrompts(t *testing.T) {
	for l, skip := range map[string]bool{"<edge-1>": true, "user@edge-1.zrh>": true, "user@edge-1> show": false, "64496 I": false, "> to 192.0.2.1": false, "*[BGP/170]": false} {
		if shouldSkipLine(l) != skip {
			t.Errorf("%q", l)
		}
	}
}
