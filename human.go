package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

// The human check (3.1). Everything is made here: no third party sees who uses the looking glass.
//
//	GET  /api/human   a picture of the sky with two gaps of different shape, and the piece that fits one of them
//	POST /api/human   where the piece was put, or, for who cannot see the picture, a heavy proof of work
//	GET  /api/pass    how many queries are left
//
// A solved check gives a pass (cookie): passQueries queries within passLife. The place of the gap travels only sealed
// (AES-GCM) in the token, each token is good for one try, and a client has few wrong tries.
const (
	skyW, skyH    = 640, 320
	pieceSize     = 96 // the box of the piece
	pieceNear     = 10 // pixels of the picture, on each side
	puzzleLife    = 2 * time.Minute
	passLife      = 30 * time.Minute
	passQueries   = 25
	hardPoW       = 5 // leading hex zeros: about a million hashes
	passCookie    = "lg_pass"
	maxPasses     = 50000
	wrongsAtOnce  = 8
	wrongsRefill  = time.Minute
	maxWrongsKept = 20000
)

var (
	puzzleBox = func() cipher.AEAD {
		k := make([]byte, 32)
		if _, err := crand.Read(k); err != nil {
			log.Fatalf("No random numbers: %v", err)
		}
		b, _ := aes.NewCipher(k)
		a, _ := cipher.NewGCM(b)
		return a
	}()

	humanMu sync.Mutex
	passes  = make(map[string]*pass)
	wrongs  = make(map[netip.Prefix]*clientLimit)
	drawing = make(chan struct{}, 2) // pictures made at the same time
)

type pass struct {
	left  int
	until time.Time
}

type puzzle struct {
	X  int    `json:"x"`
	At int64  `json:"t"`
	ID string `json:"i"`
}

func randomHex(n int) string {
	b := make([]byte, n)
	crand.Read(b)
	return hex.EncodeToString(b)
}

func sealPuzzle(p puzzle) string {
	plain, _ := json.Marshal(p)
	for len(plain) < 80 { // the length of the token must not tell the size of the numbers
		plain = append(plain, ' ')
	}
	nonce := make([]byte, puzzleBox.NonceSize())
	crand.Read(nonce)
	return base64.RawURLEncoding.EncodeToString(puzzleBox.Seal(nonce, nonce, plain, nil))
}

func openPuzzle(token string) (p puzzle, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < puzzleBox.NonceSize() {
		return p, false
	}
	n := puzzleBox.NonceSize()
	plain, err := puzzleBox.Open(nil, raw[:n], raw[n:], nil)
	return p, err == nil && json.Unmarshal(plain, &p) == nil
}

/* ---------- the picture ---------- */

type shape func(x, y float64) bool // the box is -1..1

func poly(n int, inner float64) shape { // a regular polygon, or a star when inner < 1
	return func(x, y float64) bool {
		a, r := math.Atan2(y, x), math.Hypot(x, y)
		step := math.Pi / float64(n)
		a = math.Mod(a+4*math.Pi, 2*step)
		if a > step {
			a = 2*step - a
		}
		// the edge goes from the point (1,0) to the inner corner at angle step
		cx, cy := inner*math.Cos(step), inner*math.Sin(step)
		px, py := r*math.Cos(a), r*math.Sin(a)
		return (cx-1)*py-cy*(px-1) >= 0
	}
}

var shapes = []shape{
	poly(5, .5), poly(4, .42), poly(8, .62),
	poly(3, .5), poly(6, math.Cos(math.Pi/6)),
	func(x, y float64) bool { return math.Hypot(x, y) < .9 && math.Hypot(x-.5, y+.2) > .62 }, // a moon
	func(x, y float64) bool { return math.Hypot(x, y) < .55 || x*x+y*y*14 < 1 },              // a planet with its ring
	func(x, y float64) bool {
		return math.Abs(x) < .34 && math.Abs(y) < .92 || math.Abs(y) < .34 && math.Abs(x) < .92
	}, // a cross
}

// cover says how much of a pixel the turned shape takes, 0..1
func cover(s shape, dx, dy, size, sin, cos float64) float64 {
	n := 0
	for i := 0; i < 9; i++ {
		x, y := (dx+float64(i%3)/3-.33)/size, (dy+float64(i/3)/3-.33)/size
		if s(x*cos+y*sin, y*cos-x*sin) {
			n++
		}
	}
	return float64(n) / 9
}

