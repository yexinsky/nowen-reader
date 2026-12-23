package jm

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeUpstreamTransport 让任意域名都落到同一个 httptest TLS 服务器上:
// 测试里用 "semi.test"/"good.test" 这类假域名区分「半死节点」与「健康节点」,
// 不依赖 DNS 也不依赖上游真实证书。
func fakeUpstreamTransport(srv *httptest.Server) *http.Transport {
	addr := strings.TrimPrefix(srv.URL, "https://")
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	// 假域名与证书里的 127.0.0.1 不匹配:测试内不走证书校验。
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	return tr
}

// writeEncrypted 按 doAPIRequest 的期望写回一个加密信封。
func writeEncrypted(t *testing.T, w http.ResponseWriter, ts int64, payload any) {
	t.Helper()
	plain, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	enc, err := encodeRespData(plain, strconv.FormatInt(ts, 10), "")
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	w.Header().Set("Content-Type", "application/json")
	body, _ := json.Marshal(map[string]any{"code": 200, "data": enc})
	_, _ = w.Write(body)
}

// chapterFixture 构造 /chapter 载荷。images 为空即「半死节点」的典型响应:
// HTTP 200 + code 200 + 元数据齐全,就是没有图片清单。
func chapterFixture(images []any) map[string]any {
	if images == nil {
		images = []any{}
	}
	return map[string]any{
		"id":        "1496091",
		"name":      "测试章节",
		"series_id": "0",
		"sort":      "2",
		"images":    images,
	}
}

const templateHTMLHealthy = `<html><body><script>
var speed = '';
var scramble_id = 220980;
const result = {
    images: ['00001.webp','00002.webp','00003.webp'],
    total: 3
};
</script></body></html>`

