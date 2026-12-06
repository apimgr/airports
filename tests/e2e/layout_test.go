//go:build e2e

package e2e

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

//go:embed vendor/axe.min.js
var axeAssets embed.FS

type layoutViewport struct {
	name   string
	width  int64
	height int64
}

type layoutReport struct {
	Width         int      `json:"width"`
	ScrollWidth   int      `json:"scrollWidth"`
	Outside       []string `json:"outside"`
	OverflowNodes []string `json:"overflowNodes"`
	GraphiQLBoxes []string `json:"graphiqlBoxes"`
	Unlabeled     []string `json:"unlabeled"`
	EmptySelects  int      `json:"emptySelects"`
	H1Count       int      `json:"h1Count"`
	RepeatedHeads []string `json:"repeatedHeadings"`
	SmallTargets  []string `json:"smallTargets"`
	RawText       []string `json:"rawText"`
	OversizedSVGs []string `json:"oversizedSvgs"`
	BrokenParts   []string `json:"brokenParts"`
	Overlaps      []string `json:"overlaps"`
	TightSections []string `json:"tightSections"`
	MainBelowFold bool     `json:"mainBelowFold"`
	LayoutShift   float64  `json:"layoutShift"`
}

type axeContrastReport struct {
	Violations []struct {
		Help  string `json:"help"`
		Nodes []struct {
			Target         []string `json:"target"`
			FailureSummary string   `json:"failureSummary"`
		} `json:"nodes"`
	} `json:"violations"`
}

