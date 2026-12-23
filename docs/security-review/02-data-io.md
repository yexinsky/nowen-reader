# NowenReader 安全审计报告 02 — 鉴权后数据面 / IO 汇聚点

审计对象：`D:\workspace\script\nowen-reader`（Go 1.23 + Gin，SQLite，内嵌 React 前端，Flutter 客户端接入）
威胁模型：**服务通过反向代理暴露公网，攻击者完全可控请求参数**；本报告只覆盖「请求通过鉴权之后」的危险汇聚点（SQL 注入、路径穿越/任意文件读写删、压缩包处理、SSRF 与外呼、命令注入、模板/反序列化/XXE、密钥与凭据、部署面）。
与 `01-http-edge.md` 的分工：鉴权/授权边界、限流、CORS、Cookie 下发由 01 报告负责；本报告遇到重叠项只做交叉引用，不重复计数。

---

## 一、概述

### 1.1 审计范围与工作量

| 类别 | 覆盖范围 | 实际动作 |
| --- | --- | --- |
| A. SQL 注入 | `internal/store/` 全部（93 个 `.go`，含 36 个测试文件；非测试 57 个） | 全量 grep 出 94 处 `fmt.Sprintf` 与全部 `db.Query/QueryRow/Exec`、`tx.Exec` 调用点（数百处），逐个打开上下文确认参数化/白名单情况 |
| B. 路径穿越/文件 IO | `internal/service/file_resolver.go`、`scanner.go`、`content_file_lifecycle.go`、`restore_titles.go`、`scan_rules*.go`、`volume_template.go`、`novel_chapter_rules.go`、`library_*.go`、`internal/handler/{comic,images,upload,data_admin,library_handler,thumbnails}.go` | 通读全部 `filepath.Join/Clean/Rel`、`os.Remove/RemoveAll/Rename/WriteFile/Create` 调用点，逐条判断输入来源 |
| C. 压缩包 | `internal/archive/`（18 个 `.go`：zip/rar/7z/pdf/epub/mobi/txt/html/图片夹 + 缩略图/PDF 封面） | 通读 reader 工厂与全部 `ExtractEntry`/解压写盘路径，检查条目名、解压上限、畸形输入 |
| D. SSRF/外呼 | `metadata_*.go`、`ai_*.go`、`translate_engine.go`、`local_ai*.go`、`internal/jm/`（30 个 `.go`） | 枚举全部出网调用点（`http.NewRequest/client.Get/Do/PostForm`、`http.ProxyURL`），逐条追输入来源与校验 |
| E. 命令注入 | 全仓库 `exec.Command*`、`os/exec`、`sh -c`、`cmd /c` | 枚举 11 处 `exec.Command/CommandContext` 执行点（另 10 处 `LookPath` 探测），逐条确认 argv 是否含用户输入、是否经 shell |
| F. 模板/反序列化/XXE | 全仓库 `text/template`、`html/template`、`encoding/xml`、`json.Unmarshal` | 确认无模板引擎、无 XXE 面；检查 JSON 反序列化后的字段是否进入 SQL/路径 |
| G. 密钥与凭据 | `ai_config.go`、`translate_engine.go`、`internal/jm/{store,session}.go`、`api_key_store.go`、日志与错误回显 | 检查落盘形态/权限、接口回显、日志打印、错误信息回显 |
| H. 部署面 | `Dockerfile`、`docker-entrypoint.sh`、`docker-compose*.yml`、`deploy/`、`.dockerignore` | 通读，核对默认口令/密钥、root 运行、挂载与端口、镜像内容 |

### 1.2 结论摘要

| 编号 | 严重度 | 标题 | 主要位置 |
| --- | --- | --- | --- |
| P1-1 | P1 | 封面 URL 拉取无主机/内网校验（SSRF，含大小写 scheme 绕过 https 强制） | `internal/handler/images.go:580-607`、`internal/service/metadata_apply.go:147-190` |
| P1-2 | P1 | 压缩包/图片解压解码无任何上限 → 内存耗尽（OOM）打挂服务 | `internal/archive/archive.go:360-372/435-462/497`、`internal/archive/thumbnail.go:363-367`、`internal/handler/upload.go:167-186` |
| P1-3 | P1 | 后台 goroutine 解析不可信内容且无 `recover`，崩溃直接杀进程 | `internal/service/comic_parser.go:729-800`、`internal/handler/thumbnails.go:60-70/98-112` |
| P2-1 | P2 | Gemini / Google Translate 密钥随错误信息回显给非管理员 | `internal/service/ai_llm.go:401`、`ai_stream.go:231`、`translate_engine.go:663` → 多处 `c.JSON(500, err.Error())` |
| P2-2 | P2 | 密钥与凭据明文落盘（`ai-config.json`/`translate-config.json` 0644、JM 会话 cookies） | `internal/service/ai_config.go:94,126-128`、`translate_engine.go:199-244`、`internal/jm/session.go:160-166` |
| P2-3 | P2 | 目录整理 hardlink 目标目录可指向任意系统路径（任意位置写文件的受限原语） | `internal/service/scan_rules_directory_organize.go:44-58,230-244` |
| P2-4 | P2 | 正则「消毒」不完整 + `dangerouslySetInnerHTML` 渲染书内 HTML（当前靠 CSP/nosniff 兜底） | `internal/archive/epub_reader.go:1347-1395`、前端 `TextReaderView.tsx:1651` |
| P3-* | P3 | 10 项加固建议（LIKE 未转义、fallback 路径校验缺口、动态列名、特权容器、entrypoint 递归改权限、7z 参数注入、Cookie 无 Secure 等） | 见第三节 |

**未发现 P0 级问题**：SQL 注入、路径穿越、命令注入三类经典「未授权即可用」的洞在本仓库均无实用化路径（详见第四节「已核查为安全」）。最高危的三项（P1-1～P1-3）都需要至少一个「书库管理权限」或「AI 权限」的账号，因此定级 P1；若站点开放自助注册且管理员把 `defaultAccess` 设成 public 并授予 manage，风险会显著上升。

