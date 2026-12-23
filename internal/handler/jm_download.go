package handler

// JM 批量下载端点(私有扩展,不属于 MOBILE_API.md 的 30 端点契约)。
//
//	GET    /api/jm/downloads/dirs         → 下载目录候选(书库管理目录 + 内置测试目录)
//	GET    /api/jm/downloads              → 任务列表(新→旧)
//	POST   /api/jm/downloads              → 新建下载任务(异步执行)
//	GET    /api/jm/downloads/:id          → 单任务进度
//	POST   /api/jm/downloads/:id/cancel   → 取消任务
//	DELETE /api/jm/downloads/:id          → 移除任务记录(不动已归档文件)
//
// 归档口径(见 internal/jm/download.go):逐章抓图 → 自有沙箱落盘 → 打包 zip →
// 写入目标目录(同一作品固定「标题.zip」,重复下载原子覆盖同一文件) → 清理沙箱 →
// 触发书库扫描入库。覆盖既有归档须请求体显式带上 overwrite=true,否则返回 409,
// 避免书库里同一本被静默替换。

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/nowen-reader/nowen-reader/internal/config"
	"github.com/nowen-reader/nowen-reader/internal/dlarchive"
	"github.com/nowen-reader/nowen-reader/internal/jm"
	"github.com/nowen-reader/nowen-reader/internal/service"
	"github.com/nowen-reader/nowen-reader/internal/store"
)

// jmDownloadDir 下载目录候选(前端下拉框数据源)。
type jmDownloadDir struct {
	Label       string `json:"label"`
	Path        string `json:"path"`
	Kind        string `json:"kind"` // library | test
	LibraryID   string `json:"libraryId,omitempty"`
	LibraryType string `json:"libraryType,omitempty"`
	CanManage   bool   `json:"canManage"`
	IsDefault   bool   `json:"isDefault"`
	Exists      bool   `json:"exists"`
}

// jmDownloadTestDir 内置测试目录(不入库):<DataDir>/jm/download-test。
// 首次使用(尚未在设置里选定书库目录)时的默认落点,避免误写书库。
func jmDownloadTestDir() string {
	return downloadTestDir("jm")
}

// downloadTestDir 在线源内置测试目录(不入库),JM/Pica 等源共用。
func downloadTestDir(source string) string {
	return filepath.Join(config.DataDir(), source, "download-test")
}

func jmDirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// jmDownloadDirCandidates 组装候选目录:启用的漫画/混合书库各根路径 + 内置测试目录。
// 默认项取自设置(命中候选才生效),否则回退测试目录。
// preferred 为该源设置里的上次下载目录;testSource 为该源测试目录命名空间(jm/pica)。
func downloadDirCandidates(uid, preferred, testSource string) []jmDownloadDir {
	out := make([]jmDownloadDir, 0, 8)
	libraries, err := store.GetAllLibraries()
	if err == nil {
		for _, lib := range libraries {
			if !lib.Enabled || lib.Type == "novel" {
				continue
			}
			canManage, _ := store.UserCanManageLibrary(uid, lib.ID)
			multi := len(lib.RootPaths) > 1
			for i, root := range lib.RootPaths {
				root = strings.TrimSpace(root)
				if root == "" {
					continue
				}
				label := lib.Name
				if multi {
					label = lib.Name + " (" + strconv.Itoa(i+1) + ")"
				}
				out = append(out, jmDownloadDir{
					Label:       label,
					Path:        filepath.Clean(root),
					Kind:        "library",
					LibraryID:   lib.ID,
					LibraryType: lib.Type,
					CanManage:   canManage,
					Exists:      jmDirExists(root),
				})
			}
		}
	}

	testDir := downloadTestDir(testSource)
	out = append(out, jmDownloadDir{
		Label:     "测试目录(不入库)",
		Path:      testDir,
		Kind:      "test",
		CanManage: true,
		Exists:    jmDirExists(testDir),
	})

	// 默认项:设置命中候选优先,否则测试目录
	preferred = strings.TrimSpace(preferred)
	defIdx := -1
	for i := range out {
		if preferred != "" && sameCleanPath(out[i].Path, preferred) {
			defIdx = i
			break
		}
	}
	if defIdx < 0 {
		for i := range out {
			if out[i].Kind == "test" {
				defIdx = i
				break
			}
		}
	}
	if defIdx >= 0 {
		out[defIdx].IsDefault = true
	}
	return out
}

