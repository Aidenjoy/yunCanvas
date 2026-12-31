import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronLeft, ChevronRight, Film, GitBranch, History, Trash2, X } from "lucide-react";

import { CachedResourceImage } from "@/components/cached-resource-image";
import type { CanvasTheme } from "@/lib/canvas-theme";
import { CanvasNodeType, type CanvasImageHistoryItem, type CanvasNodeData } from "@/types/canvas";
import {
    activeNodeHistoryIndex,
    branchNodeFromHistoryItem,
    deleteNodeHistoryItem,
    formatHistoryDuration,
    formatHistoryModelName,
    getHistoryActiveBadgeStyle,
    isDarkCanvasTheme,
    resolveNodeMediaHistory,
    switchNodeToHistoryItem,
} from "./yundashi-node-history-utils";

/** 严格高于画布 Composer / 浮动工具栏 (150–1101) 与 AntD Modal (1000–1300)，低于顶层 Portal Toast (2300)。 */
export const HISTORY_POPOVER_Z_INDEX = 2150;
const POPOVER_WIDTH = 288;
const POPOVER_ESTIMATED_HEIGHT = 360;
const VIEWPORT_MARGIN = 12;
const ANCHOR_GAP = 6;

export type HistoryPopoverCoords = {
    top: number;
    left: number;
    maxHeight: number;
};

export function computeHistoryPopoverPosition(
    anchorRect: Pick<DOMRect, "top" | "bottom" | "left" | "right">,
    viewport: { width: number; height: number },
    panelHeight = POPOVER_ESTIMATED_HEIGHT,
): HistoryPopoverCoords {
    const safeWidth = Math.max(POPOVER_WIDTH + VIEWPORT_MARGIN * 2, viewport.width || 1280);
    const safeHeight = Math.max(240, viewport.height || 800);

    let left = anchorRect.right - POPOVER_WIDTH;
    left = Math.max(VIEWPORT_MARGIN, Math.min(left, safeWidth - POPOVER_WIDTH - VIEWPORT_MARGIN));

    const spaceBelow = safeHeight - anchorRect.bottom - ANCHOR_GAP - VIEWPORT_MARGIN;
    const spaceAbove = anchorRect.top - ANCHOR_GAP - VIEWPORT_MARGIN;
    const clampedHeight = Math.min(panelHeight, Math.max(180, Math.max(spaceBelow, spaceAbove)));

    let top = anchorRect.bottom + ANCHOR_GAP;
    if (spaceBelow < clampedHeight && spaceAbove > spaceBelow) {
        top = anchorRect.top - ANCHOR_GAP - clampedHeight;
    }
    top = Math.max(VIEWPORT_MARGIN, Math.min(top, safeHeight - clampedHeight - VIEWPORT_MARGIN));

    return {
        top: Math.round(top),
        left: Math.round(left),
        maxHeight: Math.round(clampedHeight),
    };
}

export function shouldCloseHistoryPopoverOnPointerDown(
    target: Node | null,
    triggerEl: { contains: (node: Node | null) => boolean } | null,
    panelEl: { contains: (node: Node | null) => boolean } | null,
): boolean {
    if (!target) return false;
    if (triggerEl?.contains(target)) return false;
    if (panelEl?.contains(target)) return false;
    return true;
}

type YundashiNodeHistoryBadgeProps = {
    node: CanvasNodeData;
    theme: CanvasTheme;
    hovered: boolean;
    isSelected: boolean;
    readOnly?: boolean;
    onUpdateNode?: (nodeId: string, update: (current: CanvasNodeData) => CanvasNodeData) => void;
    onAppendNode?: (node: CanvasNodeData) => void;
};