---

## 二、发现的问题（按严重度排序）

### P1-1 封面 URL 拉取缺少主机/内网校验（SSRF）

**严重度：P1**（需「书库管理权限（canManage）」账号；管理员路径另有多处）

位置：
- `internal/handler/images.go:580-607`（`POST /api/comics/:id/cover` JSON 分支）
- `internal/service/metadata_apply.go:147-190`（`cacheCoverAsThumbnail`）
- `internal/service/metadata_apply.go:257-288`（`downloadGroupCoverToLocalInternal`）
- `internal/service/metadata_apply.go:325-380`（`DownloadSeriesCover`）

代码片段：

```go
// internal/handler/images.go:580
if body.URL != "" {
    // Validate URL scheme to prevent SSRF
    if !strings.HasPrefix(body.URL, "http://") && !strings.HasPrefix(body.URL, "https://") {
        c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid URL: only http/https schemes are allowed"})
        return
    }
    safeClient := &http.Client{Timeout: 15 * time.Second}
    resp, err := safeClient.Get(body.URL)      // 行 588：任意 host，默认跟随 3xx 重定向
    ...
    imgData, err := io.ReadAll(resp.Body)      // 行 599：响应体无上限
```

```go
// internal/service/metadata_apply.go:147
func cacheCoverAsThumbnail(comicID, coverURL string) error {
    // Bangumi 等源可能返回 http:// URL …… 显式转为 https 更安全
    coverURL = strings.Replace(coverURL, "http://", "https://", 1)   // 行 150：只替换第一处、区分大小写
    client := &http.Client{Timeout: 30 * time.Second}
    req, err := http.NewRequest("GET", coverURL, nil)                 // 行 158：无 host/IP 校验
    resp, err := client.Do(req)                                       // 行 164：跟随重定向
    imgData, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverDownloadBytes+1)) // 有 20MB 上限
```

利用输入 / 攻击场景（前置：账号对该漫画所在书库有 `canManage`，或为管理员）：

1. `POST /api/comics/<id>/cover`，body `{"url":"http://127.0.0.1:8080/api/auth/users"}` → 服务端发起请求；随后 `GET /api/comics/<id>/thumbnail` 会返回 **被缓存成缩略图的目标响应内容**（若目标是图片类响应，等于把内网内容读出来；非图片则通过 500/成功与否做布尔盲注）。
2. **绕过 http→https 强制**：`strings.Replace("http://","https://")` 区分大小写，而 Go 的 `net/url` 会把 scheme 归一化为小写（`D:\go\src\net\url\url.go:454  url.Scheme = strings.ToLower(url.Scheme)`）。因此 `{"url":"HTTP://127.0.0.1:8080/..."}`、`HtTp://169.254.169.254/latest/meta-data/` 会原样走 **明文 HTTP** 请求内网地址。
3. 同一原语的管理员入口（可打云元数据 / 内网管理面）：
   - `POST /api/metadata/apply`（`internal/handler/metadata_core_handler.go:99` → `service.ApplyMetadata`，body 里 `metadata.coverUrl` 完全可控）
   - `PUT /api/groups/:id/metadata`（`internal/handler/group_metadata_handler.go:46-52`，路由 `routes_metadata.go:201`）
   - `PUT /api/groups/:id`（`internal/handler/group_crud_handler.go:249-252`）
   - `GET /api/ai/models?apiUrl=...`（`internal/handler/ai_config_handler.go:66-115`，会带上 `Authorization: Bearer <key>` 请求该 URL）
4. 由于 `http.Client` 默认跟随重定向，攻击者可先用自己控制的公网 302 跳到内网地址，绕过将来可能加上的「URL 字符串黑名单」。

影响：内网资产探测（端口/服务指纹、`/metrics`、内网管理接口）、云环境元数据端点读取（IMDS 明文 HTTP 场景）、在可解码为图像时形成**读原语**；`images.go:599` 的无上限 `io.ReadAll` 还可被恶意/超大响应打成内存耗尽。

修复建议：
1. 统一封装 `safeFetchImage(ctx, rawURL)`：解析 URL → 仅允许 `https`；解析后的 IP 必须不属于 127.0.0.0/8、::1、10/8、172.16/12、192.168/16、169.254/16、100.64/10、0.0.0.0/8、fc00::/7、云元数据专用地址；
2. 用自定义 `Transport.DialContext` 在**连接时**校验目标 IP（防 DNS rebinding），并 `CheckRedirect` 逐跳复用同一校验或直接禁止重定向；
3. 限制响应体大小（`io.LimitReader`）、限制 Content-Type 必须是 `image/*`；
4. 删除 `strings.Replace(...,"http://","https://")` 这类伪防护。

---

### P1-2 压缩包/图片解压与解码无任何上限 → 内存耗尽（OOM）打挂服务

**严重度：P1**（需要 canManage 账号把恶意文件放进书库；之后任何有 view 权限的用户、甚至同一账号自己，都能触发放大）
**公开部署影响**：容器默认内存受限（`docker-compose.yml` 未设、`deploy/nas-online/docker-compose.yml` 设 512M），一次 OOM 即导致进程被内核杀死 / `fatal error: runtime: out of memory`，服务不可用。

位置（解压侧，全部无上限）：
- `internal/archive/archive.go:360-372` — ZIP/CBZ：`return io.ReadAll(rc)`，**完全忽略 `f.UncompressedSize64`（zip 头里声明的原始大小）**
- `internal/archive/archive.go:435-462` — RAR：`io.ReadAll(rc)`
- `internal/archive/archive.go:497` — `BatchExtractRarEntries`：`io.ReadAll(rc)` 后写盘（预热路径）
- `internal/archive/epub_reader.go:976,989,1023,1315,1677` — EPUB 各 `io.ReadAll`
- `internal/archive/mobi_reader.go:167`、`internal/archive/txt_reader.go:56` — `os.ReadFile(fp)` 整文件读入内存
- `internal/handler/upload.go:167-186` — 上传 `io.Copy(dst, src)` 无总量限制（磁盘填充）

