import { nanoid } from "nanoid";
import { create } from "zustand";

import { FRAME_HEADER_HEIGHT } from "@/lib/canvas/canvas-frame";
import { createCanvasNode } from "@/lib/canvas/canvas-project-domain";
import type { ImageSplitParams, ImageSplitPiece } from "@/lib/canvas/canvas-image-data";
import { CanvasNodeType, type CanvasConnection, type CanvasNodeData } from "@/types/canvas";

export const GRID_SPLIT_MIN_GAP_RATIO = 0.05;
export const GRID_SPLIT_MIN_CELL_PX = 32;

export type GridSplitAction = "canvas" | "storyboard" | "upscale";

export type GridSplitConfirmPayload = ImageSplitParams & {
    rowSplits: number[];
    colSplits: number[];
    selectedCells: string[];
    action: GridSplitAction;
};

export type GridCellRect = {
    row: number;
    column: number;
    key: string;
    sx: number;
    sy: number;
    sw: number;
    sh: number;
};

export function gridCellKey(row: number, column: number): string {
    return `${row}-${column}`;
}

export function createUniformSplits(count: number): number[] {
    const safeCount = Math.max(1, Math.min(5, Math.round(count)));
    if (safeCount <= 1) return [];
    return Array.from({ length: safeCount - 1 }, (_, index) => (index + 1) / safeCount);
}

export function createAllSelectedCellKeys(rows: number, columns: number): string[] {
    const keys: string[] = [];
    for (let r = 0; r < rows; r += 1) {
        for (let c = 0; c < columns; c += 1) {
            keys.push(gridCellKey(r, c));
        }
    }
    return keys;
}

export function resolveEffectiveMinGap(imageLengthPx: number, count: number): number {
    const safeLen = Math.max(1, imageLengthPx);
    const pxRatio = GRID_SPLIT_MIN_CELL_PX / safeLen;
    const maxAllowedGap = 1 / Math.max(2, count + 1);
    return Math.min(maxAllowedGap, Math.max(GRID_SPLIT_MIN_GAP_RATIO, pxRatio));
}

export function clampGridSplitLine(
    splits: readonly number[],
    index: number,
    nextValue: number,
    minGap = GRID_SPLIT_MIN_GAP_RATIO,
): number[] {
    if (index < 0 || index >= splits.length) return [...splits];
    const safeGap = Math.max(0.01, Math.min(minGap, 1 / (splits.length + 2)));
    const lower = index === 0 ? safeGap : splits[index - 1] + safeGap;
    const upper = index === splits.length - 1 ? 1 - safeGap : splits[index + 1] - safeGap;
    const clamped = upper < lower ? (lower + upper) / 2 : Math.min(upper, Math.max(lower, nextValue));
    const next = [...splits];
    next[index] = clamped;
    return next;
}

export function computeGridCellRects(
    imageWidth: number,
    imageHeight: number,
    rowSplits: readonly number[],
    colSplits: readonly number[],
): GridCellRect[] {
    const safeW = Math.max(1, Math.round(imageWidth));
    const safeH = Math.max(1, Math.round(imageHeight));
    const yStops = [0, ...rowSplits.map((v) => Math.round(v * safeH)), safeH];
    const xStops = [0, ...colSplits.map((v) => Math.round(v * safeW)), safeW];
    const rects: GridCellRect[] = [];

    for (let row = 0; row < yStops.length - 1; row += 1) {
        const sy = Math.max(0, Math.min(safeH - 1, yStops[row]));
        const nextY = row === yStops.length - 2 ? safeH : Math.max(sy + 1, Math.min(safeH, yStops[row + 1]));
        const sh = Math.max(1, nextY - sy);
        for (let column = 0; column < xStops.length - 1; column += 1) {
            const sx = Math.max(0, Math.min(safeW - 1, xStops[column]));
            const nextX = column === xStops.length - 2 ? safeW : Math.max(sx + 1, Math.min(safeW, xStops[column + 1]));
            const sw = Math.max(1, nextX - sx);
            rects.push({ row, column, key: gridCellKey(row, column), sx, sy, sw, sh });
        }
    }
    return rects;
}

export function filterSelectedGridRects(rects: readonly GridCellRect[], selectedCells?: readonly string[]): GridCellRect[] {
    if (!selectedCells) return [...rects];
    const mask = new Set(selectedCells);
    return rects.filter((rect) => mask.has(rect.key));
}

function loadImageElement(dataUrl: string): Promise<HTMLImageElement> {
    return new Promise((resolve, reject) => {
        const image = new Image();
        image.crossOrigin = "anonymous";
        image.onload = () => resolve(image);
        image.onerror = () => reject(new Error("无法读取图片，请重试"));
        image.src = dataUrl;
    });
}

function cropRectToDataUrl(image: HTMLImageElement, sx: number, sy: number, sw: number, sh: number): string {
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, sw);
    canvas.height = Math.max(1, sh);
    const context = canvas.getContext("2d");
    if (!context) return "";
    context.drawImage(image, sx, sy, sw, sh, 0, 0, canvas.width, canvas.height);
    return canvas.toDataURL("image/png");
}

