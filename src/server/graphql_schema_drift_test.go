package server

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	graphqlpkg "github.com/apimgr/airports/src/graphql"
	swaggerpkg "github.com/apimgr/airports/src/swagger"
	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
)

func TestGraphQLResponseSchemaDrift(t *testing.T) {
	server := contactTestServer(t)
	routes := server.openAPIRouteSuperset()
	spec := swaggerpkg.BuildSpecWithRoutes(Version, server.config.Server.APIVersion, "en", routes)
	paths := spec["paths"].(map[string]interface{})
	components := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	schema, err := gqlparser.LoadSchema(&gqlast.Source{Name: "schema.graphql", Input: graphqlpkg.BaseSchema})
	if err != nil {
		t.Fatalf("parse GraphQL schema: %v", err)
	}
	queryFields := make(map[string]*gqlast.FieldDefinition, len(schema.Query.Fields))
	for _, field := range schema.Query.Fields {
		queryFields[field.Name] = field
	}
	fieldPaths := graphqlPublicReadPaths(routes, paths)
	for fieldName, path := range fieldPaths {
		field := queryFields[fieldName]
		if field == nil {
			t.Errorf("public read %s at %s has no GraphQL Query field", fieldName, path)
			continue
		}
		pathItem := paths[path].(map[string]interface{})
		operation, _ := pathItem[http.MethodGet]
		if operation == nil {
			operation, _ = pathItem["get"]
		}
		operationMap, ok := operation.(map[string]interface{})
		if !ok {
			t.Errorf("OpenAPI GET operation missing for %s", path)
			continue
		}
		response, ok := operationMap["responses"].(map[string]interface{})["200"].(map[string]interface{})
		if !ok {
			t.Errorf("OpenAPI 200 response missing for %s", path)
			continue
		}
		content, _ := response["content"].(map[string]interface{})
		var responseSchema interface{}
		for _, mediaType := range []string{"application/json", "text/plain"} {
			if media, ok := content[mediaType].(map[string]interface{}); ok {
				responseSchema = media["schema"]
				break
			}
		}
		if responseSchema == nil {
			t.Errorf("OpenAPI 200 response for %s has no JSON or text schema", path)
			continue
		}
		responseSchema = resolveOpenAPISchema(t, responseSchema, components)
		if responseMap, ok := responseSchema.(map[string]interface{}); ok {
			if properties, ok := responseMap["properties"].(map[string]interface{}); ok {
				if data, exists := properties["data"]; exists {
					responseSchema = resolveOpenAPISchema(t, data, components)
				}
			}
		}
		compareGraphQLResponseType(t, fieldName, path, field.Type, responseSchema, components, schema.Types)
	}
}

func TestGraphQLPublicReadPayloadsMatchOpenAPISchemas(t *testing.T) {
	server := newTestServer(t)
	routes := server.openAPIRouteSuperset()
	spec := swaggerpkg.BuildSpecWithRoutes(Version, server.config.Server.APIVersion, "en", routes)
	paths := spec["paths"].(map[string]interface{})
	components := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	reads := server.graphqlPublicReads()
	args := map[string]interface{}{
		"ident": "KJFK", "q": "JFK", "limit": 10, "page": 1,
		"lat": 40.6398, "lon": -73.7789, "radius": 50, "units": "km",
		"latMin": 40.0, "latMax": 41.0, "lonMin": -74.0, "lonMax": -73.0,
		"country": "US", "ip": "203.0.113.9",
	}
	for field, path := range graphqlPublicReadPaths(routes, paths) {
		if strings.HasPrefix(field, "geoip") {
			continue
		}
		read := reads[field]
		if read == nil {
			t.Errorf("public read %s at %s has no REST handler", field, path)
			continue
		}
		result := read(httptest.NewRequest(http.MethodPost, "/api/graphql", nil), args)
		if result.Code != "" || result.Status >= http.StatusBadRequest {
			t.Errorf("public read %s at %s failed: code=%s status=%d message=%s", field, path, result.Code, result.Status, result.Message)
			continue
		}
		operation := openAPIGetOperation(paths[path])
		response, ok := operation["responses"].(map[string]interface{})["200"].(map[string]interface{})
		if !ok {
			t.Errorf("OpenAPI 200 response missing for %s", path)
			continue
		}
		content, _ := response["content"].(map[string]interface{})
		var schema interface{}
		for _, mediaType := range []string{"application/json", "text/plain"} {
			if media, ok := content[mediaType].(map[string]interface{}); ok {
				schema = media["schema"]
				break
			}
		}
		if schema == nil {
			t.Errorf("OpenAPI 200 response for %s has no JSON or text schema", path)
			continue
		}
		schema = resolveOpenAPISchema(t, schema, components)
		if envelope, ok := schema.(map[string]interface{}); ok {
			if properties, ok := envelope["properties"].(map[string]interface{}); ok {
				if data, exists := properties["data"]; exists {
					schema = resolveOpenAPISchema(t, data, components)
				}
			}
		}
		assertOpenAPIPayload(t, field, path, result.Data, schema, components)
	}
}