位置（解码侧）：
- `internal/archive/thumbnail.go:363-367` — `image.Decode(bytes.NewReader(imgData))`，无像素数上限；随后 `resizeGoNative` 全量解码；PNG 解码器按 IHDR 声明的 `width×height` 直接 `image.NewNRGBA`（Go 标准库对超大尺寸不设上限，乘积溢出时 panic，未溢出则尝试 GB 级分配）
- `internal/handler/images.go:481-488` — 封面上传 `io.ReadAll(file)` 无大小限制后立刻解码

利用输入 / 攻击场景：

1. **deflate 炸弹（主链）**：做一个 `.cbz`（zip），其中 `1.jpg` 是一个全零的 deflate 流，声明解压后 20 GB（压缩后约 20 MB，deflate 极限比约 1032:1）。
   `POST /api/upload`（`multipart/form-data`，字段 `files`、`libraryId=<有 manage 权限的书库>`）→ 上传成功；
   然后任意有 view 权限的请求 `GET /api/comics/<id>/page/0` → `comic_parser.GetPageImage` → `zipReader.ExtractEntry` → `io.ReadAll` 试图分配 20 GB → 进程 OOM。
   阅读时的磁盘缓存写入（`comic_parser.go:627-640`）还会把解压结果落盘，附带打满磁盘。
2. **PNG 维度炸弹**：`POST /api/comics/<id>/cover`（multipart 上传）一个几百 KB、IHDR 声明 `65535×65535` 的 PNG → `ResizeImageToWebP` → `cwebp`/`ffmpeg`/Go 三条路径都会尝试 GB 级解码（子进程与主进程同 cgroup，同样触发容器 OOM）。
3. **TXT/MOBI 全量读**：把一个数 GB 的 `.txt` 或畸形 `.mobi` 放进书库 → `newTxtReader`/`newNativeMobiReader` 的 `os.ReadFile` 直接吃满内存。
4. 上传侧无配额：一个 canManage 账号可以反复上传填满数据盘（`upload.go:180` 无上限、无磁盘余量检查）。

修复建议：
1. 解压前读取声明 size（zip：`f.UncompressedSize64`；rar：`header.UncompressedSize`/`header.UnPackedSize`），设置单条目上限（如 64MB）与整包解压总量上限（如 2GB）与条目数上限；用 `io.LimitReader` 兜底；
2. 解压比校验（`uncompressed/compressed > 200` 直接拒绝）；
3. 解码前用 `image.DecodeConfig` 校验 `width*height ≤ 阈值`（如 1 亿像素），再 `image.Decode`；
4. 上传：限制单文件大小（如 500MB）+ 每用户/每书库配额 + 磁盘余量检查；
5. 解压/解码统一走带并发上限的 worker（防止多个请求同时放大内存）。

---

### P1-3 后台 goroutine 解析不可信内容且无 `recover`，panic/OOM 直接杀进程

**严重度：P1**（与 P1-2 同源，但这条是「进程级崩溃」而非仅请求失败）

位置：
- `internal/service/comic_parser.go:729-800` `WarmupPages()`：`go func(){ ... getPooledReader(fp) → GetImageEntries → ExtractEntry / warmupPdf ... }()`，**整个 goroutine 无 `recover`**
- `internal/handler/thumbnails.go:60-70`、`98-112`：4 个 worker goroutine 里调用 `service.GetComicThumbnail()`（内部会解析压缩包并解码图片），同样无 `recover`（`defer wg.Done()` 之外没有任何保护）
- 对照：`internal/service/scanner.go:667-676, 796-806, 1357-1412` 的扫描 worker 都写了 `recover`，说明作者已意识到解析会 panic，但上述两条路径漏了

代码片段：

```go
// internal/service/comic_parser.go:729
func WarmupPages(comicID string, startPage, count int) {
	go func() {
		fp, _, err := FindComicFilePath(comicID)   // 之后是完整解压/解析，无 defer recover()
		...
```

利用输入 / 攻击场景：
- `POST /api/comics/:id/warmup`（body `{"startPage":0,"count":50}`）——**只需 view 权限**，即触发后台 goroutine 解析该书库文件；
- `POST /api/thumbnails/manage`（`{"action":"regenerate-all"}`，admin）——对全库所有文件并发解析。
- 触发条件：书库内存在畸形文件（PDF 走 rsc.io/pdf、自研 MOBI/EPUB 解析器、图片解码）。项目自己承认 rsc.io/pdf 会 panic（`internal/archive/archive.go:919-922`、`1033-1039` 专门加了 `recover`），说明「畸形输入 → panic」在本栈里是真实存在的；只要 panic/OOM 落在上述无保护 goroutine 中，进程直接退出（Go 的 `make` 失败是 fatal，不可 recover）。

影响：整个服务崩溃重启（`restart: unless-stopped` 下形成重启循环），公网可反复触发。

修复建议：
1. 所有后台解析入口统一加 `defer func(){ if r := recover(); r != nil { log... } }()`；
2. 解析动作进入受限 worker pool（并发 1-2）并设置内存/超时熔断；
3. 与 P1-2 的解压/解码上限一起修，才能同时消除 panic 与 OOM 两条路径。

---

### P2-1 Gemini / Google Translate 密钥随错误信息回显给非管理员

**严重度：P2**（需要「AI 权限」账号，或对漫画有 manage 权限的账号；触发条件是该次出网请求失败——在 NAS 直连被墙/DNS 失败时极其常见）

