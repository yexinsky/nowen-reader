"use client";

/**
 * JM 在线源 · 首页(推荐 / 最新 / 连载表)
 * PRD docs/PRD_JM_SOURCE.md M3
 *
 * - 推荐:#8 promote,serialization 区块渲染为「查看连载表」入口卡片,static 区块横向卡片流
 * - 最新:#9 latest,「加载更多」按钮 + 触底自动加载;上游无 total,满页视为可能有下一页,空页终止
 * - 连载表:#10 serialization,星期(1-7) + 类型(全部/漫画/韩漫)筛选 + 分页,默认今天(周日 0 → 7)
 * - 标签页首次激活时挂载,切回不重复请求(保持挂载 + 隐藏的简单缓存)
 */

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useSearchParams } from "react-router-dom";
import {
  Bookmark,
  CalendarCheck,
  CalendarDays,
  ChevronRight,
  Coins,
  Compass,
  Heart,
  History,
  LibraryBig,
  Loader2,
  Search,
  Sparkles,
  Tag,
} from "lucide-react";
import { PageContent, PageHeader } from "@/components/PageHeader";
import { OnlineSourceSwitch } from "@/components/OnlineSourceSwitch";
import { SheetBody, SheetHeader, SheetOverlay, sheetCardClass } from "@/components/Sheet";
import { BackToTopButton } from "@/components/jm/BackToTopButton";
import { JmDownloadTasksButton } from "@/components/jm/download/DownloadTasks";
import { JmErrorCard, JmGate } from "@/components/jm/JmGate";
import { JmComicCard } from "@/components/jm/ComicCard";
import { JmComicGrid } from "@/components/jm/ComicGrid";
import { JmBatchSelectionProvider } from "@/components/jm/download/BatchDownload";
import { JmSignCalendar } from "@/components/jm/SignCalendar";
import { resolveJmUrl } from "@/lib/jm/config";
import {
  isJmApiError,
  jmLatest,
  jmPromote,
  jmSearch,
  jmSerialization,
  jmSignStatus,
} from "@/lib/jm/client";
import { useJmSession } from "@/lib/jm/session";
import type {
  JmComicItem,
  JmPromoteSection,
  JmSerializationDay,
  JmSerializationType,
  JmSignStatus,
  JmWeekCategory,
} from "@/lib/jm/types";

const TABS = [
  { key: "recommend", label: "推荐" },
  { key: "latest", label: "最新" },
  { key: "weekly", label: "每周热门" },
  { key: "serialization", label: "连载表" },
] as const;

type TabKey = (typeof TABS)[number]["key"];

const HOME_SCROLL_STORAGE_KEY = "jm:homeScrollY";

function parseTabKey(raw: string | null): TabKey {
  if (raw === "recommend" || raw === "latest" || raw === "weekly" || raw === "serialization") {
    return raw;
  }
  return "recommend";
}

const WEEK_DAYS: { value: JmSerializationDay; label: string }[] = [
  { value: 1, label: "周一" },
  { value: 2, label: "周二" },
  { value: 3, label: "周三" },
  { value: 4, label: "周四" },
  { value: 5, label: "周五" },
  { value: 6, label: "周六" },
  { value: 7, label: "周日" },
];

const SERIAL_TYPES: { value: JmSerializationType; label: string }[] = [
  { value: "all", label: "全部" },
  { value: "manga", label: "漫画" },
  { value: "hanman", label: "韩漫" },
];

/** 今天对应的连载表 day(1=周一…7=周日;getDay 周日=0 → 7) */
function todaySerializationDay(): JmSerializationDay {
  const dow = new Date().getDay();
  return (dow === 0 ? 7 : dow) as JmSerializationDay;
}

function parseSerializationDay(raw: string | null): JmSerializationDay {
  const n = Number(raw);
  if (Number.isInteger(n) && n >= 1 && n <= 7) return n as JmSerializationDay;
  return todaySerializationDay();
}

