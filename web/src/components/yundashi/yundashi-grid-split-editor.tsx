import { useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { createPortal } from "react-dom";
import { Check, CheckSquare, LayoutGrid, LoaderCircle, RotateCcw, Send, Sparkles, Square, X } from "lucide-react";

import type { CanvasNodeData } from "@/types/canvas";
import {
    clampGridSplitLine,
    computeGridCellRects,
    createAllSelectedCellKeys,
    createUniformSplits,
    gridCellKey,
    resolveEffectiveMinGap,
    useYundashiGridSplitStore,
    type GridSplitAction,
    type GridSplitConfirmPayload,
} from "./yundashi-grid-split-utils";

export const GRID_SPLIT_PILL_BUTTON_STYLE = {
    background: "rgba(17, 24, 39, 0.78)",
    borderColor: "rgba(255, 255, 255, 0.22)",
    color: "#ffffff",
    backdropFilter: "blur(6px)",
} as const;

export const GRID_SPLIT_ACTION_BAR_STYLE = {
    background: "rgba(17, 24, 39, 0.92)",
    borderColor: "rgba(255, 255, 255, 0.16)",
    color: "#ffffff",
    backdropFilter: "blur(12px)",
    boxShadow: "0 12px 32px rgba(0, 0, 0, 0.42)",
} as const;

export const GRID_SPLIT_ACTION_BAR_Z_INDEX = 2150;
export const GRID_SPLIT_ACTION_BAR_GAP = 12;
export const GRID_SPLIT_ACTION_BAR_VIEWPORT_MARGIN_X = 12;
export const GRID_SPLIT_ACTION_BAR_VIEWPORT_TOP_MARGIN = 12;
export const GRID_SPLIT_ACTION_BAR_VIEWPORT_BOTTOM_MARGIN = 20;

export type GridSplitActionBarRect = Pick<DOMRect, "left" | "right" | "top" | "bottom" | "width" | "height">;
export type GridSplitActionBarSize = { width: number; height: number };
export type GridSplitActionBarPosition = { left: number; top: number };

/**
 * 计算底部切分操作栏的视口固定坐标：默认水平居中贴在节点正下方，
 * 节点底部超出视口或紧贴底边时夹紧到安全边距内，保证任何缩放/平移状态下都可点击。
 */
export function computeGridSplitActionBarPosition(
    rect: GridSplitActionBarRect,
    barSize: GridSplitActionBarSize,
    viewport: { width: number; height: number },
    options: { gap?: number; marginX?: number; topMargin?: number; bottomMargin?: number } = {},
): GridSplitActionBarPosition {
    const gap = options.gap ?? GRID_SPLIT_ACTION_BAR_GAP;
    const marginX = options.marginX ?? GRID_SPLIT_ACTION_BAR_VIEWPORT_MARGIN_X;
    const topMargin = options.topMargin ?? GRID_SPLIT_ACTION_BAR_VIEWPORT_TOP_MARGIN;
    const bottomMargin = options.bottomMargin ?? GRID_SPLIT_ACTION_BAR_VIEWPORT_BOTTOM_MARGIN;
    const maxLeft = Math.max(marginX, viewport.width - barSize.width - marginX);
    const centeredLeft = rect.left + rect.width / 2 - barSize.width / 2;
    const left = Math.min(maxLeft, Math.max(marginX, centeredLeft));
    const preferredTop = rect.bottom + gap;
    const maxTop = Math.max(topMargin, viewport.height - barSize.height - bottomMargin);
    const top = Math.min(maxTop, Math.max(topMargin, preferredTop));
    return { left, top };
}

const useIsomorphicLayoutEffect = typeof window !== "undefined" ? useLayoutEffect : useEffect;

type YundashiGridSplitEditorProps = {
    rows: number;
    columns: number;
    imageDimensions: { width: number; height: number };
    onCancel: () => void;
    onConfirm: (payload: GridSplitConfirmPayload) => void | Promise<void>;
};

export function YundashiGridSplitEditor({
    rows,
    columns,
    imageDimensions,
    onCancel,
    onConfirm,
}: YundashiGridSplitEditorProps) {
    const overlayRef = useRef<HTMLDivElement>(null);
    const actionBarRef = useRef<HTMLDivElement>(null);
    const [rowSplits, setRowSplits] = useState<number[]>(() => createUniformSplits(rows));
    const [colSplits, setColSplits] = useState<number[]>(() => createUniformSplits(columns));
    const [selectedSet, setSelectedSet] = useState<Set<string>>(() => new Set(createAllSelectedCellKeys(rows, columns)));
    const [submittingAction, setSubmittingAction] = useState<GridSplitAction | null>(null);
    const [actionBarPosition, setActionBarPosition] = useState<GridSplitActionBarPosition>({ left: 0, top: 0 });

    useIsomorphicLayoutEffect(() => {
        if (typeof window === "undefined") return;
        let rafId = 0;
        let lastKey = "";
        const syncPosition = () => {
            const overlay = overlayRef.current;
            if (!overlay) return;
            const rect = overlay.getBoundingClientRect();
            const bar = actionBarRef.current;
            const barWidth = bar?.offsetWidth || 360;
            const barHeight = bar?.offsetHeight || 44;
            const key = `${rect.left}|${rect.top}|${rect.width}|${rect.height}|${barWidth}|${barHeight}|${window.innerWidth}|${window.innerHeight}`;
            if (key === lastKey) return;
            lastKey = key;
            const next = computeGridSplitActionBarPosition(
                { left: rect.left, right: rect.right, top: rect.top, bottom: rect.bottom, width: rect.width, height: rect.height },
                { width: barWidth, height: barHeight },
                { width: window.innerWidth, height: window.innerHeight },
            );
            setActionBarPosition((prev) => (Math.abs(prev.left - next.left) < 0.5 && Math.abs(prev.top - next.top) < 0.5 ? prev : next));
        };
        syncPosition();
        const tick = () => {
            syncPosition();
            rafId = window.requestAnimationFrame(tick);
        };
        rafId = window.requestAnimationFrame(tick);
        window.addEventListener("resize", syncPosition);
        window.addEventListener("scroll", syncPosition, true);
        return () => {
            if (rafId) window.cancelAnimationFrame(rafId);
            window.removeEventListener("resize", syncPosition);
            window.removeEventListener("scroll", syncPosition, true);
        };
    }, []);

    useEffect(() => {
        setRowSplits(createUniformSplits(rows));
        setColSplits(createUniformSplits(columns));
        setSelectedSet(new Set(createAllSelectedCellKeys(rows, columns)));
    }, [rows, columns]);

    useEffect(() => {
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.preventDefault();
                event.stopPropagation();
                onCancel();
            }
        };
        window.addEventListener("keydown", onKeyDown);
        return () => window.removeEventListener("keydown", onKeyDown);
    }, [onCancel]);

    const totalCells = rows * columns;
    const selectedCount = selectedSet.size;
    const allSelected = selectedCount === totalCells;

    const rects = useMemo(
        () => computeGridCellRects(imageDimensions.width, imageDimensions.height, rowSplits, colSplits),
        [imageDimensions.width, imageDimensions.height, rowSplits, colSplits],
    );

    const yStops = useMemo(() => [0, ...rowSplits, 1], [rowSplits]);
    const xStops = useMemo(() => [0, ...colSplits, 1], [colSplits]);

    const beginSplitDrag = (event: ReactPointerEvent, axis: "row" | "col", index: number) => {
        const frame = overlayRef.current?.getBoundingClientRect();
        if (!frame?.width || !frame.height) return;
        event.preventDefault();
        event.stopPropagation();
        const startClient = axis === "row" ? event.clientY : event.clientX;
        const startSplits = axis === "row" ? rowSplits : colSplits;
        const frameSpan = axis === "row" ? frame.height : frame.width;
        const imageSpan = axis === "row" ? imageDimensions.height : imageDimensions.width;
        const count = axis === "row" ? rows : columns;
        const minGap = resolveEffectiveMinGap(imageSpan, count);
        const startValue = startSplits[index];

        const onMove = (moveEvent: PointerEvent) => {
            const currentClient = axis === "row" ? moveEvent.clientY : moveEvent.clientX;
            const deltaRatio = (currentClient - startClient) / frameSpan;
            const nextSplits = clampGridSplitLine(startSplits, index, startValue + deltaRatio, minGap);
            if (axis === "row") {
                setRowSplits(nextSplits);
            } else {
                setColSplits(nextSplits);
            }
        };
        const onUp = () => {
            document.removeEventListener("pointermove", onMove);
            document.removeEventListener("pointerup", onUp);
        };
        document.addEventListener("pointermove", onMove);
        document.addEventListener("pointerup", onUp);
    };

    const toggleCell = (key: string) => {
        setSelectedSet((prev) => {
            const next = new Set(prev);
            if (next.has(key)) {
                next.delete(key);
            } else {
                next.add(key);
            }
            return next;
        });
    };

    const toggleAll = () => {
        if (allSelected) {
            setSelectedSet(new Set());
        } else {
            setSelectedSet(new Set(createAllSelectedCellKeys(rows, columns)));
        }
    };

    const resetUniform = () => {
        setRowSplits(createUniformSplits(rows));
        setColSplits(createUniformSplits(columns));
    };

    const handleAction = async (action: GridSplitAction) => {
        if (submittingAction || selectedCount === 0) return;
        if (action === "storyboard" && selectedCount < 2) return;
        setSubmittingAction(action);
        try {
            await onConfirm({
                rows,
                columns,
                rowSplits,
                colSplits,
                selectedCells: Array.from(selectedSet),
                action,
            });
            onCancel();
        } finally {
            setSubmittingAction(null);
        }
    };

    const screenScale = "scale(var(--canvas-live-inverse-scale, 1))";

    const actionBar = (
        <div
            ref={actionBarRef}
            data-grid-split-action-bar="true"
            data-canvas-no-zoom
            data-canvas-keyboard-scope
            role="toolbar"
            aria-label="宫格切分操作栏"
            className="flex h-11 items-center gap-1.5 whitespace-nowrap rounded-2xl border px-2"
            style={{
                ...GRID_SPLIT_ACTION_BAR_STYLE,
                position: "fixed",
                left: `${actionBarPosition.left}px`,
                top: `${actionBarPosition.top}px`,
                zIndex: GRID_SPLIT_ACTION_BAR_Z_INDEX,
            }}
            onPointerDown={(event) => event.stopPropagation()}
            onMouseDown={(event) => event.stopPropagation()}
            onWheel={(event) => event.stopPropagation()}
            onClick={(event) => event.stopPropagation()}
        >
            <button
                type="button"
                aria-label="取消宫格切分"
                title="取消宫格切分 (Esc)"
                onClick={onCancel}
                disabled={Boolean(submittingAction)}
                className="inline-flex h-8 items-center gap-1 rounded-xl px-2 text-xs transition hover:bg-white/12 disabled:cursor-not-allowed"
                style={{ color: submittingAction ? "rgba(255, 255, 255, 0.45)" : "rgba(255, 255, 255, 0.88)" }}
            >
                <X className="size-3.5" />
                <span>宫格切分</span>
            </button>
            <span className="border-l border-white/15 pl-2.5 pr-1 text-xs font-medium tabular-nums" style={{ color: "rgba(255, 255, 255, 0.85)" }}>
                已选择 {selectedCount} 项
            </span>
            <button
                type="button"
                title={selectedCount < 2 ? "创建分镜组需要至少选择 2 格" : "将勾选格子打包为分镜组"}
                disabled={Boolean(submittingAction) || selectedCount < 2}
                onClick={() => void handleAction("storyboard")}
                className="inline-flex h-8 items-center gap-1.5 rounded-xl px-2.5 text-xs font-medium transition hover:bg-white/12 disabled:cursor-not-allowed"
                style={{ color: submittingAction || selectedCount < 2 ? "rgba(255, 255, 255, 0.45)" : "#ffffff" }}
            >
                {submittingAction === "storyboard" ? <LoaderCircle className="size-3.5 animate-spin" /> : <LayoutGrid className="size-3.5" />}
                <span>创建分镜组</span>
            </button>
            <button
                type="button"
                title="切分后自动创建 AI 画质提升批量节点（需确认后执行）"
                disabled={Boolean(submittingAction) || selectedCount === 0}
                onClick={() => void handleAction("upscale")}
                className="inline-flex h-8 items-center gap-1.5 rounded-xl px-2.5 text-xs font-medium transition hover:bg-white/12 disabled:cursor-not-allowed"
                style={{ color: submittingAction || selectedCount === 0 ? "rgba(255, 255, 255, 0.45)" : "#ffffff" }}
            >
                {submittingAction === "upscale" ? <LoaderCircle className="size-3.5 animate-spin" /> : <Sparkles className="size-3.5" />}
                <span>高清放大</span>
            </button>
            <button
                type="button"
                disabled={Boolean(submittingAction) || selectedCount === 0}
                onClick={() => void handleAction("canvas")}
                className="inline-flex h-8 items-center gap-1.5 rounded-xl px-3 text-xs font-semibold transition hover:brightness-95 disabled:cursor-not-allowed"
                style={{
                    background: submittingAction || selectedCount === 0 ? "rgba(255, 255, 255, 0.45)" : "#ffffff",
                    color: "#111827",
                }}
            >
                {submittingAction === "canvas" ? <LoaderCircle className="size-3.5 animate-spin" /> : <Send className="size-3.5" />}
                <span>发送到画布</span>
            </button>
        </div>
    );
    const actionBarPortal = typeof document !== "undefined" ? createPortal(actionBar, document.body) : null;

    return (
        <div
            ref={overlayRef}
            data-canvas-keyboard-scope
            data-grid-split-inline="true"
            aria-label="可调宫格裁切选区"
            className="absolute inset-0 z-[calc(var(--node-z-overlay)+6)] overflow-visible rounded-[inherit] select-none"
            onMouseDown={(event) => event.stopPropagation()}
            onPointerDown={(event) => event.stopPropagation()}
            onClick={(event) => event.stopPropagation()}
        >
            {/* 格子选区层 */}
            <div className="absolute inset-0 overflow-hidden rounded-[inherit]">
                {rects.map((rect) => {
                    const leftPct = xStops[rect.column] * 100;
                    const topPct = yStops[rect.row] * 100;
                    const widthPct = (xStops[rect.column + 1] - xStops[rect.column]) * 100;
                    const heightPct = (yStops[rect.row + 1] - yStops[rect.row]) * 100;
                    const checked = selectedSet.has(rect.key);
                    // 顶部最右单元格的右上角与节点右上角历史图标重合：把勾选框挪到该格左上/居中位置，避免叠在一起。
                    const topRightCornerCell = rect.row === 0 && rect.column === columns - 1;
                    const onlyColumn = columns === 1;
                    const checkboxPositionClass = topRightCornerCell
                        ? onlyColumn
                            ? "left-1/2 top-1.5"
                            : "left-1.5 top-1.5"
                        : "right-1.5 top-1.5";
                    const checkboxTransformOrigin = topRightCornerCell ? (onlyColumn ? "center top" : "left top") : "right top";
                    const checkboxTransform = topRightCornerCell && onlyColumn ? `translateX(-50%) ${screenScale}` : screenScale;
                    return (
                        <div
                            key={rect.key}
                            role="checkbox"
                            aria-checked={checked}
                            aria-label={`宫格 ${rect.row + 1}-${rect.column + 1} (${rect.sw}×${rect.sh})`}
                            onClick={() => toggleCell(rect.key)}
                            className={`absolute cursor-pointer transition-colors ${checked ? "bg-transparent hover:bg-white/6" : "bg-black/58 hover:bg-black/48"}`}
                            style={{
                                left: `${leftPct}%`,
                                top: `${topPct}%`,
                                width: `${widthPct}%`,
                                height: `${heightPct}%`,
                                boxShadow: checked ? "inset 0 0 0 1px rgba(255,255,255,0.68)" : "inset 0 0 0 1px rgba(255,255,255,0.22)",
                            }}
                        >
                            {/* 格子像素尺寸徽标 */}
                            <span
                                data-canvas-live-scale
                                data-canvas-no-zoom
                                className="pointer-events-none absolute left-1.5 bottom-1.5 rounded px-1.5 py-0.5 text-[11px] font-medium tabular-nums shadow-sm"
                                style={{
                                    transform: screenScale,
                                    transformOrigin: "left bottom",
                                    background: "rgba(17, 24, 39, 0.78)",
                                    color: "#ffffff",
                                }}
                            >
                                {rect.sw} × {rect.sh}
                            </span>
                            {/* 右上角复选框 */}
                            <button
                                type="button"
                                tabIndex={-1}
                                aria-label={checked ? `取消勾选 ${rect.row + 1}-${rect.column + 1}` : `勾选 ${rect.row + 1}-${rect.column + 1}`}
                                data-canvas-live-scale
                                data-canvas-no-zoom
                                onClick={(event) => {
                                    event.stopPropagation();
                                    toggleCell(rect.key);
                                }}
                                className={`absolute ${checkboxPositionClass} grid size-5 place-items-center rounded-md border shadow-sm transition`}
                                style={{
                                    transform: checkboxTransform,
                                    transformOrigin: checkboxTransformOrigin,
                                    background: checked ? "#ffffff" : "rgba(17, 24, 39, 0.58)",
                                    borderColor: checked ? "#ffffff" : "rgba(255, 255, 255, 0.72)",
                                    color: checked ? "#111827" : "transparent",
                                }}
                            >
                                <Check className="size-3.5" strokeWidth={2.8} />
                            </button>
                        </div>
                    );
                })}

                {/* 可拖拽水平分割线 */}
                {rowSplits.map((ratio, index) => (
                    <div
                        key={`row-line-${index}`}
                        role="separator"
                        aria-orientation="horizontal"
                        aria-label={`拖动第 ${index + 1} 条水平分割线`}
                        onPointerDown={(event) => beginSplitDrag(event, "row", index)}
                        className="group absolute left-0 right-0 z-10 h-3 -translate-y-1/2 cursor-row-resize"
                        style={{ top: `${ratio * 100}%` }}
                    >
                        <div className="absolute inset-x-0 top-1/2 h-[2px] -translate-y-1/2 bg-white/90 shadow-[0_0_4px_rgba(0,0,0,0.65)] transition group-hover:h-[3px] group-hover:bg-sky-300" />
                        <span
                            data-canvas-live-scale
                            data-canvas-no-zoom
                            className="pointer-events-none absolute left-1/2 top-1/2 h-2 w-8 -translate-x-1/2 -translate-y-1/2 rounded-full border border-black/30 bg-white shadow"
                            style={{ transform: `translate(-50%, -50%) ${screenScale}`, transformOrigin: "center" }}
                        />
                    </div>
                ))}

                {/* 可拖拽垂直分割线 */}
                {colSplits.map((ratio, index) => (
                    <div
                        key={`col-line-${index}`}
                        role="separator"
                        aria-orientation="vertical"
                        aria-label={`拖动第 ${index + 1} 条垂直分割线`}
                        onPointerDown={(event) => beginSplitDrag(event, "col", index)}
                        className="group absolute bottom-0 top-0 z-10 w-3 -translate-x-1/2 cursor-col-resize"
                        style={{ left: `${ratio * 100}%` }}
                    >
                        <div className="absolute inset-y-0 left-1/2 w-[2px] -translate-x-1/2 bg-white/90 shadow-[0_0_4px_rgba(0,0,0,0.65)] transition group-hover:w-[3px] group-hover:bg-sky-300" />
                        <span
                            data-canvas-live-scale
                            data-canvas-no-zoom
                            className="pointer-events-none absolute left-1/2 top-1/2 h-8 w-2 -translate-x-1/2 -translate-y-1/2 rounded-full border border-black/30 bg-white shadow"
                            style={{ transform: `translate(-50%, -50%) ${screenScale}`, transformOrigin: "center" }}
                        />
                    </div>
                ))}
            </div>

            {/* 左上角快捷条：重置均分 & 全选切换 */}
            <div
                data-canvas-live-scale
                data-canvas-no-zoom
                className="absolute left-2 top-2 z-20 flex items-center gap-1.5"
                style={{ transform: screenScale, transformOrigin: "left top" }}
            >
                <button
                    type="button"
                    data-testid="grid-split-reset-btn"
                    onClick={resetUniform}
                    className="inline-flex h-7 items-center gap-1 rounded-lg border px-2.5 text-xs font-medium shadow-md transition hover:brightness-125 active:brightness-95"
                    style={GRID_SPLIT_PILL_BUTTON_STYLE}
                >
                    <RotateCcw className="size-3.5" style={{ color: "#ffffff" }} />
                    <span style={{ color: "#ffffff" }}>重置均分</span>
                </button>
                <button
                    type="button"
                    data-testid="grid-split-toggle-all-btn"
                    onClick={toggleAll}
                    className="inline-flex h-7 items-center gap-1 rounded-lg border px-2.5 text-xs font-medium shadow-md transition hover:brightness-125 active:brightness-95"
                    style={GRID_SPLIT_PILL_BUTTON_STYLE}
                >
                    {allSelected ? <CheckSquare className="size-3.5" style={{ color: "#ffffff" }} /> : <Square className="size-3.5" style={{ color: "#ffffff" }} />}
                    <span style={{ color: "#ffffff" }}>{allSelected ? "取消全选" : "全选"}</span>
                </button>
            </div>

            {/* 底部浮动操作栏：Portal 到 document.body，避免被节点 overflow / 层叠上下文或 Composer 遮挡 */}
            {actionBarPortal}
        </div>
    );
}

export function YundashiGridSplitOverlay({
    node,
    hasImageContent,
    isSelected,
}: {
    node: CanvasNodeData;
    hasImageContent: boolean;
    isSelected: boolean;
}) {
    const activeNodeId = useYundashiGridSplitStore((s) => s.nodeId);
    const rows = useYundashiGridSplitStore((s) => s.rows);
    const columns = useYundashiGridSplitStore((s) => s.columns);
    const onConfirm = useYundashiGridSplitStore((s) => s.onConfirm);
    const close = useYundashiGridSplitStore((s) => s.close);
    const isActive = hasImageContent && activeNodeId === node.id && Boolean(onConfirm);

    useEffect(() => {
        if (isActive && !isSelected) {
            close();
        }
    }, [close, isActive, isSelected]);

    if (!isActive || !onConfirm) return null;

    return (
        <YundashiGridSplitEditor
            rows={rows}
            columns={columns}
            imageDimensions={{
                width: Math.max(1, node.metadata?.naturalWidth || node.width),
                height: Math.max(1, node.metadata?.naturalHeight || node.height),
            }}
            onCancel={close}
            onConfirm={onConfirm}
        />
    );
}

export { gridCellKey };