位置：
- `internal/service/ai_llm.go:401` — `reqURL := fmt.Sprintf("%s/models/%s:generateContent?key=%s", apiURL, model, cfg.CloudAPIKey)`（Gemini，key 在 URL）
- `internal/service/ai_stream.go:231` — 同上（`streamGenerateContent?...&key=`）
- `internal/service/translate_engine.go:663` — `fmt.Sprintf("https://translation.googleapis.com/language/translate/v2?key=%s", url.QueryEscape(apiKey))`
- 错误回显点（把 `err.Error()` 原样返回前端）：
  - `internal/handler/ai_metadata_handler.go:63,119,237,316`
  - `internal/handler/ai_advanced_handler.go:99,274,350`
  - `internal/handler/ai_chat_handler.go:84`（SSE 流内回显）
  - `internal/handler/tag_translate_handler.go:124,258`
- 权限：`internal/middleware/auth.go:112-126` `AIRequired()` 只要求 `user.AiEnabled`，**非管理员即可**；`translate-metadata` 走 `RequireComicManagePermission`。

代码依据（错误链）：`callGemini` 中 `resp, err := client.Do(req); if err != nil { return "", tokenUsage{}, err }`（`ai_llm.go:439-442`）直接返回 `*url.Error`，其 `Error()` 形如 `Post "https://generativelanguage.googleapis.com/...:generateContent?key=AIzaSyXXXX": dial tcp ...: connect: connection refused` —— **完整 key 在字符串里**。

利用输入 / 攻击场景：普通 AI 用户 `POST /api/comics/<id>/ai-summary`，在服务器无法访问 googleapis.com（DNS 失败/超时/被墙/代理故障）时，响应体直接回显带 key 的错误串；`ai-translate-page`、`/api/ai/chat`（SSE）同理。拿到 key 后可盗用管理员付费额度。

修复建议：
1. Gemini 改用 `x-goog-api-key` 请求头（官方支持），不在 URL 携带密钥；
2. 统一错误脱敏：返回前端前过滤 `key=`/`api_key=`/`Authorization` 等，或只返回错误类别 + 请求 ID；
3. 处理 4xx/5xx 时不要回显上游原文（当前 `newLLMHTTPError` 会把上游响应体前 500 字节回显，也可能含敏感信息）。

---

### P2-2 密钥与凭据明文落盘（含 0644 权限）

**严重度：P2**

位置与存储形态：
- `internal/service/ai_config.go:94` + `:126-128` — `<DATA_DIR>/ai-config.json`，含 `cloudApiKey` 明文，`os.WriteFile(..., 0644)`：
  ```go
  data, _ := json.MarshalIndent(cfg, "", "  ")
  return os.WriteFile(aiConfigPath(), data, 0644)
  ```
- `internal/service/translate_engine.go:199-244` — `<DATA_DIR>/translate-config.json`，含 `googleApiKey`/`baiduSecret`/`deeplApiKey` 明文，0644
- `internal/jm/session.go:160-166` — `<DATA_DIR>/jm/sessions.json`，含上游 JM 登录 cookies 明文（权限 0600，较好）；该文件位于缓存卷，且 `GET /api/jm/auth/profile` 会回显 userInfo
- `internal/config/*` — `site-config.json` 同样落在 `DATA_DIR`（0644）
- 已确认安全的部分：登录口令用 bcrypt（`internal/handler/auth.go:76-80`）、用户 API Key 只存 SHA-256（`internal/store/api_key_store.go:34-70`）、AI Key 在接口回显时做了打码（`internal/handler/ai_config_handler.go:25-31`）

影响：任何能以低权限读到容器文件系统的途径（同 NAS 上的其他容器、误配的 SMB/NFS、任意文件读漏洞、备份泄露）都能直接拿走全部第三方密钥与 JM 登录态。

修复建议：密钥文件 0600；把密钥从 `DATA_DIR` 分离到独立目录/环境变量/系统 keyring；对 `sessions.json` 引入运行时加密或缩短有效期。

---

### P2-3 目录整理 hardlink 目标目录可指向任意系统路径

**严重度：P2**（需 admin 或设置写权限）

位置：`internal/service/scan_rules_directory_organize.go:44-58`、`:230-244`

```go
hardlinkTargetDir := strings.TrimSpace(rule.HardlinkTargetDir)
if hardlinkTargetDir == "" { hardlinkTargetDir = config.DefaultOrganizedLibraryDir() }
if mode == "hardlink" {
    if abs, err := filepath.Abs(hardlinkTargetDir); err == nil { hardlinkTargetDir = abs }
    if isInsideAnyScanRoot(hardlinkTargetDir) { /* 仅拒绝「落在扫描根内」，其他一律放行 */ }
}
...
targetAbs := filepath.Join(targetRoot, filepath.FromSlash(strings.TrimSuffix(targetRel, "/")))
err = hardlinkFile(sourceAbs, targetAbs)     // os.Link(source, target)
```

利用输入：`PUT /api/scan-rules`（admin）设置 `{"directoryOrganize":{"enabled":true,"mode":"hardlink","hardlinkTargetDir":"/etc","strategy":"smartdir"}}` → `POST /api/scan-rules/apply` → 服务端在 `/etc`、`/root`、`/usr/local/bin` 等任意目录创建**硬链接**（文件名来自库内相对路径，经 `sanitizePathSegment` 清洗为单级名，扩展名保留；`hardlinkFile` 遇到已存在目标会拒绝，不会覆盖）。

影响：受限于「目标名 = 库内文件名（含 .cbz/.zip 等扩展名）、内容 = 库内文件、不能覆盖」，不构成直接 RCE；但可把文件写入任意目录（污染系统目录、影响其他服务的目录扫描/内容采集），配合库内可上传内容形成有条件的落地能力。

修复建议：目标目录限制为「站点配置的整理根目录 + 位于数据/书库卷内」，显式黑名单系统目录（`/etc`、`/root`、`/usr`、`/bin`、`C:\Windows` 等）并做 `filepath.Rel` 归属校验。

---

### P2-4 正则「消毒」不完整 + `dangerouslySetInnerHTML` 渲染书内 HTML（当前由 CSP/nosniff 兜底）

**严重度：P2**（当前不可直接执行脚本；一旦 CSP 放宽即成存储型 XSS）

