import { App, Button, Empty, Input, Segmented, Select, Spin } from "antd";
import { CloudDownload, Search } from "lucide-react";
import { useCallback, useEffect, useState } from "react";

import { useBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import {
    importYundashiDirectorAssetToLocal,
    listYundashiDirectorAssets,
    listYundashiDirectorProjects,
    type YundashiDirectorAssetItem,
    type YundashiDirectorProjectItem,
} from "./director-assets-api";

const CATEGORY_LABELS: Record<string, string> = {
    character: "角色",
    scene: "场景",
    prop: "道具",
};

export function YundashiDirectorAssetsPanel({ onImported }: { onImported?: () => void }) {
    const { message } = App.useApp();
    const { connect } = useBeefTVConnection();
    const [projects, setProjects] = useState<YundashiDirectorProjectItem[]>([]);
    const [projectId, setProjectId] = useState<string>("");
    const [category, setCategory] = useState<string>("all");
    const [keyword, setKeyword] = useState("");
    const [items, setItems] = useState<YundashiDirectorAssetItem[]>([]);
    const [authenticated, setAuthenticated] = useState(true);
    const [loading, setLoading] = useState(false);
    const [importingId, setImportingId] = useState<string | null>(null);

    useEffect(() => {
        const controller = new AbortController();
        void listYundashiDirectorProjects(controller.signal)
            .then((res) => {
                if (controller.signal.aborted) return;
                setAuthenticated(res.authenticated);
                setProjects(res.items);
                if (res.items.length > 0) setProjectId((prev) => prev || res.items[0].id);
            })
            .catch(() => undefined);
        return () => controller.abort();
    }, []);

    const loadAssets = useCallback(async () => {
        setLoading(true);
        try {
            const res = await listYundashiDirectorAssets({ projectId, category, keyword });
            setAuthenticated(res.authenticated);
            setItems(res.items);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载云导演实体失败");
        } finally {
            setLoading(false);
        }
    }, [projectId, category, keyword, message]);

    useEffect(() => {
        void loadAssets();
    }, [loadAssets]);

    const handleImport = async (item: YundashiDirectorAssetItem) => {
        setImportingId(item.id);
        try {
            await importYundashiDirectorAssetToLocal(item);
            message.success(`已导入「${item.name}」到本地资产`);
            onImported?.();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "导入失败");
        } finally {
            setImportingId(null);
        }
    };

    if (!authenticated) {
        return (
            <div className="flex flex-col items-center justify-center gap-3 py-12 text-center">
                <Empty description="登录后即可查看并导入云导演实体资产（角色 / 场景 / 道具）" />
                <Button type="primary" onClick={() => void connect()}>立即登录</Button>
            </div>
        );
    }

    return (
        <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                    <Select
                        className="w-48"
                        placeholder="全部项目"
                        value={projectId || undefined}
                        allowClear
                        onChange={(val) => setProjectId(val || "")}
                        options={projects.map((p) => ({ label: p.title || `项目 #${p.id}`, value: p.id }))}
                    />
                    <Segmented
                        value={category}
                        onChange={(val) => setCategory(String(val))}
                        options={[
                            { label: "全部", value: "all" },
                            { label: "角色", value: "character" },
                            { label: "场景", value: "scene" },
                            { label: "道具", value: "prop" },
                        ]}
                    />
                </div>
                <Input
                    allowClear
                    prefix={<Search className="size-3.5 text-foreground/45" />}
                    placeholder="搜索实体名称或提示词"
                    value={keyword}
                    onChange={(e) => setKeyword(e.target.value)}
                    className="w-56"
                />
            </div>

            {loading ? (
                <div className="flex justify-center py-12"><Spin /></div>
            ) : items.length === 0 ? (
                <Empty description="暂无云导演实体资产" />
            ) : (
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5">
                    {items.map((item) => (
                        <div key={item.id} className="group flex flex-col overflow-hidden rounded-lg border border-border/60 bg-background/60">
                            <div className="relative aspect-square bg-muted/30">
                                <img
                                    src={item.thumbnailUrl || item.sourceUrl}
                                    alt={item.name}
                                    className="size-full object-cover"
                                    loading="eager"
                                />
                                <span className="absolute left-2 top-2 rounded bg-black/60 px-1.5 py-0.5 text-[10px] text-white">
                                    {CATEGORY_LABELS[item.category] || item.category}
                                </span>
                            </div>
                            <div className="flex items-center justify-between gap-2 p-2">
                                <div className="min-w-0">
                                    <div className="truncate text-xs font-medium" title={item.name}>{item.name}</div>
                                    {item.subtitle ? <div className="truncate text-[11px] text-foreground/50">{item.subtitle}</div> : null}
                                </div>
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
        </div>
    );
}