// jmDownloadDirCandidates JM 下载目录候选(源内包装)。
func jmDownloadDirCandidates(uid string) []jmDownloadDir {
	return downloadDirCandidates(uid, jmService().Settings().DownloadDir, "jm")
}

func sameCleanPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	// Windows 盘符大小写不敏感
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

var (
	jmDownloadWireOnce sync.Once
	// jmDownloadMu 串行化 Start 时的目录校验与配置落盘
	jmDownloadMu sync.Mutex
)

// jmDownloads 取下载管理器并完成一次性接线(归档回调 → 书库扫描 → 自动标签;
// 标签过滤钩子 → 任务快照与写入口径同源)。
func jmDownloads() *jm.DownloadManager {
	dl := jmService().Downloads()
	jmDownloadWireOnce.Do(func() {
		// 快照即「入库后会挂上的标签」:过滤提前到详情解析点,下载列表展示与实际写入一致
		dl.SetTagFilter(func(tags []string) []string {
			kept, dropped := jmFilterTagsByBlocklist(tags)
			jmLogDroppedTags("下载快照", dropped)
			return kept
		})
		dl.SetOnZip(func(t *jm.DownloadTask) {
			if t.LibraryID == "" {
				return // 测试目录/非书库目录:不入库、不打标
			}
			go func() {
				jmClaimDownloadedArchive(t.LibraryID, t.ZipName)
				jmScanLibraryAfterDownload(t.LibraryID)
				jmRefreshComicMetrics(t.LibraryID, t.ZipName, t.ZipPath, t.ZipSize)
				jmApplyTagsWhenComicExists(t)
			}()
		})
	})
	return dl
}

// jmClaimDownloadedArchive 归档落盘后先解除同名「保留文件删除」墓碑。
// 记录级删除(deleteFiles=false)会给 (libraryId, relativePath) 写墓碑,Comic 插入触发器
// 据此静默 RAISE(IGNORE);若不先清除,重新下载/覆盖同一本时 zip 明明在盘上,
// 扫描却永远插不进书库,表现为「下载成功但书库看不到」。
// 下载是用户的显式写入意图,优先级高于历史上的墓碑。失败只记日志,不阻断入库流程。
func jmClaimDownloadedArchive(libraryID, zipName string) {
	if libraryID == "" || zipName == "" {
		return
	}
	cleared, err := store.ClearIgnoredLibraryContent(libraryID, zipName)
	if err != nil {
		log.Printf("[jm] 解除归档墓碑失败(library=%s, file=%s): %v", libraryID, zipName, err)
		return
	}
	if cleared {
		log.Printf("[jm] 已解除同名归档的删除墓碑,重新纳入书库(library=%s, file=%s)", libraryID, zipName)
	}
}

// jmScanLibraryAfterDownload 归档后触发书库扫描(全局同一时刻只允许一个扫描,
// 冲突时退避重试,最多 3 次)。
func jmScanLibraryAfterDownload(libraryID string) {
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(15 * time.Second)
		}
		if _, _, err := service.SyncLibraryByID(libraryID); err == nil {
			return
		} else if !strings.Contains(err.Error(), "already running") {
			log.Printf("[jm] 下载入库扫描失败(library=%s): %v", libraryID, err)
			return
		}
	}
	log.Printf("[jm] 下载入库扫描放弃(library=%s):扫描任务持续占用", libraryID)
}