func TestLayoutIntegrityAcrossPagesAndViewports(t *testing.T) {
	operatorToken := strings.TrimSpace(os.Getenv("E2E_OPERATOR_TOKEN"))
	if !strings.HasPrefix(operatorToken, "adm_") {
		t.Fatal("E2E_OPERATOR_TOKEN must be provided for protected debug layout checks")
	}
	ctx := browserContextTimeout(t, false, 7*time.Minute)
	stubMapTiles(t, ctx)
	var consoleMu sync.Mutex
	var consoleFailures []string
	chromedp.ListenTarget(ctx, func(event interface{}) {
		message, ok := event.(*cdpruntime.EventConsoleAPICalled)
		if !ok || (message.Type != cdpruntime.APITypeError && message.Type != cdpruntime.APITypeWarning) {
			return
		}
		consoleMu.Lock()
		defer consoleMu.Unlock()
		consoleFailures = append(consoleFailures, string(message.Type))
	})
	t.Cleanup(func() {
		consoleMu.Lock()
		defer consoleMu.Unlock()
		if len(consoleFailures) != 0 {
			t.Errorf("browser console reported errors or warnings: %v", consoleFailures)
		}
	})
	if err := chromedp.Run(ctx, network.Enable(), network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + operatorToken})); err != nil {
		t.Fatalf("prepare authenticated browser session: %v", err)
	}
	pages := []struct {
		name string
		path string
	}{
		{name: "home", path: "/"},
		{name: "root-health", path: "/healthz"},
		{name: "airport-directory", path: "/airports"},
		{name: "airport-search", path: "/airports/search?q=JFK"},
		{name: "nearby-airports", path: "/airports/nearby?lat=40.6413&lon=-73.7781&radius=25"},
		{name: "airport-detail", path: "/airports/KJFK"},
		{name: "statistics", path: "/stats"},
		{name: "geoip", path: "/geoip"},
		{name: "server-about", path: "/server/about"},
		{name: "server-help", path: "/server/help"},
		{name: "server-help-mcp", path: "/server/help/mcp"},
		{name: "server-health", path: "/server/healthz"},
		{name: "server-privacy", path: "/server/privacy"},
		{name: "server-preferences", path: "/server/preferences"},
		{name: "server-preferences-sync", path: "/server/preferences/sync"},
		{name: "server-owner-tokens", path: "/server/preferences/tokens"},
		{name: "server-dpo", path: "/server/dpo"},
		{name: "server-terms", path: "/server/terms"},
		{name: "server-contact", path: "/server/contact"},
		{name: "server-security", path: "/server/security"},
		{name: "server-security-policy", path: "/server/security/policy"},
		{name: "server-security-thanks", path: "/server/security/thanks"},
		{name: "server-security-report", path: "/server/security/report/LAYOUTTEST"},
		{name: "swagger-docs", path: "/server/docs/swagger"},
		{name: "graphql-docs", path: "/server/docs/graphql"},
		{name: "component-gallery", path: "/debug/components?theme=dark&dir=ltr"},
		{name: "not-found", path: "/__layout_test_missing_route__"},
		{name: "internal-server-error", path: "/debug/error500"},
	}
	viewports := []layoutViewport{
		{name: "320x640", width: 320, height: 640},
		{name: "375x812", width: 375, height: 812},
		{name: "390x844", width: 390, height: 844},
		{name: "639x800", width: 639, height: 800},
		{name: "640x800", width: 640, height: 800},
		{name: "767x900", width: 767, height: 900},
		{name: "1023x768", width: 1023, height: 768},
		{name: "768x1024-portrait", width: 768, height: 1024},
		{name: "1279x800", width: 1279, height: 800},
		{name: "1280x800", width: 1280, height: 800},
		{name: "1440x900", width: 1440, height: 900},
		{name: "1920x1080", width: 1920, height: 1080},
		{name: "820x1180", width: 820, height: 1180},
		{name: "1024x768-landscape", width: 1024, height: 768},
	}
	for _, page := range pages {
		page := page
		t.Run(page.name, func(t *testing.T) {
			t.Run("mobile-dark-en", func(t *testing.T) {
				checkPageLayout(t, ctx, page.path, viewports[1], "dark", "en", true)
			})
			if page.name == "home" {
				for _, viewport := range viewports {
					viewport := viewport
					t.Run("responsive-"+viewport.name, func(t *testing.T) {
						checkPageLayout(t, ctx, page.path, viewport, "dark", "en", false)
					})
				}
				for _, choice := range []struct{ theme, language string }{
					{"light", "en"}, {"auto", "en"}, {"dark", "ar"}, {"light", "ar"},
				} {
					choice := choice
					t.Run(choice.theme+"-"+choice.language, func(t *testing.T) {
						checkPageLayout(t, ctx, page.path, viewports[1], choice.theme, choice.language, choice.theme != "auto")
					})
				}
			}
			if page.name == "server-owner-tokens" || page.name == "swagger-docs" || page.name == "graphql-docs" {
				t.Run("light-theme", func(t *testing.T) {
					checkPageLayout(t, ctx, page.path, viewports[1], "light", "en", true)
				})
				t.Run("rtl", func(t *testing.T) {
					checkPageLayout(t, ctx, page.path, viewports[1], "dark", "ar", false)
				})
			}
		})
	}
}

