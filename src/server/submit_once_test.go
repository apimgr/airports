package server

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubmitOnceDuplicateWaitsAndReplaysResponse(t *testing.T) {
	server := &Server{}
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var actions atomic.Int32
	handler := server.submitOnceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		actions.Add(1)
		startOnce.Do(func() { close(started) })
		<-release
		http.Redirect(w, httptest.NewRequest(http.MethodGet, "/done", nil), "/done", http.StatusSeeOther)
	}))
	post := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader("value=same"))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(&http.Cookie{Name: "session", Value: "browser-session"})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstDone <- post() }()
	<-started
	secondDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { secondDone <- post() }()
	time.Sleep(25 * time.Millisecond)
	close(release)
	first, second := <-firstDone, <-secondDone
	if actions.Load() != 1 {
		t.Fatalf("action ran %d times, want once", actions.Load())
	}
	if first.Code != http.StatusSeeOther || second.Code != first.Code || second.Header().Get("Location") != "/done" || second.Body.String() != first.Body.String() {
		t.Fatalf("duplicate response differed: first=(%d,%q,%q) second=(%d,%q,%q)", first.Code, first.Header().Get("Location"), first.Body.String(), second.Code, second.Header().Get("Location"), second.Body.String())
	}
}

func TestSubmitOnceSeparatesSessionsAndBody(t *testing.T) {
	server := &Server{}
	var actions atomic.Int32
	handler := server.submitOnceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		actions.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	post := func(session, body string) {
		request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(&http.Cookie{Name: "session", Value: session})
		handler.ServeHTTP(httptest.NewRecorder(), request)
	}
	post("one", "value=first")
	post("one", "value=different")
	post("two", "value=first")
	if actions.Load() != 3 {
		t.Fatalf("action ran %d times, want 3 distinct submissions", actions.Load())
	}
}

func TestSubmitOnceExpiresFiveSecondsAfterCompletion(t *testing.T) {
	server := &Server{submitOnce: make(map[string]*submitOnceEntry)}
	entry, first := server.submitOnceClaim("key")
	if !first {
		t.Fatal("first claim was not accepted")
	}
	entry.expires = time.Now().Add(-time.Second)
	if _, first = server.submitOnceClaim("key"); !first {
		t.Fatal("expired claim was retained")
	}
}

func TestSubmitOnceReleasesGuardAfterPanic(t *testing.T) {
	server := &Server{}
	handler := server.submitOnceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("expected handler panic")
	}))
	request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader("value=one"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	func() {
		defer func() { _ = recover() }()
		handler.ServeHTTP(response, request)
	}()
	server.submitOnceMu.Lock()
	defer server.submitOnceMu.Unlock()
	if len(server.submitOnce) != 1 {
		t.Fatalf("panic left %d guard entries, want 1 completed response", len(server.submitOnce))
	}
	for _, entry := range server.submitOnce {
		select {
		case <-entry.done:
		default:
			t.Fatal("panic left the duplicate request waiting forever")
		}
	}
}

func TestSubmitOnceReplaysRecoveredPanicResponse(t *testing.T) {
	server := &Server{}
	var actions atomic.Int32
	endpoint := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		actions.Add(1)
		panic("expected handler panic")
	})
	handler := server.submitOnceMiddleware(server.panicRecoverer(endpoint))
	post := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader("value=one"))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(&http.Cookie{Name: "session", Value: "browser-session"})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	first, duplicate := post(), post()
	if actions.Load() != 1 {
		t.Fatalf("handler ran %d times, want once", actions.Load())
	}
	if first.Code != duplicate.Code || !reflect.DeepEqual(first.Header(), duplicate.Header()) || first.Body.String() != duplicate.Body.String() {
		t.Fatalf("duplicate panic response differed: first=(%d,%v,%q) duplicate=(%d,%v,%q)", first.Code, first.Header(), first.Body.String(), duplicate.Code, duplicate.Header(), duplicate.Body.String())
	}
}
