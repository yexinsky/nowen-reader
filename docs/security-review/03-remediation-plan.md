# NowenReader 安全修复方案

- 目标环境：Docker 部署在 NAS，经 **Cloudflare Tunnel + 域名**暴露公网；**单管理员**、注册已关闭；`GIN_MODE=release`
- 威胁模型：攻击者是完全不可信的公网游客（可自造任意请求头、超大 body、畸形路径），目标是**在不动现有功能的前提下把游客可达攻击面清零**
- 依据：[01-http-edge.md](./01-http-edge.md)、[02-data-io.md](./02-data-io.md)
- 分级：**批次 A** = 应用层代码改动（一次性提交，收益最大）；**批次 B** = 部署与 Cloudflare 配置（需人工在面板/SSH 操作）；**批次 C** = 结构性加固（改动面大，单独排期）

---

## 0. 环境事实（已核对源码与部署文件）

| 事实 | 位置 | 影响 |
|:---|:---|:---|
| 四个 compose 均绑定 `6680:3000`（全网卡） | `docker-compose.yml:34-35`、`.nas.yml:23-24`、`.prod.yml:20-21`、`.fnos.yml:38-39` | 局域网可直连并**完全绕过 Cloudflare**，且是明文 HTTP |
| 无 `SetTrustedProxies`，Gin 默认信任所有代理 | `cmd/server/main.go:114-131` | 限流键可被 `X-Forwarded-For` 伪造 |
| 无任何请求体上限 | `cmd/server/main.go:150-158` | 未鉴权 OOM DoS |
| 全仓库未应用全局 `RateLimit()` | `internal/middleware/ratelimit.go:113-124`（仅定义） | 除 auth 三端点外无限流 |
| 受保护媒体 `Cache-Control: public`，`private` 分支是死代码 | `internal/handler/images.go:100, 249, 305, 309, 357, 426, 698, 790, 928` | CF 边缘缓存开启 Cache Everything 时越权读取 |
| `/api/site-settings` 未鉴权回显绝对路径 | `internal/handler/routes_content.go:162` → `settings.go:42-102` | 部署布局泄露 |
| 应用完全未读取 `CF-Connecting-IP` | 全仓库 grep 无命中 | IP 判定完全依赖 Gin 的 XFF 解析 |
| 前端 SW 缓存鉴权内容，`clearServiceWorkerCache()` 无调用点 | `frontend/public/sw.js`、`frontend/src/lib/pwa.ts:84`、`frontend/src/lib/auth-context.tsx:83-87` | 共用浏览器残留已读内容，登出不清除 |
| 日志无轮转上限 | 四个 compose 无 `logging` 段；`middleware/logger.go:91-104` 记录全部 4xx | 游客刷 401 可写满 NAS 磁盘 |

---

## 1. 开工前需要你先确认的两件事

### 1.1 cloudflared 的拓扑（决定 B1 怎么改）

```bash
docker ps | grep -i cloudflared          # 是容器还是宿主机进程？
# 再看 tunnel 配置的 service 指向：
#   http://localhost:6680        → 情形 a
#   http://nowen-reader:3000     → 情形 b（同一 compose 网络）
#   http://<NAS局域网IP>:6680     → 情形 c
```

- **情形 a**：cloudflared 在 NAS 宿主机 → B1 用 `127.0.0.1:6680:3000`
- **情形 b**：cloudflared 是同一网络的容器 → B1 **直接删掉 `ports:`**（最干净，宿主机端口彻底不监听）
- **情形 c**：cloudflared 在局域网另一台机器 → 不能绑回环，用 `<NAS局域网IP>:6680:3000`，并在 NAS 防火墙上只放行该来源

### 1.2 Cloudflare 面板是否对 `/api/*` 开了缓存

进入域名的 **Caching → Cache Rules / Page Rules**，确认是否存在：`Cache Everything`、`Edge Cache TTL`、或被改过的 Cache Level，且作用范围覆盖 `/api/*` 或整站。

- 若**存在**：`/page/`、`/thumbnail` 这类被标成 `public` 的鉴权接口，很可能已经把管理员看过的内容留在边缘节点 → A4 修完后**必须去 CF 做一次 Purge Everything**。
- 若**不存在**（默认 Standard 级别不缓存无扩展名路径）：风险仅存在理论层面，A4 仍要做（响应头是权威的，CF 配置日后可变）。

