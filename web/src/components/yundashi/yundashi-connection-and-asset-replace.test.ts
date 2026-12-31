// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import type { AssetLibraryPickerItem } from "@/components/assets/asset-library-picker-modal";
import {
    CONNECTION_FLOW_CONFIG,
    ConnectionPath,
    computeConnectionPhaseDelayMs,
    resolveConnectionFlowPalette,
} from "@/components/canvas/canvas-connections";
import { buildImageToolbarTools } from "@/components/canvas/canvas-image-toolbar-tools";
import { resolveMediaNodeSettingsTools } from "@/components/canvas/canvas-video-toolbar-tools";
import { canOpenCanvasNodePromptPanel } from "@/lib/canvas/canvas-node-semantics";
import type { ImageAsset } from "@/stores/use-asset-store";
import { CanvasNodeType, type CanvasConnection, type CanvasNodeData } from "@/types/canvas";
import { ASSET_REPLACE_MODAL_Z_INDEX } from "./yundashi-asset-replace-modal";
import {
    buildAssetReplacedImageNode,
    openYundashiAssetReplacePicker,
    useYundashiAssetReplaceStore,
} from "./yundashi-asset-replace-utils";

function makeNode(id: string, x: number, y: number, status?: "loading" | "success"): CanvasNodeData {
    return {
        id,
        type: CanvasNodeType.Image,
        title: id,
        position: { x, y },
        width: 320,
        height: 180,
        metadata: status ? { status } : {},
    };
}

describe("canvas connection comet flow rework", () => {
    test("uses pathLength=100, cycle=140 (>100 for single beam), staggered 3-layer dasharrays, 1.1s/0.65s speeds, and 0 filters", () => {
        expect(CONNECTION_FLOW_CONFIG.pathLength).toBe(100);
        expect(CONNECTION_FLOW_CONFIG.cycleLength).toBe(140);
        expect(CONNECTION_FLOW_CONFIG.normalDurationMs).toBe(1100);
        expect(CONNECTION_FLOW_CONFIG.generatingDurationMs).toBe(650);

        const { glow, beam, core } = CONNECTION_FLOW_CONFIG.layers;
        expect(glow.dasharray).toBe("32 108");
        expect(beam.dasharray).toBe("22 118");
        expect(core.dasharray).toBe("10 130");
        expect(glow.strokeWidth).toBe(4.5);
        expect(beam.strokeWidth).toBe(2.2);
        expect(core.strokeWidth).toBe(1.2);

        for (const layer of [glow, beam, core]) {
            const [dash, gap] = layer.dasharray.split(" ").map(Number);
            expect(dash + gap).toBe(140);
            expect(gap).toBeGreaterThan(CONNECTION_FLOW_CONFIG.pathLength);
        }

        // FNV-1a phase stagger stays within [0, durationMs) and differentiates sibling fan-out edges
        const delays = ["conn-a", "conn-b", "conn-c", "conn-d"].map((id) =>
            computeConnectionPhaseDelayMs(id, CONNECTION_FLOW_CONFIG.normalDurationMs),
        );
        for (const delay of delays) {
            expect(delay).toBeGreaterThanOrEqual(0);
            expect(delay).toBeLessThan(1100);
        }
        expect(new Set(delays).size).toBeGreaterThan(1);

        const darkNormal = resolveConnectionFlowPalette(true, false);
        const darkGenerating = resolveConnectionFlowPalette(true, true);
        const lightNormal = resolveConnectionFlowPalette(false, false);
        const lightGenerating = resolveConnectionFlowPalette(false, true);
        expect(darkNormal.glowStroke).toBe("rgba(147, 197, 253, 0.18)");
        expect(darkNormal.beamStroke).toBe("rgba(186, 230, 253, 0.62)");
        expect(darkNormal.coreStroke).toBe("rgba(248, 250, 252, 0.92)");
        expect(lightNormal.glowStroke).toBe("rgba(99, 102, 241, 0.16)");
        expect(lightNormal.beamStroke).toBe("rgba(59, 130, 246, 0.58)");
        expect(lightNormal.coreStroke).toBe("rgba(255, 255, 255, 0.9)");
        expect(darkGenerating.beamStroke).not.toBe(darkNormal.beamStroke);
        expect(lightGenerating.beamStroke).not.toBe(lightNormal.beamStroke);

        const conn: CanvasConnection = { id: "edge-comet-1", fromNodeId: "src", toNodeId: "dst" };
        const html = renderToStaticMarkup(
            createElement(
                "svg",
                null,
                createElement(ConnectionPath, {
                    connection: conn,
                    from: makeNode("src", 0, 0),
                    to: makeNode("dst", 480, 120, "loading"),
                    active: true,
                    onSelect: () => {},
                }),
            ),
        );

        expect(html).toContain('pathLength="100"');
        expect(html).toContain("canvas-connection-pulse-glow");
        expect(html).toContain("canvas-connection-pulse-beam");
        expect(html).toContain("canvas-connection-pulse-core");
        expect(html).toContain('stroke-dasharray="32 108"');
        expect(html).toContain('stroke-dasharray="22 118"');
        expect(html).toContain('stroke-dasharray="10 130"');
        expect(html).toContain('data-connection-generating="true"');
        expect(html).not.toContain("feGaussianBlur");
        expect(html).not.toContain("drop-shadow");

        const css = readFileSync(
            resolve(import.meta.dir, "../../styles/globals/canvas/canvas-node-inspector.css"),
            "utf8",
        );
        expect(css).toContain("canvas-connection-pulse-glow 1.1s");
        expect(css).toContain("canvas-connection-pulse-beam 1.1s");
        expect(css).toContain("canvas-connection-pulse-core 1.1s");
        expect(css).toContain("animation-duration: 0.65s");
        expect(css).toContain("stroke-dashoffset: 140;");
        expect(css).toContain("stroke-dashoffset: 130;");
        expect(css).toContain("stroke-dashoffset: -10;");
        expect(css).toContain("stroke-dashoffset: 118;");
        expect(css).toContain("stroke-dashoffset: -22;");
    });
});

