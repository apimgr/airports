package server

import (
	"context"
	"encoding/json"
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
	URL         string `json:"-"`
	Description string `json:"description"`
}

func (item homepageItem) MarshalJSON() ([]byte, error) {
	type homepageItemJSON struct {
		ID          string  `json:"id"`
		Label       string  `json:"label"`
		URL         *string `json:"url"`
		Description string  `json:"description"`
	}
	var itemURL *string
	if item.URL != "" {
		itemURL = &item.URL
	}
	return json.Marshal(homepageItemJSON{ID: item.ID, Label: item.Label, URL: itemURL, Description: item.Description})
}

type homepageBadge struct {
	Label  string `json:"label"`
	Status string `json:"status"`
}

type homepageStat struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type homepageCommand struct {
	ID      string `json:"id"`
	Lang    string `json:"lang"`
	Command string `json:"command"`
}

type homepageAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Primary bool   `json:"primary"`
}

type homepageSection struct {
	ID          string            `json:"id"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Items       []homepageItem    `json:"items,omitempty"`
	Commands    []homepageCommand `json:"commands,omitempty"`
	Component   string            `json:"component,omitempty"`
}

type homepageData struct {
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	Badge         *homepageBadge    `json:"badge"`
	LeadComponent *string           `json:"lead_component"`
	Actions       []homepageAction  `json:"actions"`
	Stats         []homepageStat    `json:"stats"`
	Sections      []homepageSection `json:"sections"`
}

func localizedHomepage(ctx context.Context) homepageData {
	lang := i18n.FromContext(ctx)
	leadComponent := "Airport search"
	return homepageData{
		Title:         i18n.TranslateText(lang, "homepage.title"),
		Description:   i18n.TranslateText(lang, "homepage.description"),
		LeadComponent: &leadComponent,
		Actions:       []homepageAction{},
		Stats:         []homepageStat{},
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
			ID:          "api",
			Title:       i18n.TranslateText(lang, "homepage.sections.discovery.title"),
			Description: i18n.TranslateText(lang, "homepage.sections.discovery.description"),
			Component:   "Home discovery",
		}},
	}
}

func validateHomepage(data homepageData) error {
	if strings.TrimSpace(data.Title) == "" || strings.TrimSpace(data.Description) == "" || len(data.Title) > 256 || len(data.Description) > 4096 {
		return fmt.Errorf("homepage title or description is empty or exceeds the allowed length")
	}
	if len(data.Actions) > 2 {
		return fmt.Errorf("homepage supports at most two actions")
	}
	if data.Badge != nil {
		if strings.TrimSpace(data.Badge.Label) == "" || len(data.Badge.Label) > 256 || !homepageBadgeStatuses[data.Badge.Status] {
			return fmt.Errorf("invalid homepage badge")
		}
	}
	if data.LeadComponent != nil && !homepageComponents[*data.LeadComponent] && !homepageLeadComponents[*data.LeadComponent] {
		return fmt.Errorf("invalid homepage lead component")
	}
	statIDs := make(map[string]struct{}, len(data.Stats))
	for _, stat := range data.Stats {
		if !homepageIDPattern.MatchString(stat.ID) || strings.TrimSpace(stat.Label) == "" || strings.TrimSpace(stat.Value) == "" || len(stat.Label) > 256 || len(stat.Value) > 256 {
			return fmt.Errorf("invalid homepage stat")
		}
		if _, exists := statIDs[stat.ID]; exists {
			return fmt.Errorf("duplicate homepage stat id")
		}
		statIDs[stat.ID] = struct{}{}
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
		if index == 0 && !action.Primary {
			return fmt.Errorf("the first homepage action must be primary")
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
		if len(section.Title) > 256 || len(section.Description) > 4096 {
			return fmt.Errorf("homepage section text exceeds the allowed length")
		}
		kindCount := 0
		if section.Items != nil {
			kindCount++
		}
		if section.Commands != nil {
			kindCount++
		}
		if section.Component != "" {
			kindCount++
		}
		if kindCount != 1 {
			return fmt.Errorf("homepage section must declare exactly one content type")
		}
		if section.Component != "" {
			if !homepageComponents[section.Component] {
				return fmt.Errorf("invalid homepage component section")
			}
			continue
		}
		if strings.TrimSpace(section.Title) == "" {
			return fmt.Errorf("homepage item or command section must have a valid title")
		}
		if section.Commands != nil {
			commandIDs := make(map[string]struct{}, len(section.Commands))
			for _, command := range section.Commands {
				if !homepageIDPattern.MatchString(command.ID) || strings.TrimSpace(command.Lang) == "" || strings.TrimSpace(command.Command) == "" || len(command.Lang) > 32 || len(command.Command) > 4096 {
					return fmt.Errorf("invalid homepage command")
				}
				if _, exists := commandIDs[command.ID]; exists {
					return fmt.Errorf("duplicate homepage command id")
				}
				commandIDs[command.ID] = struct{}{}
			}
			continue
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
			if strings.TrimSpace(item.Label) == "" || strings.TrimSpace(item.Description) == "" || len(item.Label) > 256 || len(item.Description) > 4096 {
				return fmt.Errorf("homepage item text exceeds the allowed length")
			}
			if item.URL != "" {
				if err := validateHomepageURL(item.URL); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var homepageComponents = map[string]bool{"Home discovery": true}
var homepageLeadComponents = map[string]bool{"Airport search": true}
var homepageBadgeStatuses = map[string]bool{"ok": true, "info": true, "warning": true, "neutral": true}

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
