"use client";

import { useEffect } from "react";
import Link from "next/link";

export const ONLINE_LAST_SOURCE_KEY = "online:lastSource";

export function getLastOnlineSourceHref(): string {
  if (typeof window === "undefined") return "/jm";
  try {
    return localStorage.getItem(ONLINE_LAST_SOURCE_KEY) === "pica" ? "/pica" : "/jm";
  } catch {
    return "/jm";
  }
}

export function OnlineSourceSwitch({ active }: { active: "jm" | "pica" }) {
  useEffect(() => {
    try {
      localStorage.setItem(ONLINE_LAST_SOURCE_KEY, active);
    } catch {
      // 忽略隐私模式或存储配额异常
    }
  }, [active]);

  return (
    <div
      role="group"
      aria-label="切换在线漫画源"
      className="inline-flex h-8 items-center rounded-lg border border-border/60 bg-card/80 p-0.5 text-xs"
    >
      <Link
        href="/jm"
        aria-current={active === "jm" ? "page" : undefined}
        className={`inline-flex h-full items-center justify-center rounded-md px-2.5 font-medium leading-none transition-colors ${
          active === "jm"
            ? "bg-accent text-white"
            : "text-muted hover:text-foreground"
        }`}
      >
        JM
      </Link>
      <Link
        href="/pica"
        aria-current={active === "pica" ? "page" : undefined}
        className={`inline-flex h-full items-center justify-center rounded-md px-2.5 font-medium leading-none transition-colors ${
          active === "pica"
            ? "bg-accent text-white"
            : "text-muted hover:text-foreground"
        }`}
      >
        哔咔
      </Link>
    </div>
  );
}
