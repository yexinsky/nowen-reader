package archive

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// 占位图识别必须覆盖「任意扩展名」：ZIP/RAR/TXT/EPUB 的兜底封面同样是占位图，
// 若只认 PDF，非 PDF 的占位封面会被缓存永久命中，书库就永远显示不出来真实封面。
func TestIsGeneratedTextCoverMatchesAnyExtension(t *testing.T) {
	dir := t.TempDir()

	for _, name := range []string{"book.pdf", "book.txt", "book.zip", "book.rar", "book.cbz", "book.epub"} {
		cachePath := filepath.Join(dir, name+".webp")
		data, mime, err := generateTextCover(name, "id-"+name, dir, cachePath)
		if err != nil {
			t.Fatalf("generate text cover for %s: %v", name, err)
		}
		if mime != "image/png" {
			t.Fatalf("%s: mime = %q, want image/png", name, mime)
		}
		if !isGeneratedTextCover(data) {
			t.Fatalf("%s: generated fallback was not recognized", name)
		}
	}
}

func TestIsGeneratedTextCoverRejectsRealImage(t *testing.T) {
	var unrelated bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 400, 560))
	for y := 0; y < 560; y++ {
		for x := 0; x < 400; x++ {
			img.Set(x, y, image.White)
		}
	}
	if err := png.Encode(&unrelated, img); err != nil {
		t.Fatalf("encode unrelated PNG: %v", err)
	}
	if isGeneratedTextCover(unrelated.Bytes()) {
		t.Fatal("opaque white PNG was incorrectly recognized as a text cover")
	}

	// 不是 PNG 的一律不算（真实封面是 webp/jpeg）
	if isGeneratedTextCover([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46}) {
		t.Fatal("non-PNG payload was incorrectly recognized as a text cover")
	}
	if isGeneratedTextCover(nil) {
		t.Fatal("nil payload was incorrectly recognized as a text cover")
	}
}

func TestClearLegacyTextCoverCacheRemovesAllExtensions(t *testing.T) {
	dir := t.TempDir()

	placeholders := []string{"pdf_400x560.webp", "txt_400x560.webp", "zip_400x560.webp"}
	for _, name := range placeholders {
		src := "book" + filepath.Ext(name)
		if _, _, err := generateTextCover(src, "id-"+name, dir, filepath.Join(dir, name)); err != nil {
			t.Fatalf("generate placeholder %s: %v", name, err)
		}
	}

	// 真实封面：不透明 PNG，必须保留
	realPath := filepath.Join(dir, "real_400x560.webp")
	realImg := image.NewRGBA(image.Rect(0, 0, 400, 560))
	for y := 0; y < 560; y++ {
		for x := 0; x < 400; x++ {
			realImg.Set(x, y, image.White)
		}
	}
	var realBuf bytes.Buffer
	if err := png.Encode(&realBuf, realImg); err != nil {
		t.Fatalf("encode real cover: %v", err)
	}
	if err := os.WriteFile(realPath, realBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write real cover: %v", err)
	}

	removed, err := clearLegacyTextCoverCache(dir)
	if err != nil {
		t.Fatalf("clear cache: %v", err)
	}
	if removed != len(placeholders) {
		t.Fatalf("removed = %d, want %d", removed, len(placeholders))
	}
	for _, name := range placeholders {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("placeholder %s still exists, stat err = %v", name, err)
		}
	}
	if _, err := os.Stat(realPath); err != nil {
		t.Fatalf("real cover was removed: %v", err)
	}
}

// 兼容别名必须与主实现一致，防止历史调用点行为漂移。
func TestGeneratedPDFTextCoverAlias(t *testing.T) {
	dir := t.TempDir()
	data, _, err := generateTextCover("book.pdf", "alias-book", dir, filepath.Join(dir, "a.webp"))
	if err != nil {
		t.Fatalf("generate text cover: %v", err)
	}
	if !isGeneratedPDFTextCover(data) || !isGeneratedTextCover(data) {
		t.Fatal("alias disagrees with isGeneratedTextCover")
	}
}