function parseSerializationType(raw: string | null): JmSerializationType {
  if (raw === "all" || raw === "manga" || raw === "hanman") return raw;
  return "all";
}

function trimTrailingZero(s: string): string {
  return s.endsWith(".0") ? s.slice(0, -2) : s;
}

function formatCount(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1e4) return `${trimTrailingZero((n / 1e4).toFixed(1))}万`;
  return String(n);
}

export default function JmHomePage() {
  return (
    <>
      <PageHeader
        title="在线漫画"
        description="推荐 · 最新 · 每周热门 · 连载表"
        icon={Compass}
        width="management"
        actions={
          <>
            <OnlineSourceSwitch active="jm" />
            <JmDownloadTasksButton />
          </>
        }
      />
      <PageContent width="management">
        <JmGate>
          <HomeContent />
        </JmGate>
      </PageContent>
    </>
  );
}

function HomeContent() {
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseTabKey(searchParams.get("tab"));

  // 已挂载过的标签保持挂载(隐藏),切回不重复请求
  const [mountedTabs, setMountedTabs] = useState<Record<TabKey, boolean>>(() => ({
    recommend: activeTab === "recommend",
    latest: activeTab === "latest",
    weekly: activeTab === "weekly",
    serialization: activeTab === "serialization",
  }));

  useEffect(() => {
    setMountedTabs((prev) => (prev[activeTab] ? prev : { ...prev, [activeTab]: true }));
  }, [activeTab]);

  // 挂载后恢复上次滚动位置(从详情页返回时保持阅读位置)
  useEffect(() => {
    let saved = 0;
    try {
      saved = Number(sessionStorage.getItem(HOME_SCROLL_STORAGE_KEY) || "0");
    } catch {
      saved = 0;
    }
    if (!Number.isFinite(saved) || saved <= 0) return;

    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      raf2 = requestAnimationFrame(() => {
        window.scrollTo(0, saved);
      });
    });
    return () => {
      cancelAnimationFrame(raf1);
      if (raf2) cancelAnimationFrame(raf2);
    };
  }, []);

  // 被动监听滚动并在卸载时保存当前滚动位置
  useEffect(() => {
    const saveScroll = () => {
      try {
        sessionStorage.setItem(HOME_SCROLL_STORAGE_KEY, String(Math.round(window.scrollY)));
      } catch {
        // 忽略隐私模式/配额错误
      }
    };
    window.addEventListener("scroll", saveScroll, { passive: true });
    return () => {
      window.removeEventListener("scroll", saveScroll);
      saveScroll();
    };
  }, []);

  const switchTab = useCallback(
    (key: TabKey) => {
      setMountedTabs((prev) => (prev[key] ? prev : { ...prev, [key]: true }));
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set("tab", key);
          return next;
        },
        { replace: true }
      );
      try {
        sessionStorage.setItem(HOME_SCROLL_STORAGE_KEY, "0");
      } catch {
        // ignore
      }
      window.scrollTo(0, 0);
    },
    [setSearchParams]
  );

  return (
    <div>
      <UserCard />

      {/* 吸顶主标签栏 */}
      <div className="sticky top-0 z-20 -mx-4 mb-4 flex flex-nowrap items-center gap-2 overflow-x-auto scrollbar-hide border-b border-border/40 bg-background/90 px-4 py-2.5 backdrop-blur-md sm:mx-0 sm:border-b-0 sm:bg-background/90 sm:px-0">
        {TABS.map((tab) => (
          <button
            key={tab.key}
            type="button"
            onClick={() => switchTab(tab.key)}
            className={`shrink-0 whitespace-nowrap rounded-full px-4 py-1.5 text-sm font-medium transition-all ${
              activeTab === tab.key
                ? "bg-accent text-white"
                : "border border-border/40 bg-card text-muted hover:border-border hover:text-foreground"
            }`}
          >
            {tab.label}
          </button>
        ))}
      </div>

      {/* 标签面板:懒挂载 + hidden 缓存 */}
      {TABS.map((tab) => (
        <div key={tab.key} className={activeTab === tab.key ? "" : "hidden"}>
          {mountedTabs[tab.key] &&
            (tab.key === "recommend" ? (
              <RecommendTab onOpenSerialization={() => switchTab("serialization")} />
            ) : tab.key === "latest" ? (
              <LatestTab />
            ) : tab.key === "weekly" ? (
              <WeeklyTab />
            ) : (
              <SerializationTab />
            ))}
        </div>
      ))}

      <BackToTopButton />
    </div>
  );
}

