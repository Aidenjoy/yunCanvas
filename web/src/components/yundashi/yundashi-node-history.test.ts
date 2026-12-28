// @ts-nocheck
import { describe, expect, test } from "bun:test";

import { buildSettledUploadNodeMetadata } from "@/lib/canvas/canvas-file-upload";
import { buildGenerationTaskNodeResult } from "@/lib/canvas/canvas-generation-task-sync";
import { discoverNodeImageHistoryFromTasks } from "@/lib/canvas/canvas-image-history-tasks";
import { canGenerateImageInPlace, canGenerateMediaInPlace } from "@/lib/canvas/canvas-generation-layout";
import { canvasThemes } from "@/lib/canvas-theme";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import {
    activeNodeHistoryIndex,
    archiveMediaOnUploadReplace,
    branchNodeFromHistoryItem,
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
});
