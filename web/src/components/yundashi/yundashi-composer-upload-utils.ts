import { nanoid } from "nanoid";

import { imageMetadata } from "@/lib/canvas/canvas-generation-task-sync";
import { fitNodeSize } from "@/lib/canvas/canvas-node-size";
import { mediaResultMetadata } from "@/lib/canvas/canvas-node-semantics";
import { resourceFileUrl, ownedResourceIdFromMediaRef } from "@/services/api/resources";
import { uploadImage, type UploadedImage } from "@/services/image-storage";
import type { Asset } from "@/stores/use-asset-store";
import { CanvasNodeType, type CanvasConnection, type CanvasNodeData, type Position } from "@/types/canvas";

const REFERENCE_LEFT_GAP_X = 96;
const REFERENCE_VERTICAL_GAP_Y = 48;

export type ReferenceQuotaResult =
    | { ok: true }
    | { ok: false; remaining: number; message: string };

export function checkReferenceImageQuota(
    currentImageRefCount: number,
    incomingCount: number,
    maxImages: number | undefined,
): ReferenceQuotaResult {
    if (typeof maxImages !== "number" || !Number.isFinite(maxImages) || maxImages <= 0) {
        return { ok: true };
    }
    const remaining = Math.max(0, maxImages - currentImageRefCount);
    if (incomingCount <= remaining) {
        return { ok: true };
    }
    if (remaining === 0) {
        return {
            ok: false,
            remaining: 0,
            message: `当前模型最多支持 ${maxImages} 张参考图，已达上限`,
        };
    }
    return {
        ok: false,
        remaining,
        message: `当前模型最多支持 ${maxImages} 张参考图，当前已有 ${currentImageRefCount} 张，最多还可添加 ${remaining} 张`,
    };
}

export function computeLeftReferencePositions(
    targetNode: CanvasNodeData,
    existingNodes: readonly CanvasNodeData[],
    existingConnections: readonly CanvasConnection[],
    incomingSizes: ReadonlyArray<{ width: number; height: number }>,
): Position[] {
    if (!incomingSizes.length) return [];

    const incomingSourceIds = new Set(
        existingConnections
            .filter((conn) => conn.toNodeId === targetNode.id)
            .map((conn) => conn.fromNodeId),
    );
    const existingLeftRefs = existingNodes.filter(
        (n) => incomingSourceIds.has(n.id) && n.position.x < targetNode.position.x,
    );

    let cursorY = existingLeftRefs.length > 0
        ? Math.max(...existingLeftRefs.map((n) => n.position.y + n.height)) + REFERENCE_VERTICAL_GAP_Y
        : targetNode.position.y;

    return incomingSizes.map((size) => {
        const pos: Position = {
            x: Math.round(targetNode.position.x - size.width - REFERENCE_LEFT_GAP_X),
            y: Math.round(cursorY),
        };
        cursorY += size.height + REFERENCE_VERTICAL_GAP_Y;
        return pos;
    });
}

export function buildUploadedImageReferenceNode(
    fileName: string,
    uploaded: UploadedImage,
    position: Position,
): CanvasNodeData {
    const size = fitNodeSize(uploaded.width || 1024, uploaded.height || 1024);
    const baseTitle = fileName.replace(/\.[^.]+$/, "").trim() || "参考图";
    return {
        id: nanoid(),
        type: CanvasNodeType.Image,
        title: baseTitle,
        position,
        width: size.width,
        height: size.height,
        metadata: mediaResultMetadata("upload", {
            ...imageMetadata(uploaded),
            manualSize: true,
        }),
    };
}

export function buildAssetReferenceNode(asset: Asset, position: Position): CanvasNodeData | null {
    if (asset.kind !== "image") return null;
    const data = asset.data as {
        url?: string;
        dataUrl?: string;
        storageKey?: string;
        width?: number;
        height?: number;
        bytes?: number;
        mimeType?: string;
    } | undefined;
    const storageKey = data?.storageKey?.trim() || undefined;
    const ownedId = ownedResourceIdFromMediaRef(storageKey, data?.url || data?.dataUrl);
    const content = data?.url?.trim() || data?.dataUrl?.trim() || (ownedId ? resourceFileUrl(ownedId) : "");
    if (!storageKey && !content) return null;

    const widthPx = data?.width && data.width > 0 ? data.width : 1024;
    const heightPx = data?.height && data.height > 0 ? data.height : 1024;
    const size = fitNodeSize(widthPx, heightPx);

    return {
        id: nanoid(),
        type: CanvasNodeType.Image,
        title: asset.title?.trim() || "资产参考图",
        position,
        width: size.width,
        height: size.height,
        metadata: mediaResultMetadata("upload", {
            content,
            ...(storageKey ? { storageKey } : {}),
            assetId: asset.id,
            naturalWidth: widthPx,
            naturalHeight: heightPx,
            ...(data?.bytes ? { bytes: data.bytes } : {}),
            ...(data?.mimeType ? { mimeType: data.mimeType } : {}),
            manualSize: true,
        }),
    };
}

export function buildReferenceConnections(sourceNodes: readonly CanvasNodeData[], targetNodeId: string): CanvasConnection[] {
    return sourceNodes.map((src) => ({
        id: nanoid(),
        fromNodeId: src.id,
        toNodeId: targetNodeId,
    }));
}

function readFileAsDataUrl(file: File): Promise<string> {
    return new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(typeof reader.result === "string" ? reader.result : "");
        reader.onerror = () => reject(new Error(`读取图片失败：${file.name}`));
        reader.readAsDataURL(file);
    });
}

export async function createUploadedReferenceNodesAndConnections(
    targetNode: CanvasNodeData,
    existingNodes: readonly CanvasNodeData[],
    existingConnections: readonly CanvasConnection[],
    files: File[],
): Promise<{ addedNodes: CanvasNodeData[]; addedConnections: CanvasConnection[] }> {
    const uploadedEntries = await Promise.all(
        files.map(async (file) => {
            const dataUrl = await readFileAsDataUrl(file);
            const uploaded = await uploadImage(dataUrl);
            const size = fitNodeSize(uploaded.width || 1024, uploaded.height || 1024);
            return { fileName: file.name, uploaded, size };
        }),
    );
    const positions = computeLeftReferencePositions(
        targetNode,
        existingNodes,
        existingConnections,
        uploadedEntries.map((item) => item.size),
    );
    const addedNodes = uploadedEntries.map((item, idx) =>
        buildUploadedImageReferenceNode(item.fileName, item.uploaded, positions[idx] || targetNode.position),
    );
    return { addedNodes, addedConnections: buildReferenceConnections(addedNodes, targetNode.id) };
}

export function createAssetReferenceNodesAndConnections(
    targetNode: CanvasNodeData,
    existingNodes: readonly CanvasNodeData[],
    existingConnections: readonly CanvasConnection[],
    assets: Asset[],
): { addedNodes: CanvasNodeData[]; addedConnections: CanvasConnection[] } {
    const validAssets = assets.filter((a) => a.kind === "image");
    const sizes = validAssets.map((a) => {
        const d = a.data as { width?: number; height?: number } | undefined;
        return fitNodeSize(d?.width || 1024, d?.height || 1024);
    });
    const positions = computeLeftReferencePositions(targetNode, existingNodes, existingConnections, sizes);
    const addedNodes = validAssets
        .map((asset, idx) => buildAssetReferenceNode(asset, positions[idx] || targetNode.position))
        .filter((node): node is CanvasNodeData => Boolean(node));
    return { addedNodes, addedConnections: buildReferenceConnections(addedNodes, targetNode.id) };
}