func assertOpenAPIPayload(t *testing.T, field, path string, value, schema interface{}, components map[string]interface{}) {
	t.Helper()
	resolved := resolveOpenAPISchema(t, schema, components)
	definition, ok := resolved.(map[string]interface{})
	if !ok {
		t.Errorf("%s (%s) has unsupported OpenAPI schema %T", field, path, resolved)
		return
	}
	if value == nil {
		if definition["nullable"] == true {
			return
		}
		t.Errorf("%s (%s) returned null for a non-null OpenAPI schema", field, path)
		return
	}
	if branches, ok := definition["oneOf"].([]interface{}); ok {
		payload, ok := value.(map[string]interface{})
		if !ok {
			t.Errorf("%s (%s) returned %T for an OpenAPI oneOf object", field, path, value)
			return
		}
		for _, candidate := range branches {
			resolved := resolveOpenAPISchema(t, candidate, components)
			branch, ok := resolved.(map[string]interface{})
			if !ok {
				continue
			}
			properties, _ := branch["properties"].(map[string]interface{})
			valid := true
			if required, ok := branch["required"].([]interface{}); ok {
				for _, name := range required {
					key, _ := name.(string)
					if _, exists := payload[key]; !exists {
						valid = false
					}
				}
			}
			if branch["additionalProperties"] == false {
				for key := range payload {
					if _, exists := properties[key]; !exists {
						valid = false
					}
				}
			}
			if valid {
				assertOpenAPIPayload(t, field, path, value, branch, components)
				return
			}
		}
		t.Errorf("%s (%s) did not match any OpenAPI oneOf branch", field, path)
		return
	}
	var allOf []interface{}
	switch branches := definition["allOf"].(type) {
	case []interface{}:
		allOf = branches
	case []map[string]interface{}:
		for _, branch := range branches {
			allOf = append(allOf, branch)
		}
	}
	if len(allOf) != 0 {
		for _, branch := range allOf {
			assertOpenAPIPayload(t, field, path, value, branch, components)
		}
		return
	}
	if additional, exists := definition["additionalProperties"]; exists && additional != false {
		payload := reflect.ValueOf(value)
		if payload.Kind() != reflect.Map || payload.Type().Key().Kind() != reflect.String {
			t.Errorf("%s (%s) returned %T for an OpenAPI dynamic map", field, path, value)
			return
		}
		for _, key := range payload.MapKeys() {
			assertOpenAPIPayload(t, field+"."+key.String(), path, payload.MapIndex(key).Interface(), additional, components)
		}
		return
	}
	if typeName, _ := definition["type"].(string); typeName == "array" {
		array := reflect.ValueOf(value)
		if array.Kind() != reflect.Array && array.Kind() != reflect.Slice {
			t.Errorf("%s (%s) returned %T for an OpenAPI array", field, path, value)
			return
		}
		for i := 0; i < array.Len(); i++ {
			assertOpenAPIPayload(t, field+"[]", path, array.Index(i).Interface(), definition["items"], components)
		}
		return
	}
	if properties, ok := definition["properties"].(map[string]interface{}); ok {
		payload, ok := value.(map[string]interface{})
		if !ok {
			t.Errorf("%s (%s) returned %T for an OpenAPI object", field, path, value)
			return
		}
		if required, ok := definition["required"].([]interface{}); ok {
			for _, name := range required {
				key, _ := name.(string)
				if _, exists := payload[key]; !exists {
					t.Errorf("%s (%s) omitted required OpenAPI property %s", field, path, key)
				}
			}
		}
		for name, property := range properties {
			if item, exists := payload[name]; exists {
				assertOpenAPIPayload(t, field+"."+name, path, item, property, components)
			}
		}
		return
	}
	typeName, _ := definition["type"].(string)
	valid := false
	switch typeName {
	case "string":
		_, valid = value.(string)
	case "integer":
		switch number := value.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			valid = true
		case float32:
			valid = float32(int64(number)) == number
		case float64:
			valid = float64(int64(number)) == number
		}
	case "number":
		switch value.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			valid = true
		}
	case "boolean":
		_, valid = value.(bool)
	}
	if !valid {
		t.Errorf("%s (%s) returned %T, incompatible with OpenAPI %s", field, path, value, typeName)
	}
}