/* ── 顶部用户卡(登录态由 JmGate 保证) ──
 * 首屏优先:用户卡压成**单行**(头像 + 名字/等级 + 三个数值 + 快捷入口),
 * 签到从整月日历收成右侧角标按钮(点开底部抽屉),让第一行封面出现在折叠线以上。 */

function UserCard() {
  const { userInfo } = useJmSession();
  const [signOpen, setSignOpen] = useState(false);
  const [signStatus, setSignStatus] = useState<JmSignStatus | null>(null);

  // 挂载时静默拉取签到状态,让红点/已签到态在首页立即可见
  useEffect(() => {
    if (!userInfo) return;
    let cancelled = false;
    jmSignStatus()
      .then((status) => {
        if (!cancelled) setSignStatus(status);
      })
      .catch(() => {
        // 静默失败,不影响首页展示
      });
    return () => {
      cancelled = true;
    };
  }, [userInfo]);

  if (!userInfo) return null;

  const avatarUrl = resolveJmUrl(userInfo.avatarUrl);
  const initial = (userInfo.username || "?").trim().charAt(0).toUpperCase() || "?";

  const quickLinks = [
    { href: "/jm/search", icon: Search, label: "搜索" },
    // 与标签栏的「每周热门」(周排行 mv_w)区分:这里进的是「每周必看」期数页
    { href: "/jm/week", icon: CalendarDays, label: "每周必看" },
    { href: "/jm/favorites", icon: Bookmark, label: "收藏" },
    { href: "/jm/tags", icon: Tag, label: "标签" },
    { href: "/jm/history", icon: History, label: "历史" },
  ];

  return (
    <section className="mb-4 rounded-xl border border-border bg-card px-3 py-2.5 sm:px-4">
      <div className="flex items-center gap-3">
        {/* 头像 + 名字/等级 */}
        <div className="flex min-w-0 flex-1 items-center gap-2.5">
          {avatarUrl ? (
            <img
              src={avatarUrl}
              alt={userInfo.username}
              loading="lazy"
              className="h-10 w-10 shrink-0 rounded-full object-cover ring-1 ring-border"
            />
          ) : (
            <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-accent/15 text-base font-semibold text-accent">
              {initial}
            </span>
          )}
          <div className="min-w-0">
            <div className="flex items-center gap-1.5">
              <span className="truncate text-sm font-semibold text-foreground">
                {userInfo.username}
              </span>
              {userInfo.vip && (
                <span className="shrink-0 rounded-full bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-semibold text-amber-500">
                  VIP
                </span>
              )}
              <span className="shrink-0 rounded-full bg-accent/10 px-1.5 py-0.5 text-[10px] font-medium text-accent">
                Lv.{userInfo.level}
              </span>
            </div>
            {/* 数值压成一行小字,省掉原来的三行换行 */}
            <p className="mt-0.5 flex flex-wrap items-center gap-x-2.5 gap-y-0 text-[11px] text-muted">
              <span className="flex items-center gap-0.5">
                <Heart className="h-3 w-3" />
                {userInfo.favorites}/{userInfo.canFavorites}
              </span>
              <span className="flex items-center gap-0.5">
                <Coins className="h-3 w-3" />
                {formatCount(userInfo.coin)}
              </span>
              <span className="flex items-center gap-0.5">
                <Sparkles className="h-3 w-3" />
                {formatCount(userInfo.exp)}
              </span>
            </p>
          </div>
        </div>

        {/* 签到角标:未签到显示红点强调,已签到转为灰色勾 */}
        <button
          type="button"
          onClick={() => setSignOpen(true)}
          title={signStatus?.todaySigned ? "今日已签到 · 查看本月记录" : "每日签到"}
          className={`relative inline-flex h-8 shrink-0 items-center gap-1 rounded-lg border px-2.5 text-xs font-medium transition-colors ${
            signStatus?.todaySigned
              ? "border-border bg-background text-muted hover:text-foreground"
              : "border-accent/50 bg-accent/10 text-accent hover:bg-accent/15"
          }`}
        >
          <CalendarCheck className="h-3.5 w-3.5" />
          签到
          {signStatus && !signStatus.todaySigned && (
            <span className="absolute -right-0.5 -top-0.5 h-2 w-2 rounded-full bg-accent ring-2 ring-card" />
          )}
        </button>
      </div>

      {/* 快捷入口压成一行(手机上不再换行占三行):5 个入口等分整行。
          手机宽度下只留文字(图标会挤掉「每周必看」的最后一个字),sm 以上带上图标 */}
      <div className="mt-2 grid grid-cols-5 gap-1">
        {quickLinks.map(({ href, icon: Icon, label }) => (
          <Link
            key={href}
            href={href}
            className="inline-flex h-7 min-w-0 items-center justify-center gap-1 rounded-full border border-border/60 bg-background px-1 text-[11px] text-muted transition-colors hover:border-accent/50 hover:text-foreground"
          >
            <Icon className="hidden h-3.5 w-3.5 shrink-0 sm:block" />
            <span className="truncate">{label}</span>
          </Link>
        ))}
      </div>

      {/* 签到抽屉:整月日历 + 签到按钮,只在点开时挂载(省首屏一次请求) */}
      {signOpen && (
        <SheetOverlay onClose={() => setSignOpen(false)}>
          <div className={sheetCardClass} onClick={(e) => e.stopPropagation()}>
            <SheetHeader
              title={
                <>
                  <CalendarCheck className="h-4 w-4 shrink-0 text-accent" />
                  每日签到
                </>
              }
              onClose={() => setSignOpen(false)}
            />
            <SheetBody className="px-4 py-4">
              <JmSignCalendar bare onStatus={setSignStatus} onSigned={() => setSignOpen(false)} />
            </SheetBody>
          </div>
        </SheetOverlay>
      )}
    </section>
  );
}

