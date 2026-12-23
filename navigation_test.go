package main

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var navigationPageFiles = []string{
	"dashboard.html",
	"accounts.html",
	"hero-return.html",
	"history.html",
	"groups.html",
	"days_tracker.html",
}

func embeddedText(t *testing.T, name string) string {
	t.Helper()
	data, err := htmlFS.ReadFile(name)
	if err != nil {
		t.Fatalf("read embedded %s: %v", name, err)
	}
	return string(data)
}

// Every standalone page must opt in to the cross-document View Transition
// stylesheet and the prefetch/prerender helper from its <head>, exactly once.
func TestPagesOptInToNavigationTransitions(t *testing.T) {
	for _, name := range navigationPageFiles {
		body := embeddedText(t, name)
		headEnd := strings.Index(body, "</head>")
		if headEnd < 0 {
			t.Fatalf("%s: missing </head>", name)
		}
		head := body[:headEnd]
		for _, needle := range []string{
			`<link rel="stylesheet" href="/assets/transitions.css">`,
			`<script src="/assets/navigation.js"></script>`,
		} {
			if got := strings.Count(body, needle); got != 1 {
				t.Fatalf("%s: %q appears %d times in the document, want exactly 1", name, needle, got)
			}
			if !strings.Contains(head, needle) {
				t.Fatalf("%s: %q must be loaded from <head>", name, needle)
			}
		}
		// The animation stylesheet must be declared after the page styles so its
		// view-transition rules are not overridden by later stylesheets.
		if strings.Index(head, "/assets/transitions.css") < strings.Index(head, "/assets/ui-refresh.css") {
			t.Fatalf("%s: transitions.css should be loaded after ui-refresh.css", name)
		}
	}
}

// Cross-document View Transitions: opt in, keep the sidebar stable, animate only
// the main content area, and disable the motion for prefers-reduced-motion.
func TestTransitionsStylesheetContract(t *testing.T) {
	css := embeddedText(t, "assets/transitions.css")
	for _, needle := range []string{
		"@view-transition",
		"navigation: auto;",
		".sidebar { view-transition-name: app-sidebar; }",
		".app-main { view-transition-name: app-main; }",
		"::view-transition-old(app-sidebar)",
		"::view-transition-new(app-sidebar)",
		"::view-transition-old(app-main)",
		"::view-transition-new(app-main)",
		"@keyframes gb-main-out",
		"@keyframes gb-main-in",
		"translateY(10px)",
		"prefers-reduced-motion: reduce",
		"animation: none !important;",
	} {
		if !strings.Contains(css, needle) {
			t.Fatalf("transitions.css missing %q", needle)
		}
	}
	// The sidebar must not be animated: its old/new snapshots get animation:none.
	sidebarOldNew := css[strings.Index(css, "::view-transition-old(app-sidebar)"):]
	if end := strings.Index(sidebarOldNew, "}"); end >= 0 {
		block := sidebarOldNew[:end]
		if !strings.Contains(block, "animation: none;") {
			t.Fatalf("sidebar transition snapshots must stay still, got block: %s", block)
		}
	}
	// Fade-through sequencing: the old content leaves first (90ms) and the new
	// content only starts after a 60ms delay, so both are never clearly visible
	// at the same time (no double exposure); total run is 60 + 185 = 245ms.
	for _, needle := range []string{
		"gb-main-out 90ms cubic-bezier(0.3, 0.9, 0.35, 1) both",
		"gb-main-in 185ms cubic-bezier(0.22, 1, 0.36, 1) 60ms both",
		"to { opacity: 0; transform: translateY(-4px); }",
		"from { opacity: 0; transform: translateY(10px); }",
	} {
		if !strings.Contains(css, needle) {
			t.Fatalf("transitions.css missing fade-through rule %q", needle)
		}
	}
	// The UA group morph (height / scrollbar-width changes across pages) must be
	// frozen, otherwise the old/new snapshots get stretched while they animate.
	for _, needle := range []string{
		"::view-transition-group(*) {",
		"animation-duration: 0s !important;",
	} {
		if !strings.Contains(css, needle) {
			t.Fatalf("transitions.css missing group-morph guard %q", needle)
		}
	}
	// More than one page-specific size exists (e.g. 1139px dashboard, 2871px
	// hero-return): the old "160ms"/"260ms" cross-fade values must be gone.
	for _, forbidden := range []string{"160ms", "260ms", "translateY(12px)", "translateY(-6px)"} {
		if strings.Contains(css, forbidden) {
			t.Fatalf("transitions.css still contains previous cross-fade value %q", forbidden)
		}
	}
	// Pure offline stylesheet: no external imports/URLs.
	for _, forbidden := range []string{"@import", "http://", "https://"} {
		if strings.Contains(css, forbidden) {
			t.Fatalf("transitions.css must stay offline, found %q", forbidden)
		}
	}
}

