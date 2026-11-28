package main

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// The event stream (decision 0045): GET /events sends only "panel <screen>/<name>
// changed"; the page refetches that fragment from /p/. Without script, or when
// the stream drops, app.js polls every 10 s.

const servewebMaxStreams = 4 // per session

// webHub fans a panel name out to the open streams; a slow stream drops
// events (the next beat refetches everything anyway).
type webHub struct {
	mu   sync.Mutex
	subs map[chan string][32]byte
}

func (h *webHub) open(key [32]byte) (chan string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, k := range h.subs {
		if k == key {
			n++
		}
	}
	if n >= servewebMaxStreams {
		return nil, false
	}
	if h.subs == nil {
		h.subs = map[chan string][32]byte{}
	}
	ch := make(chan string, 16)
	h.subs[ch] = key
	return ch, true
}

func (h *webHub) close(ch chan string) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// changed tells every open stream that panel ("<screen>/<name>") has new data.
func (w *serveWeb) changed(panel string) {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	for ch := range w.hub.subs {
		select {
		case ch <- panel:
		default:
		}
	}
}

func (w *serveWeb) events(rw http.ResponseWriter, r *http.Request, key [32]byte) {
	ch, ok := w.hub.open(key)
	if !ok {
		w.text(rw, r, "/events", http.StatusTooManyRequests, "too many streams")
		return
	}
	defer w.hub.close(ch)
	rc := http.NewResponseController(rw)
	send := func(s string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second)) // the server's own deadline would end a long stream
		if _, err := fmt.Fprint(rw, s); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	h := rw.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	rw.WriteHeader(http.StatusOK)
	w.Log.Info("serve: web", "method", "GET", "path", "/events", "status", http.StatusOK)
	if !send(": ok\n\n") {
		return
	}
	tick := time.NewTicker(w.beat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case p := <-ch:
			if !send("event: panel\ndata: " + p + "\n\n") {
				return
			}
		case <-tick.C:
			// shortcut: no screen publishes changes yet, so each beat asks the page to refetch all panels; replace by w.changed calls.
			if _, _, live := w.authed(r); !live || !send("event: panel\ndata: *\n\n") {
				return
			}
		}
	}
}
