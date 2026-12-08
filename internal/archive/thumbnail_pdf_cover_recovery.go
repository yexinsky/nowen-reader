package archive

import (
	"bytes"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/nowen-reader/nowen-reader/internal/config"
)

var pngFileSignature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

// generateTextCover 的确定性版式常量（与 generateTextCover 保持一致）。
const (
	textCoverIconTop    = 120
	textCoverIconWidth  = 160
	textCoverIconHeight = 200
	textCoverBgR        = 15
	textCoverBgG        = 23
	textCoverBgB        = 42
)

func init() {
	thumbnailDir := config.GetThumbnailsDir()
	if _, err := os.Stat(thumbnailDir); err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[thumbnail] inspect cache directory failed: %v", err)
		}
		return
	}

	removed, err := clearLegacyTextCoverCache(thumbnailDir)
	if err != nil {
		log.Printf("[thumbnail] recover stale placeholder cover cache with warnings: %v", err)
	}
	if removed > 0 {
		log.Printf("[thumbnail] removed %d stale placeholder cover(s); real covers will be regenerated on demand", removed)
	}
}

// clearLegacyTextCoverCache removes cached 文字占位封面（PDF/ZIP/RAR/TXT/EPUB… 任意扩展名）。
// 这类占位图是在归档首页提取失败时生成的兜底图，缓存下来会让封面永远停在占位状态；
// 删除后下一次请求会重新尝试真实首页。
func clearLegacyTextCoverCache(thumbnailDir string) (int, error) {
	entries, err := os.ReadDir(thumbnailDir)
	if err != nil {
		return 0, fmt.Errorf("read thumbnail cache: %w", err)
	}

	removed := 0
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".webp") {
			continue
		}

		cachePath := filepath.Join(thumbnailDir, entry.Name())
		data, readErr := os.ReadFile(cachePath)
		if readErr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("read %s: %w", entry.Name(), readErr)
			}
			continue
		}
		if !isGeneratedTextCover(data) {
			continue
		}
		if removeErr := os.Remove(cachePath); removeErr != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("remove %s: %w", entry.Name(), removeErr)
			}
			continue
		}
		removed++
	}
	return removed, firstErr
}

// isGeneratedTextCover 识别 generateTextCover 生成的确定性占位封面。
// 判据只用「版式几何 + alpha 通道」：
//   - PNG 编码（占位图唯一输出格式，真实封面走 webp/jpeg）
//   - 背景 alpha 恒为 255，图标区 alpha 25，图标描边 alpha 15
//   - 图标区位置由 (width-160)/2 与 120 决定，与扩展名无关
//
// 不依赖文字像素，因此 ZIP/RAR/CBR/未知扩展名（字模表里没有对应字母）也能识别。
func isGeneratedTextCover(data []byte) bool {
	if len(data) < len(pngFileSignature) || !bytes.Equal(data[:len(pngFileSignature)], pngFileSignature) {
		return false
	}

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != "png" {
		return false
	}

	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < textCoverIconWidth || height <= textCoverIconTop+textCoverIconHeight {
		return false
	}

	iconLeft := (width - textCoverIconWidth) / 2
	iconTop := textCoverIconTop
	iconBottom := iconTop + textCoverIconHeight - 1
	iconRight := iconLeft + textCoverIconWidth - 1

	alphaAt := func(x, y int) uint8 {
		_, _, _, alpha := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
		return uint8(alpha >> 8)
	}

	// 背景不透明
	if alphaAt(0, 0) != 255 || alphaAt(width-1, height-1) != 255 {
		return false
	}
	// 图标内部半透明填充。取样点必须避开图标正中的文字带
	// （drawSimpleText 用 alpha 180 覆盖，且字模随扩展名变化），
	// 因此只取图标四个内缩角，任何扩展名的占位图在这里都是 alpha 25。
	const inset = 4
	for _, p := range [][2]int{
		{iconLeft + inset, iconTop + inset},
		{iconRight - inset, iconTop + inset},
		{iconLeft + inset, iconBottom - inset},
		{iconRight - inset, iconBottom - inset},
	} {
		if alphaAt(p[0], p[1]) != 25 {
			return false
		}
	}
	// 图标描边更淡
	for _, p := range [][2]int{
		{iconLeft, iconTop + 10},
		{iconLeft + 10, iconTop},
		{iconRight, iconTop + 10},
		{iconLeft + 10, iconBottom},
	} {
		if alphaAt(p[0], p[1]) != 15 {
			return false
		}
	}
	// 图标外侧必须是背景
	if alphaAt(iconLeft-1, iconTop) != 255 || alphaAt(iconLeft, iconTop-1) != 255 {
		return false
	}
	return true
}

// IsPlaceholderThumbnail 判断一份缩略图是否是 generateTextCover 生成的文字占位图。
// 返回 true 意味着归档首页提取失败（空归档/坏归档/首页全 0 字节），
// 调用方应把它当作「这本书需要人工处理」的显式信号，而不是当成正常封面。
func IsPlaceholderThumbnail(data []byte) bool {
	return isGeneratedTextCover(data)
}

// isGeneratedPDFTextCover 保留旧名字，供历史调用点与测试使用。
func isGeneratedPDFTextCover(data []byte) bool {
	return isGeneratedTextCover(data)
}

// clearLegacyPDFTextCoverCache 保留旧名字，语义已泛化为清理全部文字占位封面。
func clearLegacyPDFTextCoverCache(thumbnailDir string) (int, error) {
	return clearLegacyTextCoverCache(thumbnailDir)
}
