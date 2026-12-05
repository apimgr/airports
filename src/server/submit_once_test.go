package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInjectSubmitIDsAddsUniqueIdentifiersToPostForms(t *testing.T) {
	input := []byte(`<form method="post" action="/one"></form><form method='post' action='/two'></form><form method="get"></form>`)
	output, err := injectSubmitIDs(input)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(output), `name="submit_id"`); got != 2 {
		t.Fatalf("injected %d submission identifiers, want 2: %s", got, output)
	}
	first := postFormOpenTagPattern.FindIndex(output)
	if first == nil {
		t.Fatal("POST form disappeared")
	}
	values := strings.Split(string(output), `name="submit_id" value="`)
	if len(values) != 3 {
		t.Fatalf("submission identifiers = %d, want 2", len(values)-1)
	}
	firstID := strings.SplitN(values[1], `"`, 2)[0]
	secondID := strings.SplitN(values[2], `"`, 2)[0]
	if len(firstID) != 43 || len(secondID) != 43 || firstID == secondID {
		t.Fatalf("submission identifiers are not distinct random tokens: %q %q", firstID, secondID)
	}
}

func TestRenderedServerPagesIssueSubmissionIDs(t *testing.T) {
	server := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	response := httptest.NewRecorder()
	server.renderTemplate(response, request, "server_about", map[string]interface{}{})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `name="submit_id" value="`) {
		t.Fatalf("rendered page did not issue submission identifiers: status=%d", response.Code)
	}
}

func TestSubmitOnceReplaysResultWithoutRepeatingAction(t *testing.T) {
	server := newTestServer(t)
	var actions atomic.Int32
	handler := server.csrfMiddleware(server.submitOnceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		actions.Add(1)
		http.Redirect(w, httptest.NewRequest(http.MethodGet, "/done", nil), "/done", http.StatusSeeOther)
	})))
	token := "csrf-form-token"
	requestBody := url.Values{"csrf_token": {token}, "submit_id": {strings.Repeat("a", 43)}, "value": {"first"}}.Encode()
	responses := make([]*httptest.ResponseRecorder, 2)
	for index := range responses {
		request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader(requestBody))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
		responses[index] = httptest.NewRecorder()
		handler.ServeHTTP(responses[index], request)
	}
	if actions.Load() != 1 {
		t.Fatalf("state-changing action ran %d times, want once", actions.Load())
	}
	if responses[0].Code != http.StatusSeeOther || responses[1].Code != responses[0].Code || responses[1].Header().Get("Location") != responses[0].Header().Get("Location") || responses[1].Body.String() != responses[0].Body.String() {
		t.Fatalf("duplicate response differed: first=(%d,%q,%q) second=(%d,%q,%q)", responses[0].Code, responses[0].Header().Get("Location"), responses[0].Body.String(), responses[1].Code, responses[1].Header().Get("Location"), responses[1].Body.String())
	}
	changedBody := url.Values{"csrf_token": {token}, "submit_id": {strings.Repeat("a", 43)}, "value": {"different"}}.Encode()
	conflict := httptest.NewRecorder()
	conflictRequest := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader(changedBody))
	conflictRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	conflictRequest.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	handler.ServeHTTP(conflict, conflictRequest)
	if conflict.Code != http.StatusConflict || actions.Load() != 1 {
		t.Fatalf("reused identifier response=(%d), action count=%d; want conflict without rerunning", conflict.Code, actions.Load())
	}
}

func TestSubmitOnceExpiresAfterTenMinutes(t *testing.T) {
	now := time.Now()
	store := newSubmitOnceStore()
	store.now = func() time.Time { return now }
	server := &Server{submitOnce: store}
	var actions atomic.Int32
	handler := server.submitOnceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		actions.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	body := url.Values{"submit_id": {strings.Repeat("b", 43)}}.Encode()
	post := func() {
		request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		handler.ServeHTTP(httptest.NewRecorder(), request)
	}
	post()
	now = now.Add(submitOnceTTL + time.Second)
	post()
	if actions.Load() != 2 {
		t.Fatalf("action count after expiry = %d, want 2", actions.Load())
	}
}

func TestSubmitOnceRejectsMissingIdentifier(t *testing.T) {
	server := &Server{submitOnce: newSubmitOnceStore()}
	handler := server.submitOnceMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("handler ran without a submission identifier")
	}))
	request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader("value=first"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "identifier") {
		t.Fatalf("missing identifier response = (%d, %q)", response.Code, response.Body.String())
	}
}

func TestSubmitOnceCachesFailureWhenHandlerPanics(t *testing.T) {
	server := &Server{submitOnce: newSubmitOnceStore()}
	var actions atomic.Int32
	handler := server.submitOnceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		actions.Add(1)
		panic("action failed")
	}))
	body := url.Values{"submit_id": {strings.Repeat("c", 43)}}.Encode()
	post := func() (response *httptest.ResponseRecorder, panicked bool) {
		request := httptest.NewRequest(http.MethodPost, "/save", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response = httptest.NewRecorder()
		defer func() { panicked = recover() != nil }()
		handler.ServeHTTP(response, request)
		return response, false
	}
	if _, panicked := post(); !panicked {
		t.Fatal("first request did not propagate handler panic")
	}
	response, panicked := post()
	if panicked || response.Code != http.StatusInternalServerError || actions.Load() != 1 {
		t.Fatalf("duplicate response=(%d, panic=%t), action count=%d; want cached 500 without a second action", response.Code, panicked, actions.Load())
	}
}