// jmRefreshComicMetrics 归档覆盖后刷新书库记录的体积与页数。
// 书库扫描只处理「新增/删除」,同路径覆盖写回不会重建既有行,也不刷新 fileSize;
// 重复下载命中同名归档时必须显式回写这两项,否则书库仍显示旧文件的大小/页数。
// 只记日志、绝不向任务注错——下载本体已成功,刷新指标是附加增强。
func jmRefreshComicMetrics(libraryID, zipName, zipPath string, zipSize int64) {
	if libraryID == "" || zipName == "" {
		return
	}
	comicID := store.PathToID(libraryID, zipName)
	deadline := time.Now().Add(jmTagPollTimeout)
	for {
		exists, err := store.ComicRelativePathExists(libraryID, zipName, "")
		if err == nil && exists {
			if err := store.UpdateComicFileSize(comicID, zipSize); err != nil {
				log.Printf("[jm] 归档体积回写失败(comic=%s): %v", comicID, err)
			}
			// 覆盖后的页数可能与旧文件不同,直接按新归档重算(重算失败保留原值)。
			if pageCount, pErr := service.GetArchivePageCount(zipPath, true); pErr == nil && pageCount > 0 {
				if err := store.UpdateComicPageCount(comicID, pageCount); err != nil {
					log.Printf("[jm] 归档页数回写失败(comic=%s): %v", comicID, err)
				}
			}
			return
		}
		if err != nil {
			log.Printf("[jm] 归档指标:查询入库状态失败(comic=%s): %v", comicID, err)
			return
		}
		if time.Now().After(deadline) {
			log.Printf("[jm] 归档指标回写放弃(comic=%s):等待入库超时(%s)", comicID, jmTagPollTimeout)
			return
		}
		time.Sleep(jmTagPollInterval)
	}
}

// jmTagPollInterval / jmTagPollTimeout 入库打标签的存在性轮询节奏:
// 扫描通常数秒内完成;防抖兜底/重试耗尽时靠 fsnotify 补扫,轮询一并兜住。
const (
	jmTagPollInterval = 2 * time.Second
	jmTagPollTimeout  = 90 * time.Second
)

// jmAuthorPlaceholders 上游作者占位符(如 aid=1475046 实测 author=["N/A"])——
// 占位符不作为入库标签、不回填作者字段。
var jmAuthorPlaceholders = map[string]struct{}{
	"n/a": {}, "na": {}, "-": {}, "未知": {}, "未知作者": {}, "default_author": {}, "unknown": {},
}

// jmSyncAuthorName 作者名归一:trim、剔占位符(不区分大小写);无效返回空串。
func jmSyncAuthorName(author string) string {
	a := strings.TrimSpace(author)
	if a == "" {
		return ""
	}
	if _, ok := jmAuthorPlaceholders[strings.ToLower(a)]; ok {
		return ""
	}
	return a
}

// jmFilterTagsByBlocklist 按用户过滤名单(标签归一工作台维护)裁剪上游标签名,
// 返回保留/丢弃两组。下载入库自动打标与标签补全共用此口径:命中名单的标签
// 不建标签、不挂链,从源头挡住上游脏标签污染标签库。
// 名单读取失败时放行全部——过滤是增强,不得阻断打标。
func jmFilterTagsByBlocklist(tags []string) (kept, dropped []string) {
	if len(tags) == 0 {
		return tags, nil
	}
	kept, dropped, err := store.FilterBlockedTags(tags)
	if err != nil {
		log.Printf("[jm] 标签过滤名单读取失败,本次不过滤: %v", err)
		return tags, nil
	}
	return kept, dropped
}

// jmLogDroppedTags 记录被过滤名单丢弃的标签(打标是附加增强,只记日志不注错)。
func jmLogDroppedTags(stage string, dropped []string) {
	if len(dropped) == 0 {
		return
	}
	log.Printf("[jm] %s:已按过滤名单丢弃 %d 个标签: %s", stage, len(dropped), strings.Join(dropped, "、"))
}

