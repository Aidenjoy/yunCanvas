import { App, Button } from "antd";
import { createElement } from "react";

import type { CanvasNodeData } from "@/types/canvas";
import { syncYundashiArkAsset } from "./ark-assets-api";
import { importLocalImageToYundashiCloud } from "./source-assets-api";
import { yundashiToast } from "./yundashi-toast";

type AppFeedback = Pick<ReturnType<typeof App.useApp>, "notification"> & Partial<Pick<ReturnType<typeof App.useApp>, "message">>;

async function submitImportedSourceToArk(res: { url: string; sourceAssetId: string; sha256?: string }, name?: string) {
    const payload = {
        url: res.url,
        sourceAssetId: res.sourceAssetId,
        ...(res.sha256 ? { sha256: res.sha256 } : {}),
        name,
        assetType: "Image",
    };
    const rec = await syncYundashiArkAsset(payload);
    return rec.status === "Failed" ? await syncYundashiArkAsset({ ...payload, forceRetry: true }) : rec;
}

export type CanvasNodeCloudActionInput = AppFeedback & {
    url?: string;
    storageKey?: string;
    name?: string;
};

function isUnauthenticatedError(err: unknown): boolean {
    const status = (err as { status?: number } | null)?.status;
    const msg = err instanceof Error ? err.message : "";
    return status === 401 || msg.includes("401") || msg.includes("请先登录") || msg.toLowerCase().includes("unauthenticated");
}

function isTimeoutOrBadGatewayError(err: unknown): boolean {
    const status = (err as { status?: number } | null)?.status;
    const msg = err instanceof Error ? err.message : "";
    return status === 502 || status === 504 || /超时|timeout|502|deadline/i.test(msg);
}

function normalizeLoopbackResourceUrl(raw: string): string {
    const trimmed = raw.trim();
    if (!trimmed) return "";
    try {
        const u = new URL(trimmed);
        const host = u.hostname.toLowerCase();
        if (host === "127.0.0.1" || host === "localhost" || host === "::1") {
            const idx = u.pathname.indexOf("/api/resources/");
            if (idx >= 0) {
                return `${u.pathname.slice(idx)}${u.search}`;
            }
        }
    } catch {
        // not a full URL; keep as-is
    }
    return trimmed;
}

export function resolveCanvasImageNodeSource(node?: CanvasNodeData | null): {
    url: string;
    storageKey: string;
    name: string;
} {
    const meta = node?.metadata;
    const history = meta?.imageHistory;
    const fallbackHistory = Array.isArray(history) && history.length > 0 ? history[0] : undefined;
    const rawUrl = meta?.content?.trim() || fallbackHistory?.content?.trim() || "";
    const url = normalizeLoopbackResourceUrl(rawUrl);
    const storageKey = meta?.storageKey?.trim() || fallbackHistory?.storageKey?.trim() || "";
    const name = node?.title?.trim() || "canvas-image";
    return { url, storageKey, name };
}

export async function importCanvasNodeToCloudSource({
    url,
    storageKey,
    name,
    notification,
}: CanvasNodeCloudActionInput): Promise<void> {
    const trimmedUrl = url?.trim() || "";
    const trimmedKey = storageKey?.trim() || "";
    if (!trimmedUrl && !trimmedKey) {
        yundashiToast.warning("当前图片缺少可上传的源文件地址");
        return;
    }
    try {
        const res = await importLocalImageToYundashiCloud({
            url: trimmedUrl || undefined,
            storageKey: trimmedKey || undefined,
            name,
        });
        const key = `cloud-sync-${res.sourceAssetId || Date.now()}`;
        notification.success({
            key,
            message: "已存入云端素材库",
            description: "可直接用于云端素材引用，或立即提交方舟审核。",
            btn: createElement(
                Button,
                {
                    type: "primary",
                    size: "small",
                    onClick: async () => {
                        notification.destroy(key);
                        try {
                            const rec = await submitImportedSourceToArk(res, name);
                            if (rec.status === "Active") {
                                yundashiToast.success("该素材已通过方舟审核，Seedance 生视频时将自动复用");
                            } else if (rec.status === "Failed") {
                                yundashiToast.error(`方舟审核失败：${rec.error || "审核未通过"}`);
                            } else {
                                yundashiToast.success("已提交方舟审核（审核中），可在「方舟素材库」查看进度");
                            }
                        } catch (err) {
                            if (isUnauthenticatedError(err)) {
                                yundashiToast.warning("请先登录账号后再提交方舟审核");
                            } else if (isTimeoutOrBadGatewayError(err)) {
                                yundashiToast.warning("提交方舟审核超时或响应异常，请稍后到「方舟素材库」确认状态，避免重复提交");
                            } else {
                                yundashiToast.error(err instanceof Error ? err.message : "提交方舟审核失败");
                            }
                        }
                    },
                },
                "提交方舟审核",
            ),
        });
    } catch (err) {
        if (isUnauthenticatedError(err)) {
            yundashiToast.warning("请先登录账号后再存入云端素材库");
        } else if (isTimeoutOrBadGatewayError(err)) {
            yundashiToast.warning("上传到云端素材库超时或响应异常（云端可能已入库），请到云端源素材列表确认后再提交方舟审核，避免重复上传");
        } else {
            yundashiToast.error(err instanceof Error ? err.message : "存入云端素材库失败");
        }
    }
}

export async function submitCanvasNodeToArkReview({
    url,
    storageKey,
    name,
}: CanvasNodeCloudActionInput): Promise<void> {
    const trimmedUrl = url?.trim() || "";
    const trimmedKey = storageKey?.trim() || "";
    if (!trimmedUrl && !trimmedKey) {
        yundashiToast.warning("当前图片缺少可上传的源文件地址");
        return;
    }
    try {
        const res = await importLocalImageToYundashiCloud({
            url: trimmedUrl || undefined,
            storageKey: trimmedKey || undefined,
            name,
        });
        const rec = await submitImportedSourceToArk(res, name);
        if (rec.status === "Active") {
            yundashiToast.success("该素材已通过方舟审核，Seedance 生视频时将自动复用");
        } else if (rec.status === "Failed") {
            yundashiToast.error(`方舟审核失败：${rec.error || "审核未通过"}`);
        } else {
            yundashiToast.success("已提交方舟审核（审核中），可在「方舟素材库」查看进度");
        }
    } catch (err) {
        if (isUnauthenticatedError(err)) {
            yundashiToast.warning("请先登录账号后再提交方舟审核");
        } else if (isTimeoutOrBadGatewayError(err)) {
            yundashiToast.warning("上传到云端素材库超时或响应异常（云端可能已入库），请到云端源素材列表确认后再提交方舟审核，避免重复上传");
        } else {
            yundashiToast.error(err instanceof Error ? err.message : "提交方舟审核失败");
        }
    }
}
