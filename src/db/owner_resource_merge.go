package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type ownerResourceMergeColumn struct {
	name string
	pk   int
	kind string
}

// MergeOwnerResources transfers every resource row from source to target,
// collapsing rows that differ only by owner and primary key.
func MergeOwnerResources(tx ownerResourceExecutor, source, target string) (int64, error) {
	if tx == nil || source == "" || target == "" || source == target {
		return 0, fmt.Errorf("db: invalid owner resource merge")
	}
	tables, err := OwnerResourceTables(tx)
	if err != nil {
		return 0, err
	}
	var moved int64
	for _, table := range tables {
		count, err := mergeOwnerResourceTable(tx, table, source, target)
		if err != nil {
			return 0, fmt.Errorf("db: merge owner resources in %s: %w", table, err)
		}
		moved += count
	}
	return moved, nil
}

func mergeOwnerResourceTable(tx ownerResourceExecutor, table, source, target string) (int64, error) {
	rows, err := tx.Query(`PRAGMA table_info("` + strings.ReplaceAll(table, `"`, `""`) + `")`)
	if err != nil {
		return 0, err
	}
	var columns []ownerResourceMergeColumn
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var def any
		if err := rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); err != nil {
			_ = rows.Close()
			return 0, err
		}
		columns = append(columns, ownerResourceMergeColumn{name, pk, kind})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	var names, pks []string
	for _, c := range columns {
		names = append(names, `"`+strings.ReplaceAll(c.name, `"`, `""`)+`"`)
		if c.pk > 0 {
			pks = append(pks, c.name)
		}
	}
	if len(names) == 0 {
		return 0, fmt.Errorf("table has no columns")
	}
	query := `SELECT ` + strings.Join(names, ", ") + ` FROM "` + strings.ReplaceAll(table, `"`, `""`) + `" WHERE owner_id = ?`
	resourceRows, err := tx.Query(query, source)
	if err != nil {
		return 0, err
	}
	var moved int64
	for resourceRows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := resourceRows.Scan(dest...); err != nil {
			_ = resourceRows.Close()
			return 0, err
		}
		valueMap := make(map[string]any, len(columns))
		keyMap := make(map[string]any)
		for i, c := range columns {
			if b, ok := values[i].([]byte); ok {
				values[i] = string(b)
			}
			valueMap[c.name] = values[i]
			if c.pk > 0 {
				keyMap[c.name] = values[i]
			}
		}
		var comparisons []string
		var args []any
		for _, c := range columns {
			if c.name == "owner_id" || ownerResourceContainsString(pks, c.name) {
				continue
			}
			comparisons = append(comparisons, `"`+strings.ReplaceAll(c.name, `"`, `""`)+`" IS ?`)
			args = append(args, valueMap[c.name])
		}
		dupQuery := `SELECT 1 FROM "` + strings.ReplaceAll(table, `"`, `""`) + `" WHERE owner_id = ?`
		args = append([]any{target}, args...)
		if len(comparisons) > 0 {
			dupQuery += ` AND ` + strings.Join(comparisons, ` AND `)
		}
		dupQuery += ` LIMIT 1`
		var found int
		err := tx.QueryRow(dupQuery, args...).Scan(&found)
		where, keyArgs := ownerResourceKey(pks, keyMap)
		if err == nil {
			if _, err := tx.Exec(`DELETE FROM "`+strings.ReplaceAll(table, `"`, `""`)+`" WHERE `+where, keyArgs...); err != nil {
				_ = resourceRows.Close()
				return 0, err
			}
			moved++
			continue
		}
		if err != sql.ErrNoRows {
			_ = resourceRows.Close()
			return 0, err
		}
		if err := resolveOwnerResourceUniqueConflicts(tx, table, columns, pks, target, valueMap); err != nil {
			_ = resourceRows.Close()
			return 0, err
		}
		assignments := []string{"owner_id = ?"}
		updateArgs := []any{target}
		for i, c := range columns {
			if c.name == "owner_id" || ownerResourceContainsString(pks, c.name) {
				continue
			}
			if valueMap[c.name] != values[i] {
				assignments = append(assignments, `"`+strings.ReplaceAll(c.name, `"`, `""`)+`" = ?`)
				updateArgs = append(updateArgs, valueMap[c.name])
			}
		}
		if _, err := tx.Exec(`UPDATE "`+strings.ReplaceAll(table, `"`, `""`)+`" SET `+strings.Join(assignments, ", ")+` WHERE `+where, append(updateArgs, keyArgs...)...); err != nil {
			_ = resourceRows.Close()
			return 0, err
		}
		moved++
	}
	if err := resourceRows.Err(); err != nil {
		_ = resourceRows.Close()
		return 0, err
	}
	if err := resourceRows.Close(); err != nil {
		return 0, err
	}
	return moved, nil
}