---

## 2. 批次 A：应用层修复（7 项，一个提交可完成）

> 全部改完后的构建：`make build-full`（会 `npm run build` → 同步 `frontend/dist` 到 `web/dist` → `go build`）。仅改后端可用 `make build`。

### A1 修复限流键可信性：`SetTrustedProxies`

**问题**：`getClientIP()`（`internal/middleware/ratelimit.go:99-105`）用 `c.ClientIP()`，而项目未调用 `SetTrustedProxies`，Gin v1.10 默认信任所有代理并取 XFF **最左**值 → 攻击者每次请求换一个伪造 IP 即可让 10 次/分钟的登录限流永不触发。

**改动**：`cmd/server/main.go:114` 之后（`r := gin.New()` 下方）插入：

```go
	// 只信任本机反代（cloudflared）。Gin 解析 XFF 时从右往左取第一个不可信 IP，
	// 因此客户端伪造的最左值不会成为限流/日志的键。
	trustedProxies := []string{"127.0.0.1", "::1"}
	if v := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); v != "" {
		trustedProxies = nil
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				trustedProxies = append(trustedProxies, p)
			}
		}
	}
	if err := r.SetTrustedProxies(trustedProxies); err != nil {
		log.Printf("[Main] SetTrustedProxies(%v) failed, disabling proxy trust: %v", trustedProxies, err)
		_ = r.SetTrustedProxies(nil) // nil = 不信任任何代理，ClientIP 退化为 RemoteAddr
	}
```

- `strings` / `os` / `log` 已在 `main.go` 导入，无需新增 import。
- 情形 c（cloudflared 在别的机器）通过环境变量 `TRUSTED_PROXIES=<反代IP>` 覆盖，写在 compose 的 `environment:` 里。

**为什么这样能修好**：即使 Cloudflare 对 XFF 是「追加」语义，Gin 从右往左解析、遇到第一个不可信 IP 就返回，最右侧永远是 CF 写入的真实客户端 IP → 伪造值被忽略。**不依赖 CF 的具体行为**。

**验证**：

```bash
curl -s -o /dev/null -H "X-Forwarded-For: 1.2.3.4" https://<域名>/api/comics
docker logs --tail 20 <容器>     # QuietLogger 会打印该 4xx 的 IP；应显示真实公网 IP，不是 1.2.3.4
```

**风险**：低。影响面仅 `ClientIP()` 的取值为日志、限流、OPDS base URL 生成（后者另由 `TRUST_PROXY_HEADERS` 控制，见 `internal/handler/opds_handler.go:42`，默认关闭，不受影响）。

---

### A2 全局请求体上限

**问题**：全仓库无 `MaxBytesReader`/`MaxMultipartMemory`；`POST /api/auth/login`、`/api/auth/register`、`GET /api/auth/me` 均未鉴权，`ShouldBindJSON` 会把超大 body 读进内存 → OOM，且限流可被绕过（A1 之前）。

**改动 1**：新增 `internal/middleware/bodylimit.go`：

```go
package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// BodyLimit 为每个请求的 body 设置读取上限。
// 普通 JSON 接口用 jsonLimit；multipart 上传（/api/upload、图标、封面文件）用 uploadLimit。
func BodyLimit(jsonLimit, uploadLimit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := jsonLimit
		if strings.HasPrefix(c.GetHeader("Content-Type"), "multipart/form-data") {
			limit = uploadLimit
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}
```

**改动 2**：`cmd/server/main.go:127` 之后（`Gzip()` 下方）插入：

```go
	// 请求体上限：JSON 2MB，multipart 上传 1GB（上传本身为管理员/库管理权限）
	r.Use(middleware.BodyLimit(2<<20, 1<<30))
```

