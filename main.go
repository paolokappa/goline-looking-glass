package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/time/rate"
)

// Config is config.json
type Config struct {
	Site        SiteConfig     `json:"site"`
	Listen      string         `json:"listen"`     // LG_LISTEN wins over it
	KnownHosts  string         `json:"knownHosts"` // LG_KNOWN_HOSTS wins over it
	DataDir     string         `json:"dataDir"`    // net.json and ixp.json, made by tools/peeringdb.py; without them names and exchanges are missing
	GeoCity     string         `json:"geoCity"`    // MaxMind files; empty: no places from the addresses
	GeoASN      string         `json:"geoASN"`
	HiddenPeers []netip.Addr   `json:"hiddenPeers"`
	LogFile     string         `json:"logFile"`
	Routers     []RouterConfig `json:"routers"`
	Security    SecurityConfig `json:"security"`
}

type RouterConfig struct {
	Name        string           `json:"name"`
	Title       string           `json:"title"`
	OSType      string           `json:"osType"`
	Location    string           `json:"location"`
	IPv4Enabled bool             `json:"ipv4Enabled"`
	IPv6Enabled bool             `json:"ipv6Enabled"`
	Connection  ConnectionConfig `json:"connection"`
}

type ConnectionConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type SecurityConfig struct {
	RateLimit      RateLimitConfig `json:"rateLimit"`
	AllowedOrigins []string        `json:"allowedOrigins"`
}

type RateLimitConfig struct {
	WindowMs int `json:"windowMs"`
	Max      int `json:"max"`
}

// Request/Response structures
type ExecuteRequest struct {
	Query     string `json:"query" binding:"required"`
	Protocol  string `json:"protocol" binding:"required"`
	Addr      string `json:"addr"`
	Router    string `json:"router" binding:"required"`
	Challenge string `json:"challenge"`
	Nonce     string `json:"nonce"`
	Hash      string `json:"hash"`
}

type ExecuteResponse struct {
	Success   bool              `json:"success"`
	Router    string            `json:"router"`
	Command   string            `json:"command"`
	Output    string            `json:"output"`
	Result    any               `json:"result"`
	Names     map[string]string `json:"names,omitempty"`
	Answer    string            `json:"answer,omitempty"`
	Timestamp string            `json:"timestamp"`
}