位置：
- `internal/archive/epub_reader.go:1347-1395` `sanitizeEpubHTML()`：仅用正则删除 **成对** 的 `<script>...</script>`、`<style>`、`<head>`、`<meta>`、`<link>`、`<title>`、`<noscript>`，并删除 `class/style/id/epub:type/xmlns` 属性；**不处理** `<img src=x onerror=...>`、未闭合的 `<script src=...>`、`<base href=...>`、`<iframe>`、`<form>`/`<input>` 等
- `internal/service/comic_parser.go:445-448`：EPUB/MOBI/AZW3/HTML 章节以 `text/html; charset=utf-8` 返回给前端
- 前端 `frontend/src/components/reader/TextReaderView.tsx:1651`：`dangerouslySetInnerHTML={{ __html: content }}`
- 当前缓解（已实测代码确认）：`internal/middleware/security.go:28-35` 下发 `script-src 'self'`（无 `unsafe-inline`）+ 全局 `X-Content-Type-Options: nosniff`；EPUB 内资源经 `internal/archive/epub_reader.go:1261-1277` 取 MIME 时走 `GetMimeType`，未知扩展名兜底为 `image/jpeg`（`internal/archive/archive.go:303-321`），因此 `<script src="/api/comics/<id>/epub-resource/evil.js">` 会被 nosniff+MIME 拦下，内联事件处理器被 CSP 拦下。

残存风险：在没有脚本执行的前提下仍可做**内容欺骗/钓鱼**（在阅读器里注入伪造的登录表单、「下载客户端」按钮、同源 `<iframe>`、`<base href>` 影响后续相对 URL），并可被用于社工；且该防护依赖「CSP 不放宽」「图片资源 MIME 兜底」两个偶然条件，任何前端改版（引入内联脚本/放宽 CSP）都会立刻升级为存储型 XSS。

修复建议：服务端用白名单消毒库（如 `bluemonday`）或前端用 DOMPurify 处理后再渲染；把书内 HTML 放进 `<iframe sandbox="allow-same-origin">`（不给 `allow-scripts`）；CSP 保持不放宽。

---

### P3 级加固建议（合并列出）

| 编号 | 事项 | 位置 |
| --- | --- | --- |
| P3-1 | `LIKE` 通配符未转义（用户输入 `%`/`_` 直接进模式串，仅影响搜索结果集，无注入）：`internal/store/series_store.go:793-796`、`internal/store/comic_query.go:1148-1152`（OPDS 搜索）；对照 `internal/store/catalog_store.go:231-234` 已正确转义，建议统一 | 同左 |
| P3-2 | 无 `libraryId` 的历史数据走 `fallbackResolve`，**缺少** 主路径上的「拒绝绝对路径 + `..` 逃逸」校验：`internal/service/file_resolver.go:117-142`（主路径校验在 `:74-86`）；另外 `ResolveContentPath` 用 `os.Stat` 跟随符号链接且不复查归属，而扫描器是会复查的（`internal/service/scanner.go:235-243`），若库目录被写入指向库外的 symlink，读取/删除会跟随 | `internal/service/file_resolver.go` |
| P3-3 | `UpdateComicFields` 用 map key 直接拼列名（当前全部调用点的 key 都是硬编码，安全）；唯一「来自 JSON」的链路是 `RevertSyncLog`（`internal/store/sync_store.go:107-127` 反序列化 `MetadataSyncLog.prevValues` 后交给 `internal/store/comic_query.go:1650-1657`），属潜在注入点，建议列名白名单化 | 同左 |
| P3-4 | `docker-compose.yml:36` 默认 `privileged: true`（其余 compose 未开）。配合应用内 admin 级能力（`internal/service/local_ai.go:79-90` 任意 `LocalBinaryPath` 执行、`internal/config/config.go:498-543` PDF 工具路径、`internal/handler/browse.go` 任意目录浏览），一旦拿到 admin 会话即等于宿主机 root；建议改为显式 `cap_add`/`security_opt` | `docker-compose.yml` |
| P3-5 | `docker-entrypoint.sh:222-226` 以 root 遍历 `/mnt/*/` 逐个 `fix_permissions`：auto 模式会 `chown -R PUID:PGID` + `chmod -R u+rwX,g+rwX`，relaxed 模式追加 `a+rwX` —— 误挂载系统目录会破坏权限；`:31-38` 用 `sed` 把 `PUID/PGID` 写入 `/etc/passwd`（字段未校验，注入换行可破坏文件） | `docker-entrypoint.sh` |
| P3-6 | 7z 参数注入：`internal/archive/archive.go:748-766` 的 `7za e -y -so -p"" <archive> <entryName>`，`entryName` 来自压缩包（攻击者可控）且 7z 会把 `-` 开头的参数当开关解析；因 `-so` 限定输出到 stdout，实际影响有限，建议以 `--` 分隔或先校验条目名 | `internal/archive/archive.go:756` |
| P3-7 | 会话 Cookie 无 `Secure` 标志（`internal/middleware/auth.go:288-290`，注释说明为兼容局域网 HTTP）；公网部署必须由反代强制 HTTPS，否则 token 可被明文嗅探（`HttpOnly=true` 已确认） | 同左 |
| P3-8 | admin 可执行任意本地二进制：`internal/service/local_ai.go:79-90`（`LocalBinaryPath` 直接 `exec.CommandContext`，参数由配置拼装）、PDF 工具路径 `internal/config/config.go:498-543`；建议只接受白名单目录内的固定文件名 | 同左 |
| P3-9 | 「清空其他缓存」会删除 `DATA_DIR` 下所有非 `*.json` 内容（`internal/handler/data_admin.go:353-366`）：默认配置下 DB 在 `/data` 不受影响，但会清掉 `jm/title-rename-log.jsonl`、`jm/cache`、`jm/download-tmp`；若运维把 `DATABASE_URL` 指到 `DATA_DIR` 内且扩展名非 `.json`，会直接删库。建议改为白名单子目录 | 同左 |
| P3-10 | `err.Error()` 直出前端的模式遍布 132 处 handler（已造成 P2-1 的密钥泄露），建议加统一脱敏中间件 | `internal/handler/*.go` |