func graphqlPublicReadPaths(routes []swaggerpkg.OpenAPIRoute, paths map[string]interface{}) map[string]string {
	operationNames := make(map[string]int)
	for _, route := range routes {
		if !graphqlPublicRoute(route) || strings.Contains(route.Path, "healthz") {
			continue
		}
		operation := openAPIGetOperation(paths[route.Path])
		if operation == nil || operation["security"] != nil || operation["x-binary"] != nil {
			continue
		}
		if operationID, _ := operation["operationId"].(string); operationID != "" {
			operationNames[graphqlFieldName(operationID)]++
		}
	}
	result := make(map[string]string)
	for _, route := range routes {
		if !graphqlPublicRoute(route) {
			continue
		}
		if strings.Contains(route.Path, "healthz") {
			if strings.Contains(route.Path, "/server/healthz") && !strings.HasSuffix(route.Path, ".txt") {
				result["health"] = route.Path
			}
			continue
		}
		operation := openAPIGetOperation(paths[route.Path])
		if operation == nil || operation["security"] != nil || operation["x-binary"] != nil {
			continue
		}
		operationID, _ := operation["operationId"].(string)
		if operationID == "" {
			continue
		}
		field := graphqlFieldName(operationID)
		if operationNames[field] > 1 {
			field = lowerCamelOperationID(operationID)
		}
		result[field] = route.Path
	}
	return result
}

func graphqlPublicRoute(route swaggerpkg.OpenAPIRoute) bool {
	return route.Method == http.MethodGet && !route.Internal && !route.Auth && route.AuthType != "service" && route.Binary == "" && !isTextRepresentationRoute(route.Path) &&
		!strings.HasSuffix(route.Path, "/graphql") && !strings.Contains(route.Path, "/server/preferences") &&
		!strings.Contains(route.Path, "/server/contact") && !strings.HasSuffix(route.Path, "/swagger")
}

func openAPIGetOperation(value interface{}) map[string]interface{} {
	pathItem, _ := value.(map[string]interface{})
	operation, _ := pathItem["get"].(map[string]interface{})
	return operation
}

func resolveOpenAPISchema(t *testing.T, value interface{}, components map[string]interface{}) interface{} {
	t.Helper()
	for {
		schema := make(map[string]interface{})
		switch fields := value.(type) {
		case map[string]interface{}:
			schema = fields
		case map[string]string:
			for key, field := range fields {
				schema[key] = field
			}
		default:
			return value
		}
		ref, _ := schema["$ref"].(string)
		if ref == "" {
			return schema
		}
		const prefix = "#/components/schemas/"
		if !strings.HasPrefix(ref, prefix) {
			t.Fatalf("unsupported OpenAPI schema reference %q", ref)
		}
		value = components[strings.TrimPrefix(ref, prefix)]
		if value == nil {
			t.Fatalf("OpenAPI schema reference %q is missing", ref)
		}
	}
}

