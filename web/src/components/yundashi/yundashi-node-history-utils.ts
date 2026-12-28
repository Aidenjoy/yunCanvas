import { nanoid } from "nanoid";

import {
    buildImageHistoryItemId,
    MAX_CANVAS_IMAGE_HISTORY,
    sameHistoryIdentity,
    trimCanvasImageHistory,
} from "@/lib/canvas/canvas-image-history";
import { canOpenCanvasNodePromptPanel, mediaResultMetadata } from "@/lib/canvas/canvas-node-semantics";
import { extractOwnedResourceId } from "@/lib/canvas/canvas-resource-id";
import { ownedResourceIdFromMediaRef, resourceFileUrl, resourceStorageKey } from "@/services/api/resources";
import type { CanvasTheme } from "@/lib/canvas-theme";
import { CanvasNodeType, type CanvasImageHistoryItem, type CanvasNodeData, type CanvasNodeMetadata } from "@/types/canvas";

const INTERNAL_MODEL_PREFIX_RE = /^[^:\s]+::/;

export function formatHistoryModelName(model?: string, isVideo = false): string {
    const cleaned = (model ?? "").trim().replace(INTERNAL_MODEL_PREFIX_RE, "").trim();
    if (cleaned) return cleaned;
    return isVideo ? "视频版本" : "图片版本";
}

export function isDarkCanvasTheme(theme: CanvasTheme): boolean {
    const primary = theme.accent?.primary?.trim().toLowerCase() ?? "";
    const text = theme.node?.text?.trim().toLowerCase() ?? "";
    return primary === "#f5f5f5" || text.startsWith("#f") || text.startsWith("#e");
}

export function getHistoryActiveBadgeStyle(theme: CanvasTheme): {
    background: string;
    color: string;
    borderColor: string;
} {
    if (isDarkCanvasTheme(theme)) {
        return {
            background: "rgba(56, 189, 248, 0.18)",
            color: "#7dd3fc",
            borderColor: "rgba(56, 189, 248, 0.38)",
        };
    }
    return {
        background: "rgba(14, 165, 233, 0.14)",
        color: "#0369a1",
        borderColor: "rgba(14, 165, 233, 0.32)",
    };
}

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
    const isFailedOrLoading = node.metadata?.status === "error" || node.metadata?.status === "loading";
    if (isFailedOrLoading) {
        // 节点处于失败或生成中状态时，绝不用失败态的 taskId / model / taskCompletedAt 覆盖已有历史；
        // 若老版本升级遗留节点尚无 imageHistory 但仍保留着旧有效媒体，则剥离失败任务元数据后作为可恢复兜底项返回。
        if (stored.length > 0) return stored;
        const fallback = buildNodeHistoryItemFromMetadata(
            node.metadata
                ? {
                      ...node.metadata,
                      taskId: undefined,
                      taskOutputIndex: undefined,
                      taskCompletedAt: undefined,
                      taskCreatedAt: undefined,
                  }
                : undefined,
            mediaType,
        );
        return fallback ? upsertNodeHistoryList(stored, fallback, node.metadata?.imageHistoryRemovedIds) : stored;
    }
    const current = buildNodeHistoryItemFromMetadata(node.metadata, mediaType);
    if (!current) return stored;
    return upsertNodeHistoryList(stored, current, node.metadata?.imageHistoryRemovedIds);
}

export function activeNodeHistoryIndex(node: CanvasNodeData, items: CanvasImageHistoryItem[]): number {
    if (!items.length) return -1;
    // 失败态或生成中不锁定任何历史项为「当前」，确保用户可直接点「切回」恢复任意历史成功版本。
    if (node.metadata?.status === "error" || node.metadata?.status === "loading") return -1;
    const mediaType: "image" | "video" = node.type === CanvasNodeType.Video ? "video" : "image";
    const current = buildNodeHistoryItemFromMetadata(node.metadata, mediaType);
    if (!current) return -1;
    return items.findIndex((item) => sameHistoryIdentity(item, current));
}

