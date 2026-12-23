package main

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"net/http"
	"os"
	"strings"
	"testing"
)

// The taskbar/window icon, favicon, launcher header logo and web sidebar logo
// must all come from the same simplified brand mark. These checks lock in the
// v1.5 single-ingot artwork and the multi-size ICO/resource pipeline.
func TestBrandAssetsUnifiedAndSimplified(t *testing.T) {
	svg, err := os.ReadFile("assets/logo.svg")
	if err != nil {
		t.Fatalf("read logo.svg: %v", err)
	}
	logoSVG := string(svg)
	for _, needle := range []string{
		`viewBox="0 0 64 64"`,
		`rx="15"`,
		`#1f6352`, `#0b2c24`,
		`#fff7cf`, `#ffd86f`, `#ffe28a`, `#f7bf45`, `#d79420`, `#ffe9a3`,
		`M20 23H44L50 32H14Z`,     // single ingot top plane
		`M14 32H50L56 49.5`,       // single ingot front face
		`M48 7.5L49.9 12.9L55 15`, // one sparkle
	} {
		if !strings.Contains(logoSVG, needle) {
			t.Fatalf("assets/logo.svg missing simplified mark element %q", needle)
		}
	}
	for _, forbidden := range []string{
		"Au 999", "gb-bow", "gb-rim", "gb-glow", "<text", "<filter",
	} {
		if strings.Contains(logoSVG, forbidden) {
			t.Fatalf("assets/logo.svg still contains old detailed element %q", forbidden)
		}
	}

	logoPNG, err := os.ReadFile("assets/logo-256.png")
	if err != nil {
		t.Fatalf("read logo-256.png: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(logoPNG))
	if err != nil {
		t.Fatalf("decode logo-256.png: %v", err)
	}
	if cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("logo-256.png = %dx%d, want 256x256", cfg.Width, cfg.Height)
	}

	ico, err := os.ReadFile("assets/app.ico")
	if err != nil {
		t.Fatalf("read app.ico: %v", err)
	}
	if len(ico) < 6 || binary.LittleEndian.Uint16(ico[0:2]) != 0 || binary.LittleEndian.Uint16(ico[2:4]) != 1 {
		t.Fatalf("app.ico has an invalid ICONDIR header")
	}
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	wantSizes := []int{16, 24, 32, 48, 64, 128, 256}
	if count != len(wantSizes) {
		t.Fatalf("app.ico frame count = %d, want %d", count, len(wantSizes))
	}
	for i, want := range wantSizes {
		entry := ico[6+i*16 : 6+(i+1)*16]
		size := int(entry[0])
		if size == 0 {
			size = 256
		}
		if size != want {
			t.Fatalf("app.ico frame %d size = %d, want %d", i, size, want)
		}
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		length := int(binary.LittleEndian.Uint32(entry[8:12]))
		if offset <= 0 || length <= 0 || offset+length > len(ico) {
			t.Fatalf("app.ico frame %d out of bounds: offset=%d len=%d file=%d", i, offset, length, len(ico))
		}
	}

	// The resource object linked into the exe must be regenerated from the same
	// ICO (it should not remain the old small blue two-ingot resource). Its
	// embedded 256px frame matches the installed ICO data.
	rsrc, err := os.ReadFile("rsrc.syso")
	if err != nil {
		t.Fatalf("read rsrc.syso: %v", err)
	}
	if len(rsrc) < 100_000 {
		t.Fatalf("rsrc.syso is only %d bytes; it looks like the old icon resource", len(rsrc))
	}
	frame256Offset := int(binary.LittleEndian.Uint32(ico[6+6*16+12 : 6+6*16+16]))
	frame256Len := int(binary.LittleEndian.Uint32(ico[6+6*16+8 : 6+6*16+12]))
	if !bytes.Contains(rsrc, ico[frame256Offset:frame256Offset+frame256Len]) {
		t.Fatalf("rsrc.syso does not embed the 256px frame from the current app.ico")
	}

	manifest, err := os.ReadFile("assets/app.manifest")
	if err != nil {
		t.Fatalf("read app.manifest: %v", err)
	}
	if !strings.Contains(string(manifest), `version="1.5.0.0"`) || !strings.Contains(string(manifest), "金条管家 v1.5") {
		t.Fatalf("app.manifest version is not aligned with v1.5")
	}

	// The favicon and the logo are served through the real router from the
	// freshly embedded assets, so the browser/taskbar side uses the same files.
	app, _ := newTestApp(t)
	h := app.routes()
	rec := doJSON(t, h, "GET", "/favicon.ico", "")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), ico) {
		t.Fatalf("GET /favicon.ico = %d, %d bytes; want embedded app.ico (%d bytes)", rec.Code, rec.Body.Len(), len(ico))
	}
	rec = doJSON(t, h, "GET", "/assets/logo.svg", "")
	if rec.Code != http.StatusOK || rec.Body.String() != logoSVG {
		t.Fatalf("GET /assets/logo.svg does not serve the simplified sidebar logo")
	}
	rec = doJSON(t, h, "GET", "/assets/logo-256.png", "")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), logoPNG) {
		t.Fatalf("GET /assets/logo-256.png does not serve the launcher header logo")
	}
}
