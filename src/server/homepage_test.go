package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/common/i18n"
	xhtml "golang.org/x/net/html"
)

func TestHomepageMarkupMatchesLocalizedDataContract(t *testing.T) {
	s := contactTestServer(t)
	apiRequest := httptest.NewRequest(http.MethodGet, "/api/"+s.config.Server.APIVersion+"/homepage", nil)
	apiRequest.RemoteAddr = nextPageTestAddress()
	apiRequest.Header.Set("Accept", "application/json")
	apiResponse := httptest.NewRecorder()
	s.router.ServeHTTP(apiResponse, apiRequest)
	var envelope struct {
		OK   bool         `json:"ok"`
		Data homepageData `json:"data"`
	}
	if err := json.Unmarshal(apiResponse.Body.Bytes(), &envelope); err != nil || !envelope.OK {
		t.Fatalf("homepage API response is invalid: ok=%t error=%v", envelope.OK, err)
	}
	if envelope.Data.Actions == nil || len(envelope.Data.Actions) != 0 || envelope.Data.LeadComponent == nil || *envelope.Data.LeadComponent != "Airport search" || len(envelope.Data.Sections) != 2 || envelope.Data.Sections[1].ID != "api" || envelope.Data.Sections[1].Component != "Home discovery" {
		t.Fatal("homepage API response does not match the complete data contract")
	}
	var homepageFields map[string]json.RawMessage
	if err := json.Unmarshal(apiResponse.Body.Bytes(), &struct {
		Data *map[string]json.RawMessage `json:"data"`
	}{Data: &homepageFields}); err != nil {
		t.Fatalf("decode homepage API fields: %v", err)
	}
	if len(homepageFields) != 7 {
		t.Fatalf("homepage API has %d fields, want exactly 7: %v", len(homepageFields), homepageFields)
	}
	for _, field := range []string{"title", "description", "badge", "lead_component", "actions", "stats", "sections"} {
		if _, ok := homepageFields[field]; !ok {
			t.Errorf("homepage API is missing required field %q", field)
		}
	}
	if string(homepageFields["badge"]) != "null" || string(homepageFields["stats"]) != "[]" {
		t.Errorf("homepage API optional values are not explicit: badge=%s stats=%s", homepageFields["badge"], homepageFields["stats"])
	}
	withoutOptionalValues, err := json.Marshal(homepageData{Title: "Welcome", Description: "Explore", Actions: []homepageAction{}, Stats: []homepageStat{}, Sections: []homepageSection{}})
	if err != nil {
		t.Fatalf("marshal homepage without optional values: %v", err)
	}
	var absentFields map[string]json.RawMessage
	if err := json.Unmarshal(withoutOptionalValues, &absentFields); err != nil {
		t.Fatalf("decode homepage without optional values: %v", err)
	}
	if string(absentFields["badge"]) != "null" || string(absentFields["lead_component"]) != "null" || string(absentFields["stats"]) != "[]" {
		t.Errorf("homepage absent values have wrong JSON shape: badge=%s lead_component=%s stats=%s", absentFields["badge"], absentFields["lead_component"], absentFields["stats"])
	}
	var actionJSON map[string]json.RawMessage
	encodedAction, err := json.Marshal(homepageAction{ID: "docs", Label: "Docs", URL: "/docs"})
	if err != nil || json.Unmarshal(encodedAction, &actionJSON) != nil {
		t.Fatalf("marshal homepage action: %v", err)
	}
	if value, ok := actionJSON["primary"]; !ok || string(value) != "false" {
		t.Fatalf("homepage action primary field = %s, want false", value)
	}
	encodedItem, err := json.Marshal(homepageItem{ID: "feature", Label: "Feature", Description: "No link"})
	if err != nil {
		t.Fatalf("marshal homepage item without URL: %v", err)
	}
	var itemJSON map[string]json.RawMessage
	if err := json.Unmarshal(encodedItem, &itemJSON); err != nil {
		t.Fatalf("decode homepage item: %v", err)
	}
	if value, ok := itemJSON["url"]; !ok || string(value) != "null" {
		t.Fatalf("homepage item URL = %s, want null", value)
	}
	response := servePage(t, s, "/")
	if response.Code != http.StatusOK {
		t.Fatalf("homepage status = %d", response.Code)
	}
	document, err := xhtml.Parse(strings.NewReader(response.Body.String()))
	if err != nil {
		t.Fatalf("parse homepage: %v", err)
	}
	main := findElement(document, "main", "main-content")
	if main == nil || attrValue(main, "class") != "site-main page-home" {
		t.Fatal("homepage main is missing the exact site-main page-home classes")
	}
	section := findElement(document, "section", "homepage-section-explore")
	if section == nil || attrValue(section, "aria-labelledby") != "homepage-section-title-explore" {
		t.Fatal("homepage section is missing its stable id or heading relationship")
	}
	if countElements(section, "a", "hub-link") != 4 {
		t.Fatal("homepage must render one hub link for each data item")
	}
	componentSection := findElement(document, "section", "homepage-section-api")
	if componentSection == nil || countElements(main, "section", "section-card") != 0 {
		t.Fatal("homepage functional component must render directly without a card")
	}
	if countElements(componentSection, "ul", "node-list") != 1 || countElements(componentSection, "div", "code-block") != 5 || countElements(componentSection, "button", "copy-btn") != 5 {
		t.Fatal("homepage API URLs must use node-list code blocks with one copy control per endpoint")
	}
	if findElement(main, "input", "homepage-search-q") == nil || !strings.Contains(response.Body.String(), `class="search-form search-form--lead"`) {
		t.Fatal("homepage is missing the lead airport search form")
	}
	if countElements(main, "div", "cluster") != 0 {
		t.Fatal("homepage with no configured actions must not render an action row")
	}
	for _, id := range []string{"search", "nearby", "geoip", "stats"} {
		if findElement(document, "a", "homepage-item-explore-"+id) == nil {
			t.Errorf("homepage is missing data item %q", id)
		}
	}
	if strings.Contains(response.Body.String(), "api-version-badge") || strings.Contains(response.Body.String(), "marketing-counter") {
		t.Fatal("homepage contains non-contract status or marketing content")
	}
}

