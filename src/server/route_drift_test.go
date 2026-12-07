package server

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	graphqlpkg "github.com/apimgr/airports/src/graphql"
	"github.com/apimgr/airports/src/mode"
	swaggerpkg "github.com/apimgr/airports/src/swagger"
	"github.com/go-chi/chi/v5"
)

func TestAPIRouteDrift(t *testing.T) {
	wasDebugEnabled := mode.IsDebugEnabled()
	mode.SetDebugEnabled(false)
	t.Cleanup(func() { mode.SetDebugEnabled(wasDebugEnabled) })
	server := contactTestServer(t)
	server.setupRouter()

	projectRoutes := readIDEAAPIRoutes(t)
	templateRoutes := readAITemplateAPIRoutes(t)
	expectedSuperset := make(map[string]struct{}, len(templateRoutes)+len(projectRoutes))
	for _, route := range templateRoutes {
		expectedSuperset[route] = struct{}{}
	}
	for _, route := range projectRoutes {
		expectedSuperset[route] = struct{}{}
	}
	debugRoutes := readAIDebugRoutes(t)
	for _, route := range debugRoutes {
		expectedSuperset[route] = struct{}{}
	}
	expectedRouter := make(map[string]struct{}, len(expectedSuperset))
	for route := range expectedSuperset {
		expectedRouter[route] = struct{}{}
	}
	for _, route := range []string{
		"GET /healthz", "GET /metrics", "GET /metrics/prometheus", "GET /metrics/grafana", "GET /metrics/loki",
		"GET /llms.txt", "GET /.well-known/security.txt", "GET /.well-known/llms.txt", "GET /.well-known/pgp-key.asc",
		"GET /api/swagger", "GET /api/healthz", "POST /api/graphql", "GET /api/graphql", "POST /api/mcp", "POST /mcp", "GET /api/autodiscover",
		"GET /api/metrics", "GET /api/metrics/prometheus", "GET /api/metrics/grafana", "GET /api/metrics/loki",
	} {
		expectedSuperset[route] = struct{}{}
	}
	expected := make(map[string]struct{}, len(expectedSuperset))
	for route := range expectedSuperset {
		if strings.HasPrefix(route, "GET /debug/") && (!mode.ShouldShowDebugEndpoints() || (route == "GET /debug/pprof" || strings.Contains(route, "/debug/pprof/")) && !server.config.Server.Debug.Pprof || strings.HasSuffix(route, "/debug/vars") && !server.config.Server.Debug.RuntimeEndpoints) {
			continue
		}
		if (strings.HasPrefix(route, "GET /server/metrics") || strings.HasPrefix(route, "GET /api/metrics")) && !server.config.Server.Metrics.Enabled {
			continue
		}
		if route == "GET /healthz" && !server.config.Server.Healthz.Root.Enabled ||
			strings.HasPrefix(route, "GET /metrics") && strings.HasPrefix(route, "GET /metrics/") && (!server.config.Server.Metrics.Enabled || !server.config.Server.Metrics.Root.Enabled) ||
			route == "GET /metrics" && (!server.config.Server.Metrics.Enabled || !server.config.Server.Metrics.Root.Enabled) ||
			route == "GET /.well-known/pgp-key.asc" && !server.hasPGPKeypair() {
			continue
		}
		expected[route] = struct{}{}
	}
	expectedDocsSuperset := publicDocumentRoutes(expectedSuperset)
	expectedDocs := publicDocumentRoutes(expected)
	expectedRouterServed := make(map[string]struct{}, len(expectedRouter))
	for route := range expectedRouter {
		if _, ok := expected[route]; ok {
			expectedRouterServed[route] = struct{}{}
		}
	}

	registeredDocs := make(map[string]struct{})
	for _, route := range server.openAPIRoutes() {
		registeredDocs[route.Method+" "+route.Path] = struct{}{}
	}
	registeredRouter := make(map[string]struct{})
	apiBase := server.APIBasePath()
	_ = chi.Walk(server.router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(path, apiBase+"/") {
			path = strings.TrimPrefix(path, apiBase)
			registeredRouter[method+" "+path] = struct{}{}
		} else if strings.HasPrefix(path, "/debug/") {
			registeredRouter[method+" "+path] = struct{}{}
		}
		return nil
	})
	supersetRoutes := server.openAPIRouteSuperset()
	spec := swaggerpkg.BuildSpecWithRoutes(Version, server.config.Server.APIVersion, "en", supersetRoutes)
	paths := spec["paths"].(map[string]interface{})
	for _, route := range supersetRoutes {
		if route.MountedWhen == "" {
			continue
		}
		operation := paths[route.Path].(map[string]interface{})[strings.ToLower(route.Method)].(map[string]interface{})
		if operation["x-mounted-when"] != route.MountedWhen {
			t.Errorf("%s %s missing x-mounted-when %q", route.Method, route.Path, route.MountedWhen)
		}
	}
	documentedSuperset := routeSetFromSpec(paths, t)
	registeredSuperset := make(map[string]struct{}, len(supersetRoutes))
	for _, route := range supersetRoutes {
		registeredSuperset[route.Method+" "+route.Path] = struct{}{}
	}
	assertRouteSet(t, "AI.md+IDEA.md public route superset", expectedDocsSuperset, registeredSuperset)
	assertRouteSet(t, "OpenAPI public superset", expectedDocsSuperset, documentedSuperset)
	embedded := swaggerpkg.BuildEmbeddedSpecWithRoutes(Version, server.config.Server.APIVersion, "en", supersetRoutes)
	embeddedPaths := embedded["paths"].(map[string]interface{})
	assertRouteSet(t, "embedded OpenAPI public superset", expectedDocsSuperset, routeSetFromSpec(embeddedPaths, t))
	swaggerpkg.FilterMountedRoutes(embedded, supersetRoutes)
	assertRouteSet(t, "embedded served OpenAPI", expectedDocs, routeSetFromSpec(embeddedPaths, t))
	swaggerpkg.FilterMountedRoutes(spec, supersetRoutes)
	documented := routeSetFromSpec(paths, t)

	assertRouteSet(t, "router API/internal routes", expectedRouterServed, registeredRouter)
	assertRouteSet(t, "registered public docs routes", expectedDocsSuperset, registeredDocs)
	assertRouteSet(t, "OpenAPI mounted public routes", expectedDocs, documented)
}