---

## 三、已核查为安全的项（按 A–H 分类，含依据）

### A. SQL 注入 —— 已核查，未发现可注入点

- `internal/store` 非测试文件 57 个，共 94 处 `fmt.Sprintf`；逐一确认后，所有**进入 SQL 的动态片段**都只来自受控来源：
  - 动态排序：`internal/store/comic_query.go:257-291` 用 `switch opts.SortBy` 白名单化（默认回落到 `c."titleSortKey"`）；`internal/store/title_sort.go:68-79` 的 `TitleSortOrderSQL(alias, direction)` 把 `direction` 归一到 `ASC/DESC`、`alias` 来自代码字面量（调用点 `comic_query.go:290/1179`、`comic_stats.go:443/453`、`group_autodir.go:43`、`group_detect.go:40` 全是常量）；
  - `IN (?,?,...)` 占位符拼接：`comic_query.go:228/240/851/1135`、`ai_candidate_store.go:60`、`comic_batch.go:430/435/581/846/988/1016`、`comic_query.go:1199`、`large_shelf.go:60/229`、`series_store.go:397/791`、`tag_scenario.go:207`、`content_ignore.go:45` 等 —— 值均走 `?` 绑定，元素个数只决定占位符个数；
  - 动态表名/列名：`comic_batch.go:430` 的表名来自 `existingTables()`（`comic_batch.go:448-462`，先用 `sqlite_master` 查存在性的白名单字面量）、`library_reconcile.go:173/195`（字面量切片）、`internal/handler/data_admin.go:591`（`dbStatTables` 白名单）、`snapshot.go:520-545`（`Tag/TagScenario/Category` 字面量）；
  - `LIMIT/OFFSET`：`comic_query.go:1199/1201/1385/1387/1461/1463`、`internal/service/scan_rules.go:650` 用 `%d` + `int`（Go 的 `%d` 对 int 不会产出 SQL 片段）；
  - `UpdateComicFields`（`comic_query.go:1638-1658`）用 map key 当列名，但**全部 24 个调用点**的 key 都是硬编码字面量（`internal/handler/comic.go:744-767` 的 `updates["title"]` 等、`metadata_core_handler.go:107-130` 等），无用户可控 key；`RevertSyncLog` 的 JSON key 也只来自这些写入点（见 P3-3 的潜在风险说明）；
  - FTS5：`comic_query.go:16-40 ftsEscapeQuery()` 先替换 `" * ( ) { } : ^` 再对每个词加双引号并拼 `OR`，语法注入面已封闭（`comic_query.go:142-146` 以 `MATCH ?` 参数化传入）。
- 结论：**SQL 注入（含二次注入）在当前调用图下不成立**；`LIKE` 未转义仅剩语义影响（P3-1）。

### B. 路径穿越 / 任意文件读写删 —— 已核查，主链路安全

- 读取/删除的唯一解析入口 `internal/service/file_resolver.go:40-110`：强制基于书库根目录解析，**拒绝绝对路径**（`:76`），并用 `filepath.Rel` + `strings.HasPrefix(rel, "..")` 拒绝逃逸（`:82-85`），因此 `../../etc/passwd` 形态的 `Comic.Filename` 无法逃出书库（数据库里也没有任何 API 能直接改写 `filename`：改名的三条链路 `scan_rules_directory_organize.go:144-215`（移动）、`UpdateComicIdentityAfterMove`、`store.UpdateComicFields` 都只吃 sanitize 后的单级名或固定列）；
- 物理删除链路 `internal/handler/comic.go:250-292`、`content_delete_guard.go:20-63/71-166`：先 `ResolveContentPath` 再 `os.RemoveAll`，且要求 `canManage`；`RemoveContentFile`（`content_file_lifecycle.go:45-96`）额外拒绝根路径/盘符根，且用 `os.RemoveAll`（不跟随符号链接删除目标）；
- 上传落盘 `internal/handler/upload.go:129-135`：`filepath.Base(fh.Filename)` 只取单级名，配合扩展名白名单，无穿越；
- 目录整理 `scan_rules_directory_organize.go:246-290`（`buildDirectoryOrganizeRelPath`）与 `:387-407`（`sanitizePathSegment`）：所有目标段经清洗（替换 `/ \ : * ? " < > |`、去首尾 `.`/空格、`strings.Fields` 规整），`".."` 会被清成 `""`，且 `sameSlashPath`/`targetAbs` 归属校验到位（目标目录白名单问题另计 P2-3）；
- 缓存类写入（缩略图/页缓存/封面）全部以 `comicID`（DB 主键，来自查询结果）或整数 ID 命名，且先校验对象存在（`internal/handler/images.go:260-300`、`thumbnail.go:456-475`）；
- 库归属校验 `internal/service/library_ownership.go:220-304`：`canonicalPath` 解析符号链接、`pathWithin` 拒绝 `..`，扫描时对 symlink 文件单独复查归属（`scanner.go:235-243`），可防止「用 symlink 把库外文件索引进来」；
- `internal/handler/spa.go:157-300`（实际取文件在 `:198`）：静态文件服务使用 `http.FS`/`http.Dir`（内部做 `path.Clean` 与 `fs.ValidPath` 校验），无 `../` 读取；
- `internal/handler/browse.go:48-127` 任意目录列举、`internal/handler/data_admin.go:189-320` 缓存目录统计均为 admin 限定（`routes_content.go:192-196`、`:213`）。
- 遗留缺口已单列为 P3-2（fallback 分支 + symlink 复查）。

### C. 压缩包处理 —— 结论：无 Zip Slip / 无写盘穿越；有解压炸弹与崩溃面

