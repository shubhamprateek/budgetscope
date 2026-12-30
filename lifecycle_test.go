package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// gatedBody waits on an explicit release channel; the test never infers
// admission from arbitrary sleeps.
type gatedBody struct {
	started chan<- struct{}
	release <-chan struct{}
	reader  *bytes.Reader
	once    sync.Once
}

func (b *gatedBody) Read(p []byte) (int, error) {
	b.once.Do(func() { b.started <- struct{}{}; <-b.release })
	return b.reader.Read(p)
}
func (b *gatedBody) Close() error { return nil }

type observedBody struct{ read bool }

func (b *observedBody) Read([]byte) (int, error) { b.read = true; return 0, io.EOF }
func (b *observedBody) Close() error             { return nil }

func getStatus(h http.Handler, path string) int {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code
}

func TestAdmissionBoundsSlowBodiesAndRecovers(t *testing.T) {
	gate := newAnalysisAdmission(maxAnalyses)
	h := routesWithAdmission(gate)
	raw, err := json.Marshal(fixture())
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, maxAnalyses)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	results := make(chan int, maxAnalyses)
	for i := 0; i < maxAnalyses; i++ {
		go func() {
			body := &gatedBody{started: started, release: release, reader: bytes.NewReader(raw)}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/analyze", body))
			results <- w.Code
		}()
	}
	for i := 0; i < maxAnalyses; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("request did not reach body read")
		}
	}
	body := &observedBody{}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/analyze", body))
	if w.Code != 503 || w.Header().Get("Retry-After") != "1" || w.Header().Get("Connection") != "close" || body.read {
		t.Fatalf("overload did not reject before read: %d, %v, read=%v", w.Code, w.Header(), body.read)
	}
	for _, route := range []string{"/", "/app.js", "/healthz", "/readyz"} {
		if status := getStatus(h, route); status != 200 {
			t.Fatalf("%s unavailable during overload: %d", route, status)
		}
	}
	unblock()
	for i := 0; i < maxAnalyses; i++ {
		select {
		case code := <-results:
			if code != 200 {
				t.Fatalf("admitted request failed: %d", code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("admitted request stuck")
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/analyze", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal("capacity not recovered")
	}
	gate.beginDrain()
	if getStatus(h, "/readyz") != 503 || getStatus(h, "/healthz") != 200 {
		t.Fatal("readiness/liveness were conflated on drain")
	}
	body = &observedBody{}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/analyze", body))
	if w.Code != 503 || body.read {
		t.Fatal("drain admitted new work")
	}
}

func TestAdmissionReleasedOnBadInputAndCancellation(t *testing.T) {
	gate := newAnalysisAdmission(1)
	h := routesWithAdmission(gate)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	body := &observedBody{}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/analyze", body).WithContext(ctx))
	if body.read {
		t.Fatal("read canceled upload")
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{"{", 400}, {strings.Repeat(" ", maxBody+1), 413},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/analyze", strings.NewReader(tc.body)))
		if w.Code != tc.status || w.Header().Get("Connection") != "close" {
			t.Fatalf("got %d want %d with connection close", w.Code, tc.status)
		}
	}
	raw, _ := json.Marshal(fixture())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/analyze", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal("slot leaked after failure")
	}
}

func waitUntil(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !f() {
		select {
		case <-deadline:
			t.Fatal("condition not reached")
		case <-tick.C:
		}
	}
}

type httpOutcome struct {
	status int
	err    error
}

func TestServeDrainsAdmittedHTTPUpload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		grace  time.Duration
		finish bool
	}{
		{"finish within grace", 3 * time.Second, true},
		{"force close at deadline", 50 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			gate := newAnalysisAdmission(maxAnalyses)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			server := make(chan error, 1)
			go func() { server <- serve(ctx, listener, gate, tc.grace) }()
			client := &http.Client{Timeout: 5 * time.Second}
			defer client.CloseIdleConnections()
			read, write := io.Pipe()
			defer write.Close()
			defer read.Close()
			raw, _ := json.Marshal(fixture())
			result := make(chan httpOutcome, 1)
			go func() {
				resp, err := client.Post("http://"+listener.Addr().String()+"/api/analyze", "application/json", read)
				if err != nil {
					result <- httpOutcome{err: err}
					return
				}
				defer resp.Body.Close()
				_, err = io.Copy(io.Discard, resp.Body)
				result <- httpOutcome{status: resp.StatusCode, err: err}
			}()
			if _, err := write.Write(raw[:1]); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, func() bool { gate.mu.Lock(); defer gate.mu.Unlock(); return gate.active == 1 })
			cancel()
			waitUntil(t, func() bool { return !gate.ready() })
			if tc.finish {
				if _, err := write.Write(raw[1:]); err != nil {
					t.Fatal(err)
				}
				if err := write.Close(); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-server:
				if tc.finish && err != nil {
					t.Fatal(err)
				}
				if !tc.finish && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("wanted deadline exceeded, got %v", err)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("shutdown did not finish")
			}
			// Release the client upload writer if forced closure interrupted it.
			if !tc.finish {
				_ = write.Close()
			}
			select {
			case got := <-result:
				if tc.finish && (got.err != nil || got.status != 200) {
					t.Fatalf("admitted HTTP request failed: %+v", got)
				}
				if !tc.finish && got.err == nil {
					t.Fatalf("forced close returned status %d", got.status)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("client request stuck")
			}
		})
	}
}

// A client can leave a rejected body incomplete even after receiving the
// error. That open TCP connection must not keep the receiver from draining.
func TestRejectedHTTP1BodyCannotBlockShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	gate := newAnalysisAdmission(1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := make(chan error, 1)
	go func() { server <- serve(ctx, listener, gate, 750*time.Millisecond) }()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Invalid JSON is identified on the first byte; the remainder is
	// intentionally never sent, and this client won't close until the test ends.
	if _, err := io.WriteString(conn, "POST /api/analyze HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\nx"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 400 || !resp.Close {
		t.Fatalf("got response %d close=%v", resp.StatusCode, resp.Close)
	}
	cancel()
	select {
	case err := <-server:
		if err != nil {
			t.Fatalf("incomplete rejected upload blocked drain: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not shut down")
	}
}