func TestPageRouteDrift(t *testing.T) {
	server := contactTestServer(t)
	server.setupRouter()

	expected := make(map[string]struct{})
	for _, route := range readIDEAAPageRoutes(t) {
		expected[route] = struct{}{}
	}

	registered := make(map[string]struct{})
	_ = chi.Walk(server.router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(path, "/api/") || path == "/mcp" || isInternalRoutePath(path) {
			return nil
		}
		registered[strings.ToUpper(method)+" "+path] = struct{}{}
		return nil
	})
	assertRouteSubset(t, "IDEA.md project page routes", expected, registered)
}

func assertRouteSubset(t *testing.T, name string, expected, actual map[string]struct{}) {
	t.Helper()
	expected = normalizeRepresentationRoutes(expected)
	actual = normalizeRepresentationRoutes(actual)
	var missing []string
	for route := range expected {
		if _, ok := actual[route]; !ok {
			missing = append(missing, route)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%s are not registered: %v", name, missing)
	}
}

func readIDEAAPageRoutes(t *testing.T) []string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("..", "..", "IDEA.md"))
	if err != nil {
		t.Fatalf("read IDEA.md page route inventory: %v", err)
	}
	var routes []string
	inInventory := false
	methodColumn, pathColumn := -1, -1
	for _, line := range strings.Split(string(contents), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "### Page routes" {
			inInventory = true
			continue
		}
		if inInventory && strings.HasPrefix(trimmed, "### ") {
			break
		}
		if !inInventory {
			continue
		}
		cells := splitMarkdownTableRow(line)
		if len(cells) == 0 {
			continue
		}
		if methodColumn < 0 || pathColumn < 0 {
			for index, cell := range cells {
				switch strings.ToLower(strings.TrimSpace(cell)) {
				case "method", "methods":
					methodColumn = index
				case "path", "endpoint", "route":
					pathColumn = index
				}
			}
			continue
		}
		if methodColumn >= len(cells) || pathColumn >= len(cells) {
			continue
		}
		match := regexp.MustCompile("^`(/[^`]*)`$").FindStringSubmatch(strings.TrimSpace(cells[pathColumn]))
		if len(match) != 2 {
			continue
		}
		for _, method := range regexp.MustCompile("[/,]").Split(strings.ToUpper(strings.TrimSpace(cells[methodColumn])), -1) {
			method = strings.TrimSpace(method)
			if method != "" {
				routes = append(routes, method+" "+match[1])
			}
		}
	}
	if !inInventory {
		t.Fatal("IDEA.md has no ### Page routes inventory")
	}
	return routes
}

