// @ts-nocheck
import { describe, expect, test } from "bun:test";

import { buildSettledUploadNodeMetadata } from "@/lib/canvas/canvas-file-upload";
import { canGenerateImageInPlace, canGenerateMediaInPlace } from "@/lib/canvas/canvas-generation-layout";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import {
    activeNodeHistoryIndex,
    archiveMediaOnUploadReplace,
    branchNodeFromHistoryItem,
    deleteNodeHistoryItem,
    resolveNodeMediaHistory,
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
});
