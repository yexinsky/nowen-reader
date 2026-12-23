package store

import (
	"testing"

	"github.com/nowen-reader/nowen-reader/internal/model"
)

// 下载/上传这类「用户显式写入」必须能夺回被记录级删除墓碑挡住的书库路径,
// 否则文件在盘上、Comic 插入被触发器静默忽略,书库永远缺这一本。
func TestClearIgnoredLibraryContentReclaimsPath(t *testing.T) {
	setupTestDB(t)
	if err := RunMigrations(); err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}

	lib := &model.Library{
		ID:            "reclaim-library",
		Name:          "Reclaim Library",
		Type:          "comic",
		RootPath:      t.TempDir(),
		RootPaths:     []string{},
		Enabled:       true,
		DefaultAccess: "private",
		ScanEnabled:   true,
	}
	if err := CreateLibrary(lib); err != nil {
		t.Fatalf("CreateLibrary failed: %v", err)
	}

	const (
		relativePath = "[作者] 测试漫画 (12).zip"
		comicID      = "tombstoned-comic"
	)
	if err := AddIgnoredLibraryContents([]ComicSourceIdentity{{LibraryID: lib.ID, RelativePath: relativePath}}); err != nil {
		t.Fatalf("AddIgnoredLibraryContents failed: %v", err)
	}

	blocked, err := IgnoredLibraryContentsAmong(lib.ID, []string{relativePath, "other.zip"})
	if err != nil {
		t.Fatalf("IgnoredLibraryContentsAmong failed: %v", err)
	}
	if len(blocked) != 1 || blocked[0] != relativePath {
		t.Fatalf("blocked = %v, want [%q]", blocked, relativePath)
	}

	if _, err := db.Exec(`
		INSERT INTO "Comic" ("id", "filename", "title", "type", "libraryId", "relativePath")
		VALUES (?, ?, ?, 'comic', ?, ?)
	`, comicID, relativePath, "测试漫画", lib.ID, relativePath); err != nil {
		t.Fatalf("tombstoned insert failed: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM "Comic" WHERE "libraryId" = ? AND "relativePath" = ?`, lib.ID, relativePath).Scan(&count); err != nil {
		t.Fatalf("count blocked rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("tombstone did not block insert, count = %d", count)
	}

	cleared, err := ClearIgnoredLibraryContent(lib.ID, relativePath)
	if err != nil {
		t.Fatalf("ClearIgnoredLibraryContent failed: %v", err)
	}
	if !cleared {
		t.Fatalf("ClearIgnoredLibraryContent reported no tombstone removed")
	}

	if _, err := db.Exec(`
		INSERT INTO "Comic" ("id", "filename", "title", "type", "libraryId", "relativePath")
		VALUES (?, ?, ?, 'comic', ?, ?)
	`, comicID, relativePath, "测试漫画", lib.ID, relativePath); err != nil {
		t.Fatalf("insert after reclaim failed: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM "Comic" WHERE "libraryId" = ? AND "relativePath" = ?`, lib.ID, relativePath).Scan(&count); err != nil {
		t.Fatalf("count reclaimed rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("reclaimed row count = %d, want 1", count)
	}

	again, err := ClearIgnoredLibraryContent(lib.ID, relativePath)
	if err != nil {
		t.Fatalf("second ClearIgnoredLibraryContent failed: %v", err)
	}
	if again {
		t.Fatalf("second clear reported a removal for an already-clear path")
	}
}