func isInternalRoutePath(path string) bool {
	return strings.HasPrefix(path, "/debug/") || strings.HasPrefix(path, "/server/tor/") ||
		strings.HasPrefix(path, "/server/metrics") || strings.HasPrefix(path, "/metrics")
}

func TestGraphQLPublicReadDrift(t *testing.T) {
	server := contactTestServer(t)
	routes := server.openAPIRouteSuperset()
	spec := swaggerpkg.BuildSpecWithRoutes(Version, server.config.Server.APIVersion, "en", routes)
	paths := spec["paths"].(map[string]interface{})
	operations := make([]string, 0)
	for _, route := range routes {
		if route.Method != http.MethodGet || route.Internal || route.Auth || route.AuthType == "service" || route.Binary != "" || strings.HasSuffix(route.Path, "/graphql") {
			continue
		}
		if strings.Contains(route.Path, "/server/preferences") || strings.Contains(route.Path, "/server/contact") || strings.HasSuffix(route.Path, "/swagger") {
			continue
		}
		pathItem, ok := paths[route.Path].(map[string]interface{})
		if !ok {
			continue
		}
		operation, ok := pathItem["get"].(map[string]interface{})
		if !ok || operation["x-binary"] != nil || operation["security"] != nil || isTextRepresentationRoute(route.Path) {
			continue
		}
		operationID, _ := operation["operationId"].(string)
		if operationID == "" || strings.Contains(route.Path, "healthz") {
			continue
		}
		operations = append(operations, operationID)
	}
	derived := make(map[string]int)
	for _, operationID := range operations {
		derived[graphqlFieldName(operationID)]++
	}
	want := make(map[string]struct{})
	for _, operationID := range operations {
		field := graphqlFieldName(operationID)
		if derived[field] > 1 {
			field = lowerCamelOperationID(operationID)
		}
		want[field] = struct{}{}
	}
	for _, route := range routes {
		if route.Method == http.MethodGet && strings.Contains(route.Path, "healthz") && !route.Internal && !route.Auth {
			want["health"] = struct{}{}
			break
		}
	}
	projectPaths := make(map[string]struct{})
	for _, route := range readIDEAAPIRoutes(t) {
		_, path, _ := strings.Cut(route, " ")
		projectPaths[path] = struct{}{}
	}
	projectWant := make(map[string]struct{})
	for _, route := range routes {
		if route.Method != http.MethodGet || route.Internal || route.Auth || route.AuthType == "service" || route.Binary != "" || isTextRepresentationRoute(route.Path) || strings.Contains(route.Path, "/server/preferences") || strings.Contains(route.Path, "/server/contact") || strings.HasSuffix(route.Path, "/swagger") || strings.HasSuffix(route.Path, "/graphql") {
			continue
		}
		if _, ok := projectPaths[route.Path]; !ok {
			continue
		}
		operation, _ := paths[route.Path].(map[string]interface{})
		if operation == nil {
			continue
		}
		get, _ := operation["get"].(map[string]interface{})
		if get == nil || get["security"] != nil || get["x-binary"] != nil {
			continue
		}
		operationID, _ := get["operationId"].(string)
		field := graphqlFieldName(operationID)
		if derived[field] > 1 {
			field = lowerCamelOperationID(operationID)
		}
		projectWant[field] = struct{}{}
	}
	projectDeclared := readIDEAGraphQLFields(t)
	assertRouteSet(t, "IDEA.md GraphQL field inventory", projectWant, projectDeclared)
	query := graphqlpkg.BaseSchema[strings.Index(graphqlpkg.BaseSchema, "type Query {"):]
	query = query[:strings.Index(query, "\n}")]
	got := make(map[string]struct{})
	gotArgs := make(map[string]map[string]string)
	fieldPattern := regexp.MustCompile(`(?m)^  ([A-Za-z_][A-Za-z0-9_]*)\s*(?:\(([^)]*)\))?:`)
	for _, match := range fieldPattern.FindAllStringSubmatch(query, -1) {
		got[match[1]] = struct{}{}
		gotArgs[match[1]] = parseGraphQLArgumentTypes(match[2])
	}
	assertRouteSet(t, "GraphQL Query fields", want, got)
	wantArgs := deriveGraphQLArguments(routes, paths, derived)
	assertGraphQLArguments(t, wantArgs, gotArgs)
}