// The new document's View Transition snapshot is taken at first paint. app.js
// lives at the end of <body>, so the sidebar must be painted before it runs:
// navigation.js draws the same fallback navigation as soon as #app-nav is
// parsed (MutationObserver, before first paint), and app.js skips the later
// re-render when the markup is identical.
func TestEarlySidebarNavigationBeforeFirstPaint(t *testing.T) {
	nav := embeddedText(t, "assets/navigation.js")
	app := embeddedText(t, "assets/app.js")

	for _, needle := range []string{
		"var NAV_ITEMS = [",
		"var NAV_ICONS = {",
		"function renderEarlyNav()",
		"function watchEarlyNav()",
		"MutationObserver",
		"document.getElementById('app-nav')",
		"nav.__gbHtml = html;",
		"watchEarlyNav();",
		"<div class=\"side-label\">工作台</div>",
		"data-hero-badge",
	} {
		if !strings.Contains(nav, needle) {
			t.Fatalf("navigation.js missing early-nav piece %q", needle)
		}
	}
	// watchEarlyNav() must be installed before boot() starts speculation rules.
	if wi, bi := strings.Index(nav, "watchEarlyNav();"), strings.LastIndex(nav, "boot();"); wi < 0 || bi < 0 || wi > bi {
		t.Fatalf("watchEarlyNav() must run before boot() (watch=%d boot=%d)", wi, bi)
	}
	// The six navigation icons are duplicated in navigation.js so the first
	// paint can render them before app.js loads; they must stay byte-identical
	// to the ICONS table in app.js.
	iconRe := regexp.MustCompile(`(?m)^\s+(dashboard|users|heart|history|folder|sprout): '([^']+)',?\s*$`)
	matches := iconRe.FindAllStringSubmatch(nav, -1)
	if len(matches) != 6 {
		t.Fatalf("navigation.js NAV_ICONS: found %d of 6 nav icons", len(matches))
	}
	for _, m := range matches {
		name, body := m[1], m[2]
		if !strings.Contains(app, name+": '"+body+"'") {
			t.Fatalf("navigation.js early icon %q drifted from assets/app.js ICONS", name)
		}
	}
	// The six hrefs / labels / icons must match FALLBACK_META.nav in app.js.
	for _, tc := range [][3]string{
		{"/", "主面板", "dashboard"},
		{"/accounts", "角色列表", "users"},
		{"/hero-return", "英雄回归", "heart"},
		{"/history", "历史记录", "history"},
		{"/groups", "分组管理", "folder"},
		{"/days-tracker", "萌芽计划", "sprout"},
	} {
		for _, needle := range []string{"href: '" + tc[0] + "'", "label: '" + tc[1] + "'", "icon: '" + tc[2] + "'"} {
			if !strings.Contains(nav, needle) {
				t.Fatalf("navigation.js NAV_ITEMS missing %q for %s", needle, tc[0])
			}
			if !strings.Contains(app, needle) {
				t.Fatalf("app.js FALLBACK_META nav missing %q for %s", needle, tc[0])
			}
		}
	}

	// app.js paints the fallback nav before exposing GB (so it happens on the
	// very first script run), and its renderNav reuses the early markup when
	// identical instead of replacing the DOM (which would reset :hover).
	if ri, gb := strings.Index(app, "renderNav(FALLBACK_META.nav);"), strings.Index(app, "window.GB = {"); ri < 0 || gb < 0 || ri > gb {
		t.Fatalf("app.js must call renderNav(FALLBACK_META.nav) before window.GB (render=%d gb=%d)", ri, gb)
	}
	for _, needle := range []string{"const html = '<div class=\"side-label\">工作台</div>'", "if (nav.__gbHtml === html) return;", "nav.__gbHtml = html;", "nav.innerHTML = html;"} {
		if !strings.Contains(app, needle) {
			t.Fatalf("app.js renderNav missing early-nav dedupe piece %q", needle)
		}
	}
}

