package graphql

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/graphql-go/graphql/gqlerrors"
)

func TestExecutePublicQueryRequestAndExecutionStatuses(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantStatus int
	}{
		{name: "syntax error", query: "{ airport(", wantStatus: http.StatusBadRequest},
		{name: "validation error", query: `{ airport(ident: "KJFK") { unknownField } }`, wantStatus: http.StatusBadRequest},
		{name: "execution error", query: `{ airport(ident: "KJFK") { icao } }`, wantStatus: http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/graphql", nil)
			executePublicQuery(recorder, req, "en", request{Query: test.query}, QueryOptions{})
			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", recorder.Code, test.wantStatus, recorder.Body.String())
			}
		})
	}
}

func TestHasGraphQLRequestErrorDistinguishesExecutionErrors(t *testing.T) {
	if !hasGraphQLRequestError(gqlerrors.FormattedErrors{{Message: "invalid field"}}) {
		t.Fatal("request validation error was treated as an execution error")
	}
	if hasGraphQLRequestError(gqlerrors.FormattedErrors{{Message: "resolver failed", Path: []interface{}{"airport"}}}) {
		t.Fatal("resolver error with a response path was treated as a request error")
	}
}
