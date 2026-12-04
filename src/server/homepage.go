package server

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/apimgr/airports/src/common/i18n"
)

var homepageIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type homepageItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

type homepageAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Primary bool   `json:"primary"`
}

type homepageSection struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Items       []homepageItem `json:"items,omitempty"`
	Component   string         `json:"component,omitempty"`
}

type homepageData struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Actions     []homepageAction  `json:"actions"`
	Sections    []homepageSection `json:"sections"`
}

func localizedHomepage(ctx context.Context) homepageData {
	lang := i18n.FromContext(ctx)
	return homepageData{
		Title:       i18n.TranslateFormattedText(lang, "homepage.title", "project_name", "Airports"),
		Description: i18n.TranslateText(lang, "homepage.description"),
		Actions:     []homepageAction{},
		Sections: []homepageSection{{
			ID:          "explore",
			Title:       i18n.TranslateText(lang, "homepage.sections.explore.title"),
			Description: i18n.TranslateText(lang, "homepage.sections.explore.description"),
			Items: []homepageItem{
				{ID: "search", Label: i18n.TranslateText(lang, "homepage.sections.explore.items.search.label"), URL: "/airports/search", Description: i18n.TranslateText(lang, "homepage.sections.explore.items.search.description")},
				{ID: "nearby", Label: i18n.TranslateText(lang, "homepage.sections.explore.items.nearby.label"), URL: "/airports/nearby", Description: i18n.TranslateText(lang, "homepage.sections.explore.items.nearby.description")},
				{ID: "geoip", Label: i18n.TranslateText(lang, "homepage.sections.explore.items.geoip.label"), URL: "/geoip", Description: i18n.TranslateText(lang, "homepage.sections.explore.items.geoip.description")},
				{ID: "stats", Label: i18n.TranslateText(lang, "homepage.sections.explore.items.stats.label"), URL: "/stats", Description: i18n.TranslateText(lang, "homepage.sections.explore.items.stats.description")},
			},
		}, {
			ID:          "discovery",
			Title:       i18n.TranslateText(lang, "homepage.sections.discovery.title"),
			Description: i18n.TranslateText(lang, "homepage.sections.discovery.description"),
			Component:   "Home discovery",
		}},
	}
}

func validateHomepage(data homepageData) error {
	if len(data.Title) > 256 || len(data.Description) > 4096 {
		return fmt.Errorf("homepage title or description exceeds the allowed length")
	}
	if len(data.Actions) > 2 {
		return fmt.Errorf("homepage supports at most two actions")
	}
	actionIDs := make(map[string]struct{}, len(data.Actions))
	for index, action := range data.Actions {
		if !homepageIDPattern.MatchString(action.ID) {
			return fmt.Errorf("invalid homepage action id")
		}
		if _, exists := actionIDs[action.ID]; exists {
			return fmt.Errorf("duplicate homepage action id")
		}
		actionIDs[action.ID] = struct{}{}
		if strings.TrimSpace(action.Label) == "" || len(action.Label) > 256 {
			return fmt.Errorf("homepage action label is empty or exceeds the allowed length")
		}
		if action.Primary && index != 0 {
			return fmt.Errorf("only the first homepage action may be primary")
		}
		if err := validateHomepageURL(action.URL); err != nil {
			return err
		}
	}
	sectionIDs := make(map[string]struct{}, len(data.Sections))
	for _, section := range data.Sections {
		if !homepageIDPattern.MatchString(section.ID) {
			return fmt.Errorf("invalid homepage section id")
		}
		if _, exists := sectionIDs[section.ID]; exists {
			return fmt.Errorf("duplicate homepage section id")
		}
		sectionIDs[section.ID] = struct{}{}
		if section.Component != "" {
			if section.Items != nil || !homepageComponents[section.Component] {
				return fmt.Errorf("invalid homepage component section")
			}
			continue
		}
		if section.Items == nil {
			return fmt.Errorf("homepage item section must include an items array")
		}
		itemIDs := make(map[string]struct{}, len(section.Items))
		for _, item := range section.Items {
			if !homepageIDPattern.MatchString(item.ID) {
				return fmt.Errorf("invalid homepage item id")
			}
			if _, exists := itemIDs[item.ID]; exists {
				return fmt.Errorf("duplicate homepage item id")
			}
			itemIDs[item.ID] = struct{}{}
			if len(item.Label) > 256 || len(item.Description) > 4096 {
				return fmt.Errorf("homepage item text exceeds the allowed length")
			}
			if err := validateHomepageURL(item.URL); err != nil {
				return err
			}
		}
	}
	return nil
}

var homepageComponents = map[string]bool{"Home discovery": true}

func validateHomepageURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || raw == "" {
		return fmt.Errorf("invalid homepage item URL")
	}
	if parsed.IsAbs() {
		if parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
			return fmt.Errorf("homepage item URL must use HTTPS")
		}
		return nil
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || parsed.Host != "" || parsed.User != nil || strings.Contains(raw, "\\") {
		return fmt.Errorf("homepage item URL must be a same-origin absolute path or HTTPS URL")
	}
	return nil
}
