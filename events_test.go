package main

import (
	"strings"
	"testing"
)

func TestEventHubTracksConnectedClients(t *testing.T) {
	hub := newEventHub()
	if got := hub.clientCount(); got != 0 {
		t.Fatalf("empty hub clientCount = %d, want 0", got)
	}
	a := hub.subscribe()
	b := hub.subscribe()
	if got := hub.clientCount(); got != 2 {
		t.Fatalf("clientCount after two subscribes = %d, want 2", got)
	}
	hub.unsubscribe(a)
	if got := hub.clientCount(); got != 1 {
		t.Fatalf("clientCount after unsubscribe = %d, want 1", got)
	}
	hub.unsubscribe(b)
	if got := hub.clientCount(); got != 0 {
		t.Fatalf("clientCount after all unsubscribed = %d, want 0", got)
	}
}

// A single page opens one long-lived SSE stream. Chrome allows only six
// HTTP/1.1 connections per host; if old page streams are left open across
// navigations, the pool fills up and the next main-panel navigation stalls for
// tens of seconds. The shim must close its stream on pagehide and reconnect
// when the page is restored from bfcache.
func TestSocketShimReleasesStreamOnPageHide(t *testing.T) {
	for _, needle := range []string{
		"addEventListener('pagehide'",
		"addEventListener('pageshow'",
		"singleton.close()",
		"evt.persisted",
		"singleton._reconnect()",
		"this._source.close()",
	} {
		if !strings.Contains(socketShimJS, needle) {
			t.Fatalf("socket shim missing navigation lifecycle guard %q", needle)
		}
	}
}
