import { Button, Empty, Input, Segmented, Spin, Tooltip } from "antd";
import { CloudDownload, Search, Upload } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { yundashiToast } from "./yundashi-toast";

import { useBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { listYundashiArkAssets, normalizeArkSourceUrl, syncYundashiArkAsset, type ArkVirtualAssetStatus } from "./ark-assets-api";
import { YundashiArkAssetsPanel } from "./yundashi-ark-assets-panel";
import {
    importYundashiSourceAssetToLocal,
    listYundashiSourceAssets,
    uploadYundashiSourceAsset,
    type YundashiSourceAssetItem,
} from "./source-assets-api";
import { notifyYundashiSessionExpired, YUNDASHI_SESSION_EXPIRED_EVENT } from "./yundashi-session-events";

function resolveArkAssetType(mediaType?: string): "Image" | "Video" | "Audio" | null {
    switch ((mediaType || "").trim().toLowerCase()) {
        case "image":
            return "Image";
        case "video":
            return "Video";
        case "audio":
            return "Audio";
        default:
            return null;
    }
}

export function YundashiSourceAssetsPanel({ onImported }: { onImported?: () => void }) {
    const { connect } = useBeefTVConnection();
    const [activeTab, setActiveTab] = useState<"source" | "ark">("source");
    const [mediaType, setMediaType] = useState<string>("all");
    const [keyword, setKeyword] = useState("");
    const [items, setItems] = useState<YundashiSourceAssetItem[]>([]);
    const [authenticated, setAuthenticated] = useState(true);
    const [loading, setLoading] = useState(false);
    const [hasMore, setHasMore] = useState(false);
    const [nextStartIdx, setNextStartIdx] = useState(0);
    const [importingId, setImportingId] = useState<string | null>(null);
    const [submittingIds, setSubmittingIds] = useState<Record<string, boolean>>({});
    const [arkStatusByUrl, setArkStatusByUrl] = useState<Record<string, { status: ArkVirtualAssetStatus; error?: string }>>({});
    const [errorBanner, setErrorBanner] = useState<string | null>(null);
    const fileInputRef = useRef<HTMLInputElement | null>(null);
    const errorTimerRef = useRef<number | null>(null);

    const showVisibleError = useCallback((msg: string) => {
        setErrorBanner(msg);
        if (errorTimerRef.current !== null) {
            window.clearTimeout(errorTimerRef.current);
        }
        errorTimerRef.current = window.setTimeout(() => {
            setErrorBanner(null);
            errorTimerRef.current = null;
        }, 6000);
    }, []);

    useEffect(() => {
        const onExpired = () => {
            setAuthenticated(false);
            setItems([]);
            setArkStatusByUrl({});
            setHasMore(false);
        };
        window.addEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, onExpired);
        return () => {
            window.removeEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, onExpired);
            if (errorTimerRef.current !== null) {
                window.clearTimeout(errorTimerRef.current);
            }
        };
    }, []);

    const arkStatusSeqRef = useRef(0);

    const loadArkStatuses = useCallback(async (refresh = false, verifyActive = false) => {
        const seq = ++arkStatusSeqRef.current;
        try {
            const list = await listYundashiArkAssets(1, 100, { refresh, verifyActive });
            if (seq !== arkStatusSeqRef.current) return;
            const next: Record<string, { status: ArkVirtualAssetStatus; error?: string }> = {};
            let hasProcessing = false;
            for (const it of list) {
                if (it.Status === "Processing") hasProcessing = true;
                const entry = { status: it.Status, error: it.Error?.Message };
                if (it.SourceAssetId) {
                    const idKey = `id:${it.SourceAssetId}`;
                    if (!next[idKey]) next[idKey] = entry;
                }
                const norm = normalizeArkSourceUrl(it.URL);
                if (norm && !next[norm]) {
                    next[norm] = entry;
                }
            }
            setArkStatusByUrl(next);
            if (!refresh && hasProcessing) {
                void loadArkStatuses(true);
            }
        } catch {
            // ignore when unauthenticated or transient error
        }
    }, []);

    const load = useCallback(async (startIdx: number, append: boolean) => {
        setLoading(true);
        try {
            const res = await listYundashiSourceAssets({ startIdx, type: mediaType, keyword });
            if (!res.authenticated) {
                setAuthenticated(false);
                setItems([]);
                setArkStatusByUrl({});
                setHasMore(false);
                notifyYundashiSessionExpired();
                return;
            }
            setAuthenticated(true);
            setHasMore(res.hasMore);
            setNextStartIdx(res.nextStartIdx);
            setItems((prev) => (append ? [...prev, ...res.items] : res.items));
            void loadArkStatuses();
        } catch (err) {
            const msg = err instanceof Error ? err.message : "加载云端源素材失败";
            showVisibleError(msg);
            yundashiToast.error(msg);
        } finally {
            setLoading(false);
        }
    }, [mediaType, keyword, showVisibleError]);

    useEffect(() => {
        void load(0, false);
    }, [load]);

    useEffect(() => {
        if (activeTab === "source") {
            void loadArkStatuses();
        }
    }, [activeTab, loadArkStatuses]);

    const handleImport = async (item: YundashiSourceAssetItem) => {
        setImportingId(item.id);
        try {
            await importYundashiSourceAssetToLocal(item);
            yundashiToast.success(`已导入「${item.name}」到本地资产`);
            onImported?.();
        } catch (err) {
            const msg = err instanceof Error ? err.message : "导入失败";
            showVisibleError(msg);
            yundashiToast.error(msg);
        } finally {
            setImportingId(null);
        }
    };

    const handleSyncToArk = async (item: YundashiSourceAssetItem, forceRetry = false) => {
        if (!item.sourceUrl || submittingIds[item.id]) return;
        const arkAssetType = resolveArkAssetType(item.mediaType);
        if (!arkAssetType) {
            yundashiToast.warning("当前素材类型暂不支持提交方舟审核");
            return;
        }
        setSubmittingIds((prev) => ({ ...prev, [item.id]: true }));
        try {
            const rec = await syncYundashiArkAsset({
                url: item.sourceUrl,
                sourceAssetId: item.id,
                name: item.name,
                assetType: arkAssetType,
                ...(forceRetry ? { forceRetry: true } : {}),
            });
            setArkStatusByUrl((prev) => {
                const next = { ...prev };
                const entry = { status: rec.status, error: rec.error };
                next[`id:${item.id}`] = entry;
                const norm = normalizeArkSourceUrl(item.sourceUrl);
                if (norm) {
                    next[norm] = entry;
                }
                return next;
            });
            if (rec.status === "Active") {
                yundashiToast.success("该素材已通过方舟审核，无需重复提交");
            } else if (rec.status === "Failed") {
                const msg = `方舟审核提交失败：${rec.error || "审核未通过"}`;
                showVisibleError(msg);
                yundashiToast.error(msg);
            } else {
                yundashiToast.success("已提交方舟审核（审核中），可在「方舟素材库」查看进度");
            }
            void loadArkStatuses();
        } catch (err) {
            const msg = `方舟审核提交失败：${err instanceof Error ? err.message : "未知错误"}`;
            showVisibleError(msg);
            yundashiToast.error(msg);
        } finally {
            setSubmittingIds((prev) => {
                const next = { ...prev };
                delete next[item.id];
                return next;
            });
        }
    };

    const handleUpload = async (file: File) => {
        try {
            const mt = file.type.startsWith("video/") ? "video" : file.type.startsWith("audio/") ? "audio" : "image";
            await uploadYundashiSourceAsset(file, mt);
            yundashiToast.success(`已上传「${file.name}」到云端源素材`);
            void load(0, false);
        } catch (err) {
            const msg = err instanceof Error ? err.message : "上传失败";
            showVisibleError(msg);
            yundashiToast.error(msg);
        }
    };

    const tabHeader = (
        <div>
            <Segmented
                value={activeTab}
                onChange={(val) => setActiveTab(val as "source" | "ark")}
                options={[
                    { label: "云端源素材", value: "source" },
                    { label: "方舟素材库", value: "ark" },
                ]}
            />
        </div>
    );

    if (activeTab === "ark") {
        return (
            <div className="flex flex-col gap-4 pt-2">
                {tabHeader}
                <YundashiArkAssetsPanel authenticated={authenticated} />
            </div>
        );
    }

    if (!authenticated) {
        return (
            <div className="flex flex-col gap-4 pt-2">
                {tabHeader}
                <div className="flex flex-col items-center justify-center gap-3 py-12 text-center">
                    <Empty description="登录后即可查看并导入云端源素材库" />
                    <Button type="primary" onClick={() => void connect()}>立即登录</Button>
                </div>
            </div>
        );
    }

    return (
        <div className="flex flex-col gap-4 pt-2">
            {tabHeader}
            {errorBanner ? (
                <div
                    role="alert"
                    data-testid="yundashi-source-error-alert"
                    className="flex items-center justify-between gap-2 rounded-lg border border-red-500/40 bg-red-500/12 px-3 py-2 text-xs font-medium text-red-500 dark:text-red-300"
                >
                    <span>{errorBanner}</span>
                    <button
                        type="button"
                        aria-label="关闭错误提示"
                        className="shrink-0 opacity-75 hover:opacity-100"
                        onClick={() => setErrorBanner(null)}
                    >
                        ×
                    </button>
                </div>
            ) : null}
            <div className="flex flex-wrap items-center justify-between gap-2">
                <Segmented
                    value={mediaType}
                    onChange={(val) => setMediaType(String(val))}
                    options={[
                        { label: "全部", value: "all" },
                        { label: "图片", value: "image" },
                        { label: "视频", value: "video" },
                        { label: "音频", value: "audio" },
                    ]}
                />
                <div className="flex items-center gap-2">
                    <Input
                        allowClear
                        prefix={<Search className="size-3.5 text-foreground/45" />}
                        placeholder="搜索云端源素材"
                        value={keyword}
                        onChange={(e) => setKeyword(e.target.value)}
                        className="w-52"
                    />
                    <input
                        ref={fileInputRef}
                        type="file"
                        className="hidden"
                        accept="image/*,video/*,audio/*"
                        onChange={(e) => {
                            const f = e.target.files?.[0];
                            if (f) void handleUpload(f);
                            e.target.value = "";
                        }}
                    />
                    <Button icon={<Upload className="size-3.5" />} onClick={() => fileInputRef.current?.click()}>
                        上传到云端
                    </Button>
                </div>
            </div>

            {loading && items.length === 0 ? (
                <div className="flex justify-center py-12"><Spin /></div>
            ) : items.length === 0 ? (
                <Empty description="暂无云端源素材" />
            ) : (
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
                    {items.map((item) => (
                        <div key={item.id} className="group flex flex-col overflow-hidden rounded-lg border border-border/60 bg-background/60">
                            <div className="relative aspect-square bg-muted/30">
                                {item.mediaType === "video" ? (
                                    <video src={item.sourceUrl} className="size-full object-cover" muted playsInline />
                                ) : item.mediaType === "audio" ? (
                                    <div className="flex size-full items-center justify-center text-xs text-foreground/55">音频</div>
                                ) : (
                                    <img src={item.thumbnailUrl || item.sourceUrl} alt={item.name} referrerPolicy="no-referrer" className="size-full object-cover" loading="eager" />
                                )}
                            </div>
                            <div className="flex items-center justify-between gap-2 p-2">
                                <span className="truncate text-xs font-medium" title={item.name}>{item.name}</span>
                                <div className="flex shrink-0 items-center gap-1">
                                    {item.sourceUrl ? (() => {
                                        const arkAssetType = resolveArkAssetType(item.mediaType);
                                        if (!arkAssetType) {
                                            return (
                                                <Tooltip title="当前素材类型暂不支持提交方舟审核">
                                                    <Button size="small" type="link" disabled>
                                                        方舟审核
                                                    </Button>
                                                </Tooltip>
                                            );
                                        }
                                        const serverArkInfo = item.arkStatus
                                            ? { status: item.arkStatus, error: item.arkError }
                                            : undefined;
                                        const arkInfo = serverArkInfo ?? arkStatusByUrl[`id:${item.id}`] ?? arkStatusByUrl[normalizeArkSourceUrl(item.sourceUrl)];
                                        const isSubmitting = Boolean(submittingIds[item.id]);
                                        const isDone = arkInfo?.status === "Active" || arkInfo?.status === "Processing";
                                        const isFailed = arkInfo?.status === "Failed";
                                        const label = isSubmitting
                                            ? "提交中..."
                                            : arkInfo?.status === "Active"
                                                ? "已通过"
                                                : arkInfo?.status === "Processing"
                                                    ? "审核中"
                                                    : isFailed
                                                        ? "重新审核"
                                                        : "方舟审核";
                                        const btn = (
                                            <Button
                                                size="small"
                                                type="link"
                                                loading={isSubmitting}
                                                disabled={isSubmitting || isDone}
                                                onClick={() => void handleSyncToArk(item, isFailed)}
                                            >
                                                {label}
                                            </Button>
                                        );
                                        return isFailed ? (
                                            <Tooltip title={arkInfo?.error || "审核未通过"}>
                                                {btn}
                                            </Tooltip>
                                        ) : btn;
                                    })() : null}
                                    <Button
                                        size="small"
                                        type="link"
                                        icon={<CloudDownload className="size-3.5" />}
                                        loading={importingId === item.id}
                                        onClick={() => void handleImport(item)}
                                    >
                                        导入
                                    </Button>
                                </div>
                            </div>
                        </div>
                    ))}
                </div>
            )}

            {hasMore ? (
                <div className="flex justify-center pt-2">
                    <Button loading={loading} onClick={() => void load(nextStartIdx, true)}>加载更多</Button>
                </div>
            ) : null}
        </div>
    );
}