**注意点**：
- 按 `Content-Type` 区分而不是按路径，可以一次覆盖 `/api/upload`、`/api/site-settings/icon`、`POST /api/comics/:id/thumbnail`（`images.go:474`）三处 multipart，避免遗漏。
- 超限时表现为 handler 的 400（`Invalid request body` / `Failed to parse multipart form`），不是 413；如需语义精确可另在 handler 判断 `*http.MaxBytesError`，非必须。
- `io.ReadAll(c.Request.Body)` 的地方（`internal/handler/content_delete_guard.go:83`）也一并被兜住。
- Cloudflare 免费版单请求上限约 100MB，超大漫画包经 Tunnel 上传会被 CF 先拦（与本改动无关，但排查上传失败时要想到）。

**验证**：

```bash
# 期望 400/413，且容器内存不增长
python -c "print('{\"username\":\"'+'A'*20000000+'\",\"password\":\"x\"}')" \
  | curl -s -o /dev/null -w '%{http_code}\n' -X POST https://<域名>/api/auth/login \
    -H 'Content-Type: application/json' --data-binary @-
```
再用正常漫画文件走一次 `POST /api/upload` 确认上传未被误伤。

---

### A3 登录加固（枚举 / 爆破 / CPU 放大）

**问题**：
1. `internal/handler/auth.go:158-162` 用户不存在时**直接返回、不跑 bcrypt**，而存在时跑 `CompareHashAndPassword`（cost 10，NAS 上数十至上百毫秒）→ 可用时序差枚举管理员用户名，且枚举到之后可用无限次 bcrypt 打满 CPU。
2. `RateLimitAuth()` 只有 IP 维度且 IP 可伪造（A1 后可信，但仍有分布式的可能）。

**改动 1 — 消除时序差与 CPU 放大**：在 `internal/handler/auth.go` 包级新增：

```go
// 与存储口令同成本(10)的哑哈希：用户不存在时也消耗一次 bcrypt，
// 消除「用户名是否存在」的时序差，并抹平 CPU 放大点。
var dummyPasswordHash = func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("nowen-reader-timing-equalizer"), 10)
	return h
}()
```

把 `auth.go:158-162` 改为：

```go
	if user == nil {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(req.Password))
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid username or password"})
		return
	}
```

> 成本值必须与注册时一致（`auth.go:81` 用的就是 10），否则时间仍不等。

**改动 2 — 增加账号维度限流**：在 `internal/middleware/ratelimit.go` 末尾新增（imports 需补 `bytes`、`encoding/json`、`io`、`strings`）：

```go
// RateLimitLogin 在 IP 维度之外增加「账号」维度。
// 账号桶与来源 IP 无关，因此换 IP / 用代理池也无法重置，是对暴力破解的主要防线。
func RateLimitLogin() gin.HandlerFunc {
	ipLimiter := newRateLimiter(10, time.Minute, 20)
	accountLimiter := newRateLimiter(5, time.Minute, 10)

	return func(c *gin.Context) {
		if !ipLimiter.allow(getClientIP(c)) {
			abortLoginLimited(c)
			return
		}
		if username := peekUsername(c); username != "" {
			if !accountLimiter.allow("acct:" + strings.ToLower(username)) {
				abortLoginLimited(c)
				return
			}
		}
		c.Next()
	}
}

func abortLoginLimited(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
		"error": "Too many login attempts. Please wait a moment.",
	})
}

// peekUsername 以有界读取取出 username，再把 body 原样还原给 handler。
func peekUsername(c *gin.Context) string {
	if c.Request.Body == nil {
		return ""
	}
	buf, err := io.ReadAll(io.LimitReader(c.Request.Body, 64<<10))
	if err != nil {
		return ""
	}
	c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(buf), c.Request.Body))
	var payload struct {
		Username string `json:"username"`
	}
	if json.Unmarshal(buf, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Username)
}
```

在 `internal/handler/routes_auth.go:18` 把 `middleware.RateLimitAuth()` 换成 `middleware.RateLimitLogin()`（`register` 与 api-keys 保持 `RateLimitAuth()` 不变）。

**设计取舍（重要）**：
- 不设「全实例」登录桶。加了它，攻击者持续打即可让管理员也登不进去（自我拒绝服务）；分布式压力交给 Cloudflare 的 Rate limiting 规则（B3）处理。
- 账号桶 5 次/分钟对真人足够；若你希望更严格，可改为「连错 10 次锁定 15 分钟 + 管理界面可解锁」，但那需要额外的状态与解锁入口，属批次 C。

