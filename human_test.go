package main

import (
	"os"
	"testing"
	"time"
)

func TestPuzzle(t *testing.T) {
	for i := 0; i < 60; i++ {
		sky, piece, x, y := drawPuzzle()
		if x < 110 || x > skyW-pieceSize || y < 0 || y+pieceSize > skyH || len(sky) < 5000 || len(piece) < 500 {
			t.Fatalf("x %d y %d sky %d piece %d", x, y, len(sky), len(piece))
		}
		if d := os.Getenv("LG_PICTURES"); d != "" && i < 8 {
			os.WriteFile(d+"/sky"+string(rune('0'+i))+".jpg", sky, 0o644)
			os.WriteFile(d+"/piece"+string(rune('0'+i))+".png", piece, 0o644)
		}
	}
}

func TestPuzzleToken(t *testing.T) {
	a, b := sealPuzzle(puzzle{X: 111, At: time.Now().UnixMilli(), ID: randomHex(12)}), sealPuzzle(puzzle{X: 500, At: 1, ID: randomHex(12)})
	if len(a) != len(b) {
		t.Fatal("the length tells")
	}
	if p, ok := openPuzzle(a); !ok || p.X != 111 {
		t.Fatal("not opened", p, ok)
	}
	for _, bad := range []string{"", "x", a[:len(a)-2], "A" + a[1:], b + "AA", "!!"} {
		if _, ok := openPuzzle(bad); ok && bad != a {
			t.Fatalf("opened %q", bad)
		}
	}
}

func TestWrongsAreFew(t *testing.T) {
	n := 0
	for mayTry("203.0.113.9", false) && n < 100 {
		mayTry("203.0.113.9", true)
		n++
	}
	if n < wrongsAtOnce-1 || n > wrongsAtOnce+1 {
		t.Fatal(n)
	}
	if !mayTry("203.0.113.10", false) {
		t.Fatal("another client pays")
	}
}

func BenchmarkPuzzle(b *testing.B) {
	for b.Loop() {
		drawPuzzle()
	}
}