/* ── 会话级缓存:从二级页返回首页时命中缓存,不重新拉取上游数据 ──
 * 带 TTL:隔天再进来时不再拿昨天的推荐当"最新"(TTL 内返回首页仍是即时的)。 */

/** 缓存有效期:10 分钟。超过即视为过期,切回该标签会重新拉取 */
const HOME_TTL_MS = 10 * 60 * 1000;

const homeTabCache: {
  at?: number;
  sections?: JmPromoteSection[];
  latest?: { items: JmComicItem[]; page: number; hasNext: boolean; ended: boolean };
  weekly?: { items: JmComicItem[]; page: number; hasNext: boolean };
} = {};

/** 缓存是否仍在有效期内(无时间戳视为过期) */
function cacheFresh(): boolean {
  const at = homeTabCache.at;
  return typeof at === "number" && Date.now() - at < HOME_TTL_MS;
}

/** 写入任意一格缓存时刷新时间戳,让整份缓存一起过期 */
function touchHomeCache(): void {
  homeTabCache.at = Date.now();
}

/* ── 推荐(#8 promote) ── */

function RecommendTab({ onOpenSerialization }: { onOpenSerialization: () => void }) {
  const initialCache = cacheFresh() ? homeTabCache.sections : undefined;
  const [sections, setSections] = useState<JmPromoteSection[] | null>(() => initialCache ?? null);
  const [loading, setLoading] = useState(!initialCache);
  const [error, setError] = useState<unknown>(null);
  const reqRef = useRef(0);

  const load = useCallback(async () => {
    const req = ++reqRef.current;
    setLoading(true);
    setError(null);
    try {
      const data = await jmPromote();
      if (reqRef.current !== req) return;
      homeTabCache.sections = data.sections;
      touchHomeCache();
      setSections(data.sections);
    } catch (err) {
      if (reqRef.current !== req) return;
      setError(err);
    } finally {
      if (reqRef.current === req) setLoading(false);
    }
  }, []);

  useEffect(() => {
    // 缓存仍在有效期内时跳过首拉(返回首页不重新请求);过期则重新拉取
    const cached = cacheFresh() ? homeTabCache.sections : undefined;
    if (cached) {
      setSections(cached);
      setLoading(false);
      return;
    }
    load();
  }, [load]);

  if (loading) return <GridSkeleton />;
  if (error) return <JmErrorCard error={error} onRetry={load} />;
  if (!sections || sections.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center py-16 text-center">
        <div className="mb-3 flex h-14 w-14 items-center justify-center rounded-lg bg-muted/10">
          <Compass className="h-7 w-7 text-muted/40" />
        </div>
        <p className="mb-4 text-sm text-muted">暂无推荐内容</p>
        <button
          type="button"
          onClick={load}
          className="rounded-lg border border-border px-4 py-1.5 text-xs font-medium text-foreground transition-colors hover:bg-card-hover"
        >
          重新加载
        </button>
      </div>
    );
  }

  const serialSections = sections.filter((s) => s.kind === "serialization");
  const staticSections = sections.filter(
    (s) => s.kind === "static" && Array.isArray(s.list) && s.list.length > 0
  );
  // 推荐区所有漫画:批量下载按这个池子算「全选本页」,跨区块一并勾选
  const recommendComics: JmComicItem[] = staticSections.flatMap((s) => s.list ?? []);

  return (
    <div className="space-y-6">
      {/* 整块挂多选容器:推荐区的封面都能直接勾选批量下载,不必先点进详情页 */}
      <JmBatchSelectionProvider comics={recommendComics}>
        {/* serialization 区块 → 「查看连载表」入口卡片(切到连载表标签) */}
        {serialSections.map((s) => (
          <button
            key={s.key}
            type="button"
            onClick={onOpenSerialization}
            className="group flex w-full items-center justify-between rounded-xl border border-border bg-card p-4 text-left transition-colors hover:border-accent/40 hover:bg-card-hover"
          >
            <span className="flex min-w-0 items-center gap-3">
              <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-accent/10 text-accent">
                <LibraryBig className="h-5 w-5" />
              </span>
              <span className="min-w-0">
                <span className="block truncate text-sm font-semibold text-foreground">
                  {s.title || "连载更新"}
                </span>
                <span className="mt-0.5 block text-xs text-muted">
                  按星期浏览本周连载,支持漫画 / 韩漫筛选
                </span>
              </span>
            </span>
            <ChevronRight className="h-5 w-5 shrink-0 text-muted transition-transform group-hover:translate-x-0.5" />
          </button>
        ))}

        {/* static 区块 → 标题 + 横向滚动卡片流 */}
        {staticSections.map((s) => (
          <section key={s.key}>
            <h2 className="mb-3 flex items-center gap-2 text-sm font-semibold text-foreground">
              <Sparkles className="h-4 w-4 text-accent" />
              {s.title}
            </h2>
            <div className="flex gap-3 overflow-x-auto pb-2">
              {(s.list ?? []).map((comic, index) => (
                <div key={`${comic.aid}-${index}`} className="w-32 shrink-0 sm:w-36">
                  <JmComicCard comic={comic} />
                </div>
              ))}
            </div>
          </section>
        ))}
      </JmBatchSelectionProvider>
    </div>
  );
}