export function archiveVideoOnGenerationSuccess(
    currentMetadata: CanvasNodeMetadata | undefined,
    settledMetadata: CanvasNodeMetadata,
): CanvasImageHistoryItem[] | undefined {
    const incoming = buildNodeHistoryItemFromMetadata(
        {
            ...settledMetadata,
            fileUpload: undefined,
            taskCompletedAt: settledMetadata.taskCompletedAt || new Date().toISOString(),
        },
        "video",
    );
    let list = Array.isArray(currentMetadata?.imageHistory) ? [...currentMetadata.imageHistory] : [];
    // 若重生成前节点已有旧有效视频且尚未入库，先归档旧片再归档新片。
    if (currentMetadata && currentMetadata.status !== "error") {
        const outgoing = buildNodeHistoryItemFromMetadata(
            { ...currentMetadata, fileUpload: undefined },
            "video",
        );
        list = upsertNodeHistoryList(list, outgoing, currentMetadata.imageHistoryRemovedIds);
    }
    list = upsertNodeHistoryList(list, incoming, currentMetadata?.imageHistoryRemovedIds);
    return list.length > 0 ? list : undefined;
}

export function archiveMediaOnUploadReplace(
    currentMetadata: CanvasNodeMetadata | undefined,
    incomingMetadata: CanvasNodeMetadata,
    mediaType: "image" | "video",
): CanvasImageHistoryItem[] | undefined {
    const outgoing = buildNodeHistoryItemFromMetadata(
        currentMetadata ? { ...currentMetadata, fileUpload: undefined } : undefined,
        mediaType,
    );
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
        ...(item.model ? { model: item.model } : {}),
        ...(item.createdAt ? { taskCompletedAt: item.createdAt } : {}),
        status: "success",
        errorDetails: undefined,
        generationErrorCode: undefined,
        generationErrorSummary: undefined,
        generationProviderCode: undefined,
        generationPreflightError: undefined,
        taskFailureDiagnostics: undefined,
        taskErrorCode: undefined,
        taskStatus: undefined,
        taskStage: undefined,
        taskOutcome: undefined,
        failedPromptFingerprint: undefined,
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

export function restorePreviousMediaHistoryNode(node: CanvasNodeData): CanvasNodeData | null {
    const items = resolveNodeMediaHistory(node);
    const latest = items[items.length - 1];
    if (!latest) return null;
    return switchNodeToHistoryItem(node, latest);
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

/**
 * 替换已有媒体节点（图片/视频/音频）时，若原节点具备提示词/生成能力
 * （`canOpenCanvasNodePromptPanel`、`nodeRole === "generator"`、`resultOrigin === "generated"`
 * 或已携带 `references` / `composerContent`），保留 `nodeRole: "generator"`，
 * 避免 `resultOrigin: "upload" | "imported"` 导致 `canOpenCanvasNodePromptPanel` /
 * `showInputConnection` / `generationMode` 变为 false 而隐藏提示词栏、参考图与输入连线；
 * 同时保留 `resultOrigin: "upload" | "imported"` 以继续阻止已取消的旧生成任务覆盖新上传内容。
 */
export function resolveReplacedMediaMetadata(
    previousNode: Pick<CanvasNodeData, "type" | "metadata"> | undefined,
    origin: "upload" | "imported",
    nextMetadata: CanvasNodeMetadata,
): CanvasNodeMetadata {
    const base = mediaResultMetadata(origin, nextMetadata);
    if (!previousNode) return base;
    const prevMeta = previousNode.metadata;
    const keepGeneratorRole =
        canOpenCanvasNodePromptPanel(previousNode as CanvasNodeData)
        || prevMeta?.nodeRole === "generator"
        || prevMeta?.resultOrigin === "generated"
        || Boolean(prevMeta?.references?.length || prevMeta?.composerContent?.trim());
    return keepGeneratorRole ? { ...base, nodeRole: "generator" } : base;
}
