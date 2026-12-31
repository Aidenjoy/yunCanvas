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

export function cloneHistoryItem(item: CanvasImageHistoryItem): CanvasImageHistoryItem {
    return { ...item };
}

export function cloneHistoryList(items: readonly CanvasImageHistoryItem[] | undefined): CanvasImageHistoryItem[] {
    return Array.isArray(items) ? items.map(cloneHistoryItem) : [];
}

/**
 * 深拷贝单个画布节点的 `metadata.imageHistory` 与 `metadata.imageHistoryRemovedIds`，
 * 确保 Undo/Redo 快照进出栈时历史数组与条目对象完全隔离、不被跨快照原地污染。
 */
export function cloneCanvasNodeHistoryFields<T extends { metadata?: CanvasNodeMetadata }>(node: T): T {
    const meta = node?.metadata;
    if (!meta || (!Array.isArray(meta.imageHistory) && !Array.isArray(meta.imageHistoryRemovedIds))) {
        return node;
    }
    return {
        ...node,
        metadata: {
            ...meta,
            ...(Array.isArray(meta.imageHistory) ? { imageHistory: cloneHistoryList(meta.imageHistory) } : {}),
            ...(Array.isArray(meta.imageHistoryRemovedIds) ? { imageHistoryRemovedIds: [...meta.imageHistoryRemovedIds] } : {}),
        },
    };
}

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
    options?: { overwriteGeneration?: boolean },
): CanvasImageHistoryItem[] {
    const base = cloneHistoryList(existing);
    if (!incoming) return cloneHistoryList(trimCanvasImageHistory(base));
    const removed = new Set(removedIds || []);
    if (removed.has(incoming.id)) {
        return cloneHistoryList(trimCanvasImageHistory(base));
    }
    const overwriteGeneration = Boolean(options?.overwriteGeneration);
    const idx = base.findIndex((item) => sameHistoryIdentity(item, incoming));
    if (idx >= 0) {
        const prev = base[idx]!;
        const pickGen = <T extends string | undefined>(oldVal: T, newVal: T): T =>
            (overwriteGeneration ? newVal || oldVal : oldVal || newVal) as T;
        // 严禁在读取/切回旧版本时用当前节点 metadata 顶层的残留时间戳或模型覆盖已归档历史项，
        // 且保持原数组位置不变（绝不重排已有历史顺序）。
        base[idx] = {
            ...prev,
            ...(incoming.storageKey ? { storageKey: incoming.storageKey } : {}),
            ...(incoming.content ? { content: incoming.content } : {}),
            ...(incoming.poster ? { poster: incoming.poster } : {}),
            ...(typeof incoming.duration === "number" && incoming.duration > 0 ? { duration: incoming.duration } : {}),
            ...(incoming.assetId ? { assetId: incoming.assetId } : {}),
            ...(incoming.naturalWidth ? { naturalWidth: incoming.naturalWidth } : {}),
            ...(incoming.naturalHeight ? { naturalHeight: incoming.naturalHeight } : {}),
            ...(incoming.bytes ? { bytes: incoming.bytes } : {}),
            ...(incoming.mimeType ? { mimeType: incoming.mimeType } : {}),
            id: prev.taskId ? prev.id : incoming.id || prev.id,
            taskId: prev.taskId || incoming.taskId,
            outputIndex: prev.outputIndex ?? incoming.outputIndex,
            model: pickGen(prev.model, incoming.model),
            size: pickGen(prev.size, incoming.size),
            quality: pickGen(prev.quality, incoming.quality),
            prompt: pickGen(prev.prompt, incoming.prompt),
            createdAt: pickGen(prev.createdAt, incoming.createdAt),
        };
    } else {
        base.push(cloneHistoryItem(incoming));
    }
    return cloneHistoryList(trimCanvasImageHistory(base, incoming).slice(-MAX_CANVAS_IMAGE_HISTORY));
}

export function resolveNodeMediaHistory(node: CanvasNodeData): CanvasImageHistoryItem[] {
    if (node.type !== CanvasNodeType.Image && node.type !== CanvasNodeType.Video) return [];
    if (node.metadata?.isBatchRoot) return [];
    const mediaType: "image" | "video" = node.type === CanvasNodeType.Video ? "video" : "image";
    const removed = new Set(node.metadata?.imageHistoryRemovedIds || []);
    const stored = cloneHistoryList(node.metadata?.imageHistory).filter((item) => !removed.has(item.id));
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
    // 若当前生效媒体已在 imageHistory 中，直接保持已归档条目的原始元数据与顺序，
    // 绝不用节点顶层 Composer 的残留 model / prompt / taskCompletedAt 反写污染已归档项。
    if (stored.some((item) => sameHistoryIdentity(item, current))) {
        return stored;
    }
    return upsertNodeHistoryList(stored, current, node.metadata?.imageHistoryRemovedIds, { overwriteGeneration: false });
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
    const incomingCompletedAt =
        incomingMetadata.taskCompletedAt && incomingMetadata.taskCompletedAt !== currentMetadata?.taskCompletedAt
            ? incomingMetadata.taskCompletedAt
            : new Date().toISOString();
    const incomingAssetId =
        incomingMetadata.assetId && incomingMetadata.assetId !== currentMetadata?.assetId
            ? incomingMetadata.assetId
            : undefined;
    const incoming = buildNodeHistoryItemFromMetadata(
        {
            ...incomingMetadata,
            // 上传/素材库替换产生的新图不属于旧生成任务，必须剥离旧 taskId / taskOutputIndex / 旧 assetId / 旧 previewContent，
            // 防止新图归档项与旧生成版本撞 id 或继承旧图元数据导致串图。
            taskId: undefined,
            taskOutputIndex: undefined,
            taskCreatedAt: undefined,
            taskCompletedAt: incomingCompletedAt,
            assetId: incomingAssetId,
            ...(mediaType === "image" ? { previewContent: undefined } : {}),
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
    // 先锁定完整历史并深拷贝，切回仅更新当前展示媒体，绝不重排或丢失任何历史项
    const history = cloneHistoryList(resolveNodeMediaHistory(node));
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
        // 精确同步目标版本的时间戳并清理旧版本残留的 taskCreatedAt，防止切回旧图时把新图时间戳泄漏给旧图
        taskCompletedAt: item.createdAt,
        taskCreatedAt: undefined,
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
        ...(Array.isArray(node.metadata?.imageHistoryRemovedIds)
            ? { imageHistoryRemovedIds: [...node.metadata.imageHistoryRemovedIds] }
            : {}),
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
    const remaining = cloneHistoryList(items.filter((item) => item.id !== itemId));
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
    origin: "upload" | "imported" | "library",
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
