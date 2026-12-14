import { useState } from "react";
import { App, Button, Dropdown, Input, InputNumber, Modal, Select } from "antd";
import { Clapperboard, Sparkles } from "lucide-react";
import type { StoryboardRow } from "@/types/canvas";
import {
    mapShotsToStoryboardRows,
    splitCanvasScript,
    type CanvasScriptShot,
} from "./canvas-ai-tools-api";
import {
    listDirectorEpisodes,
    listDirectorProjects,
    listDirectorStoryboards,
    mapDirectorStoryboardsToRows,
    type DirectorEpisode,
    type DirectorProject,
    type DirectorStoryboard,
} from "./director-pipeline-api";

export function YundashiScriptToolsMenu({
    rows,
    disabled,
    onUpdateRows,
}: {
    rows: StoryboardRow[];
    disabled?: boolean;
    onUpdateRows: (nextRows: StoryboardRow[]) => void;
}) {
    const { message } = App.useApp();

    // Split modal state
    const [splitOpen, setSplitOpen] = useState(false);
    const [scriptText, setScriptText] = useState("");
    const [totalDuration, setTotalDuration] = useState<number | null>(null);
    const [perShotDuration, setPerShotDuration] = useState<number | null>(null);
    const [shots, setShots] = useState<CanvasScriptShot[]>([]);
    const [busy, setBusy] = useState(false);

    // Import director storyboards modal state
    const [importOpen, setImportOpen] = useState(false);
    const [projects, setProjects] = useState<DirectorProject[]>([]);
    const [episodes, setEpisodes] = useState<DirectorEpisode[]>([]);
    const [selectedProjectId, setSelectedProjectId] = useState<number | undefined>(undefined);
    const [selectedEpisodeId, setSelectedEpisodeId] = useState<number | undefined>(undefined);
    const [directorShots, setDirectorShots] = useState<DirectorStoryboard[]>([]);

    const applyRows = (newRows: StoryboardRow[], mode: "append" | "replace") => {
        if (mode === "replace") {
            onUpdateRows(newRows);
        } else {
            const baseNum = rows.reduce((max, r) => Math.max(max, r.shotNumber || 0), 0);
            const appended = newRows.map((r, idx) => ({ ...r, shotNumber: baseNum + idx + 1 }));
            onUpdateRows([...rows, ...appended]);
        }
        message.success(`已${mode === "replace" ? "替换" : "追加"} ${newRows.length} 条分镜`);
    };

    const openImportModal = async () => {
        setImportOpen(true);
        setBusy(true);
        try {
            const res = await listDirectorProjects();
            const list = res.list ?? [];
            setProjects(list);
            if (list[0]) {
                setSelectedProjectId(list[0].id);
                const epRes = await listDirectorEpisodes(list[0].id);
                const eps = epRes.list ?? [];
                setEpisodes(eps);
                if (eps[0]) {
                    setSelectedEpisodeId(eps[0].id);
                    const sbRes = await listDirectorStoryboards(eps[0].id);
                    setDirectorShots(sbRes.list ?? []);
                }
            }
        } catch (err) {
            message.error(err instanceof Error ? err.message : "加载云导演分镜失败");
        } finally {
            setBusy(false);
        }
    };

    return (
        <>
            <Dropdown
                disabled={disabled}
                trigger={["click"]}
                menu={{
                    items: [
                        {
                            key: "split",
                            icon: <Sparkles className="size-3.5" />,
                            label: "AI 剧本快拆",
                            onClick: () => setSplitOpen(true),
                        },
                        {
                            key: "import-director",
                            icon: <Clapperboard className="size-3.5" />,
                            label: "导入云导演分镜",
                            onClick: () => void openImportModal(),
                        },
                    ],
                }}
            >
                <Button disabled={disabled} icon={<Sparkles className="size-3.5" />}>
                    AI 分镜工具
                </Button>
            </Dropdown>

            <Modal
                title="AI 剧本快拆"
                open={splitOpen}
                onCancel={() => setSplitOpen(false)}
                footer={null}
                width={560}
                destroyOnHidden
            >
                <div className="flex flex-col gap-3 text-xs">
                    <Input.TextArea
                        rows={4}
                        placeholder="输入剧本或剧情描述，自动拆分为连续分镜…"
                        value={scriptText}
                        onChange={(e) => setScriptText(e.target.value)}
                    />
                    <div className="flex items-center gap-2">
                        <InputNumber
                            min={0}
                            max={3600}
                            placeholder="总时长(秒, 可选)"
                            value={totalDuration}
                            onChange={(v) => setTotalDuration(v)}
                            className="flex-1"
                        />
                        <InputNumber
                            min={0}
                            max={15}
                            placeholder="单镜时长(秒, 可选)"
                            value={perShotDuration}
                            onChange={(v) => setPerShotDuration(v)}
                            className="flex-1"
                        />
                    </div>
                    <Button
                        type="primary"
                        loading={busy}
                        disabled={!scriptText.trim()}
                        onClick={() => {
                            setBusy(true);
                            void splitCanvasScript({
                                script: scriptText.trim(),
                                ...(totalDuration ? { totalDuration } : {}),
                                ...(perShotDuration ? { perShotDuration } : {}),
                            })
                                .then((res) => setShots(res.shots ?? []))
                                .catch((err) => message.error(err instanceof Error ? err.message : "拆分失败"))
                                .finally(() => setBusy(false));
                        }}
                    >
                        拆分为分镜
                    </Button>
                    {shots.length > 0 && (
                        <div className="flex flex-col gap-2 rounded border border-border bg-muted/20 p-2.5">
                            <div className="font-medium">预览：{shots.length} 个镜头</div>
                            <div className="max-h-40 space-y-1 overflow-y-auto">
                                {shots.map((s, idx) => (
                                    <div key={idx} className="rounded border border-border/60 bg-background p-1.5">
                                        <div className="font-medium">
                                            #{idx + 1} {s.title} ({s.duration}s)
                                        </div>
                                        <div className="text-muted-foreground">{s.description}</div>
                                    </div>
                                ))}
                            </div>
                            <div className="flex justify-end gap-2">
                                <Button
                                    onClick={() => {
                                        applyRows(mapShotsToStoryboardRows(shots), "append");
                                        setSplitOpen(false);
                                    }}
                                >
                                    追加到末尾
                                </Button>
                                <Button
                                    type="primary"
                                    onClick={() => {
                                        applyRows(mapShotsToStoryboardRows(shots), "replace");
                                        setSplitOpen(false);
                                    }}
                                >
                                    替换当前行
                                </Button>
                            </div>
                        </div>
                    )}
                </div>
            </Modal>

            <Modal
                title="导入云导演分镜"
                open={importOpen}
                onCancel={() => setImportOpen(false)}
                footer={null}
                width={540}
                destroyOnHidden
            >
                <div className="flex flex-col gap-3 text-xs">
                    <div className="grid grid-cols-2 gap-2">
                        <Select
                            placeholder="选择项目"
                            value={selectedProjectId}
                            options={projects.map((p) => ({ label: p.title, value: p.id }))}
                            onChange={(pid) => {
                                setSelectedProjectId(pid);
                                setBusy(true);
                                void listDirectorEpisodes(pid)
                                    .then(async (res) => {
                                        const eps = res.list ?? [];
                                        setEpisodes(eps);
                                        const firstEp = eps[0]?.id;
                                        setSelectedEpisodeId(firstEp);
                                        if (firstEp) {
                                            const sbRes = await listDirectorStoryboards(firstEp);
                                            setDirectorShots(sbRes.list ?? []);
                                        } else {
                                            setDirectorShots([]);
                                        }
                                    })
                                    .finally(() => setBusy(false));
                            }}
                        />
                        <Select
                            placeholder="选择分集"
                            value={selectedEpisodeId}
                            options={episodes.map((e) => ({ label: `第${e.episodeNumber}集 · ${e.title}`, value: e.id }))}
                            onChange={(epId) => {
                                setSelectedEpisodeId(epId);
                                setBusy(true);
                                void listDirectorStoryboards(epId)
                                    .then((res) => setDirectorShots(res.list ?? []))
                                    .finally(() => setBusy(false));
                            }}
                        />
                    </div>
                    <div className="text-muted-foreground">
                        {busy ? "加载中…" : `当前分集共 ${directorShots.length} 条分镜`}
                    </div>
                    {directorShots.length > 0 && (
                        <div className="flex justify-end gap-2">
                            <Button
                                onClick={() => {
                                    applyRows(mapDirectorStoryboardsToRows(directorShots), "append");
                                    setImportOpen(false);
                                }}
                            >
                                追加到末尾
                            </Button>
                            <Button
                                type="primary"
                                onClick={() => {
                                    applyRows(mapDirectorStoryboardsToRows(directorShots), "replace");
                                    setImportOpen(false);
                                }}
                            >
                                替换当前行
                            </Button>
                        </div>
                    )}
                </div>
            </Modal>
        </>
    );
}
