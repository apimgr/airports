package db

import (
	"context"
	"database/sql"
	"testing"
)

func TestOwnerResourceCountAndDeletion(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	for _, statement := range []string{
		`CREATE TABLE owners (id TEXT PRIMARY KEY)`,
		`CREATE TABLE api_tokens (id INTEGER PRIMARY KEY, owner_id TEXT)`,
		`CREATE TABLE saved_airports (id INTEGER PRIMARY KEY, owner_id TEXT NOT NULL)`,
		`INSERT INTO owners(id) VALUES ('owner-a'), ('owner-b')`,
		`INSERT INTO saved_airports(owner_id) VALUES ('owner-a'), ('owner-a'), ('owner-b')`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	count, err := CountOwnerResources(database, "owner-a")
	if err != nil || count != 2 {
		t.Fatalf("CountOwnerResources = (%d, %v), want (2, nil)", count, err)
	}
	if err := Transaction(context.Background(), database, func(tx *TransactionHandle) error {
		deleted, err := DeleteOwnerResources(tx, "owner-a")
		if err != nil {
			return err
		}
		if deleted != 2 {
			t.Fatalf("DeleteOwnerResources deleted %d rows, want 2", deleted)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	count, err = CountOwnerResources(database, "owner-a")
	if err != nil || count != 0 {
		t.Fatalf("CountOwnerResources after deletion = (%d, %v), want (0, nil)", count, err)
	}
	count, err = CountOwnerResources(database, "owner-b")
	if err != nil || count != 1 {
		t.Fatalf("CountOwnerResources for other owner = (%d, %v), want (1, nil)", count, err)
	}
}

func TestMergeOwnerResourcesDeduplicatesAndRenamesUniqueValues(t *testing.T) {
	database, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	for _, statement := range []string{
		`CREATE TABLE owners (id TEXT PRIMARY KEY)`,
		`CREATE TABLE api_tokens (id INTEGER PRIMARY KEY, owner_id TEXT)`,
		`CREATE TABLE favorites (id INTEGER PRIMARY KEY, owner_id TEXT NOT NULL, airport TEXT NOT NULL, label TEXT NOT NULL, UNIQUE(owner_id, label))`,
		`INSERT INTO owners(id) VALUES ('owner-a'), ('owner-b')`,
		`INSERT INTO favorites(owner_id, airport, label) VALUES ('owner-a', 'JFK', 'Home'), ('owner-a', 'LAX', 'Office'), ('owner-b', 'JFK', 'Home'), ('owner-b', 'SFO', 'Office')`,
	} {
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := Transaction(context.Background(), database, func(tx *TransactionHandle) error {
		count, err := MergeOwnerResources(tx, "owner-a", "owner-b")
		if err == nil && count != 2 {
			t.Errorf("MergeOwnerResources moved %d rows, want 2", count)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := database.QueryRow(`SELECT COUNT(*) FROM favorites WHERE owner_id = 'owner-a'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("source resource count = %d, %v", count, err)
	}
	var duplicateCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM favorites WHERE owner_id = 'owner-b' AND airport = 'JFK'`).Scan(&duplicateCount); err != nil || duplicateCount != 1 {
		t.Fatalf("identical row count = %d, %v", duplicateCount, err)
	}
	var renamed string
	if err := database.QueryRow(`SELECT label FROM favorites WHERE owner_id = 'owner-b' AND airport = 'LAX'`).Scan(&renamed); err != nil || renamed != "Office (2)" {
		t.Fatalf("renamed conflicting value = %q, %v", renamed, err)
	}
}