**验证**：

```bash
# 1) 换 IP 也拦得住：前 10 次 401，之后应出现 429
for i in $(seq 1 15); do
  curl -s -o /dev/null -w "%{http_code} " -X POST https://<域名>/api/auth/login \
    -H "X-Forwarded-For: 10.0.0.$i" -H 'Content-Type: application/json' \
    -d '{"username":"admin","password":"wrong"}'
done; echo

# 2) 时序对齐：两次耗时应在同一量级（同为一次 bcrypt）
time curl -s -o /dev/null -X POST https://<域名>/api/auth/login -H 'Content-Type: application/json' -d '{"username":"nosuchuser","password":"x"}'
```

等待 1 分钟后用正确口令应能正常登录。

---

### A4 受保护媒体改为 `private`

**问题**：受 Cookie 鉴权的页面/缩略图/封面/PDF/EPUB 资源被标成 `public` 且无 `Vary`，共享缓存（含 Cloudflare Cache Everything）可把管理员的内容发给未登录访客。

**改动**：在 `internal/handler/images.go` 增加一个统一 helper：

```go
// authedMediaCache 统一受保护媒体的缓存语义。
// 这些响应依赖 Cookie 鉴权，必须 private，否则共享缓存/CDN 会把内容发给未登录访客。
func authedMediaCache(c *gin.Context, maxAge int) {
	c.Header("Cache-Control", fmt.Sprintf("private, max-age=%d", maxAge))
	c.Header("Vary", "Cookie, Authorization")
}
```

替换以下 7 处并删除死代码：

| 行 | 接口 | 改为 |
|:---|:---|:---|
| `images.go:249` | `GET /api/comics/:id/page/:pageIndex` | `authedMediaCache(c, 31536000)` |
| `images.go:305-309` | `GET /api/comics/:id/thumbnail` | 删除 `contextKeyPrivateImageCache` 分支，统一 `authedMediaCache(c, 300)` |
| `images.go:357` | 分组封面 | `authedMediaCache(c, 300)` |
| `images.go:426` | 系列封面 | `authedMediaCache(c, 300)` |
| `images.go:698` | PDF 原文 | `authedMediaCache(c, 86400)` |
| `images.go:790` | EPUB 资源 | `authedMediaCache(c, 31536000)` |
| `images.go:928` | 内嵌图片 | `authedMediaCache(c, 31536000)` |

同时删除 `images.go:100` 的 `contextKeyPrivateImageCache` 常量（改完仅剩读取点）。

**不要动**：`internal/handler/settings.go` 的站点图标（`/api/site-settings/icon` 未鉴权，`public` 是正确的）。

**附带必要小改（否则 EPUB 资源的 Vary 会被冲掉）**：`internal/middleware/gzip.go:88` 用的是 `w.Header().Set("Vary", "Accept-Encoding")`，会**覆盖** handler 已设置的 Vary。而 EPUB 资源常为 `text/html`/`text/css`/`image/svg+xml`/`application/xhtml+xml`，都在 `shouldCompressContentType`（`gzip.go:115-134`）的压缩名单里，于是 `images.go:790` 的 `Vary: Cookie, Authorization` 会被替换掉（`private` 仍是最主要控制，不构成泄露回退，但应修正）。改为合并：

```go
	// 保留 handler 已设置的 Vary（如 Cookie/Authorization），避免覆盖
	if v := w.Header().Get("Vary"); v != "" {
		w.Header().Set("Vary", v+", Accept-Encoding")
	} else {
		w.Header().Set("Vary", "Accept-Encoding")
	}
```

（图片响应是 `image/webp`/`image/jpeg`，不在压缩名单内，不受此影响。）

**验证**：

```bash
curl -sI https://<域名>/api/comics/<id>/thumbnail -H 'Cookie: nowen_session=<管理员会话>' | grep -i 'cache-control\|vary'
# 期望：private, max-age=300 + Vary: Cookie, Authorization
```
若 1.2 确认过 CF 有 Cache Everything，改完后在 CF 面板 **Purge Everything** 一次。

---

### A5 `/api/site-settings` 公开响应裁剪

