"use client";

import type React from "react";
import { useEffect, useState } from "react";
import { ArrowUp } from "lucide-react";

export function BackToTopButton(): React.ReactElement | null {
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    const onScroll = () => {
      setVisible(window.scrollY > window.innerHeight * 1.5);
    };
    onScroll();
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);

  if (!visible) return null;

  return (
    <button
      type="button"
      aria-label="回到顶部"
      onClick={() => window.scrollTo({ top: 0, behavior: "smooth" })}
      className="fixed right-4 bottom-[calc(4.5rem+env(safe-area-inset-bottom,0px))] sm:bottom-6 z-30 flex h-10 w-10 items-center justify-center rounded-full border border-border bg-card/90 text-muted shadow-lg backdrop-blur-md transition-all hover:border-accent/50 hover:text-foreground active:scale-95"
    >
      <ArrowUp className="h-4 w-4" />
    </button>
  );
}