/* ── 最新(#9 latest,分页加载) ── */

function LatestTab() {
  // 缓存过期(隔天再进来)时当作没有缓存,重新拉第一页
  const cached = cacheFresh() ? homeTabCache.latest : undefined;
  const [items, setItems] = useState<JmComicItem[]>(() => cached?.items ?? []);
  const [page, setPage] = useState(() => cached?.page ?? 0);
  const [hasNext, setHasNext] = useState(() => cached?.hasNext ?? true);
  const [loading, setLoading] = useState(!cached);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<unknown>(null);
  // 上游无 total,满页即认为可能有下一页;空页(或 hasNext=false)视为终止
  const [ended, setEnded] = useState(() => cached?.ended ?? false);
  const reqRef = useRef(0);

  const loadPage = useCallback(async (nextPage: number) => {
    const req = ++reqRef.current;
    setError(null);
    if (nextPage === 1) {
      setLoading(true);
    } else {
      setLoadingMore(true);
    }
    try {
      const data = await jmLatest(nextPage);
      if (reqRef.current !== req) return;
      setPage(nextPage);
      setHasNext(data.hasNext);
      const merged =
        nextPage === 1 ? data.list : [...(homeTabCache.latest?.items ?? []), ...data.list];
      homeTabCache.latest = {
        items: merged,
        page: nextPage,
        hasNext: data.hasNext,
        ended: !data.hasNext || data.list.length === 0,
      };
      touchHomeCache();
      setItems(merged);
      if (!data.hasNext || data.list.length === 0) setEnded(true);
    } catch (err) {
      if (reqRef.current !== req) return;
      setError(err);
    } finally {
      if (reqRef.current === req) {
        setLoading(false);
        setLoadingMore(false);
      }
    }
  }, []);

  useEffect(() => {
    if (cacheFresh() && homeTabCache.latest) {
      setLoading(false);
      return;
    }
    loadPage(1);
  }, [loadPage]);

  const canLoadMore = hasNext && !ended;
  const loadMore = useCallback(() => {
    if (loading || loadingMore || error || !canLoadMore) return;
    loadPage(page + 1);
  }, [loading, loadingMore, error, canLoadMore, page, loadPage]);

  const sentinelRef = useBottomAutoLoad(loadMore, !loading && !error && canLoadMore);

  if (loading) return <GridSkeleton />;
  if (error && items.length === 0) {
    return <JmErrorCard error={error} onRetry={() => loadPage(1)} />;
  }

  return (
    <div>
      <JmBatchSelectionProvider comics={items}>
        <JmComicGrid comics={items} emptyText="暂无最新更新" />
      </JmBatchSelectionProvider>
      {items.length > 0 && (
        <div ref={sentinelRef}>
          <LoadMoreFooter
            loadingMore={loadingMore}
            error={error}
            canLoadMore={canLoadMore}
            ended={ended}
            onLoadMore={loadMore}
            onRetry={() => loadPage(page + 1)}
          />
        </div>
      )}
    </div>
  );
}