func compareGraphQLResponseType(t *testing.T, fieldName, path string, gqlType *gqlast.Type, openAPISchema interface{}, components map[string]interface{}, types map[string]*gqlast.Definition) {
	t.Helper()
	schemaValue := resolveOpenAPISchema(t, openAPISchema, components)
	jsonSchema, ok := schemaValue.(map[string]interface{})
	if !ok {
		t.Errorf("%s (%s) has unsupported OpenAPI schema %T", fieldName, path, schemaValue)
		return
	}
	additional, hasAdditional := jsonSchema["additionalProperties"]
	if hasAdditional && additional != false {
		if gqlType.Elem == nil {
			t.Errorf("%s (%s) maps OpenAPI dynamic keys as %s, want a GraphQL entry list", fieldName, path, gqlType)
			return
		}
		entry := types[gqlType.Elem.Name()]
		if entry == nil || entry.Kind != gqlast.Object {
			t.Errorf("%s (%s) map entries use non-object GraphQL type %s", fieldName, path, gqlType.Elem.Name())
			return
		}
		keyField, valueField := entry.Fields.ForName("key"), entry.Fields.ForName("value")
		if keyField == nil || keyField.Type.Name() != "String" || valueField == nil {
			t.Errorf("%s (%s) dynamic map entry must contain key: String and value", fieldName, path)
			return
		}
		compareGraphQLResponseType(t, fieldName+".value", path, valueField.Type, additional, components, types)
		return
	}
	if branches, ok := jsonSchema["oneOf"].([]interface{}); ok {
		if gqlType.Elem != nil {
			t.Errorf("%s (%s) maps OpenAPI oneOf as GraphQL list %s", fieldName, path, gqlType)
			return
		}
		for _, branch := range branches {
			compareGraphQLResponseType(t, fieldName, path, gqlType, branch, components, types)
		}
		return
	}
	var allOf []interface{}
	switch branches := jsonSchema["allOf"].(type) {
	case []interface{}:
		allOf = branches
	case []map[string]interface{}:
		for _, branch := range branches {
			allOf = append(allOf, branch)
		}
	}
	if len(allOf) > 0 {
		for _, branch := range allOf {
			compareGraphQLResponseType(t, fieldName, path, gqlType, branch, components, types)
		}
		return
	}
	typeName, _ := jsonSchema["type"].(string)
	if typeName == "array" {
		if gqlType.Elem == nil {
			t.Errorf("%s (%s) maps OpenAPI array as GraphQL %s", fieldName, path, gqlType)
			return
		}
		compareGraphQLResponseType(t, fieldName+"[]", path, gqlType.Elem, jsonSchema["items"], components, types)
		return
	}
	if properties, ok := jsonSchema["properties"].(map[string]interface{}); ok {
		if gqlType.Elem != nil {
			t.Errorf("%s (%s) maps OpenAPI object as GraphQL list %s", fieldName, path, gqlType)
			return
		}
		definition := types[gqlType.Name()]
		if definition == nil || definition.Kind != gqlast.Object {
			t.Errorf("%s (%s) maps OpenAPI object as GraphQL %s", fieldName, path, gqlType.Name())
			return
		}
		for name, property := range properties {
			graphName := responseGraphQLName(name)
			graphField := definition.Fields.ForName(graphName)
			if graphField == nil {
				t.Errorf("%s (%s) OpenAPI property %s has no GraphQL field %s.%s", fieldName, path, name, definition.Name, graphName)
				continue
			}
			compareGraphQLResponseType(t, fieldName+"."+graphName, path, graphField.Type, property, components, types)
		}
		return
	}
	want := map[string]string{"string": "String", "integer": "Int", "number": "Float", "boolean": "Boolean"}[typeName]
	if want == "" {
		t.Errorf("%s (%s) has unsupported OpenAPI data type %q", fieldName, path, typeName)
		return
	}
	if gqlType.Elem != nil || gqlType.Name() != want {
		t.Errorf("%s (%s) maps OpenAPI %s as GraphQL %s, want %s", fieldName, path, typeName, gqlType, want)
	}
}

func responseGraphQLName(name string) string {
	parts := strings.Split(name, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}