// jmApplyTagsWhenComicExists 下载入库自动标签与作者同步(MOBILE_API.md §6):轮询等待
// 归档 zip 对应的 Comic 记录产生(PathToID 可确定性算出),然后:
// ① 挂 JM 内容标签(任务快照 tags,过滤名单命中项丢弃,不存在自动创建);
// ② 作者同步:有效作者名(非占位符)以独立 author-kind 标签挂链(与内容标签结构性区分,
// 同名内容标签撞车时日志跳过),并把 Comic.author 元数据回填(仅当为空,不覆盖刮削/手动结果)。
// 只记日志、绝不向任务注错——下载本体已成功,打标是附加增强。
func jmApplyTagsWhenComicExists(t *jm.DownloadTask) {
	if t.LibraryID == "" || t.ZipName == "" {
		return
	}
	// 标签清单 = 快照 tags(纯内容标签;作者不再并入,另走 author-kind 独立标签)
	tags := make([]string, 0, len(t.Tags))
	seen := map[string]struct{}{}
	for _, tag := range t.Tags {
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	// 过滤名单在此再兜一次(快照点已过滤,但下载耗时长,名单可能中途变更)
	if kept, dropped := jmFilterTagsByBlocklist(tags); len(dropped) > 0 {
		jmLogDroppedTags("自动标签", dropped)
		tags = kept
	}
	author := jmSyncAuthorName(t.Author)
	if author == "" && len(tags) == 0 {
		return
	}
	if !jmService().Settings().DownloadTags {
		return
	}
	comicID := store.PathToID(t.LibraryID, t.ZipName)
	deadline := time.Now().Add(jmTagPollTimeout)
	for {
		exists, err := store.ComicRelativePathExists(t.LibraryID, t.ZipName, "")
		if err == nil && exists {
			if len(tags) > 0 {
				if err := store.AddTagsToComic(comicID, tags); err != nil {
					log.Printf("[jm] 自动标签写入失败(comic=%s): %v", comicID, err)
				} else {
					log.Printf("[jm] 已自动添加 %d 个标签(comic=%s, aid=%s)", len(tags), comicID, t.Aid)
				}
			}
			// 作者独立标签(author-kind):撞既有内容标签同名时日志跳过,不影响其余流程
			if author != "" {
				if err := store.AddAuthorTagToComic(comicID, author); err != nil {
					if errors.Is(err, store.ErrAuthorNameConflictsWithTag) {
						log.Printf("[jm] 作者名与既有内容标签同名,跳过作者标签(comic=%s, author=%s)", comicID, author)
					} else {
						log.Printf("[jm] 作者标签写入失败(comic=%s): %v", comicID, err)
					}
				}
			}
			// 作者元数据回填:仅当书库记录的 author 为空,不覆盖刮削/手动结果
			if author != "" {
				if item, err := store.GetComicByID(comicID); err == nil && item != nil &&
					strings.TrimSpace(item.Author) == "" {
					if err := store.UpdateComicFields(comicID, map[string]interface{}{"author": author}); err != nil {
						log.Printf("[jm] 作者字段回填失败(comic=%s): %v", comicID, err)
					}
				}
			}
			return
		}
		if err != nil {
			log.Printf("[jm] 自动标签:查询入库状态失败(comic=%s): %v", comicID, err)
			return
		}
		if time.Now().After(deadline) {
			log.Printf("[jm] 自动标签放弃(comic=%s):等待入库超时(%s),可手动补标", comicID, jmTagPollTimeout)
			return
		}
		time.Sleep(jmTagPollInterval)
	}
}

func registerJMDownloadRoutes(g *gin.RouterGroup) {
	// 静态段先注册(与 /:id 同层级共存,gin 允许静态优先匹配)
	g.GET("/downloads/dirs", func(c *gin.Context) {
		uid := getUserID(c)
		jmOK(c, gin.H{
			"dirs":    jmDownloadDirCandidates(uid),
			"testDir": jmDownloadTestDir(),
		})
	})

	g.GET("/downloads", func(c *gin.Context) {
		jmOK(c, gin.H{"list": jmDownloads().List(), "tempRoot": jmDownloads().TempRoot()})
	})

	// 重复下载预检:返回该作品在目标目录的归档路径与是否已存在。
	// 前端在打开下载对话框/切换目录时调用,命中则提示「将覆盖」而不必等提交后才报错。
	g.GET("/downloads/check", func(c *gin.Context) {
		destDir := strings.TrimSpace(c.Query("destDir"))
		if destDir == "" {
			jmContent422(c, "destDir 必填")
			return
		}
		title := strings.TrimSpace(c.Query("title"))
		aid := strings.TrimSpace(c.Query("aid"))
		base := jm.ArchiveName(destDir, title, aid)
		jmOK(c, gin.H{
			"path":   filepath.Join(destDir, base+dlarchive.Ext),
			"name":   base + dlarchive.Ext,
			"exists": dlarchive.Exists(destDir, base),
		})
	})

	g.POST("/downloads", func(c *gin.Context) {
		var body struct {
			Aid       string   `json:"aid"`
			Title     string   `json:"title"`
			Author    string   `json:"author"`
			Pids      []string `json:"pids"`
			DestDir   string   `json:"destDir"`
			Overwrite bool     `json:"overwrite"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			jmContent422(c, err.Error())
			return
		}
		if strings.TrimSpace(body.Aid) == "" && len(body.Pids) == 0 {
			jmContent422(c, "aid 与 pids 至少提供其一")
			return
		}
		if strings.TrimSpace(body.DestDir) == "" {
			jmContent422(c, "destDir 必填")
			return
		}

		// 目标目录白名单校验:只允许书库管理中的目录(需管理权限)或内置测试目录
		uid := getUserID(c)
		var target *jmDownloadDir
		for _, dir := range jmDownloadDirCandidates(uid) {
			if sameCleanPath(dir.Path, body.DestDir) {
				d := dir
				target = &d
				break
			}
		}
		if target == nil {
			jmContent422(c, "下载目录不在候选列表中(请在书库管理中添加)")
			return
		}
		if !target.CanManage {
			c.JSON(403, gin.H{"detail": "Forbidden: 无该书库的管理权限"})
			return
		}

		// 重复下载预检:同一作品在目标目录已归档时不静默覆盖,需显式 overwrite。
		archiveName := jm.ArchiveName(target.Path, body.Title, body.Aid)
		if !body.Overwrite && dlarchive.Exists(target.Path, archiveName) {
			c.JSON(409, gin.H{
				"detail":   "该作品在目标目录已存在:「" + archiveName + dlarchive.Ext + "」。继续下载会覆盖书库中的这一份,请确认后重试",
				"path":     filepath.Join(target.Path, archiveName+dlarchive.Ext),
				"conflict": true,
			})
			return
		}

		jmDownloadMu.Lock()
		task, err := jmDownloads().Start(jm.DownloadRequest{
			Aid:       body.Aid,
			Title:     body.Title,
			Author:    body.Author,
			Pids:      body.Pids,
			DestDir:   target.Path,
			DestLabel: target.Label,
			LibraryID: target.LibraryID,
		})
		// 记住本次选择(设置读写失败不影响任务)
		if err == nil {
			st := jmService().Settings()
			if !sameCleanPath(st.DownloadDir, target.Path) {
				st.DownloadDir = target.Path
				_ = jmService().SaveSettings(st)
			}
		}
		jmDownloadMu.Unlock()

		if err != nil {
			jmFailErr(c, err, "创建下载任务失败")
			return
		}
		jmOK(c, task)
	})

	g.GET("/downloads/:id", func(c *gin.Context) {
		task := jmDownloads().Get(c.Param("id"))
		if task == nil {
			jmFail(c, jm.CodeNotFound, "任务不存在", nil)
			return
		}
		jmOK(c, task)
	})

	g.POST("/downloads/:id/cancel", func(c *gin.Context) {
		if !jmDownloads().Cancel(c.Param("id")) {
			jmFail(c, jm.CodeNotFound, "任务不存在或已结束", nil)
			return
		}
		jmOK(c, gin.H{"ok": true})
	})

	g.DELETE("/downloads/:id", func(c *gin.Context) {
		if !jmDownloads().Remove(c.Param("id")) {
			jmFail(c, jm.CodeNotFound, "任务不存在", nil)
			return
		}
		jmOK(c, gin.H{"ok": true})
	})
}
