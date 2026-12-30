package main

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// SiteConfig says whose looking glass this is. Its values are written in the page, so check lets in only what is harmless there.
type SiteConfig struct {
	ASN       uint32            `json:"asn"`
	Name      string            `json:"name"`
	Domain    string            `json:"domain"` // of the names of the routers; needed by exchanges only
	URL       string            `json:"url"`
	City      string            `json:"city"` // where the routers are: the maps start here
	Country   string            `json:"country"`
	Lat       *float64          `json:"lat"` // pointers, because zero is a good value and a forgotten one is not
	Lon       *float64          `json:"lon"`
	Contact   string            `json:"contact"`
	Exchanges map[string]string `json:"exchanges"` // label in the name of a router to name of the exchange
}

var (
	siteTextRe   = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N} .,()+/’_-]{0,59}$`)
	siteURLRe    = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:\d+)?(/[A-Za-z0-9._~/-]*)?$`)
	siteMailRe   = regexp.MustCompile(`^[A-Za-z0-9._+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
	siteDomainRe = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)
	placeRe      = regexp.MustCompile(`%%[A-Z]+%%`)
)

func (s *SiteConfig) check() error {
	if s.ASN == 0 {
		return fmt.Errorf("site.asn is missing")
	}
	for _, x := range []struct{ key, value string }{{"name", s.Name}, {"city", s.City}, {"country", s.Country}} {
		if !siteTextRe.MatchString(x.value) {
			return fmt.Errorf("site.%s: %q is empty, longer than 60 characters, or has characters other than letters, digits, spaces and . , ( ) + / ’ _ -", x.key, x.value)
		}
	}
	if u, err := url.Parse(s.URL); err != nil || u.Host == "" || !siteURLRe.MatchString(s.URL) {
		return fmt.Errorf("site.url: %q is not a plain http or https address", s.URL)
	}
	if !siteMailRe.MatchString(s.Contact) {
		return fmt.Errorf("site.contact: %q is not a mail address", s.Contact)
	}
	if s.Domain != "" && !siteDomainRe.MatchString(s.Domain) || s.Domain == "" && len(s.Exchanges) > 0 {
		return fmt.Errorf("site.domain: %q is not a domain in small letters", s.Domain)
	}
	if s.Lat == nil || s.Lon == nil || math.Abs(*s.Lat) > 90 || math.Abs(*s.Lon) > 180 {
		return fmt.Errorf("site.lat and site.lon must be the position of the routers, in degrees")
	}
	return nil
}

// pagePolicy: the page loads nothing from other sites
const pagePolicy = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// loadPage reads the page once and writes the site in it
func loadPage(name string) ([]byte, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return fillPage(string(b), &config.Site)
}

func fillPage(page string, s *SiteConfig) ([]byte, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	number := func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
	page = strings.NewReplacer("%%ASN%%", strconv.FormatUint(uint64(s.ASN), 10), "%%NAME%%", s.Name, "%%URL%%", s.URL, "%%CITY%%", s.City,
		"%%COUNTRY%%", s.Country, "%%CONTACT%%", s.Contact, "%%LAT%%", number(*s.Lat), "%%LON%%", number(*s.Lon)).Replace(page)
	if left := placeRe.FindString(page); left != "" {
		return nil, fmt.Errorf("%s in the page is unknown", left)
	}
	return []byte(page), nil
}
