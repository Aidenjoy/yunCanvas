// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { buildSettledUploadNodeMetadata } from "@/lib/canvas/canvas-file-upload";
import { buildGenerationTaskNodeResult } from "@/lib/canvas/canvas-generation-task-sync";
import { resolveCanvasNodeImageHistory } from "@/lib/canvas/canvas-image-history";
import { discoverNodeImageHistoryFromTasks } from "@/lib/canvas/canvas-image-history-tasks";
import { canGenerateImageInPlace, canGenerateMediaInPlace } from "@/lib/canvas/canvas-generation-layout";
import { stampCanvasNodeChanges } from "@/lib/canvas/canvas-node-timestamps";
import { canvasThemes } from "@/lib/canvas-theme";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import { buildAssetReplacedImageNode } from "./yundashi-asset-replace-utils";
import {
    computeHistoryPopoverPosition,
    HISTORY_POPOVER_Z_INDEX,
    shouldCloseHistoryPopoverOnPointerDown,
} from "./yundashi-node-history-popover";
import {
    activeNodeHistoryIndex,
    archiveMediaOnUploadReplace,
    branchNodeFromHistoryItem,
    cloneCanvasNodeHistoryFields,
    deleteNodeHistoryItem,
    formatHistoryModelName,
    getHistoryActiveBadgeStyle,
    resolveNodeMediaHistory,
    restorePreviousMediaHistoryNode,
    switchNodeToHistoryItem,
} from "./yundashi-node-history-utils";

