package server

import (
	"encoding/json"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/apimgr/airports/src/config"
)

type tracker struct {
	tags string
	body string
}

func jsString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func trackerFor(cfg config.TrackingConfig) (tracker, bool) {
	if config.ValidateTracking(&cfg) != nil {
		return tracker{}, false
	}
	id := html.EscapeString(cfg.ID)
	base := strings.TrimSuffix(cfg.URL, "/")
	switch cfg.Type {
	case "google":
		if strings.HasPrefix(cfg.ID, "G-") {
			return tracker{
				tags: `<script async src="https://www.googletagmanager.com/gtag/js?id=` + url.QueryEscape(cfg.ID) + `"></script>`,
				body: "window.dataLayer=window.dataLayer||[];function gtag(){dataLayer.push(arguments);}" +
					"gtag('js',new Date());gtag('config'," + jsString(cfg.ID) + ");",
			}, true
		}
		return tracker{
			tags: `<script async src="https://www.google-analytics.com/analytics.js"></script>`,
			body: "window.ga=window.ga||function(){(ga.q=ga.q||[]).push(arguments)};ga.l=+new Date;" +
				"ga('create'," + jsString(cfg.ID) + ",'auto');ga('send','pageview');",
		}, true
	case "matomo", "piwik":
		return tracker{
			tags: `<script async src="` + html.EscapeString(base+"/matomo.js") + `"></script>`,
			body: "var _paq=window._paq=window._paq||[];_paq.push(['trackPageView']);" +
				"_paq.push(['enableLinkTracking']);_paq.push(['setTrackerUrl'," + jsString(base+"/matomo.php") + "]);" +
				"_paq.push(['setSiteId'," + jsString(cfg.ID) + "]);",
		}, true
	case "owa":
		return tracker{
			tags: `<script async src="` + html.EscapeString(base+"/modules/base/js/owa.tracker-combined-min.js") + `"></script>`,
			body: "var owa_baseUrl=" + jsString(base+"/") + ";var owa_cmds=window.owa_cmds=window.owa_cmds||[];" +
				"owa_cmds.push(['setSiteId'," + jsString(cfg.ID) + "]);owa_cmds.push(['trackPageView']);owa_cmds.push(['trackClicks']);",
		}, true
	case "fathom":
		src := "https://cdn.usefathom.com/script.js"
		if cfg.URL != "" {
			src = base + "/tracker.js"
		}
		return tracker{tags: `<script src="` + html.EscapeString(src) + `" data-site="` + id + `" defer></script>`}, true
	case "plausible":
		src := "https://plausible.io/js/script.js"
		if cfg.URL != "" {
			src = base + "/js/script.js"
		}
		return tracker{tags: `<script defer data-domain="` + id + `" src="` + html.EscapeString(src) + `"></script>`}, true
	case "umami":
		return tracker{tags: `<script defer src="` + html.EscapeString(base) + `/script.js" data-website-id="` + id + `"></script>`}, true
	case "simple":
		return tracker{tags: `<script async defer src="https://scripts.simpleanalyticscdn.com/latest.js"></script>`}, true
	case "cloudflare":
		return tracker{tags: `<script defer src="https://static.cloudflareinsights.com/beacon.min.js" data-cf-beacon='{"token": "` + id + `"}'></script>`}, true
	default:
		return tracker{}, false
	}
}

func trackingMarkup(cfg config.TrackingConfig) template.HTML {
	t, ok := trackerFor(cfg)
	if !ok {
		return ""
	}
	if t.body != "" {
		t.tags += `<script async src="/server/tracking.js"></script>`
	}
	return template.HTML(t.tags)
}

func TrackingScript() template.HTML {
	cfg := config.GetApplicationConfig()
	if cfg == nil {
		return ""
	}
	return trackingMarkup(cfg.Server.Tracking)
}

func trackingScriptBody(cfg config.TrackingConfig) string {
	t, ok := trackerFor(cfg)
	if !ok {
		return ""
	}
	return t.body
}

func TrackingScriptBody() string {
	cfg := config.GetApplicationConfig()
	if cfg == nil {
		return ""
	}
	return trackingScriptBody(cfg.Server.Tracking)
}

func TrackingNoscript() template.HTML {
	cfg := config.GetApplicationConfig()
	if cfg == nil || cfg.Server.Tracking.Type != "simple" {
		return ""
	}
	return trackingNoscriptMarkup()
}

func trackingNoscriptMarkup() template.HTML {
	return template.HTML(`<noscript><img src="https://queue.simpleanalyticscdn.com/noscript.gif" alt="" referrerpolicy="no-referrer-when-downgrade"></noscript>`)
}

func (s *Server) handleTrackingScript(w http.ResponseWriter, r *http.Request) {
	s.configMu.RLock()
	cfg := s.config
	var tracking config.TrackingConfig
	if cfg != nil {
		tracking = cfg.Server.Tracking
	}
	s.configMu.RUnlock()
	if cfg == nil || !canLoadAnalytics(r, cfg) || s.isTorRequest(r) || s.isI2PRequest(r) {
		http.NotFound(w, r)
		return
	}
	body := trackingScriptBody(tracking)
	if body == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}