// Navigation helper: immediate prefetch for all six routes, moderate prerender
// on hover/pointerdown, dedicated CSS/JS prefetching, and no extra speculation
// while a prerendered page is still hidden.
func TestNavigationHelperContract(t *testing.T) {
	js := embeddedText(t, "assets/navigation.js")
	for _, needle := range []string{
		"path: '/'",
		"path: '/accounts'",
		"path: '/hero-return'",
		"path: '/history'",
		"path: '/groups'",
		"path: '/days-tracker'",
		"eagerness: 'immediate'",
		"eagerness: 'moderate'",
		"source: 'list'",
		"type = 'speculationrules'",
		"link.rel = 'prefetch'",
		"'style' : 'script'",
		"link.as = 'document'",
		"document.prerendering",
		"prerenderingchange",
		"page.path !== here",
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("navigation.js missing %q", needle)
		}
	}
	// Page-specific CSS/JS that must be prefetched (all six pages).
	for _, asset := range []string{
		"overview.css", "overview.js",
		"accounts.css", "accounts.js",
		"hero-return.css", "hero-combo.js", "hero-return.js",
		"history.css", "history.js",
		"groups.css", "groups.js",
		"days-tracker.css", "days-tracker.js",
		"server-merges.js",
	} {
		if !strings.Contains(js, "'"+asset+"'") {
			t.Fatalf("navigation.js does not prefetch %s", asset)
		}
	}
	// Browsers without Speculation Rules still get route-level link prefetch.
	if !strings.Contains(js, "addRouteLinkPrefetchFallback") || !strings.Contains(js, "supportsSpeculationRules") {
		t.Fatalf("navigation.js missing non-Chromium prefetch fallback")
	}
	for _, forbidden := range []string{"http://", "https://"} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("navigation.js must stay offline, found %q", forbidden)
		}
	}
}

// The SSE bridge must not open /api/events while document.prerendering is true.
// Once Chrome activates the prerendered page it fires prerenderingchange and the
// single connection is opened then; connectRealtime stays idempotent.
func TestConnectRealtimeDefersSSEUntilPrerenderActivation(t *testing.T) {
	js := embeddedText(t, "assets/app.js")
	start := strings.Index(js, "function connectRealtime()")
	if start < 0 {
		t.Fatal("app.js: connectRealtime not found")
	}
	end := strings.Index(js[start:], "function realtimeConnected()")
	if end < 0 {
		t.Fatal("app.js: realtimeConnected not found after connectRealtime")
	}
	fn := js[start : start+end]
	guard := strings.Index(fn, "if (document.prerendering)")
	ioCall := strings.Index(fn, "window.io()")
	if guard < 0 {
		t.Fatal("connectRealtime must check document.prerendering before opening the socket")
	}
	if ioCall < 0 || guard > ioCall {
		t.Fatalf("document.prerendering guard must run before window.io() (guard=%d io=%d)", guard, ioCall)
	}
	if !strings.Contains(fn, "prerenderingchange") {
		t.Fatal("connectRealtime must wait for prerenderingchange before connecting")
	}
	if !strings.Contains(fn, "once: true") {
		t.Fatal("the prerenderingchange hook should be one-shot")
	}
	if got := strings.Count(fn, "window.io()"); got != 1 {
		t.Fatalf("connectRealtime calls window.io() %d times, want 1 (single socket)", got)
	}
	if !strings.Contains(fn, "realtimeSocket = window.io();") {
		t.Fatal("connectRealtime must still create the socket after activation")
	}
	// The previous round's pagehide fix must remain intact: the shim still closes
	// the SSE stream when the page is left and reconnects on bfcache restore.
	for _, needle := range []string{"addEventListener('pagehide'", "singleton.close()", "evt.persisted", "singleton._reconnect()"} {
		if !strings.Contains(socketShimJS, needle) {
			t.Fatalf("socket shim lost pagehide handling %q", needle)
		}
	}
}

// The new stylesheet/helper must be embedded and served with the right types.
func TestNavigationAssetsServed(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()
	for _, tc := range []struct {
		target   string
		wantType string
		needle   string
	}{
		{"/assets/transitions.css", "text/css", "@view-transition"},
		{"/assets/navigation.js", "javascript", "speculationrules"},
	} {
		rec := doJSON(t, h, "GET", tc.target, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", tc.target, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, tc.wantType) {
			t.Fatalf("GET %s Content-Type = %q, want %q", tc.target, ct, tc.wantType)
		}
		if !strings.Contains(rec.Body.String(), tc.needle) {
			t.Fatalf("GET %s body missing %q", tc.target, tc.needle)
		}
	}

	// All six routes must serve the transition opt-in markup.
	for _, tc := range []struct{ url, file string }{
		{"/", "dashboard.html"},
		{"/accounts", "accounts.html"},
		{"/hero-return", "hero-return.html"},
		{"/history", "history.html"},
		{"/groups", "groups.html"},
		{"/days-tracker", "days_tracker.html"},
	} {
		rec := doJSON(t, h, "GET", tc.url, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", tc.url, rec.Code)
		}
		body := rec.Body.String()
		if body != embeddedText(t, tc.file) {
			t.Fatalf("GET %s does not serve the embedded %s", tc.url, tc.file)
		}
		for _, needle := range []string{"/assets/transitions.css", "/assets/navigation.js"} {
			if !strings.Contains(body, needle) {
				t.Fatalf("GET %s body missing %q", tc.url, needle)
			}
		}
	}
}