func drawPuzzle() (sky, piece []byte, x, y int) {
	img := image.NewRGBA(image.Rect(0, 0, skyW, skyH))
	type blob struct{ x, y, r, cr, cg, cb float64 }
	colours := [][3]float64{{43, 196, 230}, {143, 107, 255}, {214, 79, 196}, {40, 90, 190}, {255, 170, 80}}
	blobs := make([]blob, 9)
	for i := range blobs {
		c, k := colours[rand.IntN(len(colours))], .2+rand.Float64()*.3
		blobs[i] = blob{rand.Float64() * skyW, rand.Float64() * skyH, 50 + rand.Float64()*130, c[0] * k, c[1] * k, c[2] * k}
	}
	clamp := func(v float64) uint8 { return uint8(math.Max(0, math.Min(255, v))) }
	for py := 0; py < skyH; py++ {
		for px := 0; px < skyW; px++ {
			r, g, b := 12.0, 22.0, 52.0
			for _, o := range blobs {
				d := ((float64(px)-o.x)*(float64(px)-o.x) + (float64(py)-o.y)*(float64(py)-o.y)) / (o.r * o.r)
				if d < 6 {
					f := math.Exp(-d)
					r, g, b = r+o.cr*f, g+o.cg*f, b+o.cb*f
				}
			}
			n := rand.Float64()*18 - 9
			img.SetRGBA(px, py, color.RGBA{clamp(r + n), clamp(g + n), clamp(b + n), 255})
		}
	}
	mix := func(px, py int, r, g, b, f float64) {
		if px < 0 || py < 0 || px >= skyW || py >= skyH {
			return
		}
		c := img.RGBAAt(px, py)
		img.SetRGBA(px, py, color.RGBA{clamp(float64(c.R)*(1-f) + r*f), clamp(float64(c.G)*(1-f) + g*f), clamp(float64(c.B)*(1-f) + b*f), 255})
	}
	for i := 0; i < 170; i++ {
		sx, sy, s := rand.IntN(skyW), rand.IntN(skyH), .6+rand.Float64()*2
		for dy := -3; dy <= 3; dy++ {
			for dx := -3; dx <= 3; dx++ {
				if d := math.Hypot(float64(dx), float64(dy)); d <= s+.5 {
					mix(sx+dx, sy+dy, 240, 248, 255, math.Min(1, s+.5-d)*.9)
				}
			}
		}
	}

	// two gaps on the same line, of different shape: only one is right
	half := pieceSize / 2
	room := skyW - pieceSize - 110
	x = 110 + rand.IntN(room)
	other := x
	for other-x < pieceSize+14 && x-other < pieceSize+14 {
		other = 110 + rand.IntN(room)
	}
	y = 8 + rand.IntN(skyH-pieceSize-16)
	a := rand.IntN(len(shapes))
	b := (a + 1 + rand.IntN(len(shapes)-1)) % len(shapes)
	size := float64(half) - 5 - rand.Float64()*4
	turn := func() (float64, float64) { return math.Sincos(rand.Float64() * 2 * math.Pi) }
	sin, cos := turn()
	sin2, cos2 := turn()

	pc := image.NewNRGBA(image.Rect(0, 0, pieceSize, pieceSize))
	for py := 0; py < pieceSize; py++ {
		for px := 0; px < pieceSize; px++ {
			dx, dy := float64(px-half), float64(py-half)
			in, out := cover(shapes[a], dx, dy, size-3, sin, cos), cover(shapes[a], dx, dy, size, sin, cos)
			if out > 0 {
				c := img.RGBAAt(x+px, y+py)
				e := 1 - in // the golden edge
				pc.SetNRGBA(px, py, color.NRGBA{clamp(float64(c.R)*1.15*(1-e) + 255*e), clamp(float64(c.G)*1.15*(1-e) + 196*e), clamp(float64(c.B)*1.15*(1-e) + 81*e), clamp(out * 255)})
			}
		}
	}
	gap := func(gx int, s shape, sin, cos float64) {
		for py := 0; py < pieceSize; py++ {
			for px := 0; px < pieceSize; px++ {
				dx, dy := float64(px-half), float64(py-half)
				in, out := cover(s, dx, dy, size-2, sin, cos), cover(s, dx, dy, size, sin, cos)
				mix(gx+px, y+py, 200, 240, 255, (out-in*out)*.75)
				mix(gx+px, y+py, 3, 7, 20, in*.72)
			}
		}
	}
	gap(x, shapes[a], sin, cos)
	gap(other, shapes[b], sin2, cos2)

	var j, p bytes.Buffer
	jpeg.Encode(&j, img, &jpeg.Options{Quality: 80})
	png.Encode(&p, pc)
	return j.Bytes(), p.Bytes(), x, y
}

/* ---------- passes ---------- */

func newPass() string {
	id := randomHex(16)
	humanMu.Lock()
	defer humanMu.Unlock()
	if len(passes) >= maxPasses {
		for k := range passes { // any one: never refuse a new visitor for lack of room
			delete(passes, k)
			break
		}
	}
	passes[id] = &pass{left: passQueries, until: time.Now().Add(passLife)}
	return id
}

// queriesLeft of the pass of this client; take uses one
func queriesLeft(c *gin.Context, take bool) (left int, ok bool) {
	id, err := c.Cookie(passCookie)
	if err != nil {
		return 0, false
	}
	humanMu.Lock()
	defer humanMu.Unlock()
	p := passes[id]
	if p == nil || p.left <= 0 || time.Now().After(p.until) {
		return 0, false
	}
	if take {
		p.left--
	}
	return p.left, true
}