func deriveGraphQLArguments(routes []swaggerpkg.OpenAPIRoute, paths map[string]interface{}, nameCounts map[string]int) map[string]map[string]string {
	arguments := make(map[string]map[string]string)
	for _, route := range routes {
		if route.Method != http.MethodGet || route.Internal || route.Auth || route.AuthType == "service" || route.Binary != "" || isTextRepresentationRoute(route.Path) ||
			strings.HasSuffix(route.Path, "/graphql") || strings.Contains(route.Path, "/server/preferences") ||
			strings.Contains(route.Path, "/server/contact") || strings.HasSuffix(route.Path, "/swagger") {
			continue
		}
		if strings.Contains(route.Path, "healthz") {
			if !strings.Contains(route.Path, "/server/healthz") || strings.HasSuffix(route.Path, ".txt") {
				continue
			}
			if _, exists := arguments["health"]; !exists {
				arguments["health"] = graphqlArgumentsForPath(paths[route.Path])
			}
			continue
		}
		pathItem, ok := paths[route.Path].(map[string]interface{})
		if !ok {
			continue
		}
		operation, ok := pathItem["get"].(map[string]interface{})
		if !ok || operation["security"] != nil || operation["x-binary"] != nil {
			continue
		}
		operationID, _ := operation["operationId"].(string)
		field := graphqlFieldName(operationID)
		if nameCounts[field] > 1 {
			field = lowerCamelOperationID(operationID)
		}
		arguments[field] = graphqlArgumentsForOperation(pathItem, operation)
	}
	return arguments
}

func graphqlArgumentsForPath(pathItemValue interface{}) map[string]string {
	pathItem, _ := pathItemValue.(map[string]interface{})
	operation, _ := pathItem["get"].(map[string]interface{})
	return graphqlArgumentsForOperation(pathItem, operation)
}

func graphqlArgumentsForOperation(pathItem, operation map[string]interface{}) map[string]string {
	arguments := make(map[string]string)
	addParameters := func(value interface{}) {
		parameters := make([]map[string]interface{}, 0)
		switch items := value.(type) {
		case []map[string]interface{}:
			parameters = append(parameters, items...)
		case []interface{}:
			for _, item := range items {
				if parameter, ok := item.(map[string]interface{}); ok {
					parameters = append(parameters, parameter)
				}
			}
		}
		for _, parameter := range parameters {
			name, _ := parameter["name"].(string)
			if name == "" {
				continue
			}
			schema := parameter["schema"]
			argumentType := graphqlTypeFromOpenAPI(schema)
			if required, _ := parameter["required"].(bool); required {
				argumentType += "!"
			}
			arguments[lowerCamelOperationID(name)] = argumentType
		}
	}
	addParameters(pathItem["parameters"])
	addParameters(operation["parameters"])
	return arguments
}

