"use client";

import { useState } from "react";
import { FolderPlus, Sparkles, X } from "lucide-react";
import { useTranslation } from "@/lib/i18n";
import { suggestGroupName } from "@/lib/group-name";

interface MergeGroupDialogProps {
  selectedCount: number;
  selectedTitles?: string[];
  onConfirm: (name: string) => void;
  onClose: () => void;
}

export default function MergeGroupDialog({
  selectedCount,
  selectedTitles,
  onConfirm,
  onClose,
}: MergeGroupDialogProps) {
  const [name, setName] = useState("");
  const [autoFillHint, setAutoFillHint] = useState<string | null>(null);
  const t = useTranslation();

  const handleAutoFill = () => {
    if (!selectedTitles || selectedTitles.length === 0) return;
    const suggested = suggestGroupName(selectedTitles);
    if (suggested) {
      setName(suggested);
      setAutoFillHint(null);
    } else {
      setAutoFillHint("未检测到明显的公共名称，请手动输入");
    }
  };

  return (
    <>
      <div className="fixed inset-0 z-[60] bg-black/60 animate-backdrop-in" onClick={onClose} />
      <div className="fixed left-1/2 top-1/2 z-[60] w-[90vw] max-w-md -translate-x-1/2 -translate-y-1/2 rounded-2xl border border-border bg-card p-6 shadow-2xl animate-modal-in">
        <div className="flex items-center justify-between mb-4">
          <div className="flex items-center gap-2">
            <FolderPlus className="h-5 w-5 text-accent" />
            <h3 className="text-lg font-semibold text-foreground">
              {t.comicGroup?.mergeSelected || "合并为合集"}
            </h3>
          </div>
          <button
            onClick={onClose}
            className="flex h-8 w-8 items-center justify-center rounded-lg text-muted hover:bg-card-hover"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <p className="mb-4 text-sm text-muted">
          将选中的 <span className="font-medium text-accent">{selectedCount}</span> 项作品合并为一个合集
        </p>

        <div className="flex items-center gap-2">
          <input
            type="text"
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              if (autoFillHint) setAutoFillHint(null);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && name.trim()) {
                onConfirm(name.trim());
              }
            }}
            placeholder={t.comicGroup?.groupNamePlaceholder || "输入合集名称..."}
            className="min-w-0 flex-1 rounded-xl bg-background px-4 py-3 text-sm text-foreground placeholder-muted/50 outline-none focus:ring-2 focus:ring-accent/30"
            autoFocus
          />
          {selectedTitles && selectedTitles.length > 0 && (
            <button
              type="button"
              onClick={handleAutoFill}
              className="flex shrink-0 items-center gap-1.5 rounded-xl border border-border bg-background px-3 py-3 text-xs font-medium text-accent transition-colors hover:bg-card-hover"
              title="根据已选作品标题自动提取公共名称"
            >
              <Sparkles className="h-3.5 w-3.5" />
              <span>自动填充</span>
            </button>
          )}
        </div>
        {autoFillHint && (
          <p className="mt-2 text-xs text-muted">{autoFillHint}</p>
        )}

        <div className="mt-6 flex justify-end gap-3">
          <button
            onClick={onClose}
            className="rounded-lg bg-card px-4 py-2 text-sm text-foreground hover:bg-card-hover"
          >
            {t.common.cancel}
          </button>
          <button
            onClick={() => {
              if (name.trim()) onConfirm(name.trim());
            }}
            disabled={!name.trim()}
            className="rounded-lg bg-accent px-4 py-2 text-sm font-medium text-white disabled:opacity-50"
          >
            {t.comicGroup?.createGroup || "创建合集"}
          </button>
        </div>
      </div>
    </>
  );
}
