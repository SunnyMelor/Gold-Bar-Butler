package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// sseClient is one connected dashboard.  The old backend used Socket.IO,
// whose only job here was server-to-browser events.  Server-Sent Events cover
// that with far less machinery; a tiny local compatibility shim exposes the
// same io()/on()/emit() calls to the existing dashboard JavaScript.
type sseClient struct {
	ch chan []byte
}

type EventHub struct {
	mu      sync.RWMutex
	clients map[*sseClient]struct{}
}

func newEventHub() *EventHub {
	return &EventHub{clients: make(map[*sseClient]struct{})}
}

func (h *EventHub) subscribe() *sseClient {
	c := &sseClient{ch: make(chan []byte, 64)}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	return c
}

func (h *EventHub) unsubscribe(c *sseClient) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
}

func (h *EventHub) clientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func encodeSSE(event string, payload any) []byte {
	data, err := json.Marshal(payload)
	if err != nil {
		data = []byte("null")
	}
	return []byte("event: " + event + "\ndata: " + string(data) + "\n\n")
}

// Publish broadcasts one event to every connected dashboard.  Progress events
// are best-effort; a slow browser must never stall the HTTP server.
func (h *EventHub) Publish(event string, payload any) {
	msg := encodeSSE(event, payload)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		select {
		case c.ch <- msg:
		default:
		}
	}
}

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	client := a.hub.subscribe()
	defer a.hub.unsubscribe(client)

	// The old Socket.IO connect handler immediately emitted initial_data.
	if data, err := a.initialData(r.Context()); err != nil {
		a.log.Errorf("发送初始数据时出错: %v", err)
		_, _ = w.Write(encodeSSE("initial_data", []InitialAccount{}))
	} else {
		_, _ = w.Write(encodeSSE("initial_data", data))
	}
	flusher.Flush()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-client.ch:
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (a *App) handleSocketEmit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "无效的请求数据")
		return
	}
	switch body.Event {
	case "start_export":
		go a.runExport()
	case "start_initialization":
		go a.runInitialization()
	default:
		a.log.Warnf("忽略未知的实时事件: %s", body.Event)
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *App) handleExportTrigger(w http.ResponseWriter, r *http.Request) {
	go a.runExport()
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "message": "导出已开始"})
}

func (a *App) handleInitializeTrigger(w http.ResponseWriter, r *http.Request) {
	go a.runInitialization()
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true, "message": "初始化已开始"})
}

// socketShimJS is served at the exact path the dashboard already requests
// (/socket.io/socket.io.js).  It speaks our SSE endpoints; no Socket.IO
// server or CDN is needed, and the HTML needs no changes.
const socketShimJS = `(function () {
    'use strict';

    var EVENT_NAMES = [
        'initial_data', 'data_updated', 'update_single_account',
        'export_progress', 'export_finished',
        'initialization_progress', 'initialization_finished', 'initialization_failed'
    ];

    function MiniSocket() {
        this.listeners = {};
        this.connected = false;
        this._source = null;
        this._closed = false;
        this._connect();
    }

    MiniSocket.prototype.on = function (event, handler) {
        if (!this.listeners[event]) this.listeners[event] = [];
        this.listeners[event].push(handler);
        if (event === 'connect' && this.connected) {
            var self = this;
            setTimeout(function () { handler.call(self); }, 0);
        }
        return this;
    };

    MiniSocket.prototype.off = function (event, handler) {
        if (!this.listeners[event]) return this;
        if (!handler) {
            delete this.listeners[event];
        } else {
            this.listeners[event] = this.listeners[event].filter(function (fn) {
                return fn !== handler;
            });
        }
        return this;
    };

    MiniSocket.prototype._fire = function (event, payload) {
        var list = (this.listeners[event] || []).slice();
        for (var i = 0; i < list.length; i++) {
            try {
                list[i].call(this, payload);
            } catch (err) {
                console.error('Event handler failed: ' + event, err);
            }
        }
    };

    MiniSocket.prototype._connect = function () {
        if (this._closed) return;
        if (typeof EventSource === 'undefined') {
            console.warn('This browser does not support SSE; dashboard polling remains available.');
            return;
        }
        var self = this;
        // Never keep an old stream while reconnecting (for example after a
        // page is restored from the back/forward cache).
        if (this._source) {
            try { this._source.close(); } catch (err) { /* ignore */ }
            this._source = null;
        }
        var source = new EventSource('/api/events');
        this._source = source;
        source.onopen = function () {
            self.connected = true;
            self._fire('connect');
        };
        source.onerror = function () {
            self.connected = false;
        };
        EVENT_NAMES.forEach(function (name) {
            source.addEventListener(name, function (evt) {
                var payload = null;
                if (evt.data) {
                    try { payload = JSON.parse(evt.data); } catch (err) { payload = null; }
                }
                self._fire(name, payload);
            });
        });
    };

    // Mirrors socket.emit() for the only two client -> server events the
    // dashboard uses.  The HTTP request only acknowledges the request; the
    // actual progress arrives asynchronously over the SSE stream.
    MiniSocket.prototype.emit = function (event, data) {
        return fetch('/api/socket-emit', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ event: event, data: data === undefined ? null : data })
        }).catch(function (err) {
            console.error('Realtime request failed: ' + event, err);
        });
    };

    MiniSocket.prototype.close = function () {
        this._closed = true;
        if (this._source) {
            try { this._source.close(); } catch (err) { /* ignore */ }
            this._source = null;
        }
        this.connected = false;
    };

    MiniSocket.prototype._reconnect = function () {
        this._closed = false;
        this._connect();
    };

    var singleton = null;
    window.io = function () {
        if (!singleton) singleton = new MiniSocket();
        return singleton;
    };

    // Chrome caps HTTP/1.1 connections per host (6). Leaving one SSE stream
    // behind on every navigation can exhaust that pool: the next page then
    // waits tens of seconds for an old stream to close before its HTML/assets
    // can load. Close the stream as soon as the page is left, and reconnect
    // explicitly when the page is restored from bfcache.
    if (window.addEventListener) {
        window.addEventListener('pagehide', function () {
            if (singleton) singleton.close();
        });
        window.addEventListener('pageshow', function (evt) {
            if (evt && evt.persisted && singleton) singleton._reconnect();
        });
    }
})();
`