func graphqlTypeFromOpenAPI(value interface{}) string {
	schemaType := ""
	switch schema := value.(type) {
	case map[string]interface{}:
		schemaType, _ = schema["type"].(string)
	case map[string]string:
		schemaType = schema["type"]
	}
	switch schemaType {
	case "integer":
		return "Int"
	case "number":
		return "Float"
	case "boolean":
		return "Boolean"
	case "array":
		var item interface{}
		switch schema := value.(type) {
		case map[string]interface{}:
			item = schema["items"]
		case map[string]string:
			item = schema["items"]
		}
		return "[" + graphqlTypeFromOpenAPI(item) + "!]"
	default:
		return "String"
	}
}

func parseGraphQLArgumentTypes(arguments string) map[string]string {
	result := make(map[string]string)
	argumentPattern := regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*:\s*(\[[A-Za-z_][A-Za-z0-9_]*!?\]|[A-Za-z_][A-Za-z0-9_]*!?)(?:\s*=.*)?\s*$`)
	for _, argument := range strings.Split(arguments, ",") {
		if strings.TrimSpace(argument) == "" {
			continue
		}
		match := argumentPattern.FindStringSubmatch(argument)
		if len(match) == 3 {
			result[match[1]] = match[2]
		}
	}
	return result
}

func assertGraphQLArguments(t *testing.T, want, got map[string]map[string]string) {
	t.Helper()
	for field, expected := range want {
		actual, exists := got[field]
		if !exists {
			t.Errorf("GraphQL field %q is missing its OpenAPI arguments", field)
			continue
		}
		if len(expected) != len(actual) {
			t.Errorf("GraphQL field %q arguments = %#v, want OpenAPI arguments %#v", field, actual, expected)
			continue
		}
		for name, expectedType := range expected {
			if actual[name] != expectedType {
				t.Errorf("GraphQL field %q argument %q type = %q, want %q from OpenAPI", field, name, actual[name], expectedType)
			}
		}
	}
}

func readIDEAGraphQLFields(t *testing.T) map[string]struct{} {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("..", "..", "IDEA.md"))
	if err != nil {
		t.Fatalf("read IDEA.md GraphQL field inventory: %v", err)
	}
	fields := make(map[string]struct{})
	inInventory := false
	fieldColumn := -1
	for _, line := range strings.Split(string(contents), "\n") {
		if strings.TrimSpace(line) == "### API routes" {
			inInventory = true
			continue
		}
		if inInventory && strings.HasPrefix(strings.TrimSpace(line), "### ") {
			break
		}
		if !inInventory {
			continue
		}
		cells := splitMarkdownTableRow(line)
		if len(cells) == 0 {
			continue
		}
		if fieldColumn < 0 {
			for index, cell := range cells {
				if strings.EqualFold(strings.TrimSpace(cell), "GraphQL field") {
					fieldColumn = index
				}
			}
			continue
		}
		if fieldColumn >= len(cells) {
			continue
		}
		match := regexp.MustCompile("^`([A-Za-z_][A-Za-z0-9_]*)`$").FindStringSubmatch(strings.TrimSpace(cells[fieldColumn]))
		if len(match) == 2 {
			fields[match[1]] = struct{}{}
		}
	}
	if fieldColumn < 0 {
		t.Fatal("IDEA.md API routes inventory has no GraphQL field column")
	}
	return fields
}

func graphqlFieldName(operationID string) string {
	name := operationID
	for _, prefix := range []string{"get", "list", "read", "fetch"} {
		if strings.HasPrefix(name, prefix) && len(name) > len(prefix) {
			name = name[len(prefix):]
			break
		}
	}
	if name == "" {
		return operationID
	}
	return lowerCamelOperationID(name)
}

func lowerCamelOperationID(operationID string) string {
	if operationID == "" {
		return operationID
	}
	var result strings.Builder
	upperNext := false
	for index, char := range operationID {
		if char == '_' || char == '-' {
			upperNext = true
			continue
		}
		if index == 0 {
			char = unicode.ToLower(char)
		} else if upperNext {
			char = unicode.ToUpper(char)
			upperNext = false
		}
		result.WriteRune(char)
	}
	return result.String()
}

func publicDocumentRoutes(routes map[string]struct{}) map[string]struct{} {
	public := make(map[string]struct{}, len(routes))
	for route := range routes {
		if strings.HasPrefix(route, "GET /debug/") ||
			strings.HasPrefix(route, "GET /server/metrics") ||
			strings.HasPrefix(route, "GET /api/metrics") ||
			strings.HasPrefix(route, "GET /metrics") {
			continue
		}
		public[route] = struct{}{}
	}
	return public
}

func routeSetFromSpec(paths map[string]interface{}, t *testing.T) map[string]struct{} {
	t.Helper()
	routes := make(map[string]struct{})
	for path, item := range paths {
		methods, ok := item.(map[string]interface{})
		if !ok {
			t.Errorf("OpenAPI path %q has invalid operations", path)
			continue
		}
		for method := range methods {
			if method == "parameters" || method == "servers" {
				continue
			}
			routes[strings.ToUpper(method)+" "+path] = struct{}{}
		}
	}
	return routes
}

func readAIDebugRoutes(t *testing.T) []string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("..", "..", "AI.md"))
	if err != nil {
		t.Fatalf("read AI.md debug route contract: %v", err)
	}
	var routes []string
	inInventory := false
	for _, line := range strings.Split(string(contents), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "### pprof Endpoints" || trimmed == "### Debug API Endpoints" {
			inInventory = true
			continue
		}
		if strings.HasPrefix(trimmed, "### ") || strings.HasPrefix(trimmed, "## ") {
			inInventory = false
			continue
		}
		if !inInventory || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		match := regexp.MustCompile("`(/debug/[^`]+)`").FindStringSubmatch(line)
		if match != nil {
			routes = append(routes, "GET "+match[1])
		}
	}
	implementationEndpoint := regexp.MustCompile(`r\.Get\("/(memory|goroutines)"`)
	for _, match := range implementationEndpoint.FindAllStringSubmatch(string(contents), -1) {
		routes = append(routes, "GET /debug/"+match[1])
	}
	if len(routes) == 0 {
		t.Fatal("AI.md has no debug endpoint route contract")
	}
	return routes
}

func readAITemplateAPIRoutes(t *testing.T) []string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("..", "..", "AI.md"))
	if err != nil {
		t.Fatalf("read AI.md API route contract: %v", err)
	}
	var routes []string
	inInventory := false
	seenInventory := false
	inTokenRoutes := false
	tokenRoutePattern := regexp.MustCompile("`(GET|POST|PUT|PATCH|DELETE) /api/\\{api_version\\}(/server/preferences/tokens[^` ]*)`")
	healthTextRoute := regexp.MustCompile(`/api/\{api_version\}/server/healthz\.txt`)
	for _, line := range strings.Split(string(contents), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "**Routes** (web forms are cookie-authenticated") {
			inTokenRoutes = true
		} else if inTokenRoutes && strings.HasPrefix(trimmed, "#### ") {
			inTokenRoutes = false
		}
		if inTokenRoutes {
			for _, match := range tokenRoutePattern.FindAllStringSubmatch(line, -1) {
				routes = append(routes, match[1]+" "+match[2])
			}
		}
		if healthTextRoute.MatchString(line) {
			routes = append(routes, "GET /server/healthz.txt")
		}
		if trimmed == "### /server/ API Endpoints" || trimmed == "## Root-Level Endpoints" {
			inInventory = true
			seenInventory = true
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			inInventory = false
			continue
		}
		if !inInventory || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 2 {
			continue
		}
		path := strings.Trim(strings.TrimSpace(cells[0]), "`")
		methods := strings.Split(strings.TrimSpace(cells[1]), ",")
		if !strings.HasPrefix(path, "/api/{api_version}/") {
			continue
		}
		if strings.Contains(path, "*") {
			continue
		}
		path = strings.TrimPrefix(path, "/api/{api_version}")
		if strings.HasSuffix(path, "[.txt]") {
			base := strings.TrimSuffix(path, "[.txt]")
			for _, method := range methods {
				routes = append(routes, strings.TrimSpace(method)+" "+base, strings.TrimSpace(method)+" "+base+".txt")
			}
			continue
		}
		if strings.Contains(path, "[/{service}]") {
			base := strings.TrimSuffix(path, "[/{service}]")
			for _, method := range methods {
				for _, service := range []string{"", "/prometheus", "/grafana", "/loki"} {
					routes = append(routes, strings.TrimSpace(method)+" "+base+service)
				}
			}
			continue
		}
		for _, method := range methods {
			method = strings.TrimSpace(method)
			if method == "ALL" {
				continue
			}
			routes = append(routes, method+" "+path)
		}
	}
	if !seenInventory {
		t.Fatal("AI.md has no ### /server/ API Endpoints route contract")
	}
	routes = append(routes, "GET /", "POST /server/mcp")
	return routes
}

