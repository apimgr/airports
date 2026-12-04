package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	cssparser "github.com/tdewolff/parse/v2/css"
)

var cssIDSelector = regexp.MustCompile(`#[\pL_][\pL\pN_-]*`)
var cssBareElementDescendant = regexp.MustCompile(`\.[a-zA-Z_][\w-]*(?:[.#:\[][\w-]*)*\s+([a-z][a-z0-9-]*)\s*$`)
var cssTypeSelector = regexp.MustCompile(`(?:^|[\s>+~,])([a-zA-Z][a-zA-Z0-9-]*)`)
var cssAttributeOrPseudo = regexp.MustCompile(`\[[^\]]*\]|:{1,2}[\w-]+(?:\([^)]*\))?`)
var cssPhysicalProperty = regexp.MustCompile(`^(?:left|right|top|bottom|margin-(?:left|right|top|bottom)|padding-(?:left|right|top|bottom)|inset-(?:left|right|top|bottom)|border-(?:left|right|top|bottom)(?:-.+)?|float)$`)
var cssLiteralColor = regexp.MustCompile(`(?i)(#[0-9a-f]{3,8}\b|\b(?:rgb|rgba|hsl|hsla)\s*\()|(?:^|\s)(?:red|blue|green|black|white|gray|grey|purple|orange|yellow)(?:\s|$)`)
var cssClassName = regexp.MustCompile(`\.([a-zA-Z_][a-zA-Z0-9_-]*)`)

