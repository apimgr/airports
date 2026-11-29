package graphql

import (
	"strings"
	"testing"
)

func TestThemeCSSLayersVendoredStylesAndOverrides(t *testing.T) {
	css := ThemeCSS()
	if !strings.HasPrefix(css, `@import url("../../../static/vendor/graphiql/graphiql.min.css") layer(components);`) {
		t.Fatal("theme CSS does not import the vendored stylesheet into the components layer")
	}
	if strings.Contains(css, "@layer") {
		t.Fatal("project GraphiQL theme overrides must be unlayered to override vendored styles")
	}
	if !strings.Contains(css, ".cm-string { color: var(--color-success); }") {
		t.Fatal("GraphiQL string syntax highlighting must use the defined success color token")
	}
}
