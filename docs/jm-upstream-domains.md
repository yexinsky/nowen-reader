# JM 上游域名:半死节点记录与复检手册

上游(禁漫)的 API CDN 是按域名池轮换的,池子由 `internal/jm/domains.go` 维护:
优先级 `JM_API_DOMAINS` > 动态更新(`after_init` 域名更新服务,TTL 6h)> 静态默认。
换域本身是常态,但**换出来的节点不一定健康**——有的域能握手、能返回正确信封,
只是某个端点族的载荷是空的。这类节点在这里统一叫「半死节点」。

本文是半死节点的**固化记录**:哪些域、哪条端点、什么症状、什么日期、怎么复检、
修好后怎么放回来。代码侧的落点是 `internal/jm/domains.go` 的
`defaultSkipAPIDomains` 与 `/api/jm/health` 的 `skipped` / `degraded` 字段。

## 1. 当前排除名单

| 域名 | 端点族 | 症状 | 首次记录 | 状态 |
| --- | --- | --- | --- | --- |
| `www.cdnutc.cc` | `/chapter` | HTTP 200 + `code:200` + `name`/`series`/`tags` 齐全,但 `images` 恒为空数组;`/chapter_view_template` 直接 HTTP 500 空 body;`/latest` 能解析但 `list` 为空 | 2026-12-07 | 排除中 |

同一时刻的健康对照(2026-12-07 走代理 127.0.0.1:5070,出口 142.91.109.1):

| 域名 | `/chapter` images | `/album` | `/chapter_view_template` |
| --- | --- | --- | --- |
| `www.cdnutc.club` | 86 | 正常 | 200,86 图,`scramble_id=220980` |
| `www.cdngwc.net` | 86 | 正常 | 200,86 图 |
| `www.cdngwc.club` | 86 | 正常 | 200,86 图 |
| `www.cdnutc.cc` | **0** | 正常 | **500** |

注意 `/album` 在坏域上是正常的,所以只看"章节能不能列出来"是发现不了它的:
章节标题、话数、封面全都有,点进去才是空的。这也是用户在界面上看到的
「点击本子→开始阅读→本章暂无内容」。

## 2. 为什么必须两层机制

- **运行时降级名单**(`degradedDomainTTL = 10min`,`degradedDomainsSnapshot`):
  第一次撞上空载荷时把该域排到池尾,并让 `/chapter` 换下一个域重试。
  好处是自动、不需要人;坏处是 TTL 到期会重新首选,于是每 10 分钟又空一遍。
- **固化排除名单**(`defaultSkipAPIDomains`):复现多次、结论稳定的域名直接不进池。
  好处是启动即生效、不会被 TTL 反复放回;坏处是需要人改表(本文就是改表的依据)。

两层叠加的效果:坏域既不参与首选,也不会在降级期结束时被放回。

## 3. 复检方法

### 3.1 看运行时状态(最快)

```bash
curl -s http://<NAS>:6681/api/jm/health | jq '.data.apiDomains // .apiDomains'
```

关注三个字段:

- `active`:当前生效池,`active[0]` 就是首选;
- `skipped`:固化排除名单(本文表格的机器可读版本);
- `degraded`:`域名|端点族` 形式的运行时降级条目,例如 `www.cdnutc.cc|chapter`。

### 3.2 逐域实测 `/chapter`(确认某域是否已修好)

在仓库根目录放一个临时探针(用完删掉,不要提交),`go test` 直接跑:

```go
// internal/jm/zz_domaincheck_test.go
package jm

import (
	"context"
	"os"
	"testing"
)

func TestZZDomainCheck(t *testing.T) {
	if os.Getenv("JM_PROBE") == "" {
		t.Skip("set JM_PROBE=1")
	}
	c := NewClient(os.Getenv("JM_PROBE_PROXY"), nil)
	for _, d := range []string{"www.cdnutc.cc", "www.cdnutc.club", "www.cdngwc.net", "www.cdngwc.club"} {
		ch, err := c.fetchChapterTemplate(context.Background(), d, "462414")
		if err != nil {
			t.Logf("%-18s template ERR %v", d, err)
			continue
		}
		t.Logf("%-18s template images=%d scramble=%s", d, len(ch.Images), ch.Scramble)
	}
}
```

```powershell
$env:JM_PROBE=1; $env:JM_PROBE_PROXY="http://127.0.0.1:5070"
go test ./internal/jm/ -run TestZZDomainCheck -v -count=1
```

判定标准(必须同时满足才认为「已修好」):

1. 同一个 `pid` 连测 **5 次**,`/chapter` 的 `images` 数量 5 次都 > 0;
2. `/album` 仍有 `series`(确认没退化成另一种坏法);
3. `/chapter_view_template` 返回 200 且能解析出 `images` + `scramble_id`。

只要有一次是 0,就继续留在排除名单里——这类节点是间歇性的,单次成功不算数
(2026-12 的实测里 `www.cdnutc.club` 就有过 2/5 次 HTTP 500,但并不空图,属于可接受抖动)。

## 4. 修好之后怎么放回来

按优先级从低到高,三选一:

1. **临时放开(不改代码)**:容器加环境变量 `JM_API_SKIP_DOMAINS`,显式列出要排除的域。
   ```yaml
   environment:
     - JM_API_SKIP_DOMAINS=www.cdngwc.net   # 例:只排这一个
   ```
   语义:`JM_API_SKIP_DOMAINS` **一旦设置就以它为准**,空串表示"不排除任何域";
   要回到代码里的默认表就删掉这个变量(而不是写空串)。
2. **改固化表(推荐,留痕)**:编辑 `internal/jm/domains.go` 的 `defaultSkipAPIDomains`,
   删掉该域,同时在本文表格里把「状态」改成「已修复 YYYY-MM-DD,复检 5/5 通过」。
3. **加新条目**:发现新的半死域时,先在 `defaultSkipAPIDomains` 加域 + 注释一行症状,
   再在本文表格补一行(域名、端点族、症状、首次记录日期),最后重启镜像生效。

## 5. 相关位置索引

| 位置 | 作用 |
| --- | --- |
| `internal/jm/domains.go:231` | `defaultSkipAPIDomains`:固化排除名单 |
| `internal/jm/domains.go:237` | `skipAPIDomains()`:`JM_API_SKIP_DOMAINS` 覆盖逻辑 |
| `internal/jm/domains.go:247` | `excludeSkippedDomains()`:剔除;剔空则回退为不排除 |
| `internal/jm/domains.go:190` | `orderDomainsByFamily()`:运行时降级重排 |
| `internal/jm/api_content.go:441` | `fetchChapterMap()`:空载荷换域 + 模板兜底 |
| `internal/jm/download.go:493` | `totalImages==0` 直接判失败,不再产出 0 页 zip |
| `/api/jm/health` | `active` / `skipped` / `degraded` / `source` / `stale` |