**问题**：未鉴权接口回显 `comicsDir`/`novelsDir`/`extra*Dirs`/`pdfRendererPath`/`scraperEnabled`，泄露容器路径与 NAS 挂载点。

**难点**：该路由**没有挂** `AuthRequired`（`routes_content.go:162`），所以 `middleware.GetCurrentUser(c)` 永远是 nil，不能靠它区分管理员。需要自己解析会话 Cookie。

**改动 1**：`internal/middleware/auth.go` 末尾新增导出包装（复用已有的 `getCurrentSessionUser`，`auth.go:204-248`）：

```go
// ResolveSessionUser 在未挂 AuthRequired 的公开路由上解析会话 Cookie，
// 供需要区分「游客 / 已登录」的 handler 使用。
func ResolveSessionUser(c *gin.Context) *model.AuthUser {
	return getCurrentSessionUser(c)
}
```

**改动 2**：`internal/handler/settings.go` 新增精简响应类型，并在 `GetSettings` 末尾 `settings.go:102`（`c.JSON(http.StatusOK, resp)`）之前分流：

```go
// PublicSiteConfigResponse 是未鉴权可见的最小字段集（登录页需要）。
type PublicSiteConfigResponse struct {
	SiteName         string `json:"siteName"`
	SiteIcon         string `json:"siteIcon"`
	ThumbnailWidth   int    `json:"thumbnailWidth"`
	ThumbnailHeight  int    `json:"thumbnailHeight"`
	PageSize         int    `json:"pageSize"`
	Language         string `json:"language"`
	Theme            string `json:"theme"`
	RegistrationMode string `json:"registrationMode"`
}
```

```go
	if user := middleware.ResolveSessionUser(c); user == nil || user.Role != "admin" {
		c.JSON(http.StatusOK, PublicSiteConfigResponse{
			SiteName:         resp.SiteName,
			SiteIcon:         resp.SiteIcon,
			ThumbnailWidth:   resp.ThumbnailWidth,
			ThumbnailHeight:  resp.ThumbnailHeight,
			PageSize:         resp.PageSize,
			Language:         resp.Language,
			Theme:            resp.Theme,
			RegistrationMode: resp.RegistrationMode,
		})
		return
	}
	c.JSON(http.StatusOK, resp)
```

`settings.go` 需新增导入 `"github.com/nowen-reader/nowen-reader/internal/middleware"`。

**回归必测**：管理员登录后打开「站点设置」页，确认目录类字段仍能正常显示（带 Cookie 时走完整响应）。若前端把首次（游客态）响应缓存在全局 context 里，需要登录成功后再拉一次 `/api/site-settings`；请实测确认，必要时在登录成功的回调里补一次请求。

---

### A6 登出时清理 Service Worker 缓存

**问题**：SW 以 **cache-first** 缓存 `/api/comics/:id/page/:n` 与 `/thumbnail`（30 天）、network-first 缓存小说章节（7 天），缓存查找只按 URL、不做鉴权判断；而 `clearServiceWorkerCache()`（`frontend/src/lib/pwa.ts:84`）**全项目无调用点** → 共用浏览器上，管理员登出后家人仍可打开已缓存内容。

**改动**：`frontend/src/lib/auth-context.tsx:83-87`：

```ts
  const logout = async () => {
    try { await apiClient.post("/api/auth/logout"); } catch { /* ignore */ }
    clearServiceWorkerCache(); // 清除 page/thumbnail/chapter 本地缓存，避免共用浏览器残留
    setUser(null);
    setUserScope("", "");
  };
```

并在文件顶部加入 `import { clearServiceWorkerCache } from "./pwa";`（按现有导入风格调整路径）。

**可选加强**：`frontend/public/sw.js` 里 `/page/`、`/thumbnail` 的 `cacheFirstStrategy` 分支改为「仅当当前已登录（例如带 `nowen_session` 的请求成功过）才写入缓存」。属行为变更，建议先只做登出清理，观察一轮再说。

**验证**：`cd frontend && npm run test:pwa`（已有 `scripts/test-service-worker.mjs`），再手工走一遍「登录 → 看书 → 登出 → DevTools ▸ Application ▸ Cache Storage 应为空」。