func TestLayoutStressContentAndDeclaredComponentSizes(t *testing.T) {
	ctx := browserContext(t, false)
	if err := chromedp.Run(ctx, network.Enable(), network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + strings.TrimSpace(os.Getenv("E2E_OPERATOR_TOKEN"))}), emulation.SetDeviceMetricsOverride(320, 640, 1, false), chromedp.Navigate(baseURL(t)+"/debug/components?theme=dark&dir=ltr"), chromedp.Sleep(500*time.Millisecond)); err != nil {
		t.Fatalf("open component gallery for stress checks: %v", err)
	}
	var result struct {
		MissingSizes  []string `json:"missingSizes"`
		ShortSizes    []string `json:"shortSizes"`
		Overflow      int      `json:"overflow"`
		OverflowNodes []string `json:"overflowNodes"`
		Lists         []int    `json:"lists"`
		LongValues    []int    `json:"longValues"`
	}
	script := `(() => {
  const root = getComputedStyle(document.documentElement);
  const checks = [
    ['button', ['.btn.btn-sm', '.btn:not(.btn-sm):not(.btn-lg):not(.btn-xl)', '.btn.btn-lg', '.btn.btn-xl']],
    ['input', ['.input.input-sm', '.input:not(.input-sm):not(.input-lg)', '.input.input-lg']],
    ['toggle', ['.toggle-sm .toggle-track', '.toggle:not(.toggle-sm):not(.toggle-lg) .toggle-track', '.toggle-lg .toggle-track']],
    ['tile', ['.tile.tile-sm', '.tile:not(.tile-sm):not(.tile-lg):not(.tile-xl)', '.tile.tile-lg', '.tile.tile-xl']],
    ['badge', ['.badge.badge-sm', '.badge:not(.badge-sm):not(.badge-lg)', '.badge.badge-lg']]
  ];
  const missingSizes = [], shortSizes = [];
  for (const [name, selectors] of checks) for (const [index, selector] of selectors.entries()) {
    const size = ['sm', 'md', 'lg', 'xl'][index];
    const element = document.querySelector(selector);
    if (!element) { missingSizes.push(name + ':' + size); continue; }
    const rect = element.getBoundingClientRect();
    const expected = parseFloat(getComputedStyle(element).minBlockSize);
    if (rect.width <= 0 || rect.height <= 0 || (Number.isFinite(expected) && rect.height + 1 < expected)) shortSizes.push(name + ':' + size + ':' + Math.round(rect.height));
  }
  const main = document.querySelector('main');
  const fixture = document.createElement('section');
  fixture.className = 'section-card';
  const onion = 'a'.repeat(56) + '.onion';
  const token = 't'.repeat(64);
  const name = 'N'.repeat(64);
  const translation = 'Información del aeropuerto y preferencias de navegación '.repeat(6);
  fixture.innerHTML = '<h2>Stress content</h2><dl class="info-list"><dt>Onion</dt><dd class="info-value onion-address"></dd><dt>Token</dt><dd class="info-value api-token"></dd><dt>Name</dt><dd class="info-value"></dd><dt>Translation</dt><dd class="info-value"></dd></dl><ul class="hub-list" data-count="0"></ul><ul class="hub-list" data-count="1"><li class="hub-item">One</li></ul><ul class="hub-list" data-count="25"></ul>';
  const values = fixture.querySelectorAll('dd');
  values[0].textContent = onion; values[1].textContent = token; values[2].textContent = name; values[3].textContent = translation;
  const largest = fixture.querySelector('[data-count="25"]');
  for (let index = 0; index < 25; index++) { const item = document.createElement('li'); item.className = 'hub-item'; item.textContent = 'Airport ' + String(index + 1).padStart(2, '0') + ' · ' + name; largest.append(item); }
  main.append(fixture);
  document.documentElement.style.fontSize = '200%';
  const lists = Array.from(fixture.querySelectorAll('[data-count]')).map(list => list.children.length);
  const longValues = [onion.length, token.length, name.length, translation.length];
  const overflow = Math.max(document.documentElement.scrollWidth, document.body.scrollWidth) - innerWidth;
  const overflowNodes = Array.from(document.querySelectorAll('body *')).filter(element => {
    if (element.closest('.visually-hidden')) return false;
    const rect = element.getBoundingClientRect();
    return rect.left < -1 || rect.right > innerWidth + 1 || element.scrollWidth > element.clientWidth + 2;
  }).map(element => element.tagName.toLowerCase() + '.' + String(element.className || '').trim().replace(/\s+/g, '.') + ':' + Math.round(element.getBoundingClientRect().left) + '-' + Math.round(element.getBoundingClientRect().right) + ':' + element.clientWidth + '/' + element.scrollWidth).slice(0, 80);
  return {missingSizes, shortSizes, overflow, overflowNodes, lists, longValues};
})()`
	if err := chromedp.Run(ctx, chromedp.Evaluate(script, &result), chromedp.Evaluate(`new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))`, nil)); err != nil {
		t.Fatalf("run stress content and component size checks: %v", err)
	}
	if len(result.MissingSizes) != 0 || len(result.ShortSizes) != 0 || result.Overflow > 1 || fmt.Sprint(result.Lists) != "[0 1 25]" || len(result.LongValues) != 4 || result.LongValues[0] != 62 || result.LongValues[1] != 64 || result.LongValues[2] != 64 || result.LongValues[3] < 300 {
		t.Errorf("stress content or component sizes failed: %+v", result)
	}
}