type RouterInfo struct {
	Value       string `json:"value"`
	Text        string `json:"text"`
	Location    string `json:"location"`
	IPv4Enabled bool   `json:"ipv4Enabled"`
	IPv6Enabled bool   `json:"ipv6Enabled"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

// StreamResponse is one line of the answer of /api/execute-stream
type StreamResponse struct {
	Type    string            `json:"type"`
	Data    string            `json:"data,omitempty"`
	Error   string            `json:"error,omitempty"`
	Command string            `json:"command,omitempty"`
	Item    any               `json:"item,omitempty"`   // a hop or a ping reply, at once
	Result  any               `json:"result,omitempty"` // the whole answer, read
	Names   map[string]string `json:"names,omitempty"`  // names of the networks in the result
	Answer  string            `json:"answer,omitempty"` // "none" or "unread" when there is nothing to draw
}

var (
	config        Config
	logMutex      sync.Mutex
	challenges    = make(map[string]time.Time) // spent
	challengesMu  sync.Mutex
	powDifficulty = 4 // leading hex zeros required in SHA-256 hash
)

// hostKeyCheck verifies the routers against the known_hosts file . A router whose key changed, or is not in the
// file, is refused: after a planned change of the keys update the file and restart the service.
var hostKeyCheck ssh.HostKeyCallback

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func newSSHConfig(username, password string) *ssh.ClientConfig {
	return &ssh.ClientConfig{
		User:            username,
		Auth:            []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: hostKeyCheck,
		Timeout:         20 * time.Second,
		Config: ssh.Config{
			KeyExchanges: []string{
				"curve25519-sha256", "curve25519-sha256@libssh.org",
				"ecdh-sha2-nistp256", "ecdh-sha2-nistp384", "ecdh-sha2-nistp521",
				"diffie-hellman-group14-sha256",
				"diffie-hellman-group-exchange-sha256", // the only one that some VRP routers offer
			},
			Ciphers: []string{
				"aes128-gcm@openssh.com", "aes256-gcm@openssh.com",
				"aes256-ctr", "aes192-ctr", "aes128-ctr",
			},
			MACs: []string{
				"hmac-sha2-256-etm@openssh.com", "hmac-sha2-512-etm@openssh.com",
				"hmac-sha2-256", "hmac-sha2-512",
			},
		},
	}
}

// promptRe is the prompt of a router alone on its line: "<name>" (VRP) or "user@name>" (Junos)
var promptRe = regexp.MustCompile(`^(<[\w.-]+>|[\w.-]+@[\w.-]+>)$`)

// shouldSkipLine: prompts and greetings are not part of the answer, and say who else is on the router
func shouldSkipLine(line string) bool {
	return promptRe.MatchString(line) ||
		strings.Contains(line, "Info: The max number of VTY users") ||
		strings.Contains(line, "The current login time is") ||
		strings.Contains(line, "The last login time is") ||
		strings.Contains(line, "through SSH") ||
		strings.Contains(line, "and the number of current VTY users on line is")
}

const (
	maxOutputBytes = 4 << 20         // an answer is cut here: a whole routing table is not a lookup
	queueTime      = 8 * time.Second // for the query before of the same client to end
	commandTimeout = 2 * time.Minute // a traceroute with silent hops is the longest
	maxSessions    = 4               // SSH sessions at the same time on each router, all clients: the routers have few VTYs
)

var (
	sshSlots      sync.Map // router to its slots: the queries on one leave the other free
	activeClients sync.Map // netip.Prefix: clients with a command running
	errBusy       = errors.New("the looking glass is busy, please try again in a moment")
	errRouter     = errors.New("the router is not available right now")
	errTooLong    = errors.New("output cut: the answer is too long, ask for a more specific prefix")
	errTimeLimit  = errors.New("command timeout")
	errHalfway    = errors.New("output cut: the router closed the connection")
	errOneEach    = errors.New("one query at a time on each router, please: wait for the end of the one that is running")
)

// dialSSH: ssh.Dial limits the TCP connection only; a router that accepts and then keeps silent would hold a slot for ever.
// Closing the connection, when ctx ends, is also what wakes up the readers.
func dialSSH(ctx context.Context, addr string, cfg *ssh.ClientConfig) (*ssh.Client, func() bool, error) {
	d := net.Dialer{Timeout: cfg.Timeout}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	raw.SetDeadline(time.Now().Add(cfg.Timeout))
	cc, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	if err != nil {
		stop()
		raw.Close()
		return nil, nil, err
	}
	raw.SetDeadline(time.Time{})
	return ssh.NewClient(cc, chans, reqs), stop, nil
}

type clientRouter struct {
	client netip.Prefix
	router string
}

// runCommand executes one command and gives its lines to onLine, never at the same time. It ends when the command ends, the
// client goes away (ctx), the time or the size is over. The detail of a failure goes to the log only: it holds our addresses.
func runCommand(ctx context.Context, client string, router RouterConfig, command string, onLine func(string) bool) error {
	c := router.Connection
	key, ok := clientKey(client)
	if !ok {
		return errBusy
	}
	one := clientRouter{key, c.Host} // one for each router, so that the two can be compared
	// whoever asks again, or loads the page again, has just left the query before: it takes some seconds to notice and to end it
	for end := time.Now().Add(queueTime); ; {
		if _, running := activeClients.LoadOrStore(one, true); !running {
			break
		}
		if time.Now().After(end) {
			return errOneEach
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	defer activeClients.Delete(one)
	v, _ := sshSlots.LoadOrStore(c.Host, make(chan struct{}, maxSessions))
	slots := v.(chan struct{})
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		return errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	conn, stop, err := dialSSH(ctx, addr, newSSHConfig(c.Username, c.Password))
	if err != nil {
		log.Printf("SSH connection to %s failed: %v", addr, err)
		return errRouter
	}
	defer conn.Close()
	defer stop()

	session, err := conn.NewSession()
	if err != nil {
		log.Printf("SSH session on %s failed: %v", addr, err)
		return errRouter
	}
	defer session.Close()
	stdout, err := session.StdoutPipe()
	if err != nil {
		return errRouter
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return errRouter
	}
	// VRP shows long answers a page at a time and waits for a key that nobody presses
	if strings.HasPrefix(command, "display ") {
		command += " | no-more"
	}
	if err := session.Start(command); err != nil {
		log.Printf("Command start on %s failed: %v", addr, err)
		return errRouter
	}

	// both readers to the end; no session.Wait() beside them: it closes the pipes on lines not read yet
	var mu sync.Mutex
	total, cut, enough := 0, false, false
	readers := make(chan error, 2)
	read := func(pipe io.Reader) {
		scanner := bufio.NewScanner(pipe)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(ansiRegex.ReplaceAllString(scanner.Text(), ""))
			mu.Lock()
			total += len(scanner.Bytes()) + 1
			if total > maxOutputBytes {
				cut = true
				mu.Unlock()
				conn.Close()
				break
			}
			if line != "" && !shouldSkipLine(line) && !enough && !onLine(line) {
				enough = true // the rest would add nothing: spare the router
				mu.Unlock()
				conn.Close()
				break
			}
			mu.Unlock()
		}
		readers <- scanner.Err()
	}
	go read(stdout)
	go read(stderr)
	err = errors.Join(<-readers, <-readers)
	switch {
	case enough:
		return nil
	case cut:
		return errTooLong
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errTimeLimit
	case ctx.Err() != nil:
		return ctx.Err() // the client went away
	case errors.Is(err, bufio.ErrTooLong):
		return errTooLong
	case err != nil:
		log.Printf("Reading from %s failed: %v", addr, err)
		return errRouter
	}
	if router.OSType != "junos" {
		return nil // some VRP routers never send an exit status and drop the connection after every answer: nothing tells a cut from an end
	}
	// the output is read: no exit status means that the router closed half way
	exit := make(chan error, 1)
	go func() { exit <- session.Wait() }()
	select {
	case err = <-exit:
		var missing *ssh.ExitMissingError
		if errors.As(err, &missing) {
			log.Printf("No exit status from %s", addr)
			return errHalfway
		}
	case <-time.After(3 * time.Second):
	}
	return nil
}

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

var hostnameRegex = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// allowedQueries is the whitelist of valid query types
var allowedQueries = map[string]bool{
	"bgp": true, "advertised-routes": true, "unicast neighbors": true,
	"summary": true, "ping": true, "trace": true,
}

// notPublic: networks that nobody outside may probe through our routers
var notPublic = func() (l []netip.Prefix) {
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"2001::/32", "2001:2::/48", "2001:10::/28", "2001:20::/28", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		l = append(l, netip.MustParsePrefix(p))
	}
	return
}()

var globalV6 = netip.MustParsePrefix("2000::/3")

func isPublic(a netip.Addr) bool {
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !globalV6.Contains(a) {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// safeAddr turns what the client wrote into the only thing a router may receive: an address or a prefix written again by us,
// of the family asked for. A word of the command line of the router can never get through. Names are resolved here, so the
// address that is checked is the address that is probed.
func safeAddr(ctx context.Context, query, protocol, in string) (string, error) {
	v6 := protocol == "IPv6"
	if query == "summary" || query == "unicast neighbors" {
		return "", nil // no address in these commands
	}
	if len(in) > 253 {
		return "", errors.New("address too long")
	}
	in = strings.TrimSpace(in)
	if p, err := netip.ParsePrefix(in); err == nil && query == "bgp" {
		if p.Addr().Is4In6() || p.Addr().Is6() != v6 {
			return "", fmt.Errorf("this is not an %s prefix", protocol)
		}
		return p.Masked().String(), nil
	}
	a, err := netip.ParseAddr(in)
	if err != nil && (query == "ping" || query == "trace") && hostnameRegex.MatchString(strings.TrimSuffix(in, ".")) {
		network := "ip4"
		if v6 {
			network = "ip6"
		}
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		l, lerr := net.DefaultResolver.LookupNetIP(rctx, network, strings.TrimSuffix(in, ".")+".") // no search domains
		if lerr != nil || len(l) == 0 || !isPublic(l[0].Unmap()) {                                 // one answer: it does not tell which internal names exist
			return "", fmt.Errorf("no public %s address for this name", protocol)
		}
		a, err = l[0].Unmap(), nil
	}
	if err != nil || a.Zone() != "" || a.Is4In6() {
		return "", errors.New("invalid address: write an IP address, a prefix (BGP) or a hostname (ping, traceroute)")
	}
	if a.Is6() != v6 {
		return "", fmt.Errorf("this is not an %s address", protocol)
	}
	if (query == "ping" || query == "trace") && !isPublic(a) {
		return "", errors.New("only public addresses can be probed")
	}
	return a.String(), nil
}

// junosPrefix: Junos lists everything inside a prefix, 0.0.0.0/0 being the whole table: a large one is looked up as it is
func junosPrefix(addr string) string {
	if p, err := netip.ParsePrefix(addr); err == nil && (p.Addr().Is4() && p.Bits() < 16 || p.Addr().Is6() && p.Bits() < 32) {
		return addr + " exact"
	}
	return addr
}

// validateQuery checks that the query type is in the allowed whitelist
func validateQuery(query string) error {
	if !allowedQueries[query] {
		return fmt.Errorf("invalid query type: %s", query)
	}
	return nil
}

// Corrected command generation with proper Junos syntax
func generateCommand(query, protocol, addr string, routerConfig RouterConfig) (string, error) {
	isIPv6 := protocol == "IPv6"

	switch routerConfig.OSType {
	case "huawei":
		switch query {
		case "bgp":
			if isIPv6 {
				return fmt.Sprintf("display bgp ipv6 routing-table %s", strings.Replace(addr, "/", " ", 1)), nil
			}
			return fmt.Sprintf("display bgp routing-table %s", strings.Replace(addr, "/", " ", 1)), nil
		case "advertised-routes":
			if isIPv6 {
				return fmt.Sprintf("display bgp ipv6 routing-table peer %s advertised-routes", addr), nil
			}
			return fmt.Sprintf("display bgp routing-table peer %s advertised-routes", addr), nil
		case "unicast neighbors":
			if isIPv6 {
				return "display bgp ipv6 peer verbose", nil
			}
			return "display bgp peer verbose", nil
		case "summary":
			if isIPv6 {
				return "display bgp ipv6 peer", nil
			}
			return "display bgp peer", nil
		case "ping":
			if isIPv6 {
				return fmt.Sprintf("ping ipv6 %s", addr), nil
			}
			return fmt.Sprintf("ping %s", addr), nil
		case "trace":
			if isIPv6 {
				return fmt.Sprintf("tracert ipv6 -w 2000 %s", addr), nil
			}
			return fmt.Sprintf("tracert -w 2000 %s", addr), nil
		}

	case "junos":
		switch query {
		case "bgp":
			if isIPv6 {
				return fmt.Sprintf("show route table inet6.0 %s", junosPrefix(addr)), nil
			}
			return fmt.Sprintf("show route table inet.0 %s", junosPrefix(addr)), nil
		case "advertised-routes":
			return fmt.Sprintf("show route advertising-protocol bgp %s", addr), nil
		case "unicast neighbors":
			return "show bgp neighbor", nil
		case "summary":
			return "show bgp summary", nil
		case "ping":
			return fmt.Sprintf("ping count 5 %s", addr), nil
		case "trace":
			if isIPv6 {
				return fmt.Sprintf("traceroute %s wait 2", addr), nil
			}
			return fmt.Sprintf("traceroute %s as-number-lookup wait 2", addr), nil
		}
	}

	return "", fmt.Errorf("unsupported query type or router OS")
}

// Logging
func logCommand(ip, router, command string, success bool) {
	logMutex.Lock()
	defer logMutex.Unlock()

	timestamp := time.Now().Format(time.RFC3339)
	logEntry := fmt.Sprintf("%s - IP: %s - Router: %s - Command: %s - Success: %t\n",
		timestamp, ip, router, command, success)

	log.Print(strings.TrimSpace(logEntry))

	if config.LogFile != "" {
		file, err := os.OpenFile(config.LogFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			log.Printf("Failed to open log file: %v", err)
			return
		}
		defer file.Close()
		file.WriteString(logEntry)
	}
}

// clientLimits: one allowance per client (a /64 for IPv6), so one client cannot use up everybody's
type clientLimit struct {
	l    *rate.Limiter
	seen time.Time
}

var (
	clientLimits = make(map[netip.Prefix]*clientLimit)
	clientMu     sync.Mutex
)

// clientKey is who asks: an IPv4 address or an IPv6 /64
func clientKey(ip string) (netip.Prefix, bool) {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return netip.Prefix{}, false
	}
	a = a.Unmap().WithZone("")
	bits := 32
	if a.Is6() {
		bits = 64
	}
	p, err := a.Prefix(bits)
	return p, err == nil
}

func allowClient(ip string) bool {
	key, ok := clientKey(ip)
	if !ok {
		return false
	}
	max := config.Security.RateLimit.Max
	clientMu.Lock()
	defer clientMu.Unlock()
	if !limitFor(key, max).Allow() {
		return false
	}
	if key.Addr().Is6() { // one site has 65536 /64: together they get a few allowances, not one each
		site, _ := key.Addr().Prefix(48)
		return limitFor(site, 4*max).Allow()
	}
	return true
}

// limitFor is called with clientMu held. When the map is full an old entry leaves: a new client is never refused for that.
func limitFor(key netip.Prefix, max int) *rate.Limiter {
	c := clientLimits[key]
	if c == nil {
		if len(clientLimits) >= 20000 {
			var old netip.Prefix
			n := 0
			for k, v := range clientLimits { // the oldest of a few taken at random
				if n == 0 || v.seen.Before(clientLimits[old].seen) {
					old = k
				}
				if n++; n == 32 {
					break
				}
			}
			delete(clientLimits, old)
		}
		window := float64(config.Security.RateLimit.WindowMs) / 1000
		c = &clientLimit{l: rate.NewLimiter(rate.Limit(float64(max)/window), max)}
		clientLimits[key] = c
	}
	c.seen = time.Now()
	return c.l
}

func rateLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !allowClient(c.ClientIP()) {
			c.JSON(http.StatusTooManyRequests, ErrorResponse{Error: "Too many requests, please try again later."})
			c.Abort()
			return
		}
		c.Next()
	}
}

func loadConfig(name string) error {
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &config); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := config.Site.check(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if len(config.Routers) == 0 {
		return fmt.Errorf("%s: no routers", name)
	}
	seen := map[string]bool{}
	for i := range config.Routers {
		r := &config.Routers[i]
		if r.Name == "" || seen[r.Name] || r.Name == "both" {
			return fmt.Errorf("%s: router %d: the name %q is empty, reserved or already used", name, i+1, r.Name)
		}
		seen[r.Name] = true
		if r.OSType != "junos" && r.OSType != "huawei" {
			return fmt.Errorf("%s: router %s: osType must be junos or huawei", name, r.Name)
		}
		if r.Connection.Host == "" {
			return fmt.Errorf("%s: router %s: connection.host is missing", name, r.Name)
		}
		if r.Connection.Port == 0 {
			r.Connection.Port = 22
		}
	}
	if l := &config.Security.RateLimit; l.WindowMs <= 0 || l.Max <= 0 {
		l.WindowMs, l.Max = 900000, 100
	}
	if config.DataDir == "" {
		config.DataDir = "data"
	}
	ourAS = strconv.FormatUint(uint64(config.Site.ASN), 10)
	return nil
}

// A challenge is "random.time.signature": nothing is kept until it is spent, so asking for many fills no memory
var powKey = func() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		log.Fatalf("No random numbers: %v", err)
	}
	return b
}()

func signChallenge(body string) string {
	m := hmac.New(sha256.New, powKey)
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

func generatePowChallenge() string {
	b := make([]byte, 16)
	rand.Read(b)
	body := hex.EncodeToString(b) + "." + strconv.FormatInt(time.Now().Unix(), 10)
	return body + "." + signChallenge(body)
}

// sha256hex returns the hex-encoded SHA-256 of input
func sha256hex(input string) string {
	h := sha256.Sum256([]byte(input))
	return hex.EncodeToString(h[:])
}

const powLife = 5 * time.Minute

// verifyPoW: our signature, young, solved, and not spent before
func verifyPoW(challenge, nonce, hash string) bool {
	i := strings.LastIndexByte(challenge, '.')
	if i < 0 || len(challenge) > 120 || len(nonce) > 40 || !hmac.Equal([]byte(signChallenge(challenge[:i])), []byte(challenge[i+1:])) {
		return false
	}
	_, at, _ := strings.Cut(challenge[:i], ".")
	sec, err := strconv.ParseInt(at, 10, 64)
	if err != nil || time.Since(time.Unix(sec, 0)) > powLife || time.Until(time.Unix(sec, 0)) > time.Minute {
		return false
	}
	if sha256hex(challenge+":"+nonce) != hash || !strings.HasPrefix(hash, strings.Repeat("0", powDifficulty)) {
		return false
	}
	return spend(challenge)
}

// cleanupChallenges removes expired challenges periodically
func cleanupChallenges() {
	ticker := time.NewTicker(1 * time.Minute)
	for range ticker.C {
		challengesMu.Lock()
		for k, v := range challenges {
			if time.Since(v) > powLife+time.Minute {
				delete(challenges, k)
			}
		}
		challengesMu.Unlock()
		window := time.Duration(config.Security.RateLimit.WindowMs) * time.Millisecond
		clientMu.Lock()
		for k, v := range clientLimits {
			if time.Since(v.seen) > window {
				delete(clientLimits, k)
			}
		}
		clientMu.Unlock()
	}
}

// API Handlers
func getRoutersHandler(c *gin.Context) {
	routers := make([]RouterInfo, len(config.Routers))
	for i, router := range config.Routers {
		routers[i] = RouterInfo{
			Value:       router.Name,
			Text:        router.Title,
			Location:    router.Location,
			IPv4Enabled: router.IPv4Enabled,
			IPv6Enabled: router.IPv6Enabled,
		}
	}
	c.JSON(http.StatusOK, routers)
}

// readRequest checks everything a client sends; on false the answer is already written
func readRequest(c *gin.Context) (router RouterConfig, query, command string, ok bool) {
	bad := func(code int, msg string) (RouterConfig, string, string, bool) {
		c.JSON(code, ErrorResponse{Error: msg})
		return RouterConfig{}, "", "", false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var req ExecuteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		return bad(http.StatusBadRequest, "Invalid request")
	}
	if err := validateQuery(req.Query); err != nil {
		log.Printf("BLOCKED invalid query from %s: query=%.60q", c.ClientIP(), req.Query)
		return bad(http.StatusBadRequest, "Invalid query type")
	}
	if req.Protocol != "IPv4" && req.Protocol != "IPv6" {
		return bad(http.StatusBadRequest, "Invalid protocol")
	}
	if _, ok := queriesLeft(c, false); !ok {
		c.JSON(http.StatusForbidden, gin.H{"error": "Please pass the human check first.", "code": "human"})
		return RouterConfig{}, "", "", false
	}
	// the proof of work comes before anything that costs us work
	if !verifyPoW(req.Challenge, req.Nonce, req.Hash) {
		log.Printf("BLOCKED invalid PoW from %s", c.ClientIP())
		return bad(http.StatusForbidden, "Invalid proof of work. Please reload and try again.")
	}
	i := slices.IndexFunc(config.Routers, func(r RouterConfig) bool { return r.Name == req.Router })
	if i < 0 {
		return bad(http.StatusBadRequest, "Invalid router selection")
	}
	addr, err := safeAddr(c.Request.Context(), req.Query, req.Protocol, req.Addr)
	if err != nil {
		log.Printf("BLOCKED address from %s: addr=%.120q", c.ClientIP(), req.Addr)
		return bad(http.StatusBadRequest, err.Error())
	}
	if req.Query == "advertised-routes" && isHidden(addr) {
		return bad(http.StatusBadRequest, "this address is not one of our BGP neighbors")
	}
	command, err = generateCommand(req.Query, req.Protocol, addr, config.Routers[i])
	if err != nil {
		return bad(http.StatusBadRequest, err.Error())
	}
	if _, ok := queriesLeft(c, true); !ok { // several queries at once may have used the last one
		c.JSON(http.StatusForbidden, gin.H{"error": "Please pass the human check first.", "code": "human"})
		return RouterConfig{}, "", "", false
	}
	return config.Routers[i], req.Query, command, true
}

func executeStreamingHandler(c *gin.Context) {
	router, query, command, ok := readRequest(c)
	if !ok {
		return
	}
	c.Header("Content-Type", "application/json")
	c.Header("Cache-Control", "no-cache")
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	rc := http.NewResponseController(c.Writer)
	var mu sync.Mutex
	write := func(data string) {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second)) // a client that does not read must not hold a slot
		if _, err := io.WriteString(c.Writer, data+"\n"); err != nil {
			cancel()
			return
		}
		if err := rc.Flush(); err != nil {
			cancel()
		}
	}
	send := func(resp StreamResponse) {
		data, _ := json.Marshal(resp)
		write(string(data))
	}
	var way tracer
	send(StreamResponse{Type: "start", Command: command})
	// an empty line now and then: only by writing does the web server in front learn that the client went away, and the session ends with it
	beat := time.NewTicker(2 * time.Second)
	done := make(chan struct{})
	var beating sync.WaitGroup
	beating.Go(func() {
		for {
			select {
			case <-beat.C:
				write("")
			case <-done:
				return
			}
		}
	})
	p, lines, cover := &answer{parser: newParser(query, "")}, 0, hider{on: query == "summary" || query == "bgp"}
	err := runCommand(ctx, c.ClientIP(), router, command, func(line string) bool {
		if item := p.line(line); item != nil {
			if h, ok := item.(Hop); ok {
				item = way.locate(ctx, h)
			}
			send(StreamResponse{Type: "item", Item: item})
		}
		if lines++; lines <= maxTextLines && textIsPublic(query) {
			if text, ok := cover.text(line); ok {
				send(StreamResponse{Type: "data", Data: text})
			}
		}
		return !p.full()
	})
	if errors.Is(err, errBusy) || errors.Is(err, errOneEach) {
		giveBack(c)
	}
	beat.Stop()
	close(done)
	beating.Wait() // nothing may write after the handler has returned
	if lines > 0 || err == nil {
		out := p.outcome(err != nil, router.OSType == "junos")
		if out == answerUnread {
			log.Printf("Answer of %s not understood: %.200q", router.Name, p.unknown)
		}
		res := p.result()
		send(StreamResponse{Type: "result", Result: res, Names: asNames(res), Answer: out})
	}
	if err != nil {
		send(StreamResponse{Type: "error", Error: err.Error()})
	} else {
		send(StreamResponse{Type: "complete"})
	}
	logCommand(c.ClientIP(), router.Name, command, err == nil)
}

const maxTextLines = 2000 // the text beside the picture

// textIsPublic: the detail of the sessions names our policies and says where a password is used, so only its data are shown
func textIsPublic(query string) bool { return query != "unicast neighbors" }

func executeHandler(c *gin.Context) {
	router, query, command, ok := readRequest(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var out strings.Builder
	p, lines, cover := &answer{parser: newParser(query, "")}, 0, hider{on: query == "summary" || query == "bgp"}
	err := runCommand(ctx, c.ClientIP(), router, command, func(line string) bool {
		p.line(line)
		if lines++; lines <= maxTextLines && textIsPublic(query) {
			if text, ok := cover.text(line); ok {
				out.WriteString(text + "\n")
			}
		}
		return !p.full()
	})
	if errors.Is(err, errBusy) || errors.Is(err, errOneEach) {
		giveBack(c)
	}
	logCommand(c.ClientIP(), router.Name, command, err == nil)
	if err != nil && (lines == 0 || !errors.Is(err, errTooLong)) {
		c.JSON(http.StatusBadGateway, ErrorResponse{Error: err.Error()})
		return
	}
	if err != nil {
		out.WriteString("--- " + err.Error() + " ---\n")
	}
	res := p.result()
	c.JSON(http.StatusOK, ExecuteResponse{Success: true, Router: router.Title, Command: command, Output: out.String(), Result: res, Names: asNames(res), Answer: p.outcome(err != nil, router.OSType == "junos"), Timestamp: time.Now().Format(time.RFC3339)})
}

func challengeHandler(c *gin.Context) {
	challenge := generatePowChallenge()
	c.JSON(http.StatusOK, gin.H{
		"challenge":  challenge,
		"difficulty": powDifficulty,
	})
}

func healthHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":     "ok",
		"timestamp":  time.Now().Format(time.RFC3339),
		"version":    version,
		"routers":    len(config.Routers),
		"protocol":   "SSH",
		"algorithms": "Modern",
		"features":   "Simple JSON Streaming, Real-time output",
		"geoip":      geo.Load() != nil && geo.Load().city != nil,
	})
}

var assets = map[string]string{
	"poppins-500.woff2": "font/woff2", "poppins-700.woff2": "font/woff2", "open-sans-400.woff2": "font/woff2", "open-sans-600.woff2": "font/woff2",
	"jetbrains-mono.woff2": "font/woff2", "space.webp": "image/webp", "world.json": "application/json",
}

const version = "3.3.1"

func main() {
	if err := loadConfig("config.json"); err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	page, err := loadPage("index.html")
	if err != nil {
		log.Fatalf("Failed to load the page: %v", err)
	}
	started := time.Now()
	if hostKeyCheck, err = knownhosts.New(envOr("LG_KNOWN_HOSTS", cmp.Or(config.KnownHosts, "known_hosts"))); err != nil {
		log.Fatalf("Failed to load the router keys: %v", err)
	}

	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.Default()
	// only a web server on this host is believed when it says who the client is, not the client itself
	if err := r.SetTrustedProxies([]string{"127.0.0.1", "::1"}); err != nil {
		log.Fatalf("Trusted proxies: %v", err)
	}

	if len(config.Security.AllowedOrigins) > 0 { // none: only our own page may ask
		corsConfig := cors.DefaultConfig()
		corsConfig.AllowOrigins = config.Security.AllowedOrigins
		corsConfig.AllowCredentials = true
		r.Use(cors.New(corsConfig))
	}

	r.GET("/", func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache") // asked again each time, so a new version is seen at once
		c.Header("Content-Security-Policy", pagePolicy)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		http.ServeContent(c.Writer, c.Request, "index.html", started, bytes.NewReader(page))
	})
	r.Static("/images", "./public/images")
	r.GET("/assets/:name", func(c *gin.Context) {
		name := c.Param("name")
		kind := assets[name]
		if kind == "" {
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		c.Header("Content-Type", kind)
		c.File("./public/assets/" + name)
	})

	api := r.Group("/api")
	api.Use(rateLimitMiddleware())
	{
		api.GET("/routers", getRoutersHandler)
		api.GET("/challenge", challengeHandler)
		api.POST("/execute", executeHandler)
		api.POST("/execute-stream", executeStreamingHandler)
		api.GET("/health", healthHandler)
		api.GET("/human", humanHandler)
		api.POST("/human", humanAnswerHandler)
		api.GET("/pass", passHandler)
	}

	srv := &http.Server{
		Addr:         envOr("LG_LISTEN", cmp.Or(config.Listen, "127.0.0.1:3002")),
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 5 * time.Minute, // longer than commandTimeout
		IdleTimeout:  2 * time.Minute,
	}

	// Start PoW challenge cleanup goroutine
	go cleanupChallenges()
	go cleanupHuman()
	loadGeo()
	go watchGeo()

	go func() {
		log.Printf("GOLINE Looking Glass %s for AS%s", version, ourAS)
		log.Printf("Server running on %s", srv.Addr)
		log.Printf("Configured routers: %d", len(config.Routers))
		log.Printf("Protocol: SSH, router keys verified")

		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server failed to start: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("Queries still running were cut: %v", err)
	}

	log.Println("Server exited cleanly")
}