export async function splitDataUrlByGrid(
    dataUrl: string,
    options: {
        rowSplits: readonly number[];
        colSplits: readonly number[];
        selectedCells?: readonly string[];
    },
): Promise<ImageSplitPiece[]> {
    const image = await loadImageElement(dataUrl);
    const allRects = computeGridCellRects(image.width, image.height, options.rowSplits, options.colSplits);
    const targetRects = filterSelectedGridRects(allRects, options.selectedCells);
    return targetRects.map((rect) => ({
        row: rect.row,
        column: rect.column,
        dataUrl: cropRectToDataUrl(image, rect.sx, rect.sy, rect.sw, rect.sh),
    }));
}

export function buildStoryboardFrameFromSplitNodes(childNodes: CanvasNodeData[]): {
    frame: CanvasNodeData;
    framedChildren: CanvasNodeData[];
} | null {
    if (childNodes.length < 2) return null;
    const gap = 24;
    const padding = 24;
    const columns = Math.min(4, Math.ceil(Math.sqrt(childNodes.length)));
    const rows = Math.ceil(childNodes.length / columns);
    const cellWidth = Math.max(...childNodes.map((n) => n.width));
    const cellHeight = Math.max(...childNodes.map((n) => n.height));
    const left = Math.min(...childNodes.map((n) => n.position.x));
    const top = Math.min(...childNodes.map((n) => n.position.y));
    const frameWidth = padding * 2 + columns * cellWidth + (columns - 1) * gap;
    const frameHeight = FRAME_HEADER_HEIGHT + padding * 2 + rows * cellHeight + (rows - 1) * gap;

    const frame = createCanvasNode(
        CanvasNodeType.Frame,
        { x: left + frameWidth / 2 - padding, y: top + frameHeight / 2 - FRAME_HEADER_HEIGHT - padding },
        {
            workflowKind: "storyboard",
            workflowTitle: "分镜组",
            frame: { collapsed: false, expandedWidth: frameWidth, expandedHeight: frameHeight },
        },
    );
    frame.title = `分镜组 · ${childNodes.length} 镜`;
    frame.position = { x: left - padding, y: top - FRAME_HEADER_HEIGHT - padding };
    frame.width = frameWidth;
    frame.height = frameHeight;

    const framedChildren = childNodes.map((node, index) => {
        const column = index % columns;
        const row = Math.floor(index / columns);
        return {
            ...node,
            parentId: frame.id,
            position: {
                x: frame.position.x + padding + column * (cellWidth + gap) + (cellWidth - node.width) / 2,
                y: frame.position.y + FRAME_HEADER_HEIGHT + padding + row * (cellHeight + gap) + (cellHeight - node.height) / 2,
            },
            metadata: {
                ...node.metadata,
                workflowKind: node.metadata?.workflowKind || "shot",
                shotIndex: index + 1,
            },
        };
    });

    return { frame, framedChildren };
}

export function buildUpscaleBatchNodeForSplitNodes(childNodes: CanvasNodeData[]): {
    upscaleNode: CanvasNodeData;
    upscaleConnections: CanvasConnection[];
} | null {
    if (childNodes.length === 0) return null;
    const maxRight = Math.max(...childNodes.map((n) => n.position.x + n.width));
    const minTop = Math.min(...childNodes.map((n) => n.position.y));
    const maxBottom = Math.max(...childNodes.map((n) => n.position.y + n.height));
    const centerY = (minTop + maxBottom) / 2;

    const upscaleNode = createCanvasNode(CanvasNodeType.Upscale, { x: maxRight + 220, y: centerY });
    upscaleNode.position = { x: maxRight + 112, y: Math.max(minTop, centerY - upscaleNode.height / 2) };
    const upscaleConnections: CanvasConnection[] = childNodes.map((child) => ({
        id: nanoid(),
        fromNodeId: child.id,
        toNodeId: upscaleNode.id,
    }));
    return { upscaleNode, upscaleConnections };
}

type YundashiGridSplitState = {
    nodeId: string | null;
    rows: number;
    columns: number;
    onConfirm: ((payload: GridSplitConfirmPayload) => Promise<void> | void) | null;
    open: (
        nodeId: string,
        params: ImageSplitParams,
        onConfirm: (payload: GridSplitConfirmPayload) => Promise<void> | void,
    ) => void;
    close: () => void;
    clearIfNodeDeleted: (removedIds: Set<string>) => void;
};

export const useYundashiGridSplitStore = create<YundashiGridSplitState>((set, get) => ({
    nodeId: null,
    rows: 2,
    columns: 2,
    onConfirm: null,
    open: (nodeId, params, onConfirm) =>
        set({
            nodeId,
            rows: Math.max(1, Math.min(5, Math.round(params.rows))),
            columns: Math.max(1, Math.min(5, Math.round(params.columns))),
            onConfirm,
        }),
    close: () => set({ nodeId: null, onConfirm: null }),
    clearIfNodeDeleted: (removedIds) => {
        const current = get().nodeId;
        if (current && removedIds.has(current)) {
            set({ nodeId: null, onConfirm: null });
        }
    },
}));
