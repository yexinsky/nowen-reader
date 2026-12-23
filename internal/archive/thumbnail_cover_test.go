package archive

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCoverCropRectKeepsPortraitCentered(t *testing.T) {
	// 竖版源图（800x1200）→ 竖版目标（400x560）：应裁掉上下，不是只保留顶部
	x, y, w, h := coverCropRect(800, 1200, 400, 560)
	if w != 800 {
		t.Fatalf("width = %d, want 800 (no horizontal crop)", w)
	}
	if x != 0 {
		t.Fatalf("x = %d, want 0", x)
	}
	wantH := int(float64(800) / (400.0 / 560.0))
	if h != wantH {
		t.Fatalf("height = %d, want %d", h, wantH)
	}
	if y != (1200-wantH)/2 {
		t.Fatalf("y = %d, want %d (vertically centered)", y, (1200-wantH)/2)
	}
}

func TestCoverCropRectCropsWideSource(t *testing.T) {
	// 横版源图（2000x1000）→ 竖版目标：应裁左右并居中
	x, y, w, h := coverCropRect(2000, 1000, 400, 560)
	if h != 1000 || y != 0 {
		t.Fatalf("h/y = %d/%d, want 1000/0", h, y)
	}
	if w >= 2000 {
		t.Fatalf("width = %d, want cropped below 2000", w)
	}
	if x != (2000-w)/2 {
		t.Fatalf("x = %d, want %d (horizontally centered)", x, (2000-w)/2)
	}
}

func TestCoverCropRectMatchesTargetRatio(t *testing.T) {
	for _, src := range [][2]int{{800, 1200}, {2000, 1000}, {400, 560}, {1000, 1000}} {
		_, _, w, h := coverCropRect(src[0], src[1], 400, 560)
		got := float64(w) / float64(h)
		want := 400.0 / 560.0
		if diff := got - want; diff > 0.01 || diff < -0.01 {
			t.Fatalf("src %v: ratio = %.4f, want %.4f", src, got, want)
		}
	}
}

// buildTestJPEG 生成一张纯色 JPEG。
func buildTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestExtractFirstUsableImageSkipsEmptyEntries(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "broken.zip")

	good := buildTestJPEG(t, 60, 90)
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	// 首图 0 字节（JM 下载中断的典型残留）
	w, err := zw.Create("第01话/0001.jpg")
	if err != nil {
		t.Fatalf("create empty entry: %v", err)
	}
	if _, err := w.Write(nil); err != nil {
		t.Fatalf("write empty entry: %v", err)
	}
	// 第二张是真实图片
	w2, err := zw.Create("第01话/0002.jpg")
	if err != nil {
		t.Fatalf("create good entry: %v", err)
	}
	if _, err := w2.Write(good); err != nil {
		t.Fatalf("write good entry: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}

	reader, err := NewReader(zipPath)
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	defer reader.Close()

	data, err := extractFirstImage(reader, "archive", "test-comic")
	if err != nil {
		t.Fatalf("extractFirstImage: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("returned empty cover")
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		t.Fatalf("returned cover is not decodable: %v", err)
	}
}

func TestExtractFirstUsableImageFailsWhenAllEntriesEmpty(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "empty-pages.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"0001.jpg", "0002.jpg"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create entry %s: %v", name, err)
		}
		if _, err := w.Write(nil); err != nil {
			t.Fatalf("write entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}

	reader, err := NewReader(zipPath)
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	defer reader.Close()

	if _, err := extractFirstImage(reader, "archive", "empty-comic"); err == nil {
		t.Fatal("expected an error when every page is empty")
	}
}

// 回归：等待者必须拿到内存里的结果，不能因为缓存目录不可写而 404。
// 旧实现在这里返回 "thumbnail not found after wait"。
func TestGenerateThumbnailWaiterUsesInMemoryResult(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)

	cover := buildTestJPEG(t, 60, 90)
	done := make(chan struct{})
	close(done)
	job := &thumbnailJob{done: done, data: cover, mime: "image/jpeg", ratio: 0.66}
	thumbnailGen.Store("writer-failed-comic", job)
	defer thumbnailGen.Delete("writer-failed-comic")

	// 归档路径不存在 + 缓存目录为空：旧实现必然报错
	data, mime, ratio, err := GenerateThumbnail(filepath.Join(dir, "missing.zip"), "writer-failed-comic")
	if err != nil {
		t.Fatalf("waiter failed instead of reusing in-memory result: %v", err)
	}
	if !bytes.Equal(data, cover) {
		t.Fatal("waiter did not receive the in-memory cover")
	}
	if mime != "image/jpeg" || ratio != 0.66 {
		t.Fatalf("mime/ratio = %q/%v, want image/jpeg/0.66", mime, ratio)
	}
}

func TestGenerateThumbnailConcurrentCallersAllSucceed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)

	// 造一本 12 页的 zip
	zipPath := filepath.Join(dir, "book.zip")
	page := buildTestJPEG(t, 40, 60)
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	for i := 0; i < 12; i++ {
		w, err := zw.Create("第01话/" + string(rune('a'+i)) + ".jpg")
		if err != nil {
			t.Fatalf("create entry: %v", err)
		}
		if _, err := w.Write(page); err != nil {
			t.Fatalf("write entry: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}

	const callers = 8
	var wg sync.WaitGroup
	errs := make([]error, callers)
	sizes := make([]int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			data, _, _, err := GenerateThumbnail(zipPath, "concurrent-comic")
			errs[idx] = err
			sizes[idx] = len(data)
		}(i)
	}
	wg.Wait()

	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if sizes[i] == 0 {
			t.Fatalf("caller %d got empty cover", i)
		}
	}
}
