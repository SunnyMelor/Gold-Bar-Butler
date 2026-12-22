package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func portFromURL(t *testing.T, raw string) int {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestProbeServerNeedsPointerHeader(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_initialized":true}`))
	}))
	defer foreign.Close()
	ours := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(serverHeaderName, serverHeaderValue)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_initialized":true}`))
	}))
	defer ours.Close()

	l := &Launcher{ctx: context.Background(), healthClient: &http.Client{Timeout: time.Second}}
	l.port = portFromURL(t, foreign.URL)
	if l.probeServer() {
		t.Fatal("probeServer accepted a foreign server without the GoldBar marker header")
	}
	l.port = portFromURL(t, ours.URL)
	if !l.probeServer() {
		t.Fatal("probeServer rejected the GoldBar backend")
	}
}

func TestEnsureServerRejectsPortConflict(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	l, _ := newUploadTestLauncher(t, port)
	l.ctx = context.Background()
	l.healthClient = &http.Client{Timeout: 500 * time.Millisecond}
	l.exePath = `Z:\definitely-does-not-exist\goldbar.exe`
	if l.ensureServerRunning() {
		t.Fatal("ensureServerRunning accepted a port occupied by a foreign listener")
	}
	l.stateMu.Lock()
	cmd := l.serverCmd
	l.stateMu.Unlock()
	if cmd != nil {
		t.Fatal("ensureServerRunning spawned a server despite the port conflict")
	}
}

func TestPostRecordRejectsForeignServer(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer foreign.Close()
	l := &Launcher{
		port:       portFromURL(t, foreign.URL),
		httpClient: &http.Client{Timeout: 2 * time.Second},
	}
	ok, err := l.postRecord(context.Background(), "角色", 1, "")
	if ok {
		t.Fatal("postRecord accepted a 200 response from a foreign service without marker header")
	}
	if err == nil {
		t.Fatal("expected a descriptive error for a foreign service on the backend port")
	}
}