func TestEmbeddedStylesheetsParseAndFollowCascadeLayers(t *testing.T) {
	classCatalog := loadCSSClassCatalog(t)
	err := fs.WalkDir(staticFS, "static", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(path), ".css") {
			return nil
		}
		contents, err := staticFS.ReadFile(path)
		if err != nil {
			return err
		}
		if violations := lintCSS(contents, strings.HasPrefix(path, "static/css/"), classCatalog); len(violations) != 0 {
			t.Errorf("%s: %s", path, strings.Join(violations, "; "))
		}
		if path == "static/css/common.css" && !strings.HasPrefix(string(contents), "@layer reset, tokens, base, components, pages, utilities;") {
			t.Errorf("%s does not begin with the required cascade layer order", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded stylesheets: %v", err)
	}
}

func TestEmbeddedTemplatesUseStyledCatalogClasses(t *testing.T) {
	classCatalog := loadCSSClassCatalog(t)
	styledClasses := make(map[string]struct{})
	for _, path := range []string{"static/css/common.css", "static/css/components.css", "static/css/public.css"} {
		contents, err := staticFS.ReadFile(path)
		if err != nil {
			t.Fatalf("read project stylesheet %s: %v", path, err)
		}
		for _, match := range cssClassName.FindAllSubmatch(contents, -1) {
			styledClasses[string(match[1])] = struct{}{}
		}
	}
	templateDirectives := regexp.MustCompile(`(?s){{.*?}}`)
	classAttributes := regexp.MustCompile(`\bclass\s*=\s*"([^"]*)"`)
	classToken := regexp.MustCompile(`^[A-Za-z_](?:[A-Za-z0-9_-]*[A-Za-z0-9_])?$`)
	err := fs.WalkDir(templateFS, "template", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".tmpl") {
			return nil
		}
		contents, err := templateFS.ReadFile(path)
		if err != nil {
			return err
		}
		staticMarkup := templateDirectives.ReplaceAll(contents, []byte(" "))
		for _, attribute := range classAttributes.FindAllSubmatch(staticMarkup, -1) {
			staticClasses := attribute[1]
			classes := strings.Fields(string(staticClasses))
			for index, class := range classes {
				if !classToken.MatchString(class) {
					continue
				}
				if !isCatalogedCSSClass(class, classCatalog) {
					t.Errorf("%s uses uncataloged class %q", path, class)
					continue
				}
				if strings.HasPrefix(class, "page-") {
					continue
				}
				if _, ok := styledClasses[class]; !ok {
					if hasStyledDynamicClassSuffix(classes, index, class, classCatalog, styledClasses) {
						continue
					}
					t.Errorf("%s uses class %q with no project stylesheet rule", path, class)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded templates: %v", err)
	}
}

func hasStyledDynamicClassSuffix(classes []string, index int, class string, catalog, styles map[string]struct{}) bool {
	for _, prefix := range classes[:index] {
		if !strings.HasSuffix(prefix, "-") {
			continue
		}
		composed := prefix + class
		if _, ok := catalog[composed]; !ok {
			continue
		}
		if _, ok := styles[composed]; ok {
			return true
		}
	}
	return false
}

func TestHiddenGeoIPResultsStayHiddenDespiteComponentDisplay(t *testing.T) {
	contents, err := staticFS.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read component stylesheet: %v", err)
	}
	if !strings.Contains(string(contents), ".result-container[hidden]") || !strings.Contains(string(contents), ".error-container[hidden]") {
		t.Fatal("hidden GeoIP containers need component-layer overrides for their display rules")
	}
}

func lintCSS(source []byte, enforceArchitecture bool, catalogs ...map[string]struct{}) []string {
	parser := cssparser.NewParser(parse.NewInputBytes(source), false)
	var violations []string
	layerStack := make([]string, 0, 4)
	layerDepth := 0
	for {
		grammar, _, data := parser.Next()
		if grammar == cssparser.ErrorGrammar {
			if parser.HasParseError() {
				violations = append(violations, parser.Err().Error())
			}
			break
		}
		if !enforceArchitecture {
			continue
		}
		switch grammar {
		case cssparser.BeginAtRuleGrammar:
			layerName := ""
			if strings.EqualFold(strings.TrimSpace(string(data)), "@layer") {
				layerName = strings.TrimSpace(cssTokensText(parser.Values()))
				layerStack = append(layerStack, "@layer:"+layerName)
				layerDepth++
			} else {
				layerName = "@at:" + strings.TrimSpace(string(data)+" "+cssTokensText(parser.Values()))
				layerStack = append(layerStack, layerName)
			}
		case cssparser.EndAtRuleGrammar:
			if len(layerStack) > 0 {
				last := len(layerStack) - 1
				if strings.HasPrefix(layerStack[last], "@layer:") {
					layerDepth--
				}
				layerStack = layerStack[:last]
			}
		case cssparser.BeginRulesetGrammar:
			if layerDepth == 0 {
				violations = append(violations, "ruleset outside a cascade layer")
			}
			selector := cssTokensText(parser.Values())
			for _, part := range splitCSSSelectorList(selector) {
				if len(catalogs) > 0 && catalogs[0] != nil {
					for _, class := range cssClassName.FindAllStringSubmatch(part, -1) {
						if !isCatalogedCSSClass(class[1], catalogs[0]) {
							violations = append(violations, "uncataloged class selector ."+class[1])
						}
					}
				}
				if cssIDSelector.MatchString(stripCSSAttributes(part)) {
					violations = append(violations, "ID selector "+part)
				}
				if match := cssBareElementDescendant.FindStringSubmatch(strings.TrimSpace(part)); match != nil &&
					!strings.Contains(" dt dd th td input label ", " "+match[1]+" ") {
					violations = append(violations, "bare element descendant selector "+strings.TrimSpace(part))
				}
				if strings.Contains(strings.Join(layerStack, " "), "@layer:components") && specificityExceeds(cssSpecificity(part), [3]int{0, 4, 1}) {
					violations = append(violations, "component selector exceeds specificity (0,4,1): "+part)
				}
			}
		case cssparser.DeclarationGrammar, cssparser.CustomPropertyGrammar:
			property := strings.ToLower(strings.TrimSpace(string(data)))
			declaration := strings.ToLower(cssTokensText(parser.Values()))
			activeRules := strings.Join(strings.Fields(strings.Join(layerStack, " ")), " ")
			inTokens := strings.Contains(activeRules, "@layer:tokens")
			inReset := strings.Contains(activeRules, "@layer:reset")
			inPrint := strings.Contains(activeRules, "@media print")
			if cssPhysicalProperty.MatchString(property) {
				if property == "float" {
					if declaration == "left" || declaration == "right" {
						violations = append(violations, "physical property "+property+": "+declaration)
					}
				} else {
					violations = append(violations, "physical property "+property)
				}
			}
			if !inTokens && !inReset && isTokenBoundCSSProperty(property) && !strings.Contains(declaration, "var(") && !strings.Contains(declaration, "env(") && declaration != "auto" {
				violations = append(violations, "literal value for token-bound property "+property+": "+declaration)
			}
			if !inTokens && cssLiteralColor.MatchString(declaration) && !strings.Contains(declaration, "var(") {
				violations = append(violations, "literal color outside tokens: "+property+": "+declaration)
			}
			if strings.Contains(declaration, "!important") &&
				(!inPrint || !strings.Contains(activeRules, "@layer:utilities")) {
				violations = append(violations, "!important declaration outside print utilities: "+declaration+" in "+activeRules)
			}
		}
	}
	return uniqueStrings(violations)
}

func loadCSSClassCatalog(t *testing.T) map[string]struct{} {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate CSS conformance test source")
	}
	projectRoot := filepath.Join(filepath.Dir(sourceFile), "..", "..")
	catalog := make(map[string]struct{})
	for _, name := range []string{"AI.md", "IDEA.md"} {
		contents, err := os.ReadFile(filepath.Join(projectRoot, name))
		if err != nil {
			t.Fatalf("read %s for CSS class catalog: %v", name, err)
		}
		for _, match := range cssClassName.FindAllSubmatch(contents, -1) {
			catalog[string(match[1])] = struct{}{}
		}
	}
	for _, class := range []string{"theme-dark", "theme-light", "theme-auto"} {
		catalog[class] = struct{}{}
	}
	for component, variants := range map[string]string{
		"btn":         "primary secondary danger ghost icon",
		"alert":       "info success warning error",
		"badge":       "ok warning error info neutral",
		"site-banner": "info warning error success",
		"toast":       "success info warning error",
	} {
		for _, variant := range strings.Fields(variants) {
			catalog[component+"-"+variant] = struct{}{}
		}
	}
	for component, sizes := range map[string]string{
		"btn": "sm lg xl", "input": "sm lg", "toggle": "sm lg", "tile": "sm lg xl",
		"badge": "sm lg", "data-table": "sm", "icon": "sm lg xl hero", "empty-state": "lg xl",
	} {
		for _, size := range strings.Fields(sizes) {
			catalog[component+"-"+size] = struct{}{}
		}
	}
	return catalog
}

func isCatalogedCSSClass(class string, catalog map[string]struct{}) bool {
	if _, ok := catalog[class]; ok {
		return true
	}
	if strings.HasPrefix(class, "page-") {
		return true
	}
	for prefix, steps := range map[string]string{"mt-": "0 1 2 3 4 6 8", "mb-": "0 1 2 3 4 6 8", "gap-": "1 2 3 4 6"} {
		if strings.HasPrefix(class, prefix) && strings.Contains(" "+steps+" ", " "+strings.TrimPrefix(class, prefix)+" ") {
			return true
		}
	}
	return false
}

func isTokenBoundCSSProperty(property string) bool {
	return property == "font-size" || strings.HasPrefix(property, "margin") || strings.HasPrefix(property, "padding") ||
		property == "gap" || property == "row-gap" || property == "column-gap" || strings.Contains(property, "border-radius")
}

func cssTokensText(tokens []cssparser.Token) string {
	var builder strings.Builder
	for _, token := range tokens {
		builder.Write(token.Data)
	}
	return builder.String()
}

func cssSpecificity(selector string) [3]int {
	var specificity [3]int
	selector = regexp.MustCompile(`:where\([^)]*\)`).ReplaceAllString(selector, "")
	specificity[0] = len(cssIDSelector.FindAllString(stripCSSAttributes(selector), -1))
	specificity[1] += strings.Count(selector, "[") + strings.Count(selector, ".")
	selector = regexp.MustCompile(`:(?:not|is|has)\(`).ReplaceAllString(selector, "(")
	for index, r := range selector {
		if r == ':' && (index+1 >= len(selector) || selector[index+1] != ':') {
			specificity[1]++
		} else if r == ':' && index+1 < len(selector) && selector[index+1] == ':' {
			specificity[2]++
		}
	}
	selector = cssAttributeOrPseudo.ReplaceAllString(selector, " ")
	for _, match := range cssTypeSelector.FindAllStringSubmatch(selector, -1) {
		if match[1] != "*" {
			specificity[2]++
		}
	}
	return specificity
}

func splitCSSSelectorList(selector string) []string {
	var selectors []string
	start, brackets, parentheses := 0, 0, 0
	quote := byte(0)
	for index := 0; index < len(selector); index++ {
		char := selector[index]
		if quote != 0 {
			if char == quote && (index == 0 || selector[index-1] != '\\') {
				quote = 0
			}
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
		case '[':
			brackets++
		case ']':
			brackets--
		case '(':
			parentheses++
		case ')':
			parentheses--
		case ',':
			if brackets == 0 && parentheses == 0 {
				selectors = append(selectors, strings.TrimSpace(selector[start:index]))
				start = index + 1
			}
		}
	}
	return append(selectors, strings.TrimSpace(selector[start:]))
}

func stripCSSAttributes(selector string) string {
	var result strings.Builder
	depth := 0
	quote := byte(0)
	for index := 0; index < len(selector); index++ {
		char := selector[index]
		if depth > 0 {
			if quote != 0 {
				if char == quote && (index == 0 || selector[index-1] != '\\') {
					quote = 0
				}
			} else if char == '\'' || char == '"' {
				quote = char
			} else if char == '[' {
				depth++
			} else if char == ']' {
				depth--
			}
			continue
		}
		if char == '[' {
			depth = 1
			continue
		}
		result.WriteByte(char)
	}
	return result.String()
}

func TestCSSLinterRejectsCascadeLayerViolations(t *testing.T) {
	tests := []struct {
		name string
		css  string
	}{
		{name: "unlayered", css: ".sample { color: red; }"},
		{name: "important outside print", css: "@layer components { .sample { color: red !important; } }"},
		{name: "ID selector", css: "@layer components { #sample { color: red; } }"},
		{name: "component specificity", css: "@layer components { .a.a.a.a.a { color: red; } }"},
		{name: "bare element descendant", css: "@layer components { .section-card h2 { color: red; } }"},
		{name: "literal spacing", css: "@layer components { .sample { margin-block: 1rem; } }"},
		{name: "physical property", css: "@layer components { .sample { margin-left: var(--space-2); } }"},
		{name: "literal color", css: "@layer components { .sample { color: #fff; } }"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if violations := lintCSS([]byte(test.css), true); len(violations) == 0 {
				t.Fatal("invalid stylesheet passed CSS conformance lint")
			}
		})
	}
	if violations := lintCSS([]byte("@layer utilities { @media print { .sample { color: red !important; } } }"), true); len(violations) != 0 {
		t.Fatalf("print important exception was rejected: %s", strings.Join(violations, "; "))
	}
}

func specificityExceeds(left, right [3]int) bool {
	for index := range left {
		if left[index] != right[index] {
			return left[index] > right[index]
		}
	}
	return false
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	unique := values[:0]
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
}
