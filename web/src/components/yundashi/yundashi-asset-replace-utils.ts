import { create } from "zustand";

import type { AssetLibraryPickerItem } from "@/components/assets/asset-library-picker-modal";
import { buildSettledUploadNodeMetadata } from "@/lib/canvas/canvas-file-upload";
import { fitNodeSize } from "@/lib/canvas/canvas-node-size";
import { ownedResourceIdFromMediaRef, resourceFileUrl, resourceStorageKey } from "@/services/api/resources";
import type { ImageAsset } from "@/stores/use-asset-store";
import { CanvasNodeType, type CanvasNodeData, type CanvasNodeMetadata } from "@/types/canvas";
import { resolveReplacedMediaMetadata } from "./yundashi-node-history-utils";

type YundashiAssetReplaceStoreState = {
    targetNodeId: string | null;
    open: (node: CanvasNodeData) => void;
    close: () => void;
};

export const useYundashiAssetReplaceStore = create<YundashiAssetReplaceStoreState>((set) => ({
    targetNodeId: null,
    open: (node) => {
        if (node.type !== CanvasNodeType.Image) return;
        set({ targetNodeId: node.id });
    },
    close: () => set({ targetNodeId: null }),
}));

export function openYundashiAssetReplacePicker(node: CanvasNodeData | null | undefined) {
    if (!node || node.type !== CanvasNodeType.Image) return;
    useYundashiAssetReplaceStore.getState().open(node);
}

type AssetImagePayload = {
    content: string;
    storageKey?: string;
    assetId?: string;
    naturalWidth?: number;
    naturalHeight?: number;
    bytes?: number;
    mimeType?: string;
};

export function resolveImagePayloadFromPickerItem(selectedItem: AssetLibraryPickerItem): AssetImagePayload {
    const asset = selectedItem.asset;
    if (asset && asset.kind !== "image") {
        throw new Error("只能选择图片素材进行替换");
    }
    const imageData = (asset as ImageAsset | undefined)?.data as {
        url?: string;
        dataUrl?: string;
        storageKey?: string;
        width?: number;
        height?: number;
        bytes?: number;
        mimeType?: string;
    } | undefined;

    const rawStorageKey = imageData?.storageKey?.trim() || selectedItem.imageStorageKey?.trim() || undefined;
    const rawUrl = imageData?.url?.trim() || imageData?.dataUrl?.trim() || selectedItem.imageUrl?.trim() || "";
    const ownedId = ownedResourceIdFromMediaRef(rawStorageKey, rawUrl);
    const storageKey = rawStorageKey || (ownedId ? resourceStorageKey(ownedId) : undefined);
    const content = rawUrl || (ownedId ? resourceFileUrl(ownedId) : "");

    if (!storageKey && !content) {
        throw new Error("所选素材缺少可用图片地址");
    }

    const naturalWidth = imageData?.width && imageData.width > 0 ? imageData.width : undefined;
    const naturalHeight = imageData?.height && imageData.height > 0 ? imageData.height : undefined;

    return {
        content,
        ...(storageKey ? { storageKey } : {}),
        ...(asset?.id ? { assetId: asset.id } : {}),
        ...(naturalWidth ? { naturalWidth } : {}),
        ...(naturalHeight ? { naturalHeight } : {}),
        ...(imageData?.bytes && imageData.bytes > 0 ? { bytes: imageData.bytes } : {}),
        ...(imageData?.mimeType?.trim() ? { mimeType: imageData.mimeType.trim() } : {}),
    };
}

/**
 * 纯函数：将素材库选中图片原地替换到目标图片节点（零重复上传）。
 *
 * 严格遵循：
 * - 走 `buildSettledUploadNodeMetadata(..., { replace: true })`（内部调用 `archiveMediaOnUploadReplace`）
 *   将旧图与新素材图均归档进 `metadata.imageHistory` 且绝不写 `imageHistoryResetAt`；
 * - 走 `resolveReplacedMediaMetadata(currentNode, "library", ...)`，完整保留原生成节点的
 *   `nodeRole: "generator"`、`prompt`、`composerContent`、`references`、模型/尺寸/画质参数；
 * - 未手动锁定尺寸时按新图比例更新宽高并保持节点中心位置稳定。
 */
export function buildAssetReplacedImageNode(
    currentNode: CanvasNodeData,
    selectedItem: AssetLibraryPickerItem,
): CanvasNodeData {
    if (currentNode.type !== CanvasNodeType.Image) {
        throw new Error("仅支持替换图片节点");
    }
    const payload = resolveImagePayloadFromPickerItem(selectedItem);
    const replacedAt = new Date().toISOString();
    const incomingMeta: CanvasNodeMetadata = {
        content: payload.content,
        storageKey: payload.storageKey,
        assetId: payload.assetId,
        previewContent: undefined,
        taskId: undefined,
        taskOutputIndex: undefined,
        taskCreatedAt: undefined,
        taskCompletedAt: replacedAt,
        naturalWidth: payload.naturalWidth,
        naturalHeight: payload.naturalHeight,
        bytes: payload.bytes,
        mimeType: payload.mimeType,
        status: "success",
    };

    const settledMeta = buildSettledUploadNodeMetadata(currentNode.metadata, incomingMeta, {
        replace: true,
        preserveFreeResize: Boolean(currentNode.metadata?.freeResize),
    });
    if (payload.assetId) {
        settledMeta.assetId = payload.assetId;
    }
    settledMeta.taskCompletedAt = replacedAt;
    settledMeta.taskCreatedAt = undefined;
    settledMeta.previewContent = undefined;

    const finalMetadata = resolveReplacedMediaMetadata(currentNode, "library", settledMeta);
    const keepManualResize = Boolean(currentNode.metadata?.manualSize || currentNode.metadata?.freeResize);
    const nextSize = !keepManualResize && payload.naturalWidth && payload.naturalHeight
        ? fitNodeSize(payload.naturalWidth, payload.naturalHeight)
        : null;

    return {
        ...currentNode,
        ...(nextSize
            ? {
                width: nextSize.width,
                height: nextSize.height,
                position: {
                    x: Math.round(currentNode.position.x + (currentNode.width - nextSize.width) / 2),
                    y: Math.round(currentNode.position.y + (currentNode.height - nextSize.height) / 2),
                },
            }
            : {}),
        metadata: finalMetadata,
    };
}
