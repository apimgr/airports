package swagger

import (
	"strings"
	"testing"
)

func TestThemeCSSLayersVendoredStylesAndOverrides(t *testing.T) {
	css := ThemeCSS()
	if !strings.HasPrefix(css, `@import url("../../../static/vendor/swagger-ui/swagger-ui.css") layer(components);`) {
		t.Fatal("theme CSS does not import the vendored stylesheet into the components layer")
	}
	if strings.Contains(css, "@layer") {
		t.Fatal("project Swagger theme overrides must be unlayered to override vendored styles")
	}
}