- **Zip Slip**：`internal/archive/archive.go:360-372`（zip）、`:435-462`（rar）、`:748-766`（7z）、`epub_reader.go:1261-1279` 全部是「按条目名精确查表后读内容」，**不存在把条目路径拼到目标目录再落盘的解压动作**；唯一的落盘是页缓存 `internal/service/comic_parser.go:627-640`：`filepath.Join(cacheDir, fmt.Sprintf("%d%s", pageIndex, ext))` —— 文件名由**页序号（int）**决定，`ext` 来自 `filepath.Ext(entryName)`（不可能含分隔符），因此条目名里的 `../` 或绝对路径无法影响写盘路径；
- 批量 RAR 解压 `BatchExtractRarEntries`（`archive.go:472-515`）同样是 `{pageIdx}{ext}` 命名，安全；
- 符号链接条目：Go 的 `archive/zip` 不解压链接；`image_folder` reader（`image_folder.go:90-95`）只在 WalkDir 得到的条目名上 `Join`，无用户输入；
- 畸形压缩包：`newRarReader`/`newSevenZipReader` 对加密包、解析失败都有错误处理（`archive.go:389-430`、`:694-720`），未发现空指针/越界；MOBI 解析器对记录表做了边界校验（`mobi_reader.go:407-433`：`index` 范围、`start/end` 越界都返回错误）——**但** panic/OOM 面仍在（P1-2/P1-3）；
- **无解压上限**（`io.ReadAll`、忽略 `UncompressedSize64`）→ P1-2；**7z 参数注入** → P3-6。

### D. SSRF 与外呼 —— 元数据源安全，封面/JM 代理不安全（见 P1-1、P2-1 与 01 报告 P1-3）

- 元数据源（`metadata_anilist.go`、`metadata_bangumi.go`、`metadata_googlebooks.go`、`metadata_kitsu.go`、`metadata_mangadex.go`、`metadata_mangaupdates.go`）：请求地址全部是硬编码上游域名或固定 base + 由 `url.Values`/GraphQL variables 编码的查询参数（如 `metadata_anilist.go:14`、`:42-45`），用户输入不进入 host；`metadata_search.go:56-90` 的 `sources` 参数走 `switch` 白名单（未知值直接返回空），无法指定任意 URL；
- JM 图片代理 `internal/jm/image.go:40-70 ValidateImagePath()`：拒绝含 `://`、`\`、前导 `/`、`..` 的路径，正则白名单 `^[A-Za-z0-9_\-./]+\.(jpg|jpeg|png|webp|gif)$`、长度 ≤300，域名只能取内置池（`:205-216`），因此 `GET /api/jm/image?path=` 不能用于 SSRF；图片响应有 64MB 上限与 30s 超时（`:176-177` 常量、`:240` 的 `LimitReader`、`:190` 的 client 超时）；
- `internal/jm/client.go:46-58`、`image.go:190-200`：代理（`http.ProxyURL`）来自全局 JM 设置，**任意登录用户可改**（详情与影响见 01 报告 P1-3；本报告补充：`GET /api/jm/settings` 会原文回显该代理 URL，若运维用 `http://user:pass@host:port` 形式配置，等效于向所有登录用户泄露代理凭据——`internal/handler/jm_routes.go:173-178`）；
- AI/翻译外呼：base URL 来自管理员配置（`/api/ai/settings`、`/api/translate/config` 均 AdminRequired），非管理员无法改写，但存在密钥回显（P2-1）；
- 出网超时基本具备（`metadata_http.go:27/63` 15s、封面 15-30s、AI 120s），响应体上限在封面路径有 20MB（`metadata_apply.go:20`）、JM 图片 64MB，但 `images.go:599` 的封面 URL 分支**没有**上限（已并入 P1-1）。

### E. 命令注入 —— 已核查，无 shell 解释、无用户可控 argv

- 全仓库 `exec.Command/CommandContext` 执行点 11 处（`internal/archive/archive.go:613/704/756/897/978/1009`、`thumbnail.go:318/345`、`service/opds_pse.go:181`、`service/local_ai.go:85`），全部为 `exec.Command/CommandContext` 直接传 argv，**没有 `sh -c`、`cmd /c`、`syscall.Exec`、`StartProcess`**（已全量 grep 确认零命中）；
- 各调用点 argv 内容：
  - PDF 工具（`archive.go:1252-1330`）：`-f/-l/-r` 均为 `%d` 整数，文件路径来自 `ResolveContentPath`（绝对路径，不会以 `-` 开头）；
  - ffmpeg filter（`thumbnail.go:340-346`、`opds_pse.go:180-195`）：宽度来自 `config.GetThumbnailWidth()`/查询参数（`opds_pse.go:46` 限制 `0 ≤ maxWidth ≤ 4096` 的整数），不含字符串拼接；
  - `ebook-convert`（`archive.go:613`）：输入/输出为服务端生成的绝对路径；
  - `local_ai.go:79-90`：二进制路径与参数来自管理员配置（P3-8）；
  - **7z 的 `entryName` 是唯一「来自不可信数据」的 argv**（P3-6）。
- 结论：无命令注入；参数注入面仅 P3-6/P3-8。

### F. 模板 / 反序列化 / XXE —— 已核查，无相关风险面

- **模板**：全仓库无 `text/template`/`html/template`（grep 零命中）。章节标题模板（`internal/service/volume_template.go:63-90`）是纯字符串替换 + 正则，只写数据库 title，不参与文件路径拼接（`RenderVolumeTitle` 的 3 个调用点都是标题），无模板注入到文件系统/进程的可能；
- **XXE**：XML 解析仅 `internal/archive/epub_reader.go:214/732/950/1576/1623/1738/1786` 的 `xml.Unmarshal`（EPUB OPF/NCX/container）与 `internal/service/opds.go:601` 的输出序列化（`xml.MarshalIndent` 会自动转义，无手写字符串拼 XML）。Go 的 `encoding/xml` 不解析 DTD/外部实体、未注册的实体直接报错，因此无 XXE，也无「十亿笑」实体放大；
- **反序列化**：所有 `json.Unmarshal` 目标都是具体结构体（`internal/service/ai_*.go`、`metadata_*.go`、`internal/handler/*`）；未见 `map[string]interface{}` 直接驱动 SQL/路径的情况（唯一「map key → SQL 列名」路径是 `RevertSyncLog`，见 P3-3）；`content_delete_guard.go:151-165` 的 body 重写用 `map[string]interface{}` 但只做字段回填后重新 marshal，不进入 SQL；
- 数值越界：`internal/handler/images.go:894-899`、`opds_handler.go:496-503` 等对 index/page 做了范围与负值校验。