func resolveOwnerResourceUniqueConflicts(tx ownerResourceExecutor, table string, columns []ownerResourceMergeColumn, pks []string, target string, values map[string]any) error {
	indexes, err := tx.Query(`PRAGMA index_list("` + strings.ReplaceAll(table, `"`, `""`) + `")`)
	if err != nil {
		return err
	}
	type index struct {
		name   string
		unique int
	}
	var unique []index
	for indexes.Next() {
		var seq, isUnique, partial int
		var name, origin string
		if err := indexes.Scan(&seq, &name, &isUnique, &origin, &partial); err != nil {
			_ = indexes.Close()
			return err
		}
		if isUnique != 0 {
			unique = append(unique, index{name, isUnique})
		}
	}
	if err := indexes.Err(); err != nil {
		_ = indexes.Close()
		return err
	}
	if err := indexes.Close(); err != nil {
		return err
	}
	for _, idx := range unique {
		cols, err := tx.Query(`PRAGMA index_info("` + strings.ReplaceAll(idx.name, `"`, `""`) + `")`)
		if err != nil {
			return err
		}
		var fields []string
		owns := false
		for cols.Next() {
			var seq, cid int
			var name sql.NullString
			if err := cols.Scan(&seq, &cid, &name); err != nil {
				_ = cols.Close()
				return err
			}
			if !name.Valid {
				continue
			}
			fields = append(fields, name.String)
			if name.String == "owner_id" {
				owns = true
			}
		}
		if err := cols.Err(); err != nil {
			_ = cols.Close()
			return err
		}
		if err := cols.Close(); err != nil {
			return err
		}
		if !owns {
			continue
		}
		for suffix := 2; suffix < 10000; suffix++ {
			parts := make([]string, 0, len(fields))
			args := []any{target}
			hasNull := false
			for _, field := range fields {
				if field == "owner_id" {
					continue
				}
				value := values[field]
				if value == nil {
					hasNull = true
					break
				}
				parts = append(parts, `"`+strings.ReplaceAll(field, `"`, `""`)+`" = ?`)
				args = append(args, value)
			}
			if hasNull {
				break
			}
			q := `SELECT 1 FROM "` + strings.ReplaceAll(table, `"`, `""`) + `" WHERE owner_id = ? AND ` + strings.Join(parts, ` AND `) + ` LIMIT 1`
			var found int
			err := tx.QueryRow(q, args...).Scan(&found)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			renamed := false
			for _, field := range fields {
				if field == "owner_id" || ownerResourceContainsString(pks, field) {
					continue
				}
				value, ok := values[field].(string)
				if !ok {
					continue
				}
				values[field] = value + fmt.Sprintf(" (%d)", suffix)
				renamed = true
				break
			}
			if !renamed {
				return fmt.Errorf("unique resource conflict in %s has no renameable text value", table)
			}
			if suffix == 9999 {
				return fmt.Errorf("resource conflict suffix limit reached in %s", table)
			}
		}
	}
	return nil
}

func ownerResourceKey(pks []string, values map[string]any) (string, []any) {
	parts := make([]string, 0, len(pks))
	args := make([]any, 0, len(pks))
	for _, key := range pks {
		parts = append(parts, `"`+strings.ReplaceAll(key, `"`, `""`)+`" IS ?`)
		args = append(args, values[key])
	}
	if len(parts) == 0 {
		return `rowid = ?`, []any{}
	}
	return strings.Join(parts, ` AND `), args
}

func ownerResourceContainsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