func TestComponentGalleryStatesAndModalBehavior(t *testing.T) {
	token := strings.TrimSpace(os.Getenv("E2E_OPERATOR_TOKEN"))
	ctx := browserContext(t, false)
	if err := chromedp.Run(ctx, network.Enable(), network.SetExtraHTTPHeaders(network.Headers{"Authorization": "Bearer " + token}), emulation.SetDeviceMetricsOverride(1280, 800, 1, false)); err != nil {
		t.Fatalf("prepare gallery browser: %v", err)
	}
	page := navigate(t, ctx, "/debug/components?theme=light&dir=rtl")
	if !strings.Contains(page, "aria-labelledby=\"gallery-buttons\"") || !strings.Contains(page, "tile-xl") {
		t.Fatal("component gallery is missing shared component states or the largest tile size")
	}
	var counts map[string]int
	if err := chromedp.Run(ctx, chromedp.Evaluate(`(() => ({buttons: document.querySelectorAll('.btn-primary').length, inputs: document.querySelectorAll('.input').length, toggles: document.querySelectorAll('.toggle-track').length, tiles: document.querySelectorAll('.tile').length, badges: document.querySelectorAll('.badge').length}))()`, &counts)); err != nil {
		t.Fatal(err)
	}
	var direction string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.documentElement.dir`, &direction)); err != nil {
		t.Fatal(err)
	}
	if counts["buttons"] < 25 || counts["inputs"] < 20 || counts["toggles"] < 15 || counts["tiles"] < 20 || counts["badges"] < 15 || direction != "rtl" {
		t.Fatalf("gallery lacks state/size coverage: %v", counts)
	}
	if err := chromedp.Run(ctx, chromedp.Click("[data-js-gallery-modal-open]")); err != nil {
		t.Fatalf("open modal sample: %v", err)
	}
	var modalOpen bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('dialog[aria-labelledby="gallery-modal-title"]').matches(':modal')`, &modalOpen)); err != nil || !modalOpen {
		t.Fatalf("gallery dialog did not open as a modal with a focus trap (open=%t err=%v)", modalOpen, err)
	}
	if err := chromedp.Run(ctx, chromedp.KeyEvent("\t")); err != nil {
		t.Fatalf("tab through modal sample: %v", err)
	}
	var focusTrapped bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('dialog[aria-labelledby="gallery-modal-title"]').contains(document.activeElement)`, &focusTrapped)); err != nil || !focusTrapped {
		t.Fatalf("tab focus escaped the open modal (trapped=%t err=%v)", focusTrapped, err)
	}
	if err := chromedp.Run(ctx, chromedp.Click(`dialog[aria-labelledby="gallery-modal-title"] button[type="submit"]`)); err != nil {
		t.Fatalf("close modal sample: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.Click(`[popovertarget="gallery-popover"]`)); err != nil {
		t.Fatalf("open popover sample: %v", err)
	}
	var popoverOpen bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.getElementById('gallery-popover').matches(':popover-open')`, &popoverOpen)); err != nil || !popoverOpen {
		t.Fatalf("gallery popover did not open (open=%t err=%v)", popoverOpen, err)
	}
}

