import { nanoid } from "nanoid";

import {
    buildImageHistoryItemId,
    MAX_CANVAS_IMAGE_HISTORY,
    sameHistoryIdentity,
    trimCanvasImageHistory,
} from "@/lib/canvas/canvas-image-history";
import { extractOwnedResourceId } from "@/lib/canvas/canvas-resource-id";
import { ownedResourceIdFromMediaRef, resourceFileUrl, resourceStorageKey } from "@/services/api/resources";
import { CanvasNodeType, type CanvasImageHistoryItem, type CanvasNodeData, type CanvasNodeMetadata } from "@/types/canvas";

const MAX_TOMBSTONES = 200;

function nonDataUrl(value?: string): string | undefined {
    const trimmed = value?.trim() || "";
    if (!trimmed || trimmed.toLowerCase().startsWith("data:")) return undefined;
    return trimmed;
}

function normalizedKey(storageKey?: string, content?: string): string | undefined {
    const explicit = storageKey?.trim();
    if (explicit) return explicit;
    const owned = ownedResourceIdFromMediaRef(undefined, content);
    return owned ? resourceStorageKey(owned) : undefined;
}

export function buildNodeHistoryItemFromMetadata(
    metadata: CanvasNodeMetadata | undefined,
    mediaType: "image" | "video",
): CanvasImageHistoryItem | null {
    if (!metadata || metadata.isBatchRoot || metadata.fileUpload) return null;
    const storageKey = normalizedKey(metadata.storageKey, metadata.content);
    const ownedId = extractOwnedResourceId(storageKey, metadata.content);
    const content = nonDataUrl(metadata.content) || (ownedId ? resourceFileUrl(ownedId) : undefined);
    if (!storageKey && !content) return null;
    const id = buildImageHistoryItemId({
        taskId: metadata.taskId,
        outputIndex: metadata.taskOutputIndex,
        storageKey,
        content,
    });
    if (!id) return null;
    const poster = nonDataUrl(metadata.previewContent);
    const durationSec =
        typeof metadata.durationMs === "number" && metadata.durationMs > 0
            ? Math.round(metadata.durationMs / 1000)
            : undefined;

    return {
        id,
        mediaType,
        ...(metadata.taskId?.trim() ? { taskId: metadata.taskId.trim() } : {}),
        ...(typeof metadata.taskOutputIndex === "number" ? { outputIndex: metadata.taskOutputIndex } : {}),
        ...(storageKey ? { storageKey } : {}),
        ...(content ? { content } : {}),
        ...(poster ? { poster } : {}),
        ...(durationSec ? { duration: durationSec } : {}),
        ...(metadata.assetId?.trim() ? { assetId: metadata.assetId.trim() } : {}),
        ...(metadata.naturalWidth && metadata.naturalWidth > 0 ? { naturalWidth: metadata.naturalWidth } : {}),
        ...(metadata.naturalHeight && metadata.naturalHeight > 0 ? { naturalHeight: metadata.naturalHeight } : {}),
        ...(metadata.bytes && metadata.bytes > 0 ? { bytes: metadata.bytes } : {}),
        ...(metadata.mimeType?.trim() ? { mimeType: metadata.mimeType.trim() } : {}),
        ...(metadata.model?.trim() ? { model: metadata.model.trim() } : {}),
        ...(metadata.size?.trim() ? { size: metadata.size.trim() } : {}),
        ...(metadata.quality?.trim() ? { quality: metadata.quality.trim() } : {}),
        ...(metadata.prompt?.trim() ? { prompt: metadata.prompt.trim() } : {}),
        ...((metadata.taskCompletedAt || metadata.taskCreatedAt)?.trim()
            ? { createdAt: (metadata.taskCompletedAt || metadata.taskCreatedAt)!.trim() }
            : {}),
    };
}

export function upsertNodeHistoryList(
    existing: CanvasImageHistoryItem[] | undefined,
    incoming: CanvasImageHistoryItem | null,
    removedIds?: string[],
): CanvasImageHistoryItem[] {
    const base = Array.isArray(existing) ? [...existing] : [];
    if (!incoming) return trimCanvasImageHistory(base);
    const removed = new Set(removedIds || []);
    if (removed.has(incoming.id)) {
        return trimCanvasImageHistory(base);
    }
    const idx = base.findIndex((item) => sameHistoryIdentity(item, incoming));
    if (idx >= 0) {
        base[idx] = { ...base[idx], ...incoming, id: base[idx].taskId ? base[idx].id : incoming.id || base[idx].id };
    } else {
        base.push(incoming);
    }
    return trimCanvasImageHistory(base, incoming).slice(-MAX_CANVAS_IMAGE_HISTORY);
}

export function resolveNodeMediaHistory(node: CanvasNodeData): CanvasImageHistoryItem[] {
    if (node.type !== CanvasNodeType.Image && node.type !== CanvasNodeType.Video) return [];
    if (node.metadata?.isBatchRoot) return [];
    const mediaType: "image" | "video" = node.type === CanvasNodeType.Video ? "video" : "image";
    const removed = new Set(node.metadata?.imageHistoryRemovedIds || []);
    const stored = (node.metadata?.imageHistory || []).filter((item) => !removed.has(item.id));
    const current = buildNodeHistoryItemFromMetadata(node.metadata, mediaType);
    if (!current) return stored;
    return upsertNodeHistoryList(stored, current, node.metadata?.imageHistoryRemovedIds);
}

export function activeNodeHistoryIndex(node: CanvasNodeData, items: CanvasImageHistoryItem[]): number {
    if (!items.length) return -1;
    const mediaType: "image" | "video" = node.type === CanvasNodeType.Video ? "video" : "image";
    const current = buildNodeHistoryItemFromMetadata(node.metadata, mediaType);
    if (!current) return -1;
    return items.findIndex((item) => sameHistoryIdentity(item, current));
}

