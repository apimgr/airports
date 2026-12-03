package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	graphqlpkg "github.com/apimgr/airports/src/graphql"
)

func TestWriteOpenAPICandidateUsesRequestedPath(t *testing.T) {
	snapshotPath := filepath.Join("..", "..", "openapi.json")
	snapshotBefore, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read committed snapshot: %v", err)
	}
	graphqlSnapshotPath := filepath.Join("..", "..", "..", "graphql", "schema.graphql")
	graphqlSnapshotBefore, err := os.ReadFile(graphqlSnapshotPath)
	if err != nil {
		t.Fatalf("read committed GraphQL snapshot: %v", err)
	}

	generatedAPI := filepath.Join(t.TempDir(), "generated-api")
	outputPath := filepath.Join(generatedAPI, "openapi.json")
	graphqlPath := filepath.Join(generatedAPI, "schema.graphql")
	if err := writeOpenAPICandidate(outputPath); err != nil {
		t.Fatalf("write candidate: %v", err)
	}
	if err := writeGraphQLCandidate(graphqlPath); err != nil {
		t.Fatalf("write GraphQL candidate: %v", err)
	}

	candidate, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read candidate: %v", err)
	}
	if !json.Valid(candidate) {
		t.Fatal("generated candidate is not valid JSON")
	}
	graphqlCandidate, err := os.ReadFile(graphqlPath)
	if err != nil {
		t.Fatalf("read GraphQL candidate: %v", err)
	}
	if string(graphqlCandidate) != graphqlpkg.Schema {
		t.Fatal("generated GraphQL candidate does not match the code-first schema")
	}

	snapshotAfter, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatalf("read committed snapshot after generation: %v", err)
	}
	if !bytes.Equal(snapshotBefore, snapshotAfter) {
		t.Fatal("candidate generation modified the committed snapshot")
	}
	graphqlSnapshotAfter, err := os.ReadFile(graphqlSnapshotPath)
	if err != nil {
		t.Fatalf("read committed GraphQL snapshot after generation: %v", err)
	}
	if !bytes.Equal(graphqlSnapshotBefore, graphqlSnapshotAfter) {
		t.Fatal("GraphQL candidate generation modified the committed snapshot")
	}
}