// giveBack returns a query that never reached a router
func giveBack(c *gin.Context) {
	id, err := c.Cookie(passCookie)
	if err != nil {
		return
	}
	humanMu.Lock()
	defer humanMu.Unlock()
	if p := passes[id]; p != nil && p.left < passQueries {
		p.left++
	}
}

// mayTry: a client has few wrong answers; wrong takes one
func mayTry(ip string, wrong bool) bool {
	key, ok := clientKey(ip)
	if !ok {
		return false
	}
	humanMu.Lock()
	defer humanMu.Unlock()
	w := wrongs[key]
	if w == nil {
		if !wrong {
			return true
		}
		if len(wrongs) >= maxWrongsKept {
			for k := range wrongs {
				delete(wrongs, k)
				break
			}
		}
		w = &clientLimit{l: rate.NewLimiter(rate.Every(wrongsRefill), wrongsAtOnce)}
		wrongs[key] = w
	}
	w.seen = time.Now()
	if wrong {
		w.l.Allow()
	}
	return w.l.Tokens() >= 1
}

// spend marks a token or a challenge as used; false when it was already
func spend(id string) bool {
	challengesMu.Lock()
	defer challengesMu.Unlock()
	if _, spent := challenges[id]; spent {
		return false
	}
	challenges[id] = time.Now()
	return true
}

func cleanupHuman() {
	for range time.Tick(time.Minute) {
		humanMu.Lock()
		for k, p := range passes {
			if p.left <= 0 || time.Now().After(p.until) {
				delete(passes, k)
			}
		}
		for k, w := range wrongs {
			if time.Since(w.seen) > (wrongsAtOnce+1)*wrongsRefill {
				delete(wrongs, k)
			}
		}
		humanMu.Unlock()
	}
}

/* ---------- handlers ---------- */

const tooManyWrongs = "Too many wrong answers. Please wait a minute and try again."

func humanHandler(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !mayTry(c.ClientIP(), false) {
		c.JSON(http.StatusTooManyRequests, ErrorResponse{Error: tooManyWrongs})
		return
	}
	select {
	case drawing <- struct{}{}:
	case <-c.Request.Context().Done():
		return
	case <-time.After(5 * time.Second):
		c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: errBusy.Error()})
		return
	}
	sky, piece, x, y := drawPuzzle()
	<-drawing
	c.JSON(http.StatusOK, gin.H{
		"token": sealPuzzle(puzzle{X: x, At: time.Now().UnixMilli(), ID: randomHex(12)}),
		"sky":   "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(sky),
		"piece": "data:image/png;base64," + base64.StdEncoding.EncodeToString(piece),
		"y":     y, "width": skyW, "height": skyH, "size": pieceSize, "hard": hardPoW,
	})
}

func humanAnswerHandler(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
	var a struct {
		Token     string `json:"token"`
		X         int    `json:"x"`
		Challenge string `json:"challenge"`
		Nonce     string `json:"nonce"`
		Hash      string `json:"hash"`
	}
	if err := c.ShouldBindJSON(&a); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Error: "Invalid request"})
		return
	}
	if a.Token != "" && !mayTry(c.ClientIP(), false) {
		c.JSON(http.StatusTooManyRequests, ErrorResponse{Error: tooManyWrongs})
		return
	}
	good, late := false, false
	if a.Token == "" {
		good = strings.HasPrefix(a.Hash, strings.Repeat("0", hardPoW)) && verifyPoW(a.Challenge, a.Nonce, a.Hash)
	} else if p, ok := openPuzzle(a.Token); ok && spend("p"+p.ID) {
		age := time.Since(time.UnixMilli(p.At))
		late = age > puzzleLife
		good = !late && age > 500*time.Millisecond && a.X >= p.X-pieceNear && a.X <= p.X+pieceNear
	}
	if late {
		c.JSON(http.StatusForbidden, ErrorResponse{Error: "That picture was too old. Here is a new one."})
		return
	}
	if !good {
		if a.Token != "" { // the heavy proof of work has its own price
			mayTry(c.ClientIP(), true)
		}
		log.Printf("Human check failed from %s", c.ClientIP())
		c.JSON(http.StatusForbidden, ErrorResponse{Error: "Not quite. Try with a new picture."})
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: passCookie, Value: newPass(), Path: "/api", MaxAge: int(passLife.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	c.JSON(http.StatusOK, gin.H{"left": passQueries})
}

func passHandler(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	left, _ := queriesLeft(c, false)
	out := gin.H{"left": left}
	if ip, err := netip.ParseAddr(c.ClientIP()); err == nil && isPublic(ip.Unmap()) { // only to its owner: "trace the way to me"
		out["ip"] = ip.Unmap().String()
	}
	c.JSON(http.StatusOK, out)
}