**注意**：sw.js 的源码在 `frontend/public/sw.js`，构建后进入 `web/dist/`（`make frontend` 的 `cp -r frontend/dist/* web/dist/`）。改完必须 `make build-full`，否则 Go 里嵌入的仍是旧 SW。

---

### A7（可选，一行）注册模式默认值改 `closed`

`internal/config/config.go:469-474` 的 `GetRegistrationMode()` 在未配置时返回 `"open"`。你已手动设为 closed，所以**当前实例不受影响**；改默认值的意义是避免以后重装/新部署出现「一暴露就被人抢注管理员」的窗口。

```go
		return "closed"
```

同时更新 `docs/CONFIGURATION.md:85-91` 的相关描述。

---

## 3. 批次 B：部署与 Cloudflare（你操作）

### B1 收敛端口暴露（按 1.1 结论三选一）

- **情形 a**：`- "127.0.0.1:6680:3000"`
- **情形 b**：删除整个 `ports:` 段（容器网络内直连，宿主机不监听）
- **情形 c**：`- "<NAS局域网IP>:6680:3000"` + 防火墙限制来源

改完 `docker compose up -d`，然后确认局域网内**无法**再用 `http://<NAS-IP>:6680` 直连（这一条是当前唯一能绕过 Cloudflare 全部防护的入口，也是 Cookie 无 `Secure` 的现实风险点）。

### B2 容器日志加轮转上限

四个 compose 的 app 服务下各加一段：

```yaml
    logging:
      driver: "json-file"
      options:
        max-size: "10m"
        max-file: "3"
```

理由：`QuietLogger` 会把每个 4xx 写入 stdout，游客刷 `GET /api/comics`（永远 401）即可持续产日志，而当前无任何上限 → NAS 磁盘写满后 SQLite 也会写不进去。

### B3 Cloudflare 面板清单

1. **Rate limiting rule**（Security → WAF → Rate limiting rules）
   - 匹配：`http.request.uri.path eq "/api/auth/login"`（可再加 `/api/auth/register`）
   - 计数键：**`ip.src`**（CF 取真实连接源 IP，不受任何请求头影响 → 不受 XFF 伪造影响）
   - 阈值建议：10 次/分钟，动作 Block（或 Managed Challenge），超时 60s
2. **SSL/TLS → Edge Certificates**：打开 **Always Use HTTPS** 与 **HSTS**
3. **Caching**：确认没有任何 Cache Rule / Page Rule 对 `/api/*` 或整站启用 Cache Everything；若 1.2 发现有，A4 上线后 Purge Everything
4. **（可选）Cloudflare Access**：你已经用 Tunnel，天然可挂 Access 罩住整站或仅 `/api/auth/*`
   - ⚠️ 会**直接阻断** Flutter 客户端与第三方 OPDS 阅读器的外网直连（它们无法完成 SSO），需要改用 service token；不确定就先不做这一条
5. 顺手确认 **Bot Fight Mode / Security Level** 处于默认或更高，能过滤掉大部分批量扫描器

### B4（可选）若链路中还有 Nginx

在反代加一层与应用无关的限流（键必须用真实来源地址，不要用可伪造变量）：

```nginx
limit_req_zone $binary_remote_addr zone=login:10m rate=10r/m;
location /api/auth/login { limit_req zone=login burst=5 nodelay; proxy_pass http://127.0.0.1:6680; }
```

---

## 4. 批次 C：结构性加固（单独排期）

这些当前**游客够不着**（需要管理员或库管理权限），但一旦新增第二个用户或重开注册就会立刻变成可利用项，建议在下次功能迭代里排入。

