import { useState } from "react";
import { Alert, App, Button, Input, Modal } from "antd";
import { Sparkles } from "lucide-react";
import {
    applyAgentDraftToCanvas,
    generateCanvasAgentDraft,
    type CanvasAgentDraft,
} from "./canvas-ai-tools-api";

function extractCanvasIdFromLocation(): string {
    if (typeof window === "undefined") return "";
    const match = window.location.pathname.match(/^\/(?:canvas|projects)\/([^/]+)/);
    return match?.[1] ? decodeURIComponent(match[1]) : "";
}

export function YundashiAgentDraftButton() {
    const { message } = App.useApp();
    const [open, setOpen] = useState(false);
    const [goal, setGoal] = useState("");
    const [draft, setDraft] = useState<CanvasAgentDraft | null>(null);
    const [busy, setBusy] = useState(false);
    const [errorMsg, setErrorMsg] = useState<string | null>(null);

    const handleGenerate = async () => {
        if (busy || !goal.trim()) return;
        setBusy(true);
        setErrorMsg(null);
        try {
            const res = await generateCanvasAgentDraft(goal.trim());
            setDraft(res);
        } catch (err) {
            const msg = err instanceof Error ? err.message : "生成画布草案失败";
            setErrorMsg(msg);
            message.error(msg);
        } finally {
            setBusy(false);
        }
    };

    const handleApply = async () => {
        const canvasId = extractCanvasIdFromLocation();
        if (busy || !canvasId || !draft) return;
        setBusy(true);
        setErrorMsg(null);
        try {
            await applyAgentDraftToCanvas(canvasId, draft);
            message.success("已应用画布草案到当前画布");
            setOpen(false);
        } catch (err) {
            const msg = err instanceof Error ? err.message : "应用画布草案失败";
            setErrorMsg(msg);
            message.error(msg);
        } finally {
            setBusy(false);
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
                onCancel={() => setOpen(false)}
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
                            if (errorMsg) setErrorMsg(null);
                        }}
                    />
                    {errorMsg ? (
                        <Alert
                            type="error"
                            showIcon
                            message={errorMsg}
                            className="text-xs"
                        />
                    ) : null}
                    <Button
                        type="primary"
                        loading={busy}
                        disabled={busy || !goal.trim()}
                        onClick={() => void handleGenerate()}
                    >
                        {busy ? "正在生成草案…" : "生成草案"}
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
                            <Button type="primary" loading={busy} disabled={busy} onClick={() => void handleApply()}>
                                一键应用到画布
                            </Button>
                        </div>
                    )}
                </div>
            </Modal>
        </>
    );
}
