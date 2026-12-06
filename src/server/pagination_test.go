package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
)

func TestPaginationPagesPreserveQueryAndStayWithinSevenLinks(t *testing.T) {
	query := url.Values{"q": {"New York"}, "limit": {"25"}}
	pages := paginationPages(10, 40, "/airports/search", query)
	links := 0
	current := false
	for _, page := range pages {
		if page.Gap {
			continue
		}
		links++
		parsed, err := url.Parse(page.URL)
		if err != nil {
			t.Fatal(err)
		}
		if parsed.Query().Get("q") != "New York" || parsed.Query().Get("limit") != "25" {
			t.Fatalf("pagination URL lost search state: %q", page.URL)
		}
		if page.Current {
			current = page.Number == 10
		}
	}
	if links > 7 || !current {
		t.Fatalf("pagination emitted %d links and current page present=%t", links, current)
	}
}

func TestSearchPageRendersNoJSServerResultsAndEmptyState(t *testing.T) {
	server := contactTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/airports/search?q=Intl&limit=1&page=2", nil)
	request.RemoteAddr = nextPageTestAddress()
	request.Header.Set("Accept", "text/html")
	request.Header.Set("User-Agent", "Lynx/2.9")
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("search page status = %d", response.Code)
	}
	document, err := xhtml.Parse(strings.NewReader(response.Body.String()))
	if err != nil {
		t.Fatal(err)
	}
	results := findElement(document, "div", "search-results")
	if results == nil || countElements(results, "li", "result-item") != 1 {
		t.Fatal("search page did not render the server-filtered result item")
	}
	if !hasCurrentPageLink(document, "2") {
		t.Fatal("search pagination is missing the current page link")
	}
	if strings.Contains(response.Body.String(), "<script") {
		t.Fatal("text-browser search response still requires JavaScript")
	}

	emptyRequest := httptest.NewRequest(http.MethodGet, "/airports/search?q=NoSuchAirport", nil)
	emptyRequest.RemoteAddr = nextPageTestAddress()
	emptyRequest.Header.Set("Accept", "text/html")
	emptyRequest.Header.Set("User-Agent", "Lynx/2.9")
	emptyResponse := httptest.NewRecorder()
	server.router.ServeHTTP(emptyResponse, emptyRequest)
	if emptyResponse.Code != http.StatusOK || !strings.Contains(emptyResponse.Body.String(), "NoSuchAirport") || !strings.Contains(emptyResponse.Body.String(), `class="empty-state`) {
		t.Fatalf("search empty state did not retain the query and next step: status=%d", emptyResponse.Code)
	}
}

func hasCurrentPageLink(node *xhtml.Node, value string) bool {
	if node.Type == xhtml.ElementNode && node.Data == "a" && attrValue(node, "aria-current") == "page" && strings.TrimSpace(nodeText(node)) == value {
		return true
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if hasCurrentPageLink(child, value) {
			return true
		}
	}
	return false
}