func checkPageLayout(t *testing.T, ctx context.Context, path string, viewport layoutViewport, theme, language string, checkContrast bool) {
	t.Helper()
	base := baseURL(t)
	preferences := acceptedPreferencesCookie()
	operations := []chromedp.Action{
		emulation.SetDeviceMetricsOverride(viewport.width, viewport.height, 1, false),
		network.SetCookie(preferences.Name, preferences.Value).WithURL(base).WithPath("/"),
		network.SetCookie("theme", theme).WithURL(base).WithPath("/"),
		network.SetCookie("lang", language).WithURL(base).WithPath("/"),
	}
	pagePath := path
	if strings.HasPrefix(path, "/debug/components?") {
		pagePath = strings.TrimSuffix(path, "&dir=ltr") + "&dir=" + map[bool]string{true: "rtl", false: "ltr"}[language == "ar"]
		pagePath = strings.Replace(pagePath, "theme=dark", "theme="+theme, 1)
	}
	operations = append(operations, chromedp.Navigate(base+pagePath), chromedp.Evaluate(`new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(resolve, 350))))`, nil))
	var report layoutReport
	operations = append(operations, chromedp.Evaluate(`(() => {
  const visible = element => {
    const style = getComputedStyle(element);
    return style.display !== 'none' && style.visibility !== 'hidden' && element.getClientRects().length > 0 && !element.closest('.visually-hidden');
  };
  document.documentElement.style.setProperty('overflow-x', 'visible', 'important');
  document.body.style.setProperty('overflow-x', 'visible', 'important');
  const outside = [];
  const overflowNodes = [];
  const graphiqlBoxes = [];
  for (const element of document.querySelectorAll('body *')) {
    if (!visible(element) || (element.matches('.nav-panel') && !document.querySelector('.nav-checkbox')?.checked)) continue;
    const scrollContainer = element.closest('.table-wrapper,.code-block,.CodeMirror,.CodeMirror-scroll');
    if (scrollContainer && scrollContainer !== element) continue;
    const rect = element.getBoundingClientRect();
    if (rect.left < -1 || rect.right > innerWidth + 1) outside.push(element.tagName.toLowerCase() + '.' + String(element.className || '').trim().replace(/\s+/g, '.') + ':' + Math.round(rect.left) + '-' + Math.round(rect.right) + ':' + element.textContent.trim().slice(0, 24));
    if (element.scrollWidth > element.clientWidth + 2) overflowNodes.push(element.tagName.toLowerCase() + '.' + String(element.className || '').trim().replace(/\s+/g, '.') + ':' + element.clientWidth + '/' + element.scrollWidth);
  }
  for (const element of document.querySelectorAll('#graphiql,.graphiql-container,.graphiql-main,.graphiql-sessions,.graphiql-session,.graphiql-editors,.graphiql-query-editor,.graphiql-editor-tools,.graphiql-editor-tool,.CodeMirror')) {
    const rect = element.getBoundingClientRect();
    const style = getComputedStyle(element);
    graphiqlBoxes.push(element.className + '@' + Math.round(rect.left) + ',' + Math.round(rect.top) + '-' + Math.round(rect.right) + ',' + Math.round(rect.bottom) + ':' + style.display + '/' + style.flex + '/' + style.minBlockSize);
  }
  const unlabeled = Array.from(document.querySelectorAll('input:not([type="hidden"]), select, textarea:not([aria-hidden="true"])')).filter(element => visible(element) && !Array.from(element.labels || []).some(label => label.textContent.trim()) && !element.getAttribute('aria-label') && !element.getAttribute('aria-labelledby')).map(element => element.outerHTML.slice(0, 160));
  const emptySelects = Array.from(document.querySelectorAll('select')).filter(select => select.options.length === 0).length;
  const h1Count = Array.from(document.querySelectorAll('h1')).filter(visible).length;
  const targetMin = innerWidth < 768 ? 44 : 24;
  const smallTargets = Array.from(document.querySelectorAll('a[href], button, input:not([type="hidden"]):not([type="checkbox"]):not([type="radio"]), select, textarea:not([aria-hidden="true"]), [role="textbox"], [role="switch"], [role="radio"], [role="checkbox"], [role="tab"]')).filter(visible).map(element => element.matches('input[type="checkbox"],input[type="radio"],[role="switch"],[role="radio"]') ? (element.closest('label') || element) : element).map(element => ({element, rect: element.getBoundingClientRect()})).filter(({rect}) => rect.width < targetMin || rect.height < targetMin).map(({element, rect}) => element.tagName.toLowerCase() + '.' + String(element.className || '').trim().replace(/\s+/g, '.') + ':' + Math.round(rect.width) + 'x' + Math.round(rect.height));
  const headingCounts = new Map();
  for (const heading of document.querySelectorAll('h1,h2,h3,h4,h5,h6')) { const text = heading.innerText.trim().replace(/\s+/g, ' '); if (text) headingCounts.set(text, (headingCounts.get(text) || 0) + 1); }
  const repeatedHeadings = Array.from(headingCounts).filter(([, count]) => count > 1).map(([text]) => text).slice(0, 8);
  const prose = document.body.cloneNode(true);
  prose.querySelectorAll('pre,code').forEach(element => element.remove());
  const rawText = (prose.innerText.match(/(?:^[a-z0-9_]+(?:\.[a-z0-9_]+)+$|undefined|null|NaN|\[object Object\]|\{\{|\}\}|\bTODO\b)/gim) || []).filter(value => !/^(?:\d{1,3}\.){3}\d{1,3}$/.test(value)).slice(0, 8);
  const iconSizeProbe = document.createElement('div');
  iconSizeProbe.style.cssText = 'position:absolute;inline-size:var(--icon-hero);block-size:var(--icon-hero)';
  document.body.append(iconSizeProbe);
  const heroIconSize = iconSizeProbe.getBoundingClientRect().width;
  iconSizeProbe.remove();
  const oversizedSvgs = Array.from(document.querySelectorAll('svg')).filter(svg => !svg.closest('.illustration') && (svg.getBoundingClientRect().width > heroIconSize || svg.getBoundingClientRect().height > heroIconSize)).map(svg => svg.outerHTML.slice(0, 120));
  const brokenParts = [];
  for (const control of document.querySelectorAll('.toggle-track, .tile, [role="switch"], [role="radio"], [role="tab"]')) {
    if (!visible(control)) continue;
    const rect = control.getBoundingClientRect();
    const parent = control.matches('.tile') ? control.parentElement : control.closest('.toggle, [role="radiogroup"], [role="tablist"]') || control.parentElement;
    const bounds = parent.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0 || rect.left < bounds.left - 1 || rect.right > bounds.right + 1 || rect.top < bounds.top - 1 || rect.bottom > bounds.bottom + 1) brokenParts.push(control.outerHTML.slice(0, 120));
  }
  const textBoxes = Array.from(document.querySelectorAll('h1,h2,h3,h4,p,li,a[href],button,label,td,th,dt,dd,input:not([type="hidden"]),select,textarea:not([aria-hidden="true"]),[role="textbox"],[role="switch"],[role="radio"],[role="checkbox"],[role="tab"]')).filter(visible).filter(element => !element.closest('dialog:modal,[popover]:popover-open,.toast,.nav-panel'));
  const overlaps = [];
  for (let left = 0; left < textBoxes.length; left++) for (let right = left + 1; right < textBoxes.length; right++) {
    const first = textBoxes[left], second = textBoxes[right];
    if (first.contains(second) || second.contains(first)) continue;
    const a = first.getBoundingClientRect(), b = second.getBoundingClientRect();
    if (Math.min(a.right,b.right) - Math.max(a.left,b.left) > 1 && Math.min(a.bottom,b.bottom) - Math.max(a.top,b.top) > 1) overlaps.push(first.tagName.toLowerCase() + '.' + String(first.className || '') + '@' + Math.round(a.left) + ',' + Math.round(a.top) + '-' + Math.round(a.right) + ',' + Math.round(a.bottom) + ' / ' + second.tagName.toLowerCase() + '.' + String(second.className || '') + '@' + Math.round(b.left) + ',' + Math.round(b.top) + '-' + Math.round(b.right) + ',' + Math.round(b.bottom));
  }
  const tightSections = [];
  for (const parent of document.querySelectorAll('main, .container')) {
    const blocks = Array.from(parent.children).filter(element => element.matches('.section-card,.form-actions'));
    for (let index = 1; index < blocks.length; index++) {
      const previous = blocks[index - 1].getBoundingClientRect(), next = blocks[index].getBoundingClientRect();
      if (Math.min(previous.right,next.right) - Math.max(previous.left,next.left) > 0 && next.top >= previous.bottom && next.top - previous.bottom < 23) tightSections.push(blocks[index - 1].className + ' -> ' + blocks[index].className);
    }
  }
  const mainHeading = document.querySelector('main h1');
  const mainBelowFold = !mainHeading || mainHeading.getBoundingClientRect().top >= innerHeight;
  const shifts = performance.getEntriesByType('layout-shift').filter(entry => !entry.hadRecentInput).reduce((total, entry) => total + entry.value, 0);
  return {width: innerWidth, scrollWidth: document.documentElement.scrollWidth, outside: [...new Set(outside)].slice(0, 12), overflowNodes: [...new Set(overflowNodes)].slice(0, 12), graphiqlBoxes: graphiqlBoxes.slice(0, 20), unlabeled: unlabeled.slice(0, 8), emptySelects, h1Count, repeatedHeadings, smallTargets: smallTargets.slice(0, 8), rawText, oversizedSvgs: oversizedSvgs.slice(0, 8), brokenParts: brokenParts.slice(0, 8), overlaps: overlaps.slice(0, 8), tightSections: tightSections.slice(0, 8), mainBelowFold, layoutShift: shifts};
})()`, &report))
	if err := chromedp.Run(ctx, operations...); err != nil {
		t.Fatalf("layout check %s at %s theme=%s lang=%s: %v", path, viewport.name, theme, language, err)
	}
	if report.ScrollWidth > report.Width || len(report.Outside) != 0 || len(report.Unlabeled) != 0 || report.EmptySelects != 0 || report.H1Count != 1 || len(report.RepeatedHeads) != 0 || len(report.RawText) != 0 || len(report.OversizedSVGs) != 0 || len(report.BrokenParts) != 0 || len(report.Overlaps) != 0 || len(report.TightSections) != 0 || report.MainBelowFold || report.LayoutShift >= 0.1 {
		t.Errorf("layout contract failed for %s at %s theme=%s lang=%s: %+v", path, viewport.name, theme, language, report)
	}
	if len(report.SmallTargets) != 0 {
		targetSize := "24x24"
		if viewport.width < 768 {
			targetSize = "44x44"
		}
		t.Errorf("interactive targets are smaller than %s at %s on %s: %v", targetSize, viewport.name, path, report.SmallTargets)
	}
	if checkContrast {
		assertPageContrast(t, ctx)
	}
}

