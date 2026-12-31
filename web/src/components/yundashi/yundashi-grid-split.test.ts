// @ts-nocheck
import { afterAll, describe, expect, mock, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { createElement, type ReactNode } from "react";

import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import {
    buildStoryboardFrameFromSplitNodes,
    buildUpscaleBatchNodeForSplitNodes,
    clampGridSplitLine,
    computeGridCellRects,
    createAllSelectedCellKeys,
    createUniformSplits,
    filterSelectedGridRects,
    gridCellKey,
} from "./yundashi-grid-split-utils";

const portalMounts: Array<{ container: unknown }> = [];
const documentBodyStub = { __documentBodyStub: true };
mock.module("react-dom", () => ({
    createPortal: (children: ReactNode, container: unknown) => {
        portalMounts.push({ container });
        return createElement("div", { "data-grid-split-portal-target": container === documentBodyStub ? "document-body" : "unknown" }, children);
    },
}));
const {
    GRID_SPLIT_ACTION_BAR_STYLE,
    GRID_SPLIT_ACTION_BAR_Z_INDEX,
    GRID_SPLIT_PILL_BUTTON_STYLE,
    YundashiGridSplitEditor,
    computeGridSplitActionBarPosition,
} = await import("./yundashi-grid-split-editor");

afterAll(() => {
    mock.restore();
});

describe("yundashi adjustable grid split utils", () => {
    test("createUniformSplits generates uniform percentages and resets cleanly", () => {
        expect(createUniformSplits(1)).toEqual([]);
        expect(createUniformSplits(2)).toEqual([0.5]);
        expect(createUniformSplits(3).map((v) => Number(v.toFixed(4)))).toEqual([0.3333, 0.6667]);
        expect(createUniformSplits(4)).toEqual([0.25, 0.5, 0.75]);
    });

    test("clampGridSplitLine enforces minGap and prevents crossing or out-of-bounds", () => {
        const initial = [0.33, 0.66];
        // Dragging first line past second line must stop at second - minGap
        const pushedRight = clampGridSplitLine(initial, 0, 0.9, 0.05);
        expect(pushedRight[0]).toBeCloseTo(0.61, 5);
        expect(pushedRight[1]).toBe(0.66);

        // Dragging first line below 0 must stop at minGap
        const pushedLeft = clampGridSplitLine(initial, 0, -0.2, 0.05);
        expect(pushedLeft[0]).toBeCloseTo(0.05, 5);

        // Dragging second line past 1 must stop at 1 - minGap
        const pushedEnd = clampGridSplitLine(initial, 1, 1.2, 0.05);
        expect(pushedEnd[1]).toBeCloseTo(0.95, 5);

        // Dragging second line across first line must stop at first + minGap
        const crossedLeft = clampGridSplitLine(initial, 1, 0.1, 0.05);
        expect(crossedLeft[1]).toBeCloseTo(0.38, 5);
    });

    test("computeGridCellRects covers exact full image dimensions for 1x2, 2x1, 2x2, and non-uniform 3x3 without 1px gaps", () => {
        // 1x2 (1 row, 2 cols)
        const r1x2 = computeGridCellRects(1001, 500, [], [0.3]);
        expect(r1x2.length).toBe(2);
        expect(r1x2[0]).toMatchObject({ row: 0, column: 0, sx: 0, sy: 0, sw: 300, sh: 500 });
        expect(r1x2[1]).toMatchObject({ row: 0, column: 1, sx: 300, sy: 0, sw: 701, sh: 500 });
        expect(r1x2[0].sw + r1x2[1].sw).toBe(1001);

        // 2x1 (2 rows, 1 col)
        const r2x1 = computeGridCellRects(640, 999, [0.4], []);
        expect(r2x1.length).toBe(2);
        expect(r2x1[0].sh + r2x1[1].sh).toBe(999);
        expect(r2x1[1].sy + r2x1[1].sh).toBe(999);

        // 2x2 non-uniform
        const r2x2 = computeGridCellRects(1920, 1080, [0.25], [0.6]);
        expect(r2x2.length).toBe(4);
        expect(r2x2[0]).toMatchObject({ sx: 0, sy: 0, sw: 1152, sh: 270 });
        expect(r2x2[3]).toMatchObject({ sx: 1152, sy: 270, sw: 768, sh: 810 });

        // 3x3 non-uniform: sum of widths per row == 1000, sum of heights per col == 777
        const r3x3 = computeGridCellRects(1000, 777, [0.2, 0.7], [0.15, 0.55]);
        expect(r3x3.length).toBe(9);
        const row0Width = r3x3.filter((c) => c.row === 0).reduce((acc, c) => acc + c.sw, 0);
        const col0Height = r3x3.filter((c) => c.column === 0).reduce((acc, c) => acc + c.sh, 0);
        expect(row0Width).toBe(1000);
        expect(col0Height).toBe(777);
    });

    test("selection mask exports only checked cells", () => {
        const all = computeGridCellRects(800, 800, [0.5], [0.5]);
        expect(createAllSelectedCellKeys(2, 2)).toEqual(["0-0", "0-1", "1-0", "1-1"]);
        const selected = filterSelectedGridRects(all, [gridCellKey(0, 1), gridCellKey(1, 0)]);
        expect(selected.map((c) => c.key)).toEqual(["0-1", "1-0"]);
    });

    test("storyboard frame requires >= 2 nodes and upscale batch node connects all split children", () => {
        const mkNode = (id: string, x: number): CanvasNodeData => ({
            id,
            type: CanvasNodeType.Image,
            title: id,
            position: { x, y: 100 },
            width: 300,
            height: 200,
            metadata: {},
        });

        // N < 2 must return null
        expect(buildStoryboardFrameFromSplitNodes([])).toBeNull();
        expect(buildStoryboardFrameFromSplitNodes([mkNode("n1", 0)])).toBeNull();

        // N >= 2 creates a storyboard Frame containing all children
        const sb = buildStoryboardFrameFromSplitNodes([mkNode("n1", 0), mkNode("n2", 400)]);
        expect(sb).not.toBeNull();
        expect(sb!.frame.type).toBe(CanvasNodeType.Frame);
        expect(sb!.frame.metadata?.workflowKind).toBe("storyboard");
        expect(sb!.framedChildren.every((c) => c.parentId === sb!.frame.id)).toBe(true);

        // Upscale batch node connects all children without auto-running
        const up = buildUpscaleBatchNodeForSplitNodes([mkNode("n1", 0), mkNode("n2", 400)]);
        expect(up).not.toBeNull();
        expect(up!.upscaleNode.type).toBe(CanvasNodeType.Upscale);
        expect(up!.upscaleConnections.length).toBe(2);
        expect(up!.upscaleConnections.map((c) => c.fromNodeId)).toEqual(["n1", "n2"]);
        expect(up!.upscaleConnections.every((c) => c.toNodeId === up!.upscaleNode.id)).toBe(true);
    });

    test("renders explicit light text (#ffffff) on dark translucent pill buttons for light-theme contrast", () => {
        expect(GRID_SPLIT_PILL_BUTTON_STYLE.color).toBe("#ffffff");
        expect(GRID_SPLIT_PILL_BUTTON_STYLE.background).toContain("rgba(17, 24, 39");
        expect(GRID_SPLIT_ACTION_BAR_STYLE.color).toBe("#ffffff");
        expect(GRID_SPLIT_ACTION_BAR_STYLE.boxShadow).toBe("0 12px 32px rgba(0, 0, 0, 0.42)");

        const html = renderToStaticMarkup(
            createElement(YundashiGridSplitEditor, {
                rows: 2,
                columns: 2,
                imageDimensions: { width: 912, height: 512 },
                onCancel: () => {},
                onConfirm: () => {},
            }),
        );
        expect(html).toContain('data-testid="grid-split-reset-btn"');
        expect(html).toContain('data-testid="grid-split-toggle-all-btn"');
        expect(html).toContain("重置均分");
        expect(html).toContain("取消全选");
        expect(html).toContain("color:#ffffff");
        expect(html).toContain("rgba(17, 24, 39, 0.78)");
    });

    test("bottom action bar portals to document.body with fixed positioning and z-index 2150", () => {
        const previousDocument = globalThis.document;
        globalThis.document = { body: documentBodyStub };
        portalMounts.length = 0;
        try {
            const html = renderToStaticMarkup(
                createElement(YundashiGridSplitEditor, {
                    rows: 2,
                    columns: 2,
                    imageDimensions: { width: 912, height: 512 },
                    onCancel: () => {},
                    onConfirm: () => {},
                }),
            );
            expect(portalMounts.length).toBe(1);
            expect(portalMounts[0].container).toBe(documentBodyStub);
            expect(html).toContain('data-grid-split-portal-target="document-body"');
            expect(html).toContain('data-grid-split-action-bar="true"');
            expect(html).toContain('role="toolbar"');
            expect(html).toContain("position:fixed");
            expect(html).toContain(`z-index:${GRID_SPLIT_ACTION_BAR_Z_INDEX}`);
            expect(GRID_SPLIT_ACTION_BAR_Z_INDEX).toBe(2150);
            expect(html).toContain("color:#111827");
            expect(html).toContain("发送到画布");
            expect(html).toContain("创建分镜组");
            expect(html).toContain("高清放大");
            expect(html).toContain("data-canvas-no-zoom");
        } finally {
            if (previousDocument === undefined) delete globalThis.document;
            else globalThis.document = previousDocument;
        }
    });

    test("computeGridSplitActionBarPosition anchors below node and clamps within viewport safe area", () => {
        const barSize = { width: 360, height: 44 };
        const viewport = { width: 1280, height: 800 };
        const baseRect = { left: 400, top: 100, right: 720, bottom: 500, width: 320, height: 400 };

        // 默认：水平居中贴在节点正下方 rect.bottom + 12
        expect(computeGridSplitActionBarPosition(baseRect, barSize, viewport)).toEqual({ left: 380, top: 512 });

        // 节点底部超出视口：夹紧到 bottom >= 20px
        const belowViewport = computeGridSplitActionBarPosition({ ...baseRect, top: 700, bottom: 1200 }, barSize, viewport);
        expect(belowViewport.top).toBe(800 - 44 - 20);
        expect(belowViewport.top + barSize.height).toBeLessThanOrEqual(viewport.height - 20);

        // 节点紧贴底边：仍保证底部 20px 安全边距
        const nearBottom = computeGridSplitActionBarPosition({ ...baseRect, top: 620, bottom: 770 }, barSize, viewport);
        expect(nearBottom.top).toBe(800 - 44 - 20);
        expect(nearBottom.top).toBeLessThan(770 + 12);
        expect(nearBottom.top + barSize.height).toBeLessThanOrEqual(viewport.height - 20);

        // 节点底边完全移出视口上方（缩放/平移）：夹紧到视口顶部安全边距
        const aboveViewport = computeGridSplitActionBarPosition({ ...baseRect, top: -900, bottom: -500 }, barSize, viewport);
        expect(aboveViewport.top).toBe(12);

        // 水平右侧溢出：right <= viewport.width - 12
        const rightOverflow = computeGridSplitActionBarPosition({ ...baseRect, left: 1150, right: 1470 }, barSize, viewport);
        expect(rightOverflow.left).toBe(1280 - 360 - 12);
        expect(rightOverflow.left + barSize.width).toBeLessThanOrEqual(viewport.width - 12);

        // 水平左侧溢出：left >= 12
        const leftOverflow = computeGridSplitActionBarPosition({ ...baseRect, left: -500, right: -180 }, barSize, viewport);
        expect(leftOverflow.left).toBe(12);
        expect(leftOverflow.left).toBeGreaterThanOrEqual(12);
    });
});
