package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/apimgr/airports/src/common/i18n"
	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/gqlerrors"
	graphqlast "github.com/graphql-go/graphql/language/ast"
	"github.com/vektah/gqlparser/v2"
	gqlast "github.com/vektah/gqlparser/v2/ast"
)

type queryContextKey struct{}

type queryState struct {
	request *http.Request
	options QueryOptions
}

type publicReadError struct {
	message string
	code    string
	status  int
}

func (e publicReadError) Error() string { return e.message }

func (e publicReadError) Extensions() map[string]interface{} {
	return map[string]interface{}{"code": e.code, "status": e.status}
}

var executableSchemas sync.Map

func schemaForLanguage(lang string) (graphql.Schema, error) {
	if value, ok := executableSchemas.Load(lang); ok {
		return value.(graphql.Schema), nil
	}
	parsed, err := gqlparser.LoadSchema(&gqlast.Source{Name: "schema.graphql", Input: SchemaForLanguage(lang)})
	if err != nil {
		return graphql.Schema{}, fmt.Errorf("parse GraphQL schema: %w", err)
	}
	types := map[string]graphql.Type{
		"String": graphql.String, "Boolean": graphql.Boolean, "Int": graphql.Int,
		"Float": graphql.Float, "ID": graphql.ID,
	}
	for name, def := range parsed.Types {
		if def.BuiltIn || strings.HasPrefix(name, "__") {
			continue
		}
		switch def.Kind {
		case gqlast.Object:
			definition := def
			types[name] = graphql.NewObject(graphql.ObjectConfig{
				Name: name, Description: definition.Description,
				Fields: graphql.FieldsThunk(func() graphql.Fields {
					fields := make(graphql.Fields, len(definition.Fields))
					for _, field := range definition.Fields {
						fieldDefinition := field
						if strings.HasPrefix(fieldDefinition.Name, "__") {
							continue
						}
						arguments := make(graphql.FieldConfigArgument, len(fieldDefinition.Arguments))
						for _, arg := range fieldDefinition.Arguments {
							argType, typeErr := graphqlType(arg.Type, types)
							if typeErr != nil {
								panic(typeErr)
							}
							input, ok := argType.(graphql.Input)
							if !ok {
								panic(fmt.Errorf("argument %s.%s has non-input type", fieldDefinition.Name, arg.Name))
							}
							config := &graphql.ArgumentConfig{Type: input, Description: arg.Description}
							if arg.DefaultValue != nil {
								config.DefaultValue, _ = arg.DefaultValue.Value(nil)
							}
							arguments[arg.Name] = config
						}
						outputType, typeErr := graphqlType(fieldDefinition.Type, types)
						if typeErr != nil {
							panic(typeErr)
						}
						fieldConfig := &graphql.Field{
							Type: outputType.(graphql.Output), Args: arguments,
							Description: fieldDefinition.Description,
						}
						if definition.Name == parsed.Query.Name {
							fieldConfig.Resolve = resolveQueryField
						}
						fields[fieldDefinition.Name] = fieldConfig
					}
					return fields
				}),
			})
		case gqlast.InputObject:
			definition := def
			types[name] = graphql.NewInputObject(graphql.InputObjectConfig{
				Name: name, Description: definition.Description,
				Fields: graphql.InputObjectConfigFieldMapThunk(func() graphql.InputObjectConfigFieldMap {
					fields := make(graphql.InputObjectConfigFieldMap, len(definition.Fields))
					for _, field := range definition.Fields {
						inputType, typeErr := graphqlType(field.Type, types)
						if typeErr != nil {
							panic(typeErr)
						}
						fields[field.Name] = &graphql.InputObjectFieldConfig{Type: inputType.(graphql.Input), Description: field.Description}
					}
					return fields
				}),
			})
		case gqlast.Enum:
			values := make(graphql.EnumValueConfigMap, len(def.EnumValues))
			for _, value := range def.EnumValues {
				values[value.Name] = &graphql.EnumValueConfig{Value: value.Name, Description: value.Description}
			}
			types[name] = graphql.NewEnum(graphql.EnumConfig{Name: name, Description: def.Description, Values: values})
		case gqlast.Scalar:
			types[name] = graphql.NewScalar(graphql.ScalarConfig{
				Name: name, Description: def.Description,
				Serialize:    func(value interface{}) interface{} { return value },
				ParseValue:   func(value interface{}) interface{} { return value },
				ParseLiteral: func(valueAST graphqlast.Value) interface{} { return valueAST.GetValue() },
			})
		default:
			return graphql.Schema{}, fmt.Errorf("unsupported GraphQL schema type %s (%s)", name, def.Kind)
		}
	}
	query, ok := types[parsed.Query.Name].(*graphql.Object)
	if !ok {
		return graphql.Schema{}, fmt.Errorf("GraphQL query type %s is not an object", parsed.Query.Name)
	}
	schema, err := graphql.NewSchema(graphql.SchemaConfig{Query: query})
	if err != nil {
		return graphql.Schema{}, fmt.Errorf("build GraphQL schema: %w", err)
	}
	actual, _ := executableSchemas.LoadOrStore(lang, schema)
	if actual != nil {
		return actual.(graphql.Schema), nil
	}
	return schema, nil
}

