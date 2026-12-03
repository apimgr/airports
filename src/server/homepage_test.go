package server

import (
	"context"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/common/i18n"
)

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
			data: homepageData{Title: "Welcome", Sections: []homepageSection{{
				ID: "explore", Items: []homepageItem{{ID: "external", URL: "https://example.com/airports"}},
			}}},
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
			if len(data.Sections) != 1 {
				t.Fatalf("homepage sections = %d, want 1", len(data.Sections))
			}
			if len(data.Sections[0].Items) != 4 {
				t.Fatalf("homepage items = %d, want 4", len(data.Sections[0].Items))
			}
			for _, value := range []string{data.Title, data.Description, data.Sections[0].Title, data.Sections[0].Description} {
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
