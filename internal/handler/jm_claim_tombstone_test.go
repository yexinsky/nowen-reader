package handler

import (
	"testing"

	"github.com/nowen-reader/nowen-reader/internal/model"
	"github.com/nowen-reader/nowen-reader/internal/store"
)

// 在线下载(JM/哔咔)归档落盘后必须能夺回被「保留文件删除」墓碑占住的路径:
// 否则 zip 在盘上、扫描被触发器静默 IGNORE,书库永远看不到这本,
// 只留下「等待入库超时」的自动打标失败日志。
func TestJMClaimDownloadedArchiveReclaimsTombstonedPath(t *testing.T) {
	setupTestRouter(t)
	lib := &model.Library{
		ID:            "jm-claim-library",
		Name:          "JM Claim Library",
		Type:          "comic",
		RootPath:      t.TempDir(),
		Enabled:       true,
		DefaultAccess: "private",
		ScanEnabled:   true,
	}
	if err := store.CreateLibrary(lib); err != nil {
		t.Fatalf("CreateLibrary failed: %v", err)
	}

	const zipName = "[作者] 在线下载测试 (24).zip"
	if err := store.AddIgnoredLibraryContents([]store.ComicSourceIdentity{{LibraryID: lib.ID, RelativePath: zipName}}); err != nil {
		t.Fatalf("AddIgnoredLibraryContents failed: %v", err)
	}

	insert := func(id string) {
		t.Helper()
		if _, err := store.DB().Exec(`
			INSERT INTO "Comic" ("id", "filename", "title", "type", "libraryId", "relativePath")
			VALUES (?, ?, '在线下载测试', 'comic', ?, ?)
		`, id, zipName, lib.ID, zipName); err != nil {
			t.Fatalf("insert comic: %v", err)
		}
	}
	countRows := func() int {
		t.Helper()
		var count int
		if err := store.DB().QueryRow(`
			SELECT COUNT(*) FROM "Comic" WHERE "libraryId" = ? AND "relativePath" = ?
		`, lib.ID, zipName).Scan(&count); err != nil {
			t.Fatalf("count comics: %v", err)
		}
		return count
	}

	// 墓碑在位时,扫描式插入被静默丢弃。
	insert("jm-claim-blocked")
	if got := countRows(); got != 0 {
		t.Fatalf("tombstone should have blocked the insert, rows = %d", got)
	}

	// 下载归档回调先夺回路径,之后扫描即可正常入库。
	jmClaimDownloadedArchive(lib.ID, zipName)
	insert("jm-claim-ok")
	if got := countRows(); got != 1 {
		t.Fatalf("archive insert after claim, rows = %d, want 1", got)
	}

	// 幂等:没有墓碑时静默通过,不影响后续流程。
	jmClaimDownloadedArchive(lib.ID, zipName)
	jmClaimDownloadedArchive("", zipName)
	jmClaimDownloadedArchive(lib.ID, "")
}