describe("replace image from asset library", () => {
    test("replaces AI-generated image node with zero re-upload, preserves prompt/references/generator role/connections, and archives both versions into imageHistory", () => {
        const generatedNode: CanvasNodeData = {
            id: "img-gen-1",
            type: CanvasNodeType.Image,
            title: "镜头3 首帧",
            position: { x: 400, y: 200 },
            width: 320,
            height: 180,
            metadata: {
                nodeRole: "generator",
                resultOrigin: "generated",
                status: "success",
                content: "/api/resources/res_old_gen/file",
                storageKey: "resource:res_old_gen",
                naturalWidth: 1600,
                naturalHeight: 900,
                prompt: "雨夜天台，赛博霓虹，电影光影",
                composerContent: "雨夜天台，@角色1 站在霓虹下",
                references: ["ref-1"],
                model: "beeftv::seedream-4.0",
                size: "16:9",
                quality: "2k",
                taskId: "task-old-1",
            },
        };

        const connections: CanvasConnection[] = [
            { id: "c-in", fromNodeId: "ref-1", toNodeId: generatedNode.id },
            { id: "c-out", fromNodeId: generatedNode.id, toNodeId: "video-next-1" },
        ];

        const libraryAsset: ImageAsset = {
            id: "asset-lib-42",
            kind: "image",
            title: "雨夜替身参考图",
            category: "environment",
            createdAt: "2026-12-28T08:00:00.000Z",
            updatedAt: "2026-12-28T08:00:00.000Z",
            data: {
                dataUrl: "/api/resources/res_lib_42/file",
                storageKey: "resource:res_lib_42",
                width: 1080,
                height: 1920,
                bytes: 245760,
                mimeType: "image/png",
            },
        };

        const pickerItem: AssetLibraryPickerItem = {
            id: libraryAsset.id,
            title: libraryAsset.title,
            category: "scene",
            kindLabel: "图片",
            mediaKind: "image",
            asset: libraryAsset,
        };

        const replaced = buildAssetReplacedImageNode(generatedNode, pickerItem);

        // 零重复上传：直接复用素材库 resource 与 assetId
        expect(replaced.id).toBe(generatedNode.id);
        expect(replaced.metadata?.content).toBe("/api/resources/res_lib_42/file");
        expect(replaced.metadata?.storageKey).toBe("resource:res_lib_42");
        expect(replaced.metadata?.assetId).toBe("asset-lib-42");

        // 完整保留生成节点身份、提示词、参考图与模型参数
        expect(replaced.metadata?.nodeRole).toBe("generator");
        expect(canOpenCanvasNodePromptPanel(replaced)).toBe(true);
        expect(replaced.metadata?.prompt).toBe("雨夜天台，赛博霓虹，电影光影");
        expect(replaced.metadata?.composerContent).toBe("雨夜天台，@角色1 站在霓虹下");
        expect(replaced.metadata?.references).toEqual(generatedNode.metadata?.references);
        expect(replaced.metadata?.model).toBe("beeftv::seedream-4.0");
        expect(replaced.metadata?.size).toBe("16:9");
        expect(replaced.metadata?.quality).toBe("2k");

        // 旧图与新素材图均进入 imageHistory，绝不写 imageHistoryResetAt
        expect(replaced.metadata?.imageHistoryResetAt).toBeUndefined();
        const historyKeys = (replaced.metadata?.imageHistory || []).map((item) => item.storageKey);
        expect(historyKeys).toContain("resource:res_old_gen");
        expect(historyKeys).toContain("resource:res_lib_42");
        expect(historyKeys.length).toBe(2);

        // 按新图 9:16 比例更新节点尺寸（高 > 宽），同时所有连线仍指向原节点 ID
        expect(replaced.height).toBeGreaterThan(replaced.width);
        expect(connections.some((c) => c.toNodeId === replaced.id && c.fromNodeId === "ref-1")).toBe(true);
        expect(connections.some((c) => c.fromNodeId === replaced.id && c.toNodeId === "video-next-1")).toBe(true);
    });

    test("exposes dual replace entries in image settings toolbar and high modal z-index above Composer", () => {
        const node = makeNode("img-1", 0, 0, "success");
        const noop = () => {};
        const tools = buildImageToolbarTools(node, {
            onUpload: noop,
            onToggleFreeResize: noop,
            onAnnotate: noop,
            onMaskEdit: noop,
            onEmotion: noop,
            onPortraitTexture: noop,
            onCrop: noop,
            onUpscale: noop,
            onSuperResolve: noop,
            onAngle: noop,
            onLighting: noop,
            onPanorama: noop,
            onViewImage: noop,
            onCopyPrompt: noop,
            onReversePrompt: noop,
        });
        const settingsTools = resolveMediaNodeSettingsTools(tools, "image");
        const replaceLocal = settingsTools.find((t) => t.id === "replace");
        const replaceLib = settingsTools.find((t) => t.id === "replaceFromLibrary");

        expect(replaceLocal?.label).toBe("替换本地图片");
        expect(replaceLib?.label).toBe("从素材库替换");

        useYundashiAssetReplaceStore.getState().close();
        openYundashiAssetReplacePicker(node);
        expect(useYundashiAssetReplaceStore.getState().targetNodeId).toBe("img-1");
        useYundashiAssetReplaceStore.getState().close();
        expect(useYundashiAssetReplaceStore.getState().targetNodeId).toBeNull();

        expect(ASSET_REPLACE_MODAL_Z_INDEX).toBe(2200);
        expect(ASSET_REPLACE_MODAL_Z_INDEX).toBeGreaterThan(1101);
        expect(ASSET_REPLACE_MODAL_Z_INDEX).toBeLessThan(2300);
    });

    test("replacing a 2-version image node from asset library yields 3/3 independent history entries (#3 distinct from #2 in id, storageKey, content, assetId, and timestamp)", () => {
        const twoVersionNode: CanvasNodeData = {
            id: "img-shot2",
            type: CanvasNodeType.Image,
            title: "镜2 引出方法 首帧",
            position: { x: 200, y: 120 },
            width: 320,
            height: 180,
            updatedAt: "2026-12-28T10:00:00.000Z",
            metadata: {
                nodeRole: "generator",
                resultOrigin: "generated",
                status: "success",
                content: "/api/resources/res_v2/file",
                storageKey: "resource:res_v2",
                assetId: "asset-old-v2",
                previewContent: "/api/resources/res_v2_preview/file",
                taskId: "task-v2",
                taskOutputIndex: 0,
                taskCompletedAt: "2026-12-28T10:00:00.000Z",
                prompt: "镜2提示词",
                references: ["ref-a"],
                imageHistory: [
                    {
                        id: "task-v1:0",
                        mediaType: "image",
                        taskId: "task-v1",
                        outputIndex: 0,
                        storageKey: "resource:res_v1",
                        content: "/api/resources/res_v1/file",
                        assetId: "asset-old-v1",
                        createdAt: "2026-12-28T09:50:00.000Z",
                    },
                    {
                        id: "task-v2:0",
                        mediaType: "image",
                        taskId: "task-v2",
                        outputIndex: 0,
                        storageKey: "resource:res_v2",
                        content: "/api/resources/res_v2/file",
                        assetId: "asset-old-v2",
                        createdAt: "2026-12-28T10:00:00.000Z",
                    },
                ],
            },
        };

        const replaced = buildAssetReplacedImageNode(twoVersionNode, {
            id: "asset-new-v3",
            title: "新素材图",
            category: "environment",
            kindLabel: "图片",
            mediaKind: "image",
            asset: {
                id: "asset-new-v3",
                kind: "image",
                title: "新素材图",
                category: "environment",
                createdAt: "2026-12-30T06:00:00.000Z",
                updatedAt: "2026-12-30T06:00:00.000Z",
                data: {
                    dataUrl: "/api/resources/res_v3/file",
                    storageKey: "resource:res_v3",
                    width: 1280,
                    height: 720,
                    bytes: 98765,
                    mimeType: "image/png",
                },
            },
        });

        const history = replaced.metadata?.imageHistory || [];
        expect(history.length).toBe(3);
        const [item1, item2, item3] = history;
        expect(item1.storageKey).toBe("resource:res_v1");
        expect(item2.storageKey).toBe("resource:res_v2");
        expect(item3.storageKey).toBe("resource:res_v3");
        expect(item3.content).toBe("/api/resources/res_v3/file");
        expect(item3.id).not.toBe(item2.id);
        expect(item3.assetId).toBe("asset-new-v3");
        expect(item3.assetId).not.toBe(item2.assetId);
        expect(item3.poster).toBeUndefined();
        expect(item3.createdAt).not.toBe(item2.createdAt);
        expect(replaced.metadata?.previewContent).toBeUndefined();
        expect(replaced.metadata?.prompt).toBe("镜2提示词");
        expect(replaced.metadata?.references).toEqual(["ref-a"]);

        // Modal commits via functional setNodes without pre-mutating nodesRef.current
        const modalSrc = readFileSync(resolve(import.meta.dir, "./yundashi-asset-replace-modal.tsx"), "utf8");
        expect(modalSrc).toContain("setNodes((current) =>");
        expect(modalSrc).not.toContain("nodesRef.current = nextNodes");
    });
});
