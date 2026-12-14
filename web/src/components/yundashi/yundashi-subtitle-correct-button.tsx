import { useState } from "react";
import { App, Button, Modal } from "antd";
import { Sparkles } from "lucide-react";
import type { SrtEntry } from "@/types/timeline";
import { correctEditSubtitles, type EditSubtitle } from "./director-edit-api";

export function YundashiSubtitleCorrectButton({
    entries,
    disabled,
    onApply,
}: {
    entries: SrtEntry[];
    disabled?: boolean;
    onApply: (nextEntries: SrtEntry[]) => void;
}) {
    const { message } = App.useApp();
    const [loading, setLoading] = useState(false);
    const [previewOpen, setPreviewOpen] = useState(false);
    const [corrected, setCorrected] = useState<EditSubtitle[]>([]);

    const handleCorrect = async () => {
        if (entries.length === 0) return;
        setLoading(true);
        try {
            const payload: EditSubtitle[] = entries.map((e) => ({
                text: e.text,
                start: e.startMs / 1000,
                end: e.endMs / 1000,
                style: {
                    fontFamily: "PingFang SC",
                    fontSize: 18,
                    color: "#ffffff",
                    position: "bottom",
                    animation: "",
                },
            }));
            const res = await correctEditSubtitles({ subtitles: payload });
            setCorrected(res.subtitles ?? []);
            setPreviewOpen(true);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "AI 字幕纠错失败");
        } finally {
            setLoading(false);
        }
    };

    const handleConfirm = () => {
        const nextEntries = entries.map((entry, idx) => ({
            ...entry,
            text: corrected[idx]?.text?.trim() || entry.text,
        }));
        onApply(nextEntries);
        setPreviewOpen(false);
        message.success("已应用 AI 字幕纠错结果");
    };

    return (
        <>
            <Button
                size="small"
                icon={<Sparkles className="size-3.5" />}
                loading={loading}
                disabled={disabled || entries.length === 0}
                onClick={() => void handleCorrect()}
            >
                AI 字幕纠错
            </Button>
            <Modal
                title="AI 字幕纠错预览"
                open={previewOpen}
                onCancel={() => setPreviewOpen(false)}
                onOk={handleConfirm}
                okText="应用纠错结果"
                cancelText="取消"
                width={560}
            >
                <div className="max-h-72 space-y-2 overflow-y-auto text-xs">
                    {entries.map((entry, idx) => {
                        const nextText = corrected[idx]?.text?.trim() || entry.text;
                        const changed = nextText !== entry.text;
                        return (
                            <div
                                key={entry.index ?? idx}
                                className={`rounded border p-2 ${changed ? "border-primary/40 bg-primary/5" : "border-border/60"}`}
                            >
                                <div className="text-muted-foreground">#{idx + 1} 原文：{entry.text}</div>
                                {changed ? (
                                    <div className="mt-1 font-medium text-foreground">纠错：{nextText}</div>
                                ) : (
                                    <div className="mt-0.5 text-[11px] text-muted-foreground">（无需修改）</div>
                                )}
                            </div>
                        );
                    })}
                </div>
            </Modal>
        </>
    );
}