// TestPhotoDetailSkipsSemiDeadDomain 回归「本章暂无内容」:
// 池首位节点对 /chapter 回 200 + 空 images(实测 www.cdnutc.cc),旧实现直接采纳
// → PhotoDetail 得到空 images → 前端「本章暂无内容」、下载「该章节没有可下载的图片」。
// 修复后必须继续向后取到有图片清单的节点。
func TestPhotoDetailSkipsSemiDeadDomain(t *testing.T) {
	t.Setenv("JM_API_DOMAINS", "semi.test,good.test")
	const ts = int64(1700000000)
	healthyImages := []any{"00001.webp", "00002.webp", "00003.webp"}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		semi := strings.HasPrefix(r.Host, "semi.")
		switch r.URL.Path {
		case "/chapter":
			if semi {
				writeEncrypted(t, w, ts, chapterFixture(nil))
				return
			}
			writeEncrypted(t, w, ts, chapterFixture(healthyImages))
		case "/album":
			writeEncrypted(t, w, ts, map[string]any{
				"id": "1496091", "name": "测试章节", "series": []any{},
			})
		case "/chapter_view_template":
			if semi {
				http.Error(w, "", http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, templateHTMLHealthy)
		case "/setting":
			_, _ = io.WriteString(w, `{"code":200,"data":""}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &Client{
		http:       &http.Client{Transport: fakeUpstreamTransport(srv), Timeout: 10 * time.Second},
		cookies:    map[string]string{},
		appVersion: defaultAppVersion,
	}
	cl.ts.Store(ts)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	got, err := cl.PhotoDetail(ctx, "1496091")
	if err != nil {
		t.Fatalf("PhotoDetail: %v", err)
	}
	photos := dataMap(got)
	images := listOf(photos["images"])
	if len(images) != len(healthyImages) {
		t.Fatalf("images = %d, want %d(半死节点被采纳 ⇒ 本章暂无内容)", len(images), len(healthyImages))
	}
	if !domainDegraded("semi.test", domainFamilyChapter) {
		t.Fatal("半死节点未被标记降级,下一次请求仍会先撞空响应")
	}
	// 降级节点必须排到池尾:后续章节不再每章多付一次空响应往返。
	ordered := orderDomainsByFamily([]string{"semi.test", "good.test"}, domainFamilyChapter)
	if ordered[0] != "good.test" {
		t.Fatalf("orderDomainsByFamily = %v, 期望健康节点在首位", ordered)
	}
}

// TestFetchChapterMapTemplateFallback 整池 /chapter 都无图片清单时,
// 回退 /chapter_view_template(网页端同一份 images + scramble_id)。
func TestFetchChapterMapTemplateFallback(t *testing.T) {
	t.Setenv("JM_API_DOMAINS", "semi.test")
	const ts = int64(1700000001)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chapter":
			writeEncrypted(t, w, ts, chapterFixture(nil))
		case "/chapter_view_template":
			_, _ = io.WriteString(w, templateHTMLHealthy)
		case "/setting":
			_, _ = io.WriteString(w, `{"code":200,"data":""}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &Client{
		http:       &http.Client{Transport: fakeUpstreamTransport(srv), Timeout: 10 * time.Second},
		cookies:    map[string]string{},
		appVersion: defaultAppVersion,
	}
	cl.ts.Store(ts)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	chapter, err := cl.fetchChapterMap(ctx, "1496091")
	if err != nil {
		t.Fatalf("fetchChapterMap: %v", err)
	}
	if names := chapterPageArr(chapter); len(names) != 3 {
		t.Fatalf("chapter_view_template 兜底未生效: images=%v", names)
	}
	if got := fieldStr(chapter, "scramble_id"); got != "220980" {
		t.Fatalf("scramble_id = %q, 期望从模板取到 220980", got)
	}
}

// TestFetchChapterMapKeepsGenuinelyEmptyChapter 上游该章确实没有内容时保持原语义
// (返回空章节 → 前端仍显示「本章暂无内容」),不能被兜底逻辑改写成错误。
func TestFetchChapterMapKeepsGenuinelyEmptyChapter(t *testing.T) {
	t.Setenv("JM_API_DOMAINS", "empty.test")
	const ts = int64(1700000002)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chapter":
			writeEncrypted(t, w, ts, chapterFixture(nil))
		case "/chapter_view_template":
			_, _ = io.WriteString(w, "<html><body>no result here</body></html>")
		case "/setting":
			_, _ = io.WriteString(w, `{"code":200,"data":""}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &Client{
		http:       &http.Client{Transport: fakeUpstreamTransport(srv), Timeout: 10 * time.Second},
		cookies:    map[string]string{},
		appVersion: defaultAppVersion,
	}
	cl.ts.Store(ts)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	chapter, err := cl.fetchChapterMap(ctx, "1496083")
	if err != nil {
		t.Fatalf("fetchChapterMap: %v", err)
	}
	if fieldStr(chapter, "name") == "" {
		t.Fatal("空章节也不该丢掉章节元数据(name 为空会变成 3001 章节不存在)")
	}
	if names := chapterPageArr(chapter); len(names) != 0 {
		t.Fatalf("空章节不该凭空多出图片: %v", names)
	}
}

func TestParseChapterTemplate(t *testing.T) {
	tpl := parseChapterTemplate(templateHTMLHealthy)
	if len(tpl.Images) != 3 || tpl.Images[0] != "00001.webp" {
		t.Fatalf("images = %v", tpl.Images)
	}
	if tpl.Scramble != "220980" {
		t.Fatalf("scramble = %q", tpl.Scramble)
	}
	// 页面里只有加载图、没有结果清单时不该产出假页面
	empty := parseChapterTemplate(`<html><img src="/templates/frontend/airav/img/app-loading.gif"/></html>`)
	if len(empty.Images) != 0 {
		t.Fatalf("噪声被当成图片清单: %v", empty.Images)
	}
}

// TestDegradedDomainTTLExpires 降级标记到期后节点重新参与首选(上游修好可自愈)。
func TestDegradedDomainTTLExpires(t *testing.T) {
	markDomainDegraded("ttl.test", domainFamilyChapter)
	if !domainDegraded("ttl.test", domainFamilyChapter) {
		t.Fatal("刚标记的节点应处于降级期")
	}
	degradedMu.Lock()
	degradedAt[degradedKey("ttl.test", domainFamilyChapter)] = time.Now().Add(-degradedDomainTTL - time.Second)
	degradedMu.Unlock()
	if domainDegraded("ttl.test", domainFamilyChapter) {
		t.Fatal("过期标记应被清除")
	}
	if ordered := orderDomainsByFamily([]string{"ttl.test", "other.test"}, domainFamilyChapter); ordered[0] != "ttl.test" {
		t.Fatalf("过期后应回到原顺序, got %v", ordered)
	}
}
