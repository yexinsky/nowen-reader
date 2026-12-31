"use client";

/**
 * JM 在线源 · 漫画卡片(JmComicCard)
 * 供在线首页 / 搜索 / 每周必看 / 收藏 / 历史等列表复用。
 *
 * - 封面一律经 resolveJmUrl 走 JM 服务端代理,不直连上游图片域名(PRD §5.3)
 * - 隐私策略:命中 NSFW 且开启隐私模糊时封面恒定遮蔽,hover 不解除(PRD §5.2,与站内 ComicCard 口径一致)
 * - 点击跳转在线源详情页 /jm/comic/{aid}
 */

import Link from "next/link";
import { Check, Eye, Heart, Images } from "lucide-react";
import { isNSFW } from "@/lib/nsfw";
import { usePrivacyMode } from "@/hooks/usePrivacyMode";
import { resolveJmUrl } from "@/lib/jm/config";
import { JmCover } from "@/components/jm/LetterCover";
import { useJmBatchSelection } from "@/components/jm/download/BatchDownload";
import { JmQuickDownloadButton } from "@/components/jm/download/QuickDownloadButton";
import type { JmComicItem } from "@/lib/jm/types";

function trimTrailingZero(s: string): string {
  return s.endsWith(".0") ? s.slice(0, -2) : s;
}

/** 计数字段紧凑格式化(服务端已换算为 int,如 45000 → 4.5万) */
function formatCount(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1e8) return `${trimTrailingZero((n / 1e8).toFixed(1))}亿`;
  if (n >= 1e4) return `${trimTrailingZero((n / 1e4).toFixed(1))}万`;
  return String(n);
}

/** 精确导出签名:其他板块(收藏/历史/详情)依赖此签名,勿改动 */
export function JmComicCard({ comic }: { comic: JmComicItem }) {
  const { enabled: privacyEnabled, blurNSFW } = usePrivacyMode();
  // 多选模式(可选能力,由上层 JmBatchSelectionProvider 注入;未包容器时为 null)
  const batch = useJmBatchSelection();
  const selecting = batch?.selectMode ?? false;
  const checked = batch?.isSelected(comic.aid) ?? false;
  // NSFW 判定:标签优先、标题兜底;隐私模式 + 模糊开关同时开启才遮蔽
  const shouldBlur =
    isNSFW({ tags: comic.tags, title: comic.title }) && privacyEnabled && blurNSFW;
  const coverUrl = resolveJmUrl(comic.coverUrl);
  const detailHref = `/jm/comic/${comic.aid}`;

  return (
    <div className="group flex min-w-0 flex-col">
      <div className="relative">
        <Link
          href={detailHref}
          className="block"
          aria-label={comic.title}
          onClick={(e) => {
            // 多选模式下封面点击 = 切换选中,不跳转(标题仍可进详情)
            if (selecting && batch) {
              e.preventDefault();
              batch.toggle(comic.aid);
            }
          }}
        >
          <div className="relative aspect-[3/4] w-full overflow-hidden rounded-lg bg-muted/10">
            {/* 无封面/加载失败 → 标题首字字母封面;按下时轻微回弹,给触屏一点反馈 */}
            <JmCover
              src={coverUrl}
              title={comic.title}
              blurred={shouldBlur}
              className="transition-transform duration-300 group-hover:scale-105 group-active:scale-[0.98]"
            />
            {selecting && (
              <span
                className={`absolute left-1.5 top-1.5 flex h-6 w-6 items-center justify-center rounded-md border shadow-sm ${
                  checked ? "border-accent bg-accent text-white" : "border-white/60 bg-black/40"
                }`}
              >
                {checked && <Check className="h-4 w-4" />}
              </span>
            )}
            {comic.updateAt && (
              <span className="absolute bottom-1.5 right-1.5 rounded bg-black/60 px-1.5 py-0.5 text-[10px] leading-none text-white/90">
                {comic.updateAt}
              </span>
            )}
          </div>
        </Link>
        {!selecting && (
          <div
            className="absolute right-1.5 top-1.5 z-10"
            onClick={(e) => {
              e.preventDefault();
              e.stopPropagation();
            }}
          >
            <JmQuickDownloadButton
              aid={comic.aid}
              title={comic.title}
              author={comic.author}
              compact
            />
          </div>
        )}
      </div>

      <div className="mt-2 min-w-0">
        <Link
          href={detailHref}
          title={comic.title}
          className="line-clamp-2 text-sm font-medium leading-snug text-foreground/90 transition-colors hover:text-accent"
        >
          {comic.title || "无标题"}
        </Link>
        <p className="mt-1 truncate text-xs text-muted">
          {comic.author || "未知作者"}
          {comic.category ? ` · ${comic.category}` : ""}
        </p>
        {/* 上游列表接口不下发 likes/views/image_count(见 MOBILE_API.md §2.1),
            仅在拿到非 0 值时展示对应图标,避免恒显 0 造成「未获取」的观感 */}
        {(comic.likes > 0 || comic.views > 0 || comic.imageCount > 0) && (
          <div className="mt-1 flex items-center gap-3 text-[11px] text-muted/80">
            {comic.likes > 0 && (
              <span className="flex items-center gap-1" title="爱心数">
                <Heart className="h-3 w-3" />
                {formatCount(comic.likes)}
              </span>
            )}
            {comic.views > 0 && (
              <span className="flex items-center gap-1" title="点击数">
                <Eye className="h-3 w-3" />
                {formatCount(comic.views)}
              </span>
            )}
            {comic.imageCount > 0 && (
              <span className="flex items-center gap-1" title="图片数">
                <Images className="h-3 w-3" />
                {formatCount(comic.imageCount)}
              </span>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