describe("yundashi unified node history (image + video)", () => {
    const makeVideoNode = (): CanvasNodeData => ({
        id: "vid-node-1",
        type: CanvasNodeType.Video,
        title: "镜头 1",
        position: { x: 100, y: 200 },
        width: 480,
        height: 270,
        metadata: {
            content: "/api/resources/res-v2/file",
            storageKey: "resource:res-v2",
            assetId: "asset-v2",
            previewContent: "/api/resources/poster-v2/file",
            durationMs: 10000,
            prompt: "当前新提示词",
            model: "doubao-seedance-2.5",
            references: [{ id: "ref-1", url: "/api/resources/ref-1/file" }],
            imageHistory: [
                {
                    id: "task-1:0",
                    taskId: "task-1",
                    storageKey: "resource:res-v1",
                    content: "/api/resources/res-v1/file",
                    assetId: "asset-v1",
                    poster: "/api/resources/poster-v1/file",
                    duration: 5,
                    mediaType: "video",
                    model: "doubao-seedance-2.0",
                    prompt: "旧提示词",
                },
                {
                    id: "task-2:0",
                    taskId: "task-2",
                    storageKey: "resource:res-v2",
                    content: "/api/resources/res-v2/file",
                    assetId: "asset-v2",
                    poster: "/api/resources/poster-v2/file",
                    duration: 10,
                    mediaType: "video",
                    model: "doubao-seedance-2.5",
                    prompt: "当前新提示词",
                },
            ],
        },
    });

    test("switches video node primary media with poster/duration while preserving prompt and references", () => {
        const node = makeVideoNode();
        const items = resolveNodeMediaHistory(node);
        expect(items.length).toBe(2);
        expect(activeNodeHistoryIndex(node, items)).toBe(1);

        const switched = switchNodeToHistoryItem(node, items[0]);
        expect(switched.id).toBe(node.id);
        expect(switched.metadata?.storageKey).toBe("resource:res-v1");
        expect(switched.metadata?.previewContent).toBe("/api/resources/poster-v1/file");
        expect(switched.metadata?.durationMs).toBe(5000);
        // Preserves current prompt & references by default
        expect(switched.metadata?.prompt).toBe("当前新提示词");
        expect(switched.metadata?.references).toEqual(node.metadata?.references);
    });

    test("upload replacement archives outgoing media into imageHistory without setting imageHistoryResetAt", () => {
        const currentMeta = {
            content: "/api/resources/old-img/file",
            storageKey: "resource:old-img",
            prompt: "保留提示词",
            model: "doubao-seedream-5-5",
            size: "16:9",
        };
        const settled = buildSettledUploadNodeMetadata(
            currentMeta,
            {
                content: "/api/resources/new-img/file",
                storageKey: "resource:new-img",
                mimeType: "image/png",
                naturalWidth: 1024,
                naturalHeight: 576,
            },
            { replace: true },
        );
        expect(settled.imageHistoryResetAt).toBeUndefined();
        expect(settled.prompt).toBe("保留提示词");
        expect(settled.size).toBe("16:9");
        expect(settled.imageHistory?.length).toBe(2);
        expect(settled.imageHistory?.[0].storageKey).toBe("resource:old-img");
        expect(settled.imageHistory?.[1].storageKey).toBe("resource:new-img");

        const videoArchived = archiveMediaOnUploadReplace(
            { content: "/api/resources/old-vid/file", storageKey: "resource:old-vid", durationMs: 6000 },
            { content: "/api/resources/new-vid/file", storageKey: "resource:new-vid", durationMs: 8000 },
            "video",
        );
        expect(videoArchived?.length).toBe(2);
        expect(videoArchived?.[0].mediaType).toBe("video");
        expect(videoArchived?.[1].duration).toBe(8);
    });

    test("branchNodeFromHistoryItem spawns offset standalone node with historical media and prompt", () => {
        const source = makeVideoNode();
        const items = resolveNodeMediaHistory(source);
        const branched = branchNodeFromHistoryItem(source, items[0]);
        expect(branched.id).not.toBe(source.id);
        expect(branched.type).toBe(CanvasNodeType.Video);
        expect(branched.position.x).toBe(source.position.x + source.width + 88);
        expect(branched.metadata?.storageKey).toBe("resource:res-v1");
        expect(branched.metadata?.previewContent).toBe("/api/resources/poster-v1/file");
        expect(branched.metadata?.prompt).toBe("旧提示词");
        expect(branched.metadata?.generatedFromNodeId).toBe(source.id);
    });

    test("deleteNodeHistoryItem records tombstone and falls back to remaining item when deleting active version", () => {
        const node = makeVideoNode();
        const updated = deleteNodeHistoryItem(node, "task-2:0");
        expect(updated.metadata?.imageHistory?.length).toBe(1);
        expect(updated.metadata?.imageHistory?.[0].id).toBe("task-1:0");
        expect(updated.metadata?.imageHistoryRemovedIds).toContain("task-2:0");
        // Automatically fell back to task-1:0
        expect(updated.metadata?.storageKey).toBe("resource:res-v1");
        expect(updated.metadata?.previewContent).toBe("/api/resources/poster-v1/file");
    });

    test("unifies existing Image and Video nodes to regenerate in-place by default unless explicitly set to new-version", () => {
        const existingImage: CanvasNodeData = {
            id: "img-shot-5",
            type: CanvasNodeType.Image,
            title: "镜头5 首帧",
            position: { x: 0, y: 0 },
            width: 320,
            height: 180,
            metadata: { content: "/api/resources/img-1/file", storageKey: "resource:img-1" },
        };
        const existingVideo: CanvasNodeData = {
            id: "vid-shot-5",
            type: CanvasNodeType.Video,
            title: "镜头5 视频",
            position: { x: 0, y: 0 },
            width: 320,
            height: 180,
            metadata: { content: "/api/resources/vid-1/file", storageKey: "resource:vid-1" },
        };
        const explicitNewVersion: CanvasNodeData = {
            ...existingImage,
            metadata: { ...existingImage.metadata, generationResultPlacement: "new-version" },
        };

        expect(canGenerateImageInPlace(existingImage)).toBe(true);
        expect(canGenerateMediaInPlace(existingVideo, CanvasNodeType.Video)).toBe(true);
        expect(canGenerateImageInPlace(explicitNewVersion)).toBe(false);
    });

    test("strips internal channel prefixes from model display names and provides high-contrast active badge styles", () => {
        expect(formatHistoryModelName("beeftv::doubao-seedream-5-5", false)).toBe("doubao-seedream-5-5");
        expect(formatHistoryModelName("yundashi::doubao-seedance-2.5", true)).toBe("doubao-seedance-2.5");
        expect(formatHistoryModelName("doubao-seedance-2.0", true)).toBe("doubao-seedance-2.0");
        expect(formatHistoryModelName("", false)).toBe("图片版本");
        expect(formatHistoryModelName("   ", true)).toBe("视频版本");

        const darkBadge = getHistoryActiveBadgeStyle(canvasThemes.dark);
        expect(darkBadge.background).toBe("rgba(56, 189, 248, 0.18)");
        expect(darkBadge.color).toBe("#7dd3fc");
        expect(darkBadge.background).not.toBe("#f5f5f5");
        expect(darkBadge.color).not.toBe("#fff");

        const lightBadge = getHistoryActiveBadgeStyle(canvasThemes.light);
        expect(lightBadge.background).toBe("rgba(14, 165, 233, 0.14)");
        expect(lightBadge.color).toBe("#0369a1");
        expect(lightBadge.color).not.toBe("#fff");
    });

    test("video generation lifecycle: 1st success archives history, 2nd 403 failure preserves v1 without pollution & recovers cleanly, 2nd success accumulates 2 versions", async () => {
        const mediaIO = {
            resolveImageUrl: async (_k: any, u: string) => u,
            uploadImage: async () => ({ url: "", storageKey: "", width: 0, height: 0, bytes: 0, mimeType: "image/png" }),
            resolveMediaUrl: async (_k: any, u: string) => u,
            storeGeneratedVideo: async () => ({ url: "", storageKey: "", width: 1280, height: 720, durationMs: 6000, bytes: 7221188, mimeType: "video/mp4" }),
            storeGeneratedAudio: async () => ({ url: "", storageKey: "", durationMs: 0, bytes: 0, mimeType: "audio/mpeg" }),
            fetchBlob: async () => new Blob(),
        };

        // Scenario A: empty video node completes 1st generation -> imageHistory has 1 full video entry
        const emptyVideoNode: CanvasNodeData = {
            id: "video-yX6s_GpPbm",
            type: CanvasNodeType.Video,
            title: "镜1 开篇痛点 成片",
            position: { x: 0, y: 0 },
            width: 720,
            height: 405,
            metadata: {
                status: "loading",
                model: "beeftv::doubao-seedance-2.0",
                prompt: "镜1 开篇痛点",
                previewContent: "/api/resources/res-poster-v1/file",
            },
        };
        const taskV1 = {
            id: "0a14d62363d83b50c63806b02b704d0c",
            type: "canvas_video",
            status: "succeeded",
            model: "beeftv::doubao-seedance-2.0",
            prompt: "镜1 开篇痛点",
            completedAt: "2026-12-25T18:50:10+08:00",
            inputJson: JSON.stringify({ mode: "video", metadata: { nodeId: "video-yX6s_GpPbm" }, config: { size: "16:9", vquality: "720" } }),
            resultJson: JSON.stringify({
                mode: "video",
                video: {
                    url: "/api/resources/ca4695d25e930f52a255100464aa1346/file",
                    storageKey: "resource:ca4695d25e930f52a255100464aa1346",
                    width: 1280,
                    height: 720,
                    durationMs: 6041,
                    bytes: 7221188,
                    mimeType: "video/mp4",
                },
            }),
        };
        const afterV1 = await buildGenerationTaskNodeResult(emptyVideoNode, taskV1 as any, [emptyVideoNode], mediaIO as any);
        expect(afterV1.metadata?.imageHistory?.length).toBe(1);
        expect(afterV1.metadata?.imageHistory?.[0].storageKey).toBe("resource:ca4695d25e930f52a255100464aa1346");
        expect(afterV1.metadata?.imageHistory?.[0].model).toBe("beeftv::doubao-seedance-2.0");
        expect(afterV1.metadata?.imageHistory?.[0].createdAt).toBe("2026-12-25T18:50:10+08:00");
        expect(afterV1.metadata?.imageHistory?.[0].duration).toBe(6);

        // Scenario B: 2nd regen switches to seedance-2.5 and fails with 403 -> v1 stays pristine, no failed entry, activeIndex=-1, restore clears error
        const failedV2: CanvasNodeData = {
            ...afterV1,
            metadata: {
                ...afterV1.metadata,
                status: "error",
                model: "beeftv::doubao-seedance-2.5",
                taskId: "2e7c58743a19c713d1a09778515dab88",
                taskCompletedAt: "2026-12-28T10:32:04+08:00",
                errorDetails: "当前渠道没有使用该模型的权限。",
                generationErrorCode: "permission",
                taskErrorCode: "permission",
                taskStatus: "failed",
            },
        };
        const historyDuringError = resolveNodeMediaHistory(failedV2);
        expect(historyDuringError.length).toBe(1);
        expect(historyDuringError[0].createdAt).toBe("2026-12-25T18:50:10+08:00");
        expect(historyDuringError[0].model).toBe("beeftv::doubao-seedance-2.0");
        expect(historyDuringError[0].taskId).toBe("0a14d62363d83b50c63806b02b704d0c");
        expect(activeNodeHistoryIndex(failedV2, historyDuringError)).toBe(-1);

        const restored = restorePreviousMediaHistoryNode(failedV2)!;
        expect(restored).not.toBeNull();
        expect(restored.metadata?.status).toBe("success");
        expect(restored.metadata?.errorDetails).toBeUndefined();
        expect(restored.metadata?.generationErrorCode).toBeUndefined();
        expect(restored.metadata?.taskErrorCode).toBeUndefined();
        expect(restored.metadata?.storageKey).toBe("resource:ca4695d25e930f52a255100464aa1346");
        expect(restored.metadata?.model).toBe("beeftv::doubao-seedance-2.0");

        // Scenario C: 2nd generation succeeds -> imageHistory accumulates 2 distinct versions & task backfill discovers video tasks
        const taskV2 = {
            ...taskV1,
            id: "task-video-v2",
            model: "beeftv::doubao-seedance-2.5",
            completedAt: "2026-12-28T11:00:00+08:00",
            resultJson: JSON.stringify({
                mode: "video",
                video: {
                    url: "/api/resources/res-video-v2/file",
                    storageKey: "resource:res-video-v2",
                    width: 1280,
                    height: 720,
                    durationMs: 8000,
                    bytes: 9000000,
                    mimeType: "video/mp4",
                },
            }),
        };
        const afterV2 = await buildGenerationTaskNodeResult(restored, taskV2 as any, [restored], mediaIO as any);
        expect(afterV2.metadata?.imageHistory?.length).toBe(2);
        expect(afterV2.metadata?.imageHistory?.[0].storageKey).toBe("resource:ca4695d25e930f52a255100464aa1346");
        expect(afterV2.metadata?.imageHistory?.[1].storageKey).toBe("resource:res-video-v2");

        const discovered = discoverNodeImageHistoryFromTasks(afterV2, [taskV1 as any, taskV2 as any]);
        expect(discovered.length).toBe(2);
        expect(discovered[0].mediaType).toBe("video");
        expect(discovered[1].storageKey).toBe("resource:res-video-v2");
    });

    test("legacy failed video node without imageHistory does not stamp failure timestamp onto recoverable video", () => {
        const legacyFailedNode: CanvasNodeData = {
            id: "video-yX6s_GpPbm",
            type: CanvasNodeType.Video,
            title: "镜1 开篇痛点 成片",
            position: { x: 0, y: 0 },
            width: 720,
            height: 405,
            metadata: {
                status: "error",
                content: "/api/resources/ca4695d25e930f52a255100464aa1346/file",
                storageKey: "resource:ca4695d25e930f52a255100464aa1346",
                taskId: "2e7c58743a19c713d1a09778515dab88",
                taskCompletedAt: "2026-12-28T10:32:04+08:00",
                errorDetails: "当前渠道没有使用该模型的权限。",
            },
        };
        const items = resolveNodeMediaHistory(legacyFailedNode);
        expect(items.length).toBe(1);
        expect(items[0].createdAt).toBeUndefined();
        expect(items[0].taskId).toBeUndefined();
        expect(activeNodeHistoryIndex(legacyFailedNode, items)).toBe(-1);
    });

    test("history popover portals to document.body above Composer (zIndex 2150 < Toast 2300), clamps viewport, and ignores inside clicks", () => {
        const src = readFileSync(resolve(import.meta.dir, "./yundashi-node-history-popover.tsx"), "utf8");
        expect(src).toContain("createPortal(");
        expect(src).toContain("document.body");
        expect(src).toContain('position: "fixed"');
        expect(HISTORY_POPOVER_Z_INDEX).toBe(2150);
        expect(HISTORY_POPOVER_Z_INDEX).toBeGreaterThan(1101); // above Composer / dialog popover
        expect(HISTORY_POPOVER_Z_INDEX).toBeLessThan(2300); // below yundashi-toast

        // Flips upward when near bottom of viewport
        const flipped = computeHistoryPopoverPosition(
            { top: 680, bottom: 708, left: 900, right: 980 },
            { width: 1280, height: 760 },
            320,
        );
        expect(flipped.top).toBeLessThan(680);
        expect(flipped.left).toBeGreaterThanOrEqual(12);

        // Inside-panel / trigger clicks do not close; outside clicks close
        const triggerNode = {} as Node;
        const panelNode = {} as Node;
        const outsideNode = {} as Node;
        const triggerEl = { contains: (n: Node | null) => n === triggerNode };
        const panelEl = { contains: (n: Node | null) => n === panelNode };
        expect(shouldCloseHistoryPopoverOnPointerDown(panelNode, triggerEl, panelEl)).toBe(false);
        expect(shouldCloseHistoryPopoverOnPointerDown(triggerNode, triggerEl, panelEl)).toBe(false);
        expect(shouldCloseHistoryPopoverOnPointerDown(outsideNode, triggerEl, panelEl)).toBe(true);
    });

    test("switching back to #1 does not leak #2 timestamp/model onto #1", () => {
        const nodeAtV2: CanvasNodeData = {
            id: "img-cat-1",
            type: CanvasNodeType.Image,
            title: "红围巾橘猫",
            position: { x: 0, y: 0 },
            width: 320,
            height: 320,
            metadata: {
                nodeRole: "generator",
                resultOrigin: "generated",
                status: "success",
                content: "/api/resources/res-cat-v2/file",
                storageKey: "resource:res-cat-v2",
                taskId: "task-cat-v2",
                model: "doubao-seedream-5-0-flash",
                taskCompletedAt: "2026-12-17T14:14:00.000Z",
                imageHistory: [
                    {
                        id: "storage:resource:res-cat-v1",
                        mediaType: "image",
                        storageKey: "resource:res-cat-v1",
                        content: "/api/resources/res-cat-v1/file",
                    },
                    {
                        id: "task-cat-v2:0",
                        mediaType: "image",
                        taskId: "task-cat-v2",
                        outputIndex: 0,
                        storageKey: "resource:res-cat-v2",
                        content: "/api/resources/res-cat-v2/file",
                        model: "doubao-seedream-5-0-flash",
                        createdAt: "2026-12-17T14:14:00.000Z",
                    },
                ],
            },
        };

        const switchedToV1 = switchNodeToHistoryItem(nodeAtV2, nodeAtV2.metadata!.imageHistory![0]!);
        expect(switchedToV1.metadata?.taskCompletedAt).toBeUndefined();
        expect(switchedToV1.metadata?.taskCreatedAt).toBeUndefined();

        const resolved = resolveNodeMediaHistory(switchedToV1);
        expect(resolved.length).toBe(2);
        expect(resolved[0].storageKey).toBe("resource:res-cat-v1");
        expect(resolved[0].createdAt).toBeUndefined();
        expect(resolved[0].model).toBeUndefined();
        expect(resolved[1].storageKey).toBe("resource:res-cat-v2");
        expect(resolved[1].createdAt).toBe("2026-12-17T14:14:00.000Z");
        expect(resolved[1].model).toBe("doubao-seedream-5-0-flash");
        expect(activeNodeHistoryIndex(switchedToV1, resolved)).toBe(0);
    });

    test("adversarial multi-round Ctrl+Z / Ctrl+Y stress test with identical timestamps preserves exact history count, order, and active badge", () => {
        const SAME_TS = "2026-12-17T14:14:00.000Z";

        // Step 0: 生成 #1
        const step0: CanvasNodeData = {
            id: "img-stress-1",
            type: CanvasNodeType.Image,
            title: "压测节点",
            position: { x: 100, y: 100 },
            width: 320,
            height: 320,
            metadata: {
                nodeRole: "generator",
                resultOrigin: "generated",
                status: "success",
                content: "/api/resources/res-v1/file",
                storageKey: "resource:res-v1",
                taskId: "task-v1",
                taskOutputIndex: 0,
                model: "doubao-seedream-5-0-flash",
                taskCompletedAt: SAME_TS,
                prompt: "红围巾橘猫",
                imageHistory: [
                    {
                        id: "task-v1:0",
                        mediaType: "image",
                        taskId: "task-v1",
                        outputIndex: 0,
                        storageKey: "resource:res-v1",
                        content: "/api/resources/res-v1/file",
                        model: "doubao-seedream-5-0-flash",
                        createdAt: SAME_TS,
                    },
                ],
            },
        };

        // Step 1: 生成 #2（与 #1 完全相同时间戳）
        const step1: CanvasNodeData = {
            ...cloneCanvasNodeHistoryFields(step0),
            metadata: {
                ...cloneCanvasNodeHistoryFields(step0).metadata,
                content: "/api/resources/res-v2/file",
                storageKey: "resource:res-v2",
                taskId: "task-v2",
                taskOutputIndex: 0,
                taskCompletedAt: SAME_TS,
                imageHistory: [
                    ...cloneCanvasNodeHistoryFields(step0).metadata!.imageHistory!,
                    {
                        id: "task-v2:0",
                        mediaType: "image",
                        taskId: "task-v2",
                        outputIndex: 0,
                        storageKey: "resource:res-v2",
                        content: "/api/resources/res-v2/file",
                        model: "doubao-seedream-5-0-flash",
                        createdAt: SAME_TS,
                    },
                ],
            },
        };

        // Step 2: 切回 #1
        const step2 = switchNodeToHistoryItem(step1, step1.metadata!.imageHistory![0]!);

        // Step 3: 从素材库替换产生 #3
        const step3 = buildAssetReplacedImageNode(step2, {
            id: "asset-v3",
            title: "素材库图3",
            category: "environment",
            kindLabel: "图片",
            mediaKind: "image",
            asset: {
                id: "asset-v3",
                kind: "image",
                title: "素材库图3",
                category: "environment",
                createdAt: SAME_TS,
                updatedAt: SAME_TS,
                data: {
                    dataUrl: "/api/resources/res-v3/file",
                    storageKey: "resource:res-v3",
                    width: 1024,
                    height: 1024,
                    bytes: 12345,
                    mimeType: "image/png",
                },
            },
        });

        // Step 4: 删除 #2
        const step4 = deleteNodeHistoryItem(step3, "task-v2:0");

        const timeline = [step0, step1, step2, step3, step4];
        const snapshotSignature = (node: CanvasNodeData) => {
            const history = resolveNodeMediaHistory(node);
            const activeIdx = activeNodeHistoryIndex(node, history);
            return {
                content: node.metadata?.content,
                storageKey: node.metadata?.storageKey,
                historyPairs: history.map((item) => [item.id, item.content]),
                badge: `${activeIdx + 1}/${history.length}`,
            };
        };

        const expectedSignatures = timeline.map(snapshotSignature);
        expect(expectedSignatures[0].badge).toBe("1/1");
        expect(expectedSignatures[1].badge).toBe("2/2");
        expect(expectedSignatures[2].badge).toBe("1/2");
        expect(expectedSignatures[3].badge).toBe("3/3");
        expect(expectedSignatures[4].badge).toBe("2/2");
        expect(expectedSignatures[4].historyPairs.map((p) => p[0])).toEqual(["task-v1:0", "storage:resource:res-v3"]);

        // 模拟 useCanvasHistory 的深拷贝补丁栈 + stampCanvasNodeChanges
        const past: Array<{ before: CanvasNodeData; after: CanvasNodeData }> = [];
        const future: Array<{ before: CanvasNodeData; after: CanvasNodeData }> = [];
        let live: CanvasNodeData = cloneCanvasNodeHistoryFields(step0);
        for (let i = 1; i < timeline.length; i += 1) {
            const nextNode = cloneCanvasNodeHistoryFields(timeline[i]!);
            past.push({ before: cloneCanvasNodeHistoryFields(live), after: cloneCanvasNodeHistoryFields(nextNode) });
            live = stampCanvasNodeChanges([live], [nextNode])[0]!;
        }

        const undo = () => {
            const patch = past.pop()!;
            future.push(patch);
            live = stampCanvasNodeChanges([live], [cloneCanvasNodeHistoryFields(patch.before)])[0]!;
        };
        const redo = () => {
            const patch = future.pop()!;
            past.push(patch);
            live = stampCanvasNodeChanges([live], [cloneCanvasNodeHistoryFields(patch.after)])[0]!;
        };

        // 连续 3 轮完整 Undo 到底 ↔ Redo 到顶，逐帧校验 0 丢图、0 重复、0 乱序
        for (let round = 0; round < 3; round += 1) {
            for (let idx = timeline.length - 2; idx >= 0; idx -= 1) {
                undo();
                expect(snapshotSignature(live)).toEqual(expectedSignatures[idx]);
            }
            expect(past.length).toBe(0);
            expect(future.length).toBe(timeline.length - 1);

            for (let idx = 1; idx < timeline.length; idx += 1) {
                redo();
                expect(snapshotSignature(live)).toEqual(expectedSignatures[idx]);
            }
            expect(future.length).toBe(0);
            expect(past.length).toBe(timeline.length - 1);
        }

        // 中途停在 Step 2（1/2）并与同时间戳任务回填叠加，验证不会把 #2 倒置到 #1 前面
        undo(); // -> step3
        undo(); // -> step2
        expect(snapshotSignature(live)).toEqual(expectedSignatures[2]);
        const discoveredWithSameTs = [
            {
                id: "task-v2:0",
                mediaType: "image" as const,
                taskId: "task-v2",
                outputIndex: 0,
                storageKey: "resource:res-v2",
                content: "/api/resources/res-v2/file",
                createdAt: SAME_TS,
            },
            {
                id: "task-v3-extra:0",
                mediaType: "image" as const,
                taskId: "task-v3-extra",
                outputIndex: 0,
                storageKey: "resource:res-v3-extra",
                content: "/api/resources/res-v3-extra/file",
                createdAt: SAME_TS,
            },
        ];
        const merged = resolveCanvasNodeImageHistory(live, discoveredWithSameTs);
        expect(merged.map((item) => item.id)).toEqual(["task-v1:0", "task-v2:0", "task-v3-extra:0"]);

        // 中途从 Step 2 做一次切换再撤销，精确回到 Step 2
        const switchedMid = switchNodeToHistoryItem(live, live.metadata!.imageHistory![1]!);
        past.push({ before: cloneCanvasNodeHistoryFields(live), after: cloneCanvasNodeHistoryFields(switchedMid) });
        future.length = 0;
        live = stampCanvasNodeChanges([live], [switchedMid])[0]!;
        expect(snapshotSignature(live).badge).toBe("2/2");
        undo();
        expect(snapshotSignature(live)).toEqual(expectedSignatures[2]);

        // 验证 use-canvas-history.ts 包含防抖落盘、applyingHistoryRef 基线对齐与深拷贝保护
        const historyHookSrc = readFileSync(resolve(import.meta.dir, "../../pages/canvas/use-canvas-history.ts"), "utf8");
        expect(historyHookSrc).toContain("cloneCanvasNodeHistoryFields");
        expect(historyHookSrc).toContain("lastHistoryRef.current = next;");
    });
});