export function YundashiNodeHistoryBadge({
    node,
    theme,
    hovered,
    isSelected,
    readOnly,
    onUpdateNode,
    onAppendNode,
}: YundashiNodeHistoryBadgeProps) {
    const [open, setOpen] = useState(false);
    const [coords, setCoords] = useState<HistoryPopoverCoords | null>(null);
    const containerRef = useRef<HTMLDivElement>(null);
    const panelRef = useRef<HTMLDivElement>(null);

    const isMediaNode = node.type === CanvasNodeType.Image || node.type === CanvasNodeType.Video;
    const items = isMediaNode ? resolveNodeMediaHistory(node) : [];
    const currentIndex = activeNodeHistoryIndex(node, items);

    const syncCoords = useCallback(() => {
        const trigger = containerRef.current;
        if (!trigger || typeof window === "undefined") return;
        const rect = trigger.getBoundingClientRect();
        const panelHeight = panelRef.current?.offsetHeight || POPOVER_ESTIMATED_HEIGHT;
        const next = computeHistoryPopoverPosition(
            rect,
            { width: window.innerWidth, height: window.innerHeight },
            panelHeight,
        );
        setCoords((prev) =>
            prev && prev.top === next.top && prev.left === next.left && prev.maxHeight === next.maxHeight
                ? prev
                : next,
        );
    }, []);

    useEffect(() => {
        if (!open) {
            setCoords(null);
            return;
        }
        syncCoords();
        let rafId = 0;
        const track = () => {
            syncCoords();
            rafId = window.requestAnimationFrame(track);
        };
        rafId = window.requestAnimationFrame(track);

        const onPointerDown = (event: PointerEvent) => {
            if (shouldCloseHistoryPopoverOnPointerDown(event.target as Node | null, containerRef.current, panelRef.current)) {
                setOpen(false);
            }
        };
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === "Escape") setOpen(false);
        };
        const onViewportChange = () => syncCoords();

        document.addEventListener("pointerdown", onPointerDown);
        window.addEventListener("keydown", onKeyDown);
        window.addEventListener("resize", onViewportChange);
        window.addEventListener("scroll", onViewportChange, true);
        return () => {
            window.cancelAnimationFrame(rafId);
            document.removeEventListener("pointerdown", onPointerDown);
            window.removeEventListener("keydown", onKeyDown);
            window.removeEventListener("resize", onViewportChange);
            window.removeEventListener("scroll", onViewportChange, true);
        };
    }, [open, syncCoords]);

    if (!isMediaNode || items.length === 0) return null;

    // 单版本 (= 1) 仅悬停/选中、已展开或节点处于失败态时显示；多版本 (> 1) 常驻显示角标
    const isSingle = items.length === 1;
    const isErrorState = node.metadata?.status === "error";
    if (isSingle && !isErrorState && !hovered && !isSelected && !open) return null;

    const isBusy = node.metadata?.status === "loading";
    const canMutate = !readOnly && !isBusy && Boolean(onUpdateNode);
    const canStep = canMutate && items.length > 1 && (hovered || isSelected);

    const handleStep = (offset: -1 | 1) => {
        if (!canMutate || !onUpdateNode || items.length < 2) return;
        const base = currentIndex >= 0 ? currentIndex : items.length - 1;
        const nextIdx = (base + offset + items.length) % items.length;
        const target = items[nextIdx];
        if (!target) return;
        onUpdateNode(node.id, (current) => switchNodeToHistoryItem(current, target));
    };

    const handleSwitch = (item: CanvasImageHistoryItem, restorePrompt = false) => {
        if (!canMutate || !onUpdateNode) return;
        onUpdateNode(node.id, (current) => switchNodeToHistoryItem(current, item, { restorePrompt }));
    };

    const handleBranch = (item: CanvasImageHistoryItem) => {
        if (readOnly || !onAppendNode) return;
        const branched = branchNodeFromHistoryItem(node, item);
        onAppendNode(branched);
        setOpen(false);
    };

    const handleDelete = (itemId: string) => {
        if (!canMutate || !onUpdateNode) return;
        onUpdateNode(node.id, (current) => deleteNodeHistoryItem(current, itemId));
    };

    const newestFirst = [...items].reverse();
    const isDark = isDarkCanvasTheme(theme);
    const activeBadgeStyle = getHistoryActiveBadgeStyle(theme);
    const listMaxHeight = coords ? Math.max(120, coords.maxHeight - 40) : 320;

    const popoverPanel =
        open && typeof document !== "undefined" && document.body
            ? createPortal(
                  <div
                      ref={panelRef}
                      data-canvas-no-zoom
                      data-canvas-keyboard-scope
                      data-testid="yundashi-node-history-popover"
                      role="dialog"
                      aria-label="节点生成历史"
                      className="fixed w-72 overflow-hidden rounded-xl border shadow-2xl backdrop-blur-xl"
                      style={{
                          position: "fixed",
                          top: coords?.top ?? VIEWPORT_MARGIN,
                          left: coords?.left ?? VIEWPORT_MARGIN,
                          zIndex: HISTORY_POPOVER_Z_INDEX,
                          background: theme.toolbar.panel,
                          borderColor: theme.toolbar.border,
                          color: theme.node.text,
                      }}
                      onMouseDown={(event) => event.stopPropagation()}
                      onPointerDown={(event) => event.stopPropagation()}
                      onWheel={(event) => event.stopPropagation()}
                  >
                      <div className="flex items-center justify-between border-b px-3 py-2 text-xs font-semibold" style={{ borderColor: theme.toolbar.border, color: theme.node.text }}>
                          <span className="inline-flex items-center gap-1.5">
                              <History className="size-3.5" />
                              生成历史 ({items.length})
                          </span>
                          <button
                              type="button"
                              aria-label="关闭历史浮层"
                              onClick={() => setOpen(false)}
                              className="grid size-6 place-items-center rounded-md opacity-70 transition hover:bg-black/8 hover:opacity-100 dark:hover:bg-white/10"
                              style={{ color: theme.node.text }}
                          >
                              <X className="size-3.5" />
                          </button>
                      </div>
                      <div className="space-y-1.5 overflow-y-auto p-2" style={{ maxHeight: listMaxHeight }}>
                          {newestFirst.map((item, revIdx) => {
                              const origIndex = items.length - 1 - revIdx;
                              const isActive = origIndex === currentIndex;
                              const isVideo = node.type === CanvasNodeType.Video || item.mediaType === "video";
                              const durationLabel = isVideo ? formatHistoryDuration(item.duration) : "";
                              const thumbSrc = isVideo ? item.poster : item.content;
                              const thumbStorageKey = isVideo ? undefined : item.storageKey;

                              return (
                                  <div
                                      key={item.id}
                                      className="flex items-center gap-2 rounded-lg border p-1.5 text-xs transition"
                                      style={{
                                          borderColor: isActive ? theme.accent.primary : theme.toolbar.border,
                                          background: isActive ? theme.accent.primarySoft : "transparent",
                                          color: theme.node.text,
                                      }}
                                  >
                                      <button
                                          type="button"
                                          disabled={!canMutate || isActive}
                                          onClick={() => handleSwitch(item)}
                                          className="relative grid size-12 shrink-0 place-items-center overflow-hidden rounded-md bg-black/25 disabled:cursor-default"
                                          style={{ color: theme.node.text }}
                                          title={isActive ? "当前生效版本" : "点击切回此版本"}
                                      >
                                          {thumbSrc || thumbStorageKey ? (
                                              <CachedResourceImage
                                                  key={`${item.id}:${thumbStorageKey || thumbSrc || ""}`}
                                                  storageKey={thumbStorageKey}
                                                  src={thumbSrc}
                                                  previewSize={128}
                                                  alt=""
                                                  loading="lazy"
                                                  decoding="async"
                                                  draggable={false}
                                                  className="h-full w-full object-cover"
                                              />
                                          ) : (
                                              <Film className="size-5 opacity-60" />
                                          )}
                                          {durationLabel ? (
                                              <span
                                                  className="absolute bottom-0.5 right-0.5 rounded px-1 text-[10px] leading-tight tabular-nums"
                                                  style={{ background: "rgba(17, 24, 39, 0.8)", color: "#ffffff" }}
                                              >
                                                  {durationLabel}
                                              </span>
                                          ) : null}
                                      </button>
                                      <div className="min-w-0 flex-1">
                                          <div className="flex items-center gap-1.5">
                                              <span className="truncate font-medium" style={{ color: theme.node.text }}>
                                                  #{origIndex + 1} {formatHistoryModelName(item.model, isVideo)}
                                              </span>
                                              {isActive ? (
                                                  <span
                                                      data-testid="yundashi-history-active-badge"
                                                      className="inline-flex shrink-0 items-center gap-0.5 rounded-full border px-1.5 py-0.5 text-[10px] font-semibold leading-none"
                                                      style={activeBadgeStyle}
                                                  >
                                                      <Check className="size-2.5" />
                                                      当前
                                                  </span>
                                              ) : null}
                                          </div>
                                          {item.createdAt ? (
                                              <div className="mt-0.5 truncate text-[10px] opacity-65" style={{ color: theme.node.text }}>
                                                  {item.createdAt.replace("T", " ").slice(0, 16)}
                                              </div>
                                          ) : null}
                                          <div className="mt-1 flex items-center gap-1">
                                              {!isActive && canMutate ? (
                                                  <button
                                                      type="button"
                                                      onClick={() => handleSwitch(item)}
                                                      className="rounded border px-1.5 py-0.5 text-[10px] font-medium transition hover:bg-black/8 dark:hover:bg-white/10"
                                                      style={{ borderColor: theme.toolbar.border, color: theme.node.text }}
                                                  >
                                                      切回
                                                  </button>
                                              ) : null}
                                              {!readOnly && onAppendNode ? (
                                                  <button
                                                      type="button"
                                                      onClick={() => handleBranch(item)}
                                                      className="inline-flex items-center gap-0.5 rounded border px-1.5 py-0.5 text-[10px] font-medium transition hover:bg-black/8 dark:hover:bg-white/10"
                                                      style={{ borderColor: theme.toolbar.border, color: theme.node.text }}
                                                      title="将此版本拉出为独立画布节点"
                                                  >
                                                      <GitBranch className="size-2.5" />
                                                      分支
                                                  </button>
                                              ) : null}
                                              {canMutate && items.length > 1 ? (
                                                  <button
                                                      type="button"
                                                      onClick={() => handleDelete(item.id)}
                                                      className="ml-auto grid size-5 place-items-center rounded transition hover:bg-red-500/15"
                                                      style={{ color: isDark ? "#f87171" : "#dc2626" }}
                                                      aria-label="删除此历史版本"
                                                      title="删除此历史版本"
                                                  >
                                                      <Trash2 className="size-3" />
                                                  </button>
                                              ) : null}
                                          </div>
                                      </div>
                                  </div>
                              );
                          })}
                      </div>
                  </div>,
                  document.body,
              )
            : null;

    return (
        <div
            ref={containerRef}
            data-canvas-no-zoom
            data-testid="yundashi-node-history-badge"
            className="relative inline-flex shrink-0 items-center"
            onMouseDown={(event) => event.stopPropagation()}
            onPointerDown={(event) => event.stopPropagation()}
            onDoubleClick={(event) => event.stopPropagation()}
            onWheel={(event) => event.stopPropagation()}
        >
            <div
                className="inline-flex h-7 items-center rounded-[var(--r-md)] border px-1 text-xs font-medium backdrop-blur-md"
                style={{
                    background: theme.toolbar.panel,
                    borderColor: theme.toolbar.border,
                    color: theme.node.text,
                    fontVariantNumeric: "tabular-nums",
                }}
            >
                {canStep ? (
                    <button
                        type="button"
                        className="grid size-5 place-items-center rounded-[var(--r-sm)] transition-colors hover:bg-black/8 dark:hover:bg-white/10"
                        style={{ color: theme.node.text }}
                        aria-label="切换上一版"
                        title="上一版"
                        onClick={(event) => {
                            event.stopPropagation();
                            handleStep(-1);
                        }}
                    >
                        <ChevronLeft className="size-3.5" />
                    </button>
                ) : null}
                <button
                    type="button"
                    className="inline-flex h-5 items-center gap-1 rounded-[var(--r-sm)] px-1.5 leading-none transition-colors hover:bg-black/8 dark:hover:bg-white/10"
                    style={{ color: theme.node.text }}
                    aria-label={isSingle ? "查看生成历史 (1)" : `查看生成历史 (${currentIndex + 1}/${items.length})`}
                    title={isSingle ? "查看生成历史" : `历史版本 ${currentIndex + 1}/${items.length}`}
                    onClick={(event) => {
                        event.stopPropagation();
                        setOpen((prev) => !prev);
                    }}
                >
                    <History className="size-3.5" />
                    {!isSingle ? <span>{currentIndex >= 0 ? `${currentIndex + 1}/${items.length}` : `${items.length}`}</span> : null}
                </button>
                {canStep ? (
                    <button
                        type="button"
                        className="grid size-5 place-items-center rounded-[var(--r-sm)] transition-colors hover:bg-black/8 dark:hover:bg-white/10"
                        style={{ color: theme.node.text }}
                        aria-label="切换下一版"
                        title="下一版"
                        onClick={(event) => {
                            event.stopPropagation();
                            handleStep(1);
                        }}
                    >
                        <ChevronRight className="size-3.5" />
                    </button>
                ) : null}
            </div>
            {popoverPanel}
        </div>
    );
}