func readIDEAAPIRoutes(t *testing.T) []string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("..", "..", "IDEA.md"))
	if err != nil {
		t.Fatalf("read IDEA.md API route inventory: %v", err)
	}
	var routes []string
	inInventory := false
	methodColumn, pathColumn := -1, -1
	for _, line := range strings.Split(string(contents), "\n") {
		if strings.TrimSpace(line) == "### API routes" {
			inInventory = true
			continue
		}
		if inInventory && strings.HasPrefix(strings.TrimSpace(line), "### ") {
			break
		}
		if !inInventory {
			continue
		}
		cells := splitMarkdownTableRow(line)
		if len(cells) == 0 {
			continue
		}
		if methodColumn < 0 || pathColumn < 0 {
			for index, cell := range cells {
				header := strings.ToLower(strings.TrimSpace(cell))
				if header == "method" || header == "methods" {
					methodColumn = index
				}
				if header == "path" || header == "endpoint" || header == "route" {
					pathColumn = index
				}
			}
			continue
		}
		if methodColumn >= len(cells) || pathColumn >= len(cells) {
			continue
		}
		pathMatch := regexp.MustCompile("^`(/api/\\{api_version\\}(?:/[^`]*)?)`$").FindStringSubmatch(strings.TrimSpace(cells[pathColumn]))
		if len(pathMatch) != 2 {
			continue
		}
		path := strings.TrimPrefix(pathMatch[1], "/api/{api_version}")
		if path == "" {
			path = "/"
		}
		for _, method := range regexp.MustCompile("[/,]").Split(strings.ToUpper(strings.TrimSpace(cells[methodColumn])), -1) {
			method = strings.TrimSpace(method)
			if method != "" {
				routes = append(routes, method+" "+path)
			}
		}
	}
	if !inInventory {
		t.Fatal("IDEA.md has no ### API routes inventory")
	}
	return routes
}