### G. 密钥与凭据 —— 存储与回显面已核查（问题见 P2-1、P2-2；其余安全）

- 口令：bcrypt cost 10（`internal/handler/auth.go:76-80`）；用户 API Key：仅存 SHA-256 + 常量时间比较（`internal/store/api_key_store.go:34-70`、`:145-160`），列表接口不回显 secret（`keyPrefix` 只含前 8 字符）；
- 接口回显：`GET /api/ai/settings` 对 key 打码（`internal/handler/ai_config_handler.go:25-31`），`PUT` 时若含 `****` 则保留原值（`:54-57`）——设计正确；JM 设置接口会回显代理原文（见 D 节）；
- 日志：全仓库日志语句中未发现打印 token/password/cookie/apiKey（grep `log.*(key|token|password|cookie|secret)` 仅命中不敏感的计数与用户名）；`internal/jm/client.go`/`api_account.go` 未打印凭据；错误日志缓冲区只记录 method/path/query/status（`internal/middleware/error_log.go:80-121`），但**会把完整 query string 存内存并经 `GET /api/logs`（admin）回显**，若有接口把密钥放在 query（如 `GET /api/ai/models?apiKey=`，`ai_config_handler.go:70`）则会被记录，属 P3 级别；
- 容器内无默认口令/默认密钥：`docker-entrypoint.sh`、`Dockerfile`、全部 compose 未硬编码密码；首次用户由 `POST /api/auth/register` 创建且**第一个用户即 admin**（`internal/handler/auth.go:87-92`）——该「初始化窗口」问题已由 01 报告 P1-2 记录，此处不重复。

### H. 部署面 —— 已核查（问题见 P3-4/P3-5；其余符合预期）

- 镜像内容：多阶段构建，最终镜像只含静态二进制、`docker-entrypoint.sh` 与内嵌前端；`.dockerignore` 排除了 `data/`、`.cache/`、`comics/`、`*.db`、`.git/`，且**未包含**开发日志/示例库（`dev-*.log` 等仅进入 builder 阶段，不落最终镜像）；无源码、无密钥入库；
- 运行身份：`Dockerfile` 创建 `appuser(1001)`，entrypoint 以 root 做权限修复后 `exec su-exec appuser`（`docker-entrypoint.sh:244`），常态非 root；
- 端口/挂载：仅暴露 3000（宿主 6680），挂载为 `./data:/data`、`./comics`、`./novels`、`./cache:/app/.cache`，非「挂 `/`」的过宽形态；
- 默认无鉴权：不存在；但**注册模式默认 `open`**（`internal/config/config.go:469-474`），公网暴露需显式改为 `invite/closed`（01 报告 P1-4）；
- 健康检查、`GIN_MODE=release`、时区、`TRUST_PROXY_HEADERS`（默认关）等配置合理；`privileged: true` 与 entrypoint 的递归改权限是主要部署风险（P3-4/P3-5）。

---

## 四、遗留不确定项

1. **panic 可达性未做 PoC**：P1-3 的「畸形文件 → 后台 goroutine panic → 进程退出」依赖第三方 `rsc.io/pdf` 或自研 MOBI/EPUB 解析器在具体畸形样本上的行为。仓库自身的 `recover` 注释与 `image.*` 的 panic 条件（`D:\go\src\image\image.go:95-101`）证明该风险真实存在，但我没有构造可复现样本，**未验证具体最小触发文件**。
2. **OOM 阈值为估算**：P1-2 的炸弹规模（deflate ≈1032:1）与容器内存上限（compose 未设 `mem_limit`；`deploy/nas-online` 为 512M）决定实际效果；不同部署（原生 NAS 进程、大内存主机）表现不同——大内存主机上可能只是响应极慢而非崩溃。
3. **CSP 兜底的有效性边界**：P2-4 的「外部 script 被 nosniff+MIME 拦截」结论基于 `GetMimeType` 未知扩展名兜底 `image/jpeg`（`archive.go:303-321`）与全局 nosniff；若某类资源（如 `epub-resource` 命中 `GetMimeType` 已列出的 `.gif`/`.webp`）被浏览器按其他方式处理、或未来新增 MIME 映射，需要重新评估。未在真实浏览器中验证注入样本。
4. **`ResolveContentPath` 的 symlink 复查缺口**（P3-2）需要一个「能在书库目录内创建 symlink」的前置写入原语（SMB/NFS 共享、JM 下载目录、其他容器）才能形成实际越权读取，未构造端到端链。
5. **`deploy/nas-online/docker-compose.yml` 中挂载的真实 NAS 路径**（`/vol1/<DATA_DIR>`、`/vol2/.../<COMICS_DIR>`）来自作者环境，属个人部署信息，未评估其泄露影响（仅提示：仓库内不应保留真实路径）。
6. **未覆盖**：前端 React 代码（除 P2-4 涉及的渲染点）、Flutter 客户端、`scripts/`、`release.sh`、`Makefile`、`.github/workflows`，以及 `cmd/dbcheck`、`cmd/migrate`（本地运维工具，不含 HTTP 面）。`internal/jm/` 的 30 个文件中，`api_account.go`、`api_content.go`、`backend.go`、`crypto.go`、`scramble.go` 只做了「URL 构造不引入用户可控 host」与「无凭据日志」两项定向核对，未逐行审阅其业务逻辑。

---

*报告完成时间：2026-10-09。所有结论均基于当前工作区代码（未修改任何业务代码，仅新增本报告文件）。*