/* ── 每周热门(#13 search 的周排行 mv_w,对齐原应用板块) ── */

function WeeklyTab() {
  // 缓存过期(隔天再进来)时当作没有缓存,重新拉第一页
  const cached = cacheFresh() ? homeTabCache.weekly : undefined;
  const [items, setItems] = useState<JmComicItem[]>(() => cached?.items ?? []);
  const [page, setPage] = useState(() => cached?.page ?? 0);
  const [hasNext, setHasNext] = useState(() => cached?.hasNext ?? true);
  const [loading, setLoading] = useState(!cached);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const reqRef = useRef(0);

  const loadPage = useCallback(async (nextPage: number) => {
    const req = ++reqRef.current;
    setError(null);
    if (nextPage === 1) {
      setLoading(true);
    } else {
      setLoadingMore(true);
    }
    try {
      // 周排行:无关键字走 /categories/filter 分支(mv_w 合法),页大小 80
      const data = await jmSearch({ sort: "mv_w", page: nextPage });
      if (reqRef.current !== req) return;
      setPage(nextPage);
      setHasNext(data.hasNext);
      const merged =
        nextPage === 1 ? data.list : [...(homeTabCache.weekly?.items ?? []), ...data.list];
      homeTabCache.weekly = { items: merged, page: nextPage, hasNext: data.hasNext };
      touchHomeCache();
      setItems(merged);
    } catch (err) {
      if (reqRef.current !== req) return;
      setError(err);
    } finally {
      if (reqRef.current === req) {
        setLoading(false);
        setLoadingMore(false);
      }
    }
  }, []);

  useEffect(() => {
    if (cacheFresh() && homeTabCache.weekly) {
      setLoading(false);
      return;
    }
    loadPage(1);
  }, [loadPage]);

  const canLoadMore = hasNext;
  const loadMore = useCallback(() => {
    if (loading || loadingMore || error || !canLoadMore) return;
    loadPage(page + 1);
  }, [loading, loadingMore, error, canLoadMore, page, loadPage]);

  const sentinelRef = useBottomAutoLoad(loadMore, !loading && !error && canLoadMore);

  if (loading) return <GridSkeleton />;
  if (error && items.length === 0) {
    return <JmErrorCard error={error} onRetry={() => loadPage(1)} />;
  }

  return (
    <div>
      <JmBatchSelectionProvider comics={items}>
        <JmComicGrid comics={items} emptyText="暂无每周热门" />
      </JmBatchSelectionProvider>
      {items.length > 0 && (
        <div ref={sentinelRef}>
          <LoadMoreFooter
            loadingMore={loadingMore}
            error={error}
            canLoadMore={canLoadMore}
            ended={!hasNext}
            onLoadMore={loadMore}
            onRetry={() => loadPage(page + 1)}
          />
        </div>
      )}
    </div>
  );
}

