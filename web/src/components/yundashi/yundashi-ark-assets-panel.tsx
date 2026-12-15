import { App, Button, Empty, Input, Spin, Tag, Tooltip } from "antd";
import { Copy, RefreshCw, Upload } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import {
    getYundashiArkAssetStatus,
    listYundashiArkAssets,
    syncYundashiArkAsset,
    type ArkListedAssetItem,
} from "./ark-assets-api";
import { uploadYundashiSourceAsset } from "./source-assets-api";

type YundashiArkAssetsPanelProps = {
    onSelectArkAsset?: (uri: string, item: ArkListedAssetItem) => void;
};

export function YundashiArkAssetsPanel({ onSelectArkAsset }: YundashiArkAssetsPanelProps) {
    const { message, modal } = App.useApp();
    const [items, setItems] = useState<ArkListedAssetItem[]>([]);
    const [loading, setLoading] = useState(false);
    const [submitting, setSubmitting] = useState(false);
    const [urlInput, setUrlInput] = useState("");
    const fileInputRef = useRef<HTMLInputElement | null>(null);
    const pollTimerRef = useRef<number | null>(null);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const list = await listYundashiArkAssets(1, 50);
            setItems(list);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载方舟素材库失败");
        } finally {
            setLoading(false);
        }
    }, [message]);

    useEffect(() => {
        void load();
    }, [load]);

    useEffect(() => {
        const processingItems = items.filter((it) => it.Status === "Processing" && it.Id);
        if (processingItems.length === 0) return;

        let cancelled = false;
        pollTimerRef.current = window.setTimeout(async () => {
            try {
                await Promise.all(processingItems.map((it) => getYundashiArkAssetStatus(it.Id).catch(() => null)));
                if (!cancelled) {
                    const refreshed = await listYundashiArkAssets(1, 50);
                    if (!cancelled) setItems(refreshed);
                }
            } catch {
                // ignore transient poll failure
            }
        }, 3500);

        return () => {
            cancelled = true;
            if (pollTimerRef.current !== null) {
                window.clearTimeout(pollTimerRef.current);
                pollTimerRef.current = null;
            }
        };
    }, [items]);

    const handleSyncUrl = async () => {
        if (submitting) return;
        const trimmed = urlInput.trim();
        if (!trimmed) {
            message.warning("请输入公网可访问的图片地址");
            return;
        }
        setSubmitting(true);
        try {
            await syncYundashiArkAsset({ url: trimmed, assetType: "Image" });
            message.success("已提交方舟素材审核");
            setUrlInput("");
            await load();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "提交方舟素材失败");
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
                        name: file.name,
                        assetType: "Image",
                    });
                    message.success(`已提交「${file.name}」进行方舟素材审核`);
                    await load();
                } catch (err) {
                    message.error(err instanceof Error ? err.message : "上传到方舟素材库失败");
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
            message.success(`已复制 ${uri}，请在视频节点切换为「参考生成」并绑定为参考图`);
        } catch {
            message.info(`请手动复制引用标识：${uri}`);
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

    return (
        <div className="flex flex-col gap-4">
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
                <Button icon={<RefreshCw className="w-3.5 h-3.5" />} loading={loading} onClick={() => void load()}>
                    刷新
                </Button>
            </div>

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
                            className="rounded-lg border border-black/10 dark:border-white/10 p-3 flex flex-col gap-2 bg-black/[0.02] dark:bg-white/[0.02]"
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
                            <div className="flex justify-end gap-2">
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
                                                    name: item.Name,
                                                    assetType: item.AssetType || "Image",
                                                    ...(item.Model ? { model: item.Model } : {}),
                                                    forceRetry: true,
                                                });
                                                message.success("已重新提交方舟素材审核");
                                                await load();
                                            } catch (err) {
                                                message.error(err instanceof Error ? err.message : "重新提交审核失败");
                                            } finally {
                                                setSubmitting(false);
                                            }
                                        }}
                                    >
                                        重新提交审核
                                    </Button>
                                ) : null}
                                <Button
                                    size="small"
                                    disabled={item.Status !== "Active"}
                                    icon={<Copy className="w-3 h-3" />}
                                    onClick={() => void handleCopyOrSelect(item)}
                                >
                                    {onSelectArkAsset ? "引用到视频" : "复制 asset://"}
                                </Button>
                            </div>
                        </div>
                    ))}
                </div>
            )}
        </div>
    );
}
