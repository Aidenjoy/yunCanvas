import { useState } from "react";
import { useLocation, useParams } from "react-router";
import { Alert, Button, Input, Modal } from "antd";
import { Sparkles } from "lucide-react";
import { useCanvasStore } from "@/stores/canvas/use-canvas-store";
import {
    applyAgentDraftToCanvas,
    generateCanvasAgentDraft,
    type CanvasAgentDraft,
} from "./canvas-ai-tools-api";
import { yundashiToast } from "./yundashi-toast";

export function resolveActiveCanvasId(routeCanvasId?: string, pathname?: string, hash?: string): string {
    const trimmedRouteId = (routeCanvasId || "").trim();
    const effectivePath = pathname ?? (typeof window !== "undefined" ? window.location.pathname : "");
    const effectiveHash = hash ?? (typeof window !== "undefined" ? window.location.hash : "");

    // 1. 优先使用画布路由参数 (/canvas/:id) 或在 useCanvasStore 中匹配到的真实画布 ID
    if (trimmedRouteId) {
        if (effectivePath.startsWith("/canvas/")) {
            return trimmedRouteId;
        }
        const existsInStore = useCanvasStore.getState().projects.some((p) => p.id === trimmedRouteId);
        if (existsInStore) {
            return trimmedRouteId;
        }
    }

    // 2. 兜底从 pathname 或 hash 解析 /canvas/:id（不误把 /projects/:projectId 当作 canvasId）
    for (const candidate of [effectivePath, effectiveHash.replace(/^#/, "")]) {
        const match = candidate.match(/^\/canvas\/([^/?#]+)/);
        if (match?.[1]) {
            return decodeURIComponent(match[1]);
        }
    }
    return "";
}

export function YundashiAgentDraftButton() {
    const params = useParams<{ id?: string }>();
    const location = useLocation();
    const [open, setOpen] = useState(false);
    const [goal, setGoal] = useState("");
    const [draft, setDraft] = useState<CanvasAgentDraft | null>(null);
    const [generating, setGenerating] = useState(false);
    const [applying, setApplying] = useState(false);
    const [generateError, setGenerateError] = useState<string | null>(null);
    const [applyError, setApplyError] = useState<string | null>(null);

    const busy = generating || applying;

    const handleGenerate = async () => {
        if (busy || !goal.trim()) return;
        setGenerating(true);
        setGenerateError(null);
        setApplyError(null);
        try {
            const res = await generateCanvasAgentDraft(goal.trim());
            setDraft(res);
        } catch (err) {
            const msg = err instanceof Error ? err.message : "生成画布草案失败";
            setGenerateError(msg);
            yundashiToast.error(msg);
        } finally {
            setGenerating(false);
        }
    };

    const handleApply = async () => {
        if (busy || !draft) return;
        const canvasId = resolveActiveCanvasId(params.id, location.pathname, location.hash);
        if (!canvasId) {
            const msg = "未识别到当前画布，请先打开一个画布后再应用";
            setApplyError(msg);
            yundashiToast.error(msg);
            return;
        }
        setApplying(true);
        setApplyError(null);
        try {
            await applyAgentDraftToCanvas(canvasId, draft);
            yundashiToast.success("已应用画布草案到当前画布");
            setOpen(false);
        } catch (err) {
            const msg = err instanceof Error ? err.message : "应用画布草案失败";
            setApplyError(msg);
            yundashiToast.error(msg);
        } finally {
            setApplying(false);
        }
    };

    return (
        <>
            <Button size="middle" icon={<Sparkles className="size-3.5" />} onClick={() => setOpen(true)}>
                AI 生成画布草案
            </Button>
            <Modal
                title="AI 生成画布草案"
                open={open}
                onCancel={() => {
                    if (!applying) setOpen(false);
                }}
                footer={null}
                width={520}
                destroyOnHidden
            >
                <div className="flex flex-col gap-3 text-xs">
                    <Input.TextArea
                        rows={4}
                        placeholder="输入创作需求，AI 将生成完整画布节点与连线草案…"
                        value={goal}
                        onChange={(e) => {
                            setGoal(e.target.value);
                            if (generateError) setGenerateError(null);
                        }}
                    />
                    {generateError ? (
                        <Alert
                            type="error"
                            showIcon
                            message={generateError}
                            className="text-xs"
                        />
                    ) : null}
                    <Button
                        type="primary"
                        loading={generating}
                        disabled={busy || !goal.trim()}
                        onClick={() => void handleGenerate()}
                    >
                        {generating ? "正在生成草案…" : "生成草案"}
                    </Button>
                    {draft && (
                        <div className="flex flex-col gap-2 rounded border border-border bg-muted/20 p-2.5">
                            <div className="font-medium">
                                预览：{draft.nodes.length} 个节点 · {draft.connections.length} 条连线
                            </div>
                            <div className="max-h-40 space-y-1 overflow-y-auto">
                                {draft.nodes.map((n, idx) => (
                                    <div key={idx} className="rounded border border-border/60 bg-background px-2 py-1">
                                        <span className="mr-1.5 rounded bg-muted px-1 py-0.5 text-[10px]">{n.type}</span>
                                        <span className="font-medium">{n.title}</span>
                                    </div>
                                ))}
                            </div>
                            {applyError ? (
                                <Alert
                                    type="error"
                                    showIcon
                                    message={applyError}
                                    className="text-xs"
                                />
                            ) : null}
                            <Button type="primary" loading={applying} disabled={busy} onClick={() => void handleApply()}>
                                {applying ? "正在写入画布…" : "一键应用到画布"}
                            </Button>
                        </div>
                    )}
                </div>
            </Modal>
        </>
    );
}