export function archiveMediaOnUploadReplace(
    currentMetadata: CanvasNodeMetadata | undefined,
    incomingMetadata: CanvasNodeMetadata,
    mediaType: "image" | "video",
): CanvasImageHistoryItem[] | undefined {
    const outgoing = buildNodeHistoryItemFromMetadata(currentMetadata, mediaType);
    const incoming = buildNodeHistoryItemFromMetadata(
        {
            ...incomingMetadata,
            taskCompletedAt: incomingMetadata.taskCompletedAt || new Date().toISOString(),
        },
        mediaType,
    );
    let list = Array.isArray(currentMetadata?.imageHistory) ? [...currentMetadata.imageHistory] : [];
    list = upsertNodeHistoryList(list, outgoing, currentMetadata?.imageHistoryRemovedIds);
    list = upsertNodeHistoryList(list, incoming, currentMetadata?.imageHistoryRemovedIds);
    return list.length > 0 ? list : undefined;
}

export function switchNodeToHistoryItem(
    node: CanvasNodeData,
    item: CanvasImageHistoryItem,
    options?: { restorePrompt?: boolean },
): CanvasNodeData {
    const mediaType: "image" | "video" = node.type === CanvasNodeType.Video ? "video" : "image";
    const history = resolveNodeMediaHistory(node);
    const nextMeta: CanvasNodeMetadata = {
        ...node.metadata,
        content: item.content || (item.storageKey ? resourceFileUrl(extractOwnedResourceId(item.storageKey) || "") : node.metadata?.content),
        storageKey: item.storageKey,
        assetId: item.assetId,
        naturalWidth: item.naturalWidth ?? node.metadata?.naturalWidth,
        naturalHeight: item.naturalHeight ?? node.metadata?.naturalHeight,
        bytes: item.bytes ?? node.metadata?.bytes,
        mimeType: item.mimeType ?? node.metadata?.mimeType,
        taskId: item.taskId,
        taskOutputIndex: item.outputIndex,
        status: "success",
        imageHistory: history,
    };
    if (mediaType === "video") {
        nextMeta.previewContent = item.poster;
        if (typeof item.duration === "number" && item.duration > 0) {
            nextMeta.durationMs = item.duration * 1000;
        }
    }
    if (options?.restorePrompt && item.prompt) {
        nextMeta.prompt = item.prompt;
    }
    return {
        ...node,
        metadata: nextMeta,
    };
}

export function branchNodeFromHistoryItem(sourceNode: CanvasNodeData, item: CanvasImageHistoryItem): CanvasNodeData {
    const isVideo = sourceNode.type === CanvasNodeType.Video || item.mediaType === "video";
    const nodeType = isVideo ? CanvasNodeType.Video : CanvasNodeType.Image;
    const baseTitle = (sourceNode.title || (isVideo ? "视频" : "图片")).trim();
    const nextMeta: CanvasNodeMetadata = {
        content: item.content,
        storageKey: item.storageKey,
        assetId: item.assetId,
        naturalWidth: item.naturalWidth ?? sourceNode.metadata?.naturalWidth,
        naturalHeight: item.naturalHeight ?? sourceNode.metadata?.naturalHeight,
        bytes: item.bytes,
        mimeType: item.mimeType,
        model: item.model ?? sourceNode.metadata?.model,
        size: item.size ?? sourceNode.metadata?.size,
        quality: item.quality ?? sourceNode.metadata?.quality,
        prompt: item.prompt ?? sourceNode.metadata?.prompt,
        status: "success",
        nodeRole: "result",
        resultOrigin: "derived",
        generatedFromNodeId: sourceNode.id,
        ...(isVideo && item.poster ? { previewContent: item.poster } : {}),
        ...(isVideo && typeof item.duration === "number" && item.duration > 0 ? { durationMs: item.duration * 1000 } : {}),
    };

    return {
        id: nanoid(),
        type: nodeType,
        title: `${baseTitle} · 历史分支`,
        position: {
            x: sourceNode.position.x + sourceNode.width + 88,
            y: sourceNode.position.y + 24,
        },
        width: sourceNode.width,
        height: sourceNode.height,
        metadata: nextMeta,
    };
}

export function deleteNodeHistoryItem(node: CanvasNodeData, itemId: string): CanvasNodeData {
    const items = resolveNodeMediaHistory(node);
    const targetIdx = items.findIndex((item) => item.id === itemId);
    if (targetIdx < 0) return node;

    const currentIdx = activeNodeHistoryIndex(node, items);
    const remaining = items.filter((item) => item.id !== itemId);
    const tombstones = Array.from(new Set([...(node.metadata?.imageHistoryRemovedIds || []), itemId])).slice(-MAX_TOMBSTONES);

    if (currentIdx === targetIdx && remaining.length > 0) {
        // 平滑切换到相邻最新有效版本
        const fallback = remaining[Math.min(targetIdx, remaining.length - 1)];
        const switched = switchNodeToHistoryItem(node, fallback);
        return {
            ...switched,
            metadata: {
                ...switched.metadata,
                imageHistory: remaining,
                imageHistoryRemovedIds: tombstones,
            },
        };
    }

    return {
        ...node,
        metadata: {
            ...node.metadata,
            imageHistory: remaining,
            imageHistoryRemovedIds: tombstones,
        },
    };
}

export function formatHistoryDuration(seconds?: number): string {
    if (!seconds || !Number.isFinite(seconds) || seconds <= 0) return "";
    const mins = Math.floor(seconds / 60);
    const secs = Math.round(seconds % 60);
    return mins > 0 ? `${mins}:${String(secs).padStart(2, "0")}` : `${secs}s`;
}