func graphqlType(source *gqlast.Type, types map[string]graphql.Type) (graphql.Type, error) {
	var result graphql.Type
	if source.Elem != nil {
		inner, err := graphqlType(source.Elem, types)
		if err != nil {
			return nil, err
		}
		result = graphql.NewList(inner)
	} else {
		var ok bool
		result, ok = types[source.NamedType]
		if !ok {
			return nil, fmt.Errorf("unknown GraphQL type %q", source.NamedType)
		}
	}
	if source.NonNull {
		result = graphql.NewNonNull(result)
	}
	return result, nil
}

func resolveQueryField(params graphql.ResolveParams) (interface{}, error) {
	state, ok := params.Context.Value(queryContextKey{}).(queryState)
	if !ok {
		return nil, fmt.Errorf("GraphQL request context is missing")
	}
	field := params.Info.FieldName
	read := state.options.PublicReads[field]
	if read == nil {
		return nil, publicReadError{message: "Unsupported public query", code: "NOT_FOUND", status: http.StatusNotFound}
	}
	result := read(state.request, params.Args)
	if result.Code != "" || result.Status >= http.StatusBadRequest {
		status := result.Status
		if status < http.StatusBadRequest {
			status = http.StatusInternalServerError
		}
		code := result.Code
		if code == "" {
			code = "INTERNAL_SERVER_ERROR"
		}
		message := result.Message
		if message == "" {
			message = code
		}
		return nil, publicReadError{message: message, code: code, status: status}
	}
	normalized, ok := graphqlOutput(map[string]interface{}{field: result.Data}).(map[string]interface{})
	if ok {
		return normalized[field], nil
	}
	return result.Data, nil
}

func executePublicQuery(w http.ResponseWriter, r *http.Request, lang string, req request, options QueryOptions) bool {
	schema, err := schemaForLanguage(lang)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, response{Errors: []errorMessage{{Message: "GraphQL schema is unavailable"}}})
		return true
	}
	ctx := context.WithValue(r.Context(), queryContextKey{}, queryState{request: r, options: options})
	result := graphql.Do(graphql.Params{
		Schema: schema, RequestString: strings.TrimSpace(req.Query),
		VariableValues: req.Variables, OperationName: req.OperationName, Context: ctx,
	})
	w.Header().Set("Content-Type", "application/graphql-response+json")
	if hasGraphQLRequestError(result.Errors) {
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(result)
	return true
}

func hasGraphQLRequestError(graphQLErrors gqlerrors.FormattedErrors) bool {
	for _, graphQLError := range graphQLErrors {
		if len(graphQLError.Path) == 0 {
			return true
		}
	}
	return false
}

func schemaDescriptions(lang string) (string, error) {
	source := &gqlast.Source{Name: "schema.graphql", Input: BaseSchema}
	parsed, err := gqlparser.LoadSchema(source)
	if err != nil {
		return "", err
	}
	type insertion struct {
		position int
		text     string
	}
	insertions := make([]insertion, 0)
	schemaRunes := []rune(BaseSchema)
	for _, definition := range parsed.Types {
		if definition.BuiltIn || definition.Position == nil {
			continue
		}
		typePosition := definition.Position.Start
		for typePosition > 0 && schemaRunes[typePosition-1] != '\n' {
			typePosition--
		}
		insertions = append(insertions, insertion{position: typePosition, text: i18n.TranslateFormattedText(lang, "graphql.schema_type_description", "name", definition.Name)})
		for _, field := range definition.Fields {
			if field.Position == nil {
				continue
			}
			insertions = append(insertions, insertion{position: field.Position.Start, text: i18n.TranslateFormattedText(lang, "graphql.schema_field_description", "name", field.Name)})
		}
	}
	sort.Slice(insertions, func(i, j int) bool { return insertions[i].position > insertions[j].position })
	result := []rune(BaseSchema)
	for _, item := range insertions {
		description, _ := json.Marshal(item.text)
		prefix := append([]rune(nil), result[:item.position]...)
		prefix = append(prefix, []rune(string(description)+" ")...)
		result = append(prefix, result[item.position:]...)
	}
	return string(result), nil
}
