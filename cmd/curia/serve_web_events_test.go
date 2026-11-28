package main

import (
	"bufio"
	"net/http"
	"testing"
	"time"
)

// stream opens /events and returns its status and a reader of its lines.
func (f *servewebFix) stream(cookie string) (int, *bufio.Reader) {
	f.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, f.srv.URL+"/events", nil)
	req.Header.Set("Cookie", cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp.StatusCode, bufio.NewReader(resp.Body)
}

func TestServewebEventsPublishAndLimit(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	cookie := f.login(f.device("phone"))
	if r := f.do(http.MethodGet, "/events", "", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/events with no session = %d, want 401", r.StatusCode)
	}
	var readers []*bufio.Reader
	for i := range servewebMaxStreams {
		code, rd := f.stream(cookie)
		if code != http.StatusOK {
			t.Fatalf("stream %d = %d", i, code)
		}
		if l, _ := rd.ReadString('\n'); l != ": ok\n" {
			t.Fatalf("first line = %q", l)
		}
		readers = append(readers, rd)
	}
	if code, _ := f.stream(cookie); code != http.StatusTooManyRequests {
		t.Errorf("stream %d = %d, want 429", servewebMaxStreams+1, code)
	}
	other := f.login(f.device("tablet"))
	if code, _ := f.stream(other); code != http.StatusOK {
		t.Errorf("another session's stream = %d, want 200 (the limit is per session)", code)
	}
	f.srvWeb().changed("board/main")
	rd := readers[0]
	var got string
	for range 3 {
		l, err := rd.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		got += l
	}
	if got != "\nevent: panel\ndata: board/main\n" {
		t.Errorf("event = %q", got)
	}
}

func TestServewebEventsEndWithTheSession(t *testing.T) {
	f := servewebNewFix(t, true, "http")
	f.srvWeb().beat = 20 * time.Millisecond
	cookie := f.login(f.device("phone"))
	_, rd := f.stream(cookie)
	if _, err := rd.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	f.now.Store(f.clock().Add(2 * time.Hour).UnixNano()) // the session expires
	done := make(chan struct{})
	go func() {
		for {
			if _, err := rd.ReadString('\n'); err != nil {
				close(done)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived its session")
	}
}
