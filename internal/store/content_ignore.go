package store

import (
	"fmt"
	"path"
	"strings"
)

// ComicSourceIdentity identifies a scanned source independently from the
// database row ID. It is used to keep record-only deletions hidden while the
// physical file remains on disk.
type ComicSourceIdentity struct {
	ID           string
	LibraryID    string
	RelativePath string
}

// GetComicSourceIdentities returns the library-relative identities for the
// requested comic rows. Missing IDs are ignored.
func GetComicSourceIdentities(ids []string) ([]ComicSourceIdentity, error) {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return []ComicSourceIdentity{}, nil
	}

	placeholders := make([]string, len(unique))
	args := make([]interface{}, len(unique))
	for i, id := range unique {
		placeholders[i] = "?"
		args[i] = id
	}

	rows, err := db.Query(fmt.Sprintf(`
		SELECT "id", COALESCE("libraryId", ''), COALESCE(NULLIF("relativePath", ''), "filename")
		FROM "Comic"
		WHERE "id" IN (%s)
	`, strings.Join(placeholders, ",")), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]ComicSourceIdentity, 0, len(unique))
	for rows.Next() {
		var item ComicSourceIdentity
		if err := rows.Scan(&item.ID, &item.LibraryID, &item.RelativePath); err != nil {
			return nil, err
		}
		normalized, err := normalizeIgnoredRelativePath(item.RelativePath)
		if err != nil || item.LibraryID == "" {
			continue
		}
		item.RelativePath = normalized
		result = append(result, item)
	}
	return result, rows.Err()
}

// AddIgnoredLibraryContents stores tombstones for record-only deletions.
// Automatic scans are blocked by the Comic insert trigger.
func AddIgnoredLibraryContents(items []ComicSourceIdentity) error {
	return updateIgnoredLibraryContents(items, true)
}

// RemoveIgnoredLibraryContents removes tombstones, primarily used to roll back
// a failed delete request.
func RemoveIgnoredLibraryContents(items []ComicSourceIdentity) error {
	return updateIgnoredLibraryContents(items, false)
}

// ClearIgnoredLibraryContent drops one tombstone by source path and reports
// whether a row was actually removed. Archive producers (JM/PicACG downloads,
// uploads) use it to re-claim a path that a previous record-only deletion hid:
// without this the insert trigger keeps swallowing the rescanned row forever.
func ClearIgnoredLibraryContent(libraryID, relativePath string) (bool, error) {
	libraryID = strings.TrimSpace(libraryID)
	normalized, err := normalizeIgnoredRelativePath(relativePath)
	if err != nil || libraryID == "" {
		return false, err
	}
	if err := ensureIgnoredContentSchema(); err != nil {
		return false, err
	}
	res, err := db.Exec(`
		DELETE FROM "LibraryIgnoredContent"
		WHERE "libraryId" = ? AND "relativePath" = ?
	`, libraryID, normalized)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// IgnoredLibraryContentsAmong reports which of the given source paths still
// carry a tombstone. Scanners use it to explain an insert that produced no row
// instead of silently reporting "added" for a file the trigger rejected.
func IgnoredLibraryContentsAmong(libraryID string, relativePaths []string) ([]string, error) {
	libraryID = strings.TrimSpace(libraryID)
	if libraryID == "" || len(relativePaths) == 0 {
		return nil, nil
	}
	normalized := make([]string, 0, len(relativePaths))
	seen := make(map[string]struct{}, len(relativePaths))
	for _, rel := range relativePaths {
		clean, err := normalizeIgnoredRelativePath(rel)
		if err != nil {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		normalized = append(normalized, clean)
	}
	if len(normalized) == 0 {
		return nil, nil
	}

	blocked := make([]string, 0, 4)
	for _, rel := range normalized {
		var hit int
		if err := db.QueryRow(`
			SELECT EXISTS(
				SELECT 1 FROM "LibraryIgnoredContent"
				WHERE "libraryId" = ? AND "relativePath" = ?
			)
		`, libraryID, rel).Scan(&hit); err != nil {
			return nil, err
		}
		if hit != 0 {
			blocked = append(blocked, rel)
		}
	}
	return blocked, nil
}

func updateIgnoredLibraryContents(items []ComicSourceIdentity, ignored bool) error {
	if len(items) == 0 {
		return nil
	}
	// Production installs this schema through migration 32. Keeping a small
	// idempotent guard here makes deletion safe for partially upgraded databases
	// and lightweight test databases that only ran createTables().
	if err := ensureIgnoredContentSchema(); err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		libraryID := strings.TrimSpace(item.LibraryID)
		relativePath, normalizeErr := normalizeIgnoredRelativePath(item.RelativePath)
		if normalizeErr != nil || libraryID == "" {
			continue
		}
		key := libraryID + "\x00" + relativePath
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		if ignored {
			if _, err := tx.Exec(`
				INSERT INTO "LibraryIgnoredContent" ("libraryId", "relativePath")
				VALUES (?, ?)
				ON CONFLICT("libraryId", "relativePath") DO NOTHING
			`, libraryID, relativePath); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`
				DELETE FROM "LibraryIgnoredContent"
				WHERE "libraryId" = ? AND "relativePath" = ?
			`, libraryID, relativePath); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func ensureIgnoredContentSchema() error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS "LibraryIgnoredContent" (
			"libraryId" TEXT NOT NULL,
			"relativePath" TEXT NOT NULL,
			"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY ("libraryId", "relativePath"),
			CONSTRAINT "LibraryIgnoredContent_libraryId_fkey" FOREIGN KEY ("libraryId")
				REFERENCES "Library" ("id") ON DELETE CASCADE ON UPDATE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS "LibraryIgnoredContent_libraryId_idx" ON "LibraryIgnoredContent"("libraryId")`,
		`CREATE TRIGGER IF NOT EXISTS "Comic_ignored_content_before_insert"
		 BEFORE INSERT ON "Comic"
		 WHEN EXISTS (
			SELECT 1 FROM "LibraryIgnoredContent" ignored
			WHERE ignored."libraryId" = COALESCE(NEW."libraryId", '')
			  AND ignored."relativePath" = COALESCE(NULLIF(NEW."relativePath", ''), NEW."filename")
		 ) BEGIN
			SELECT RAISE(IGNORE);
		 END`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("ensure ignored content schema: %w", err)
		}
	}
	return nil
}

func normalizeIgnoredRelativePath(value string) (string, error) {
	raw := strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if raw == "" {
		return "", fmt.Errorf("relative path is empty")
	}
	isDirectory := strings.HasSuffix(raw, "/")
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || path.IsAbs(cleaned) || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("invalid relative path: %s", value)
	}
	if isDirectory {
		cleaned += "/"
	}
	return cleaned, nil
}