func assertPageContrast(t *testing.T, ctx context.Context) {
	t.Helper()
	script, err := axeAssets.ReadFile("vendor/axe.min.js")
	if err != nil {
		t.Fatalf("read vendored axe-core: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(string(script), nil)); err != nil {
		t.Fatalf("inject vendored axe-core: %v", err)
	}
	var report axeContrastReport
	err = chromedp.Run(ctx, chromedp.Evaluate(`axe.run(document, {runOnly: {type: 'rule', values: ['color-contrast']}}).then(result => ({violations: result.violations.map(violation => ({help: violation.help, nodes: violation.nodes.map(node => ({target: node.target, failureSummary: node.failureSummary}))}))}))`, &report, func(params *cdpruntime.EvaluateParams) *cdpruntime.EvaluateParams {
		return params.WithAwaitPromise(true)
	}))
	if err != nil {
		t.Fatalf("run axe-core color-contrast check: %v", err)
	}
	if len(report.Violations) != 0 {
		encoded, _ := json.Marshal(report.Violations)
		t.Errorf("axe-core found color-contrast violations: %s", encoded)
	}
}

func browserContextTimeout(t *testing.T, noJS bool, timeout time.Duration) context.Context {
	t.Helper()
	options := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.NoSandbox, chromedp.DisableGPU, chromedp.Flag("unsafely-treat-insecure-origin-as-secure", baseURL(t)))
	if browser := os.Getenv("CHROME_BIN"); browser != "" {
		options = append(options, chromedp.ExecPath(browser))
	}
	allocator, cancelAllocator := chromedp.NewExecAllocator(t.Context(), options...)
	ctx, cancelBrowser := chromedp.NewContext(allocator)
	ctx, cancelTimeout := context.WithTimeout(ctx, timeout)
	t.Cleanup(func() {
		cancelTimeout()
		cancelBrowser()
		cancelAllocator()
	})
	if noJS {
		if err := chromedp.Run(ctx, emulation.SetScriptExecutionDisabled(true)); err != nil {
			t.Fatalf("disable JavaScript: %v", err)
		}
	}
	return ctx
}