func splitMarkdownTableRow(line string) []string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "|") {
		return nil
	}
	trimmed = strings.Trim(trimmed, "|")
	cells := strings.Split(trimmed, "|")
	for index := range cells {
		cells[index] = strings.TrimSpace(cells[index])
	}
	return cells
}

func assertRouteSet(t *testing.T, name string, expected, actual map[string]struct{}) {
	t.Helper()
	expected = normalizeRepresentationRoutes(expected)
	actual = normalizeRepresentationRoutes(actual)
	var missing, extra []string
	for route := range expected {
		if _, ok := actual[route]; !ok {
			missing = append(missing, route)
		}
	}
	for route := range actual {
		if _, ok := expected[route]; !ok {
			extra = append(extra, route)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("%s route drift: missing=%v extra=%v", name, missing, extra)
	}
}

func normalizeRepresentationRoutes(routes map[string]struct{}) map[string]struct{} {
	normalized := make(map[string]struct{}, len(routes))
	for route := range routes {
		if strings.HasSuffix(route, ".txt") {
			canonical := strings.TrimSuffix(route, ".txt")
			if _, exists := routes[canonical]; exists {
				continue
			}
		}
		normalized[route] = struct{}{}
	}
	return normalized
}

func isTextRepresentationRoute(path string) bool {
	if !strings.HasSuffix(path, ".txt") {
		return false
	}
	switch path {
	case "/llms.txt", "/.well-known/llms.txt", "/.well-known/security.txt":
		return false
	default:
		return true
	}
}