| 编号 | 项 | 位置 | 一句话说明 |
|:---|:---|:---|:---|
| C1 | 解压/图片解码上限 + 后台解析 `recover` | `internal/archive/archive.go:360-372,435-462`、`epub_reader.go`、`upload.go:167-186`、`internal/service/comic_parser.go:729-800` | CBZ deflate 炸弹与超大 PNG 可致 OOM；畸形 PDF/EPUB 在无保护的 goroutine 里 panic 会带崩进程（**防打挂的核心**，建议下个迭代优先） |
| C2 | JM 设置权限收紧 + 统一 `safeFetch` | `internal/handler/jm_routes.go:84,180-220`、`images.go:578-590`、`internal/service/metadata_apply.go:147-152` | `proxy`/`downloadDir` 应进 `AdminRequired`；封面 URL 抓取需拒绝私网/回环/链路本地地址并防 DNS rebinding |
| C3 | 章节 HTML 白名单消毒 + CSP 收紧 | `epub_reader.go:1347-1395`、`frontend/src/components/reader/TextReaderView.tsx:1651`、`middleware/security.go:28-35` | 目前被 `script-src 'self'` 挡住脚本执行，剩余 `<img>`/CSS 外带；`img-src` 建议收到 `'self' data: blob:` |
| C4 | 密钥外置与错误脱敏 | `ai_llm.go:401`、`ai_stream.go:231`、`translate_engine.go:663`、`ai_config.go:94` | Gemini/Google Translate 的 key 目前在 URL 里且随 500 错误回显；文件权限建议 0600 |

---

## 5. 执行顺序与验收

**建议顺序**：`A1 → A3 → A2 → A4 → A5 → A6(+A7) → make build-full → 部署 → B2 → B1 → B3`

其中 **A1 + A3 是最小必要集**（挡住「唯一账号被爆破」与「CPU 被打满」），单独上线也成立。

**整体验收清单**（逐条可执行）：

```bash
BASE=https://<域名>

# 1. 伪造 XFF 不再影响限流键
curl -s -o /dev/null -H "X-Forwarded-For: 1.2.3.4" $BASE/api/comics && docker logs --tail 5 <容器>

# 2. 登录：换 IP 仍被账号维度拦住（前 10 次 401，其后 429）
for i in $(seq 1 15); do curl -s -o /dev/null -w "%{http_code} " -X POST $BASE/api/auth/login \
  -H "X-Forwarded-For: 10.0.0.$i" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"wrong"}'; done; echo

# 3. 超大 body 被拒且内存平稳
python -c "print('{\"username\":\"'+'A'*20000000+'\",\"password\":\"x\"}')" | \
  curl -s -o /dev/null -w '%{http_code}\n' -X POST $BASE/api/auth/login -H 'Content-Type: application/json' --data-binary @-

# 4. 未鉴权站点设置不再含路径
curl -s $BASE/api/site-settings | grep -i 'dir\|pdfRenderer' && echo "❌ 仍有泄露" || echo "✅ 已裁剪"

# 5. 受保护媒体为 private
curl -sI $BASE/api/comics/<id>/thumbnail -H "Cookie: nowen_session=<管理员会话>" | grep -i 'cache-control\|vary'

# 6. 局域网端口是否已收敛（按 B1 结论执行）
curl -s -m 3 -o /dev/null -w '%{http_code}\n' http://<NAS-IP>:6680/api/health   # 期望连接失败

# 7. 正常功能回归
#    - 登录/登出、书库列表、翻页、缩略图、设置页（含目录字段）、上传、OPDS 客户端、手机 App、PWA 离线阅读
```

**回归重点**（本次改动最容易误伤的三处）：
1. 管理员设置页的目录字段（A5 裁剪只对非管理员生效）
2. 文件上传（A2 的 multipart 放行是否生效）
3. PWA 离线阅读（A6 登出清缓存后，「已登录状态」下的离线阅读应仍然可用）

---

## 6. 本方案明确不做的事

- **不启用 Cloudflare Access 全站覆盖**：会立即切断 Flutter 客户端与 OPDS 阅读器的外网访问。若你确认这两个客户端不需要外网直连，它是消除登录接口暴露面的最优解，可作为 B3 的可选项单独评估。
- **不改动解压/解码逻辑**：改动面大且需要畸形样本做 PoC，放进批次 C 单独一轮，避免和本轮的边界加固混在一起难以定位问题。
- **不引入 CSRF token**：当前所有写操作均为非 GET + `SameSite=Lax`，且 CORS 缺陷在注册关闭后无实际影响；等未来放宽 `SameSite` 或引入跨站嵌入场景时再一并处理（批次 C 可顺带做 `Origin` 校验）。
