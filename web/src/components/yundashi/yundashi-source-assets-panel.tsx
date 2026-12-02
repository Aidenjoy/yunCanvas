import { App, Button, Empty, Input, Segmented, Spin } from "antd";
import { CloudDownload, Search, Upload } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";

import { useBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { YundashiDirectorAssetsPanel } from "./yundashi-director-assets-panel";
import {
    importYundashiSourceAssetToLocal,
    listYundashiSourceAssets,
    uploadYundashiSourceAsset,
    type YundashiSourceAssetItem,
} from "./source-assets-api";

export function YundashiSourceAssetsPanel({ onImported }: { onImported?: () => void }) {
    const { message } = App.useApp();
    const { connect } = useBeefTVConnection();
    const [activeTab, setActiveTab] = useState<"source" | "director">("source");
    const [mediaType, setMediaType] = useState<string>("all");
    const [keyword, setKeyword] = useState("");
    const [items, setItems] = useState<YundashiSourceAssetItem[]>([]);
    const [authenticated, setAuthenticated] = useState(true);
    const [loading, setLoading] = useState(false);
    const [hasMore, setHasMore] = useState(false);
    const [nextStartIdx, setNextStartIdx] = useState(0);
    const [importingId, setImportingId] = useState<string | null>(null);
    const fileInputRef = useRef<HTMLInputElement | null>(null);

    const load = useCallback(async (startIdx: number, append: boolean) => {
        setLoading(true);
        try {
            const res = await listYundashiSourceAssets({ startIdx, type: mediaType, keyword });
            setAuthenticated(res.authenticated);
            setHasMore(res.hasMore);
            setNextStartIdx(res.nextStartIdx);
            setItems((prev) => (append ? [...prev, ...res.items] : res.items));
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载云端源素材失败");
        } finally {
            setLoading(false);
        }
    }, [mediaType, keyword, message]);

    useEffect(() => {
        void load(0, false);
    }, [load]);

    const handleImport = async (item: YundashiSourceAssetItem) => {
        setImportingId(item.id);
        try {
            await importYundashiSourceAssetToLocal(item);
            message.success(`已导入「${item.name}」到本地资产`);
            onImported?.();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "导入失败");
        } finally {
            setImportingId(null);
        }
    };

    const handleUpload = async (file: File) => {
        try {
            const mt = file.type.startsWith("video/") ? "video" : file.type.startsWith("audio/") ? "audio" : "image";
            await uploadYundashiSourceAsset(file, mt);
            message.success(`已上传「${file.name}」到云端源素材`);
            void load(0, false);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "上传失败");
        }
    };

    if (activeTab === "director") {
        return (
            <div className="space-y-4">
                <Segmented
                    value={activeTab}
                    onChange={(val) => setActiveTab(val as "source" | "director")}
                    options={[
                        { label: "云端源素材", value: "source" },
                        { label: "云导演实体库", value: "director" },
                    ]}
                />
                <YundashiDirectorAssetsPanel onImported={onImported} />
            </div>
        );
    }

    if (!authenticated) {
        return (
            <div className="space-y-4">
                <Segmented
                    value={activeTab}
                    onChange={(val) => setActiveTab(val as "source" | "director")}
                    options={[
                        { label: "云端源素材", value: "source" },
                        { label: "云导演实体库", value: "director" },
                    ]}
                />
                <div className="flex flex-col items-center justify-center gap-3 py-12 text-center">
                    <Empty description="登录后即可查看并导入云端源素材库" />
                    <Button type="primary" onClick={() => void connect()}>立即登录</Button>
                </div>
            </div>
        );
    }

    return (
        <div className="space-y-4">
            <Segmented
                value={activeTab}
                onChange={(val) => setActiveTab(val as "source" | "director")}
                options={[
                    { label: "云端源素材", value: "source" },
                    { label: "云导演实体库", value: "director" },
                ]}
            />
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
