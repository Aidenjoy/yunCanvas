import { App, Button, Empty, Input, Spin, Tag, Tooltip } from "antd";
import { Copy, RefreshCw, Upload } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import { useBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import {
    listYundashiArkAssets,
    removeLocalYundashiArkAsset,
    syncYundashiArkAsset,
    type ArkListedAssetItem,
} from "./ark-assets-api";
import { uploadYundashiSourceAsset } from "./source-assets-api";
import { notifyYundashiSessionExpired, YUNDASHI_SESSION_EXPIRED_EVENT } from "./yundashi-session-events";
import { yundashiToast } from "./yundashi-toast";

const ARK_POLL_INTERVALS_MS = [3000, 5000, 10000] as const;
const ARK_POLL_MAX_DURATION_MS = 10 * 60 * 1000;

function isArkAssetPending(status?: string): boolean {
    return status === "Processing";
}

function isArkUnauthenticatedError(err: unknown): boolean {
    if (!err || typeof err !== "object") return false;
    const status = (err as { status?: number }).status;
    if (status === 401) return true;
    const msg = err instanceof Error ? err.message : "";
    return msg.includes("401") || msg.includes("请先登录") || msg.toLowerCase().includes("unauthenticated");
}

type YundashiArkAssetsPanelProps = {
    authenticated?: boolean;
    onSelectArkAsset?: (uri: string, item: ArkListedAssetItem) => void;
};

export function YundashiArkAssetsPanel({ authenticated = true, onSelectArkAsset }: YundashiArkAssetsPanelProps) {
    const { modal } = App.useApp();
    const { connect } = useBeefTVConnection();
    const [items, setItems] = useState<ArkListedAssetItem[]>([]);
    const [unauthenticated, setUnauthenticated] = useState(false);
    const [loading, setLoading] = useState(false);
    const [submitting, setSubmitting] = useState(false);
    const [urlInput, setUrlInput] = useState("");
    const [pollTimedOut, setPollTimedOut] = useState(false);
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
            setUnauthenticated(true);
            setItems([]);
        };
        window.addEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, onExpired);
        return () => {
            window.removeEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, onExpired);
            if (errorTimerRef.current !== null) {
                window.clearTimeout(errorTimerRef.current);
            }
        };
    }, []);
    const pollTimerRef = useRef<number | null>(null);
    const pollStartedAtRef = useRef<number | null>(null);
    const pollStepRef = useRef(0);
    const requestSeqRef = useRef(0);

    const resetPollWindow = useCallback(() => {
        pollStartedAtRef.current = null;
        pollStepRef.current = 0;
        setPollTimedOut(false);
    }, []);

    const fetchList = useCallback(async (refresh: boolean, verifyActive = false): Promise<ArkListedAssetItem[] | null> => {
        const seq = ++requestSeqRef.current;
        const list = await listYundashiArkAssets(1, 50, { refresh, verifyActive });
        if (seq !== requestSeqRef.current) return null;
        setUnauthenticated(false);
        setItems(list);
        return list;
    }, []);

    const load = useCallback(async (refresh = false, verifyActive = false) => {
        setLoading(true);
        try {
            const list = await fetchList(refresh, verifyActive);
            if (!refresh && list && list.some((it) => isArkAssetPending(it.Status))) {
                void fetchList(true).catch(() => undefined);
            }
        } catch (err) {
            if (isArkUnauthenticatedError(err)) {
                setUnauthenticated(true);
                setItems([]);
                notifyYundashiSessionExpired();
            } else {
                const msg = err instanceof Error ? err.message : "加载方舟素材库失败";
                showVisibleError(msg);
                yundashiToast.error(msg);
            }
        } finally {
            setLoading(false);
        }
    }, [fetchList, showVisibleError]);

    useEffect(() => {
        if (!authenticated) return;
        void load(false);
    }, [authenticated, load]);

    useEffect(() => {
        if (!authenticated || unauthenticated) return;
        const handleFocus = () => {
            if (!items.some((it) => isArkAssetPending(it.Status))) return;
            void fetchList(true).catch(() => undefined);
        };
        window.addEventListener("focus", handleFocus);
        return () => window.removeEventListener("focus", handleFocus);
    }, [authenticated, unauthenticated, items, fetchList]);

    useEffect(() => {
        if (!authenticated || unauthenticated) return;
        const processingItems = items.filter((it) => isArkAssetPending(it.Status) && it.Id);
        if (processingItems.length === 0) {
            resetPollWindow();
            return;
        }

        if (pollStartedAtRef.current === null) {
            pollStartedAtRef.current = Date.now();
            pollStepRef.current = 0;
        }
        const elapsed = Date.now() - pollStartedAtRef.current;
        if (elapsed >= ARK_POLL_MAX_DURATION_MS) {
            setPollTimedOut(true);
            return;
        }

        const delay = ARK_POLL_INTERVALS_MS[Math.min(pollStepRef.current, ARK_POLL_INTERVALS_MS.length - 1)];
        let cancelled = false;
        pollTimerRef.current = window.setTimeout(async () => {
            pollStepRef.current += 1;
            try {
                if (!cancelled) {
                    await fetchList(true);
                }
            } catch {
                // ignore transient poll failure
            }
        }, delay);

        return () => {
            cancelled = true;
            if (pollTimerRef.current !== null) {
                window.clearTimeout(pollTimerRef.current);
                pollTimerRef.current = null;
            }
        };
    }, [authenticated, unauthenticated, items, fetchList, resetPollWindow]);

    const handleSyncUrl = async () => {
        if (submitting) return;
        const trimmed = urlInput.trim();
        if (!trimmed) {
            yundashiToast.warning("请输入公网可访问的图片地址");
            return;
        }
        setSubmitting(true);
        try {
            await syncYundashiArkAsset({ url: trimmed, assetType: "Image" });
            yundashiToast.success("已提交方舟素材审核");
            setUrlInput("");
            resetPollWindow();
            await load();
        } catch (err) {
            if (isArkUnauthenticatedError(err)) {
                setUnauthenticated(true);
                setItems([]);
                notifyYundashiSessionExpired();
            } else {
                const msg = err instanceof Error ? err.message : "提交方舟素材失败";
                showVisibleError(msg);
                yundashiToast.error(msg);
            }
        } finally {
            setSubmitting(false);
        }
    };

    const handleUploadFile = (file: File) => {
        modal.confirm({
            title: "上传到方舟素材库",
            content: "仅可上传你拥有肖像、版权或其他合法使用权的图片。审核通过后，Seedance 将自动使用 asset:// 引用该素材。",
            okText: "确认拥有使用权并上传",
            cancelText: "取消",
            onOk: async () => {
                setSubmitting(true);
                try {
                    const uploaded = await uploadYundashiSourceAsset(file, "image");
                    if (!uploaded.sourceUrl) {
                        throw new Error("上传未返回可用的公网地址");
                    }
                    await syncYundashiArkAsset({
                        url: uploaded.sourceUrl,
                        sourceAssetId: uploaded.id,
                        name: file.name,
                        assetType: "Image",
                    });
                    yundashiToast.success(`已提交「${file.name}」进行方舟素材审核`);
                    resetPollWindow();
                    await load();
                } catch (err) {
                    if (isArkUnauthenticatedError(err)) {
                        setUnauthenticated(true);
                        setItems([]);
                        notifyYundashiSessionExpired();
                    } else {
                        const msg = err instanceof Error ? err.message : "上传到方舟素材库失败";
                        showVisibleError(msg);
                        yundashiToast.error(msg);
                    }
                } finally {
                    setSubmitting(false);
                }
            },
        });
    };

    const handleCopyOrSelect = async (item: ArkListedAssetItem) => {
        const uri = `asset://${item.Id}`;
        if (onSelectArkAsset) {
            onSelectArkAsset(uri, item);
            return;
        }
        try {
            await navigator.clipboard.writeText(uri);
            yundashiToast.success(`已复制 ${uri}，请在视频节点切换为「参考生成」并绑定为参考图`);
        } catch {
            yundashiToast.info(`请手动复制引用标识：${uri}`);
        }
    };

    const renderStatusTag = (item: ArkListedAssetItem) => {
        if (item.Status === "Active") return <Tag color="success">已通过</Tag>;
        if (item.Status === "Failed") {
            return (
                <Tooltip title={item.Error?.Message || "审核未通过"}>
                    <Tag color="error">未通过</Tag>
                </Tooltip>
            );
        }
        return <Tag color="processing">审核中</Tag>;
    };

    if (!authenticated || unauthenticated) {
        return (
            <div className="flex flex-col items-center justify-center gap-3 py-12 text-center">
                <Empty description="登录后即可查看并管理方舟素材库" />
                <Button type="primary" onClick={() => void connect()}>立即登录</Button>
            </div>
        );
    }

    return (
        <div className="flex flex-col gap-4">
            {errorBanner ? (
                <div
                    role="alert"
                    data-testid="yundashi-ark-error-alert"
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
            <div className="flex flex-wrap items-center gap-3">
                <input
                    ref={fileInputRef}
                    type="file"
                    accept="image/*"
                    className="hidden"
                    onChange={(e) => {
                        const file = e.target.files?.[0];
                        e.target.value = "";
                        if (file) handleUploadFile(file);
                    }}
                />
                <Button
                    type="primary"
                    icon={<Upload className="w-3.5 h-3.5" />}
                    loading={submitting}
                    onClick={() => fileInputRef.current?.click()}
                >
                    上传图片入库
                </Button>
                <Input
                    value={urlInput}
                    onChange={(e) => setUrlInput(e.target.value)}
                    placeholder="或粘贴公网图片 URL 提交审核"
                    className="max-w-xs"
                    onPressEnter={() => void handleSyncUrl()}
                />
                <Button loading={submitting} onClick={() => void handleSyncUrl()}>
                    提交审核
                </Button>
                <Button icon={<RefreshCw className="w-3.5 h-3.5" />} loading={loading} onClick={() => { resetPollWindow(); void load(true, true); }}>
                    刷新
                </Button>
            </div>

            {pollTimedOut && items.some((it) => it.Status === "Processing") ? (
                <div className="text-xs text-foreground/60">
                    部分素材审核耗时较长，已暂停自动刷新，可点击上方「刷新」手动查看最新状态。
                </div>
            ) : null}

            {loading && items.length === 0 ? (
                <div className="py-10 flex justify-center">
                    <Spin />
                </div>
            ) : items.length === 0 ? (
                <Empty description="暂无方舟素材，请先上传人像或参考图" />
            ) : (
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                    {items.map((item) => (
                        <div
                            key={item.Id}
                            className="overflow-hidden rounded-lg border border-black/10 dark:border-white/10 p-3 flex flex-col gap-2 bg-black/[0.02] dark:bg-white/[0.02]"
                        >
                            <div className="flex items-start gap-2.5">
                                {item.URL ? (
                                    <img
                                        src={item.URL}
                                        alt={item.Name}
                                        className="w-14 h-14 rounded object-cover shrink-0 bg-black/10"
                                    />
                                ) : (
                                    <div className="w-14 h-14 rounded bg-black/10 shrink-0" />
                                )}
                                <div className="min-w-0 flex-1">
                                    <div className="text-sm font-medium truncate" title={item.Name}>
                                        {item.Name || item.Id}
                                    </div>
                                    <div className="text-xs opacity-60 truncate" title={item.Id}>
                                        {item.Id}
                                    </div>
                                    <div className="mt-1">{renderStatusTag(item)}</div>
                                </div>
                            </div>
                            {item.Status === "Failed" && item.Error?.Message ? (
                                <div className="text-xs text-red-500 line-clamp-2">{item.Error.Message}</div>
                            ) : null}
                            <div className="flex flex-wrap items-center justify-end gap-2">
                                {item.Status === "Failed" ? (
                                    <Button
                                        size="small"
                                        disabled={submitting || !item.URL}
                                        onClick={async () => {
                                            if (submitting || !item.URL) return;
                                            setSubmitting(true);
                                            try {
                                                await syncYundashiArkAsset({
                                                    url: item.URL,
                                                    ...(item.SourceAssetId ? { sourceAssetId: item.SourceAssetId } : {}),
                                                    name: item.Name,
                                                    assetType: item.AssetType || "Image",
                                                    ...(item.Model ? { model: item.Model } : {}),
                                                    forceRetry: true,
                                                });
                                                yundashiToast.success("已重新提交方舟素材审核");
                                                resetPollWindow();
                                                await load();
                                            } catch (err) {
                                                const msg = err instanceof Error ? err.message : "重新提交审核失败";
                                                showVisibleError(msg);
                                                yundashiToast.error(msg);
                                            } finally {
                                                setSubmitting(false);
                                            }
                                        }}
                                    >
                                        重新审核
                                    </Button>
                                ) : null}
                                <Button
                                    size="small"
                                    type="text"
                                    danger
                                    onClick={async () => {
                                        try {
                                            await removeLocalYundashiArkAsset(item.Id);
                                            setItems((prev) => prev.filter((x) => x.Id !== item.Id));
                                            yundashiToast.success("已移除本地缓存记录");
                                        } catch (err) {
                                            const msg = err instanceof Error ? err.message : "移除本地记录失败";
                                            showVisibleError(msg);
                                            yundashiToast.error(msg);
                                        }
                                    }}
                                >
                                    移除
                                </Button>
                                {item.Status === "Active" ? (
                                    <Button
                                        size="small"
                                        icon={<Copy className="w-3 h-3" />}
                                        onClick={() => void handleCopyOrSelect(item)}
                                    >
                                        {onSelectArkAsset ? "引用到视频" : "复制 asset://"}
                                    </Button>
                                ) : null}
                            </div>
                        </div>
                    ))}
                </div>
            )}
        </div>
    );
}