/* ── 连载表(#10 serialization) ── */

function SerializationTab() {
  const [searchParams, setSearchParams] = useSearchParams();
  const day = parseSerializationDay(searchParams.get("day"));
  const type = parseSerializationType(searchParams.get("stype"));

  const setDay = useCallback(
    (nextDay: JmSerializationDay) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set("tab", "serialization");
          next.set("day", String(nextDay));
          return next;
        },
        { replace: true }
      );
    },
    [setSearchParams]
  );

  const setType = useCallback(
    (nextType: JmSerializationType) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set("tab", "serialization");
          next.set("stype", nextType);
          return next;
        },
        { replace: true }
      );
    },
    [setSearchParams]
  );

  const [items, setItems] = useState<JmComicItem[]>([]);
  const [page, setPage] = useState(0);
  const [hasNext, setHasNext] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const reqRef = useRef(0);

  const load = useCallback(
    async (nextDay: JmSerializationDay, nextType: JmSerializationType, nextPage: number) => {
      const req = ++reqRef.current;
      setError(null);
      if (nextPage === 1) {
        setLoading(true);
      } else {
        setLoadingMore(true);
      }
      try {
        const data = await jmSerialization(nextDay, nextType, nextPage);
        if (reqRef.current !== req) return;
        setPage(nextPage);
        setHasNext(data.hasNext);
        setItems((prev) => (nextPage === 1 ? data.list : [...prev, ...data.list]));
      } catch (err) {
        if (reqRef.current !== req) return;
        setError(err);
      } finally {
        if (reqRef.current === req) {
          setLoading(false);
          setLoadingMore(false);
        }
      }
    },
    []
  );

  // 切换星期 / 类型 → 重置并回到第一页
  useEffect(() => {
    load(day, type, 1);
  }, [day, type, load]);

  const loadMore = useCallback(() => {
    if (loading || loadingMore || error || !hasNext) return;
    load(day, type, page + 1);
  }, [loading, loadingMore, error, hasNext, day, type, page, load]);

  const sentinelRef = useBottomAutoLoad(loadMore, !loading && !error && hasNext);

  return (
    <div>
      {/* 星期 + 类型筛选:始终挂载,切换筛选时不闪烁 */}
      <div className="mb-5 flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <ClockLabel />
          {WEEK_DAYS.map((d) => (
            <button
              key={d.value}
              type="button"
              onClick={() => setDay(d.value)}
              className={`rounded-full px-3 py-1.5 text-xs font-medium transition-all ${
                day === d.value
                  ? "bg-accent text-white"
                  : "border border-border/40 bg-card text-muted hover:border-border hover:text-foreground"
              }`}
            >
              {d.label}
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-muted">类型</span>
          {SERIAL_TYPES.map((t) => (
            <button
              key={t.value}
              type="button"
              onClick={() => setType(t.value)}
              className={`rounded-full px-3 py-1.5 text-xs font-medium transition-all ${
                type === t.value
                  ? "bg-accent text-white"
                  : "border border-border/40 bg-card text-muted hover:border-border hover:text-foreground"
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>

      {loading ? (
        <GridSkeleton />
      ) : error && items.length === 0 ? (
        <JmErrorCard error={error} onRetry={() => load(day, type, 1)} />
      ) : (
        <>
          <JmBatchSelectionProvider comics={items}>
            <JmComicGrid comics={items} emptyText="该筛选下暂无连载更新" />
          </JmBatchSelectionProvider>
          {items.length > 0 && (
            <div ref={sentinelRef}>
              <LoadMoreFooter
                loadingMore={loadingMore}
                error={error}
                canLoadMore={hasNext}
                ended={!hasNext}
                onLoadMore={loadMore}
                onRetry={() => load(day, type, page + 1)}
              />
            </div>
          )}
        </>
      )}
    </div>
  );
}

function ClockLabel() {
  return <span className="text-xs text-muted">星期</span>;
}

/* ── 通用小件 ── */

/** 触底自动加载:观察 sentinel,可见即触发 loadMore;「加载更多」按钮为兜底双支持 */
function useBottomAutoLoad(loadMore: () => void, enabled: boolean) {
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const el = sentinelRef.current;
    if (!el || !enabled) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) loadMore();
      },
      { rootMargin: "480px 0px" }
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [loadMore, enabled]);
  return sentinelRef;
}

/** 分页列表尾部状态:加载中 / 出错重试 / 加载更多按钮 / 终止提示 */
function LoadMoreFooter({
  loadingMore,
  error,
  canLoadMore,
  ended,
  onLoadMore,
  onRetry,
}: {
  loadingMore: boolean;
  error: unknown;
  canLoadMore: boolean;
  ended: boolean;
  onLoadMore: () => void;
  onRetry: () => void;
}) {
  if (loadingMore) {
    return (
      <div className="flex items-center justify-center gap-2 py-6 text-sm text-muted">
        <Loader2 className="h-4 w-4 animate-spin" />
        加载中…
      </div>
    );
  }
  if (error) {
    return (
      <div className="flex flex-col items-center gap-2 py-6 text-sm text-muted">
        <span>加载更多失败{isJmApiError(error) ? `:${error.message}` : ""}</span>
        <button
          type="button"
          onClick={onRetry}
          className="rounded-lg border border-border px-4 py-1.5 text-xs font-medium text-foreground transition-colors hover:bg-card-hover"
        >
          重试
        </button>
      </div>
    );
  }
  if (canLoadMore) {
    return (
      <div className="flex justify-center py-6">
        <button
          type="button"
          onClick={onLoadMore}
          className="rounded-lg border border-border px-6 py-2 text-sm font-medium text-foreground transition-colors hover:border-accent/50 hover:text-accent"
        >
          加载更多
        </button>
      </div>
    );
  }
  if (ended) {
    return <p className="py-6 text-center text-xs text-muted/70">没有更多了</p>;
  }
  return null;
}

/** 网格骨架屏 */
function GridSkeleton({ count = 12 }: { count?: number }) {
  return (
    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 sm:gap-4 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6">
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className="animate-pulse">
          <div className="aspect-[3/4] w-full rounded-lg bg-card/60" />
          <div className="mt-2 h-3.5 w-3/4 rounded bg-card/60" />
          <div className="mt-1.5 h-3 w-1/2 rounded bg-card/60" />
        </div>
      ))}
    </div>
  );
}
