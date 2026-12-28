import { Button, Empty, Input, Segmented, Spin, Tag } from "antd";
import { Copy, Search } from "lucide-react";
import { useCallback, useEffect, useState } from "react";

import { useBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { listYundashiPrompts, type YundashiPromptTemplateItem } from "./prompt-templates-api";
import { yundashiToast } from "./yundashi-toast";

export function YundashiPromptTemplatesPanel({ onSelectContent }: { onSelectContent?: (content: string) => void }) {
    const { connect } = useBeefTVConnection();
    const [scope, setScope] = useState<string>("all");
    const [tag, setTag] = useState("");
    const [keyword, setKeyword] = useState("");
    const [items, setItems] = useState<YundashiPromptTemplateItem[]>([]);
    const [authenticated, setAuthenticated] = useState(true);
    const [loading, setLoading] = useState(false);

    const load = useCallback(async () => {
        setLoading(true);
        try {
            const res = await listYundashiPrompts({ scope, tag, keyword });
            setAuthenticated(res.authenticated);
            setItems(res.items);
        } catch (err) {
            yundashiToast.error(err instanceof Error ? err.message : "加载云端 Prompt 模板失败");
        } finally {
            setLoading(false);
        }
    }, [scope, tag, keyword]);

    useEffect(() => {
        void load();
    }, [load]);

    const handleCopyOrUse = async (item: YundashiPromptTemplateItem) => {
        if (onSelectContent) {
            onSelectContent(item.content);
            yundashiToast.success(`已填充模板「${item.title}」`);
            return;
        }
        try {
            await navigator.clipboard.writeText(item.content);
            yundashiToast.success(`已复制模板「${item.title}」`);
        } catch {
            yundashiToast.error("复制失败");
        }
    };

    if (!authenticated) {
        return (
            <div className="flex flex-col items-center justify-center gap-3 py-8 text-center">
                <Empty description="登录后即可使用云端 Prompt 模板库" />
                <Button type="primary" onClick={() => void connect()}>立即登录</Button>
            </div>
        );
    }

    return (
        <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
                <Segmented
                    value={scope}
                    onChange={(val) => setScope(String(val))}
                    options={[
                        { label: "全部", value: "all" },
                        { label: "公开", value: "public" },
                        { label: "团队", value: "org" },
                        { label: "个人", value: "private" },
                    ]}
                />
                <div className="flex items-center gap-2">
                    <Input
                        allowClear
                        placeholder="按标签筛选"
                        value={tag}
                        onChange={(e) => setTag(e.target.value)}
                        className="w-32"
                    />
                    <Input
                        allowClear
                        prefix={<Search className="size-3.5 text-foreground/45" />}
                        placeholder="搜索模板"
                        value={keyword}
                        onChange={(e) => setKeyword(e.target.value)}
                        className="w-48"
                    />
                </div>
            </div>

            {loading ? (
                <div className="flex justify-center py-8"><Spin /></div>
            ) : items.length === 0 ? (
                <Empty description="暂无匹配的云端 Prompt 模板" />
            ) : (
                <div className="grid gap-2 sm:grid-cols-2">
                    {items.map((item) => (
                        <div key={item.id} className="flex flex-col justify-between gap-2 rounded-lg border border-border/60 p-3">
                            <div className="space-y-1">
                                <div className="flex items-center justify-between gap-2">
                                    <span className="truncate text-sm font-medium">{item.title}</span>
                                    <Button size="small" type="link" icon={<Copy className="size-3.5" />} onClick={() => void handleCopyOrUse(item)}>
                                        {onSelectContent ? "使用" : "复制"}
                                    </Button>
                                </div>
                                {item.description ? <p className="line-clamp-1 text-xs text-foreground/55">{item.description}</p> : null}
                                <p className="line-clamp-2 text-xs text-foreground/75">{item.content}</p>
                            </div>
                            {item.tags.length > 0 ? (
                                <div className="flex flex-wrap gap-1">
                                    {item.tags.map((t) => <Tag key={t} className="m-0 text-[11px]">{t}</Tag>)}
                                </div>
                            ) : null}
                        </div>
                    ))}
                </div>
            )}
        </div>
    );
}