func findElement(node *xhtml.Node, tag, id string) *xhtml.Node {
	if node.Type == xhtml.ElementNode && node.Data == tag && attrValue(node, "id") == id {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findElement(child, tag, id); found != nil {
			return found
		}
	}
	return nil
}

func countElements(node *xhtml.Node, tag, class string) int {
	count := 0
	if node.Type == xhtml.ElementNode && node.Data == tag && hasClass(node, class) {
		count++
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		count += countElements(child, tag, class)
	}
	return count
}

func TestValidateHomepage(t *testing.T) {
	tests := []struct {
		name    string
		data    homepageData
		wantErr bool
	}{
		{
			name: "empty fallback",
			data: homepageData{Title: "Welcome", Description: "Airports", Sections: []homepageSection{}},
		},
		{
			name: "valid localized content",
			data: homepageData{
				Title: "Welcome", Description: "Explore airports",
				Sections: []homepageSection{{
					ID: "explore", Title: "Explore", Items: []homepageItem{{
						ID: "airport-list", Label: "Airports", URL: "/airports", Description: "Browse airports",
					}},
				}},
			},
		},
		{
			name: "valid HTTPS URL",
			data: homepageData{Title: "Welcome", Description: "Browse airports", Sections: []homepageSection{{
				ID: "explore", Title: "Explore", Items: []homepageItem{{ID: "external", Label: "Airports", Description: "Browse airports", URL: "https://example.com/airports"}},
			}}},
		},
		{
			name: "valid action and component section",
			data: homepageData{Title: "Welcome", Description: "Browse airports", Actions: []homepageAction{{ID: "docs", Label: "Docs", URL: "https://example.com/docs", Primary: true}}, Sections: []homepageSection{{ID: "discovery", Component: "Home discovery"}}},
		},
		{
			name:    "reject secondary primary action",
			data:    homepageData{Title: "Welcome", Actions: []homepageAction{{ID: "one", Label: "One", URL: "/one"}, {ID: "two", Label: "Two", URL: "/two", Primary: true}}},
			wantErr: true,
		},
		{
			name:    "reject action list without a primary action",
			data:    homepageData{Title: "Welcome", Actions: []homepageAction{{ID: "one", Label: "One", URL: "/one"}}},
			wantErr: true,
		},
		{
			name:    "reject unknown component",
			data:    homepageData{Title: "Welcome", Sections: []homepageSection{{ID: "discovery", Component: "Unknown"}}},
			wantErr: true,
		},
		{
			name: "duplicate item id",
			data: homepageData{Title: "Welcome", Sections: []homepageSection{{
				ID: "explore", Items: []homepageItem{{ID: "airport", URL: "/airports"}, {ID: "airport", URL: "/stats"}},
			}}},
			wantErr: true,
		},
		{
			name: "reject protocol relative URL",
			data: homepageData{Title: "Welcome", Sections: []homepageSection{{
				ID: "explore", Items: []homepageItem{{ID: "external", URL: "//example.com"}},
			}}},
			wantErr: true,
		},
		{
			name: "reject non HTTPS URL",
			data: homepageData{Title: "Welcome", Sections: []homepageSection{{
				ID: "explore", Items: []homepageItem{{ID: "external", URL: "http://example.com"}},
			}}},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateHomepage(tt.data)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateHomepage() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestLocalizedHomepageHasIDEAContentInEveryLocale(t *testing.T) {
	for _, lang := range []string{"ar", "de", "en", "es", "fr", "it", "ja", "zh"} {
		t.Run(lang, func(t *testing.T) {
			data := localizedHomepage(i18n.SetLanguage(context.Background(), lang))
			if err := validateHomepage(data); err != nil {
				t.Fatalf("localized homepage is invalid: %v", err)
			}
			if len(data.Actions) != 0 || data.Actions == nil {
				t.Fatal("homepage actions must be an empty, non-nil array")
			}
			if len(data.Sections) != 2 {
				t.Fatalf("homepage sections = %d, want 2", len(data.Sections))
			}
			if len(data.Sections[0].Items) != 4 {
				t.Fatalf("homepage items = %d, want 4", len(data.Sections[0].Items))
			}
			if data.LeadComponent == nil || *data.LeadComponent != "Airport search" || data.Sections[1].Component != "Home discovery" || data.Sections[1].Title == "" || data.Sections[1].Description == "" {
				t.Fatal("homepage functional component section is incomplete")
			}
			for _, value := range []string{data.Title, data.Description, data.Sections[0].Title, data.Sections[0].Description, data.Sections[1].Title, data.Sections[1].Description} {
				if strings.Contains(value, "homepage.") {
					t.Fatalf("homepage translation key was not resolved: %q", value)
				}
			}
			for _, item := range data.Sections[0].Items {
				if strings.Contains(item.Label, "homepage.") || strings.Contains(item.Description, "homepage.") {
					t.Fatalf("homepage item %q has unresolved translation text", item.ID)
				}
			}
		})
	}
}
