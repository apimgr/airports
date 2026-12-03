package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apimgr/airports/src/config"
	graphqlpkg "github.com/apimgr/airports/src/graphql"
	"github.com/apimgr/airports/src/server"
	"github.com/apimgr/airports/src/swagger"
)

func main() {
	output := flag.String("output", "", "path for the generated OpenAPI candidate")
	graphqlOutput := flag.String("graphql-output", "", "path for the generated GraphQL candidate")
	flag.Parse()
	if strings.TrimSpace(*output) == "" {
		fmt.Fprintln(os.Stderr, "openapi-gen: -output is required")
		os.Exit(2)
	}
	if strings.TrimSpace(*graphqlOutput) == "" {
		fmt.Fprintln(os.Stderr, "openapi-gen: -graphql-output is required")
		os.Exit(2)
	}
	if err := writeOpenAPICandidate(*output); err != nil {
		fmt.Fprintf(os.Stderr, "openapi-gen: %v\n", err)
		os.Exit(1)
	}
	if err := writeGraphQLCandidate(*graphqlOutput); err != nil {
		fmt.Fprintf(os.Stderr, "openapi-gen: %v\n", err)
		os.Exit(1)
	}
}

func writeOpenAPICandidate(output string) error {
	routes := server.OpenAPIRouteSupersetForBuild()
	apiVersion := config.DefaultApplicationConfig().Server.APIVersion
	spec := swagger.BuildSpecWithRoutes("dev", apiVersion, "en", routes)
	body, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal OpenAPI candidate: %w", err)
	}
	body = append(body, '\n')
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return fmt.Errorf("create candidate directory: %w", err)
	}
	if err := os.WriteFile(output, body, 0o644); err != nil {
		return fmt.Errorf("write candidate: %w", err)
	}
	return nil
}

func writeGraphQLCandidate(output string) error {
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return fmt.Errorf("create GraphQL candidate directory: %w", err)
	}
	if err := os.WriteFile(output, []byte(graphqlpkg.Schema), 0o644); err != nil {
		return fmt.Errorf("write GraphQL candidate: %w", err)
	}
	return nil
}
