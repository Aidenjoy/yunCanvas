import { useCallback, useEffect, useRef, useState } from "react";
import {
    createDirectorEpisode,
    createDirectorProject,
    extractEpisodeEntities,
    generateStoryboardImage,
    generateStoryboardPrompt,
    generateStoryboardVideo,
    getEpisodePipeline,
    listDirectorEpisodes,
    listDirectorProjects,
    listDirectorStoryboards,
    rewriteEpisode,
    splitEpisodeStoryboards,
    syncDirectorEpisodeToCanvas,
    type DirectorEpisode,
    type DirectorProject,
    type DirectorStoryboard,
    type PipelineStep,
} from "./director-pipeline-api";

export function DirectorPipelinePanel({ canvasId, isOpen }: { canvasId: string; isOpen: boolean }) {
    const [projects, setProjects] = useState<DirectorProject[]>([]);
    const [selectedProjectId, setSelectedProjectId] = useState<number | null>(null);
    const [episodes, setEpisodes] = useState<DirectorEpisode[]>([]);
    const [selectedEpisodeId, setSelectedEpisodeId] = useState<number | null>(null);
    const [steps, setSteps] = useState<PipelineStep[]>([]);
    const [storyboards, setStoryboards] = useState<DirectorStoryboard[]>([]);
    const [busy, setBusy] = useState(false);
    const [submittingShots, setSubmittingShots] = useState<Record<string, boolean>>({});
    const shotActionKeysRef = useRef<Record<string, string>>({});
    const episodeReqSeqRef = useRef(0);
    const [error, setError] = useState("");
    const [notice, setNotice] = useState("");

    // Quick create state
    const [showCreate, setShowCreate] = useState(false);
    const [newTitle, setNewTitle] = useState("");
    const [newContent, setNewContent] = useState("");

    const refreshProjects = useCallback(async () => {
        try {
            const res = await listDirectorProjects();
            const list = res.list ?? [];
            setProjects(list);
            if (list.length > 0 && selectedProjectId === null) {
                setSelectedProjectId(list[0].id);
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : "加载项目列表失败");
        }
    }, [selectedProjectId]);

    useEffect(() => {
        if (!isOpen) return;
        void refreshProjects();
    }, [isOpen, refreshProjects]);

    useEffect(() => {
        if (!isOpen || selectedProjectId === null) return;
        const seq = ++episodeReqSeqRef.current;
        void listDirectorEpisodes(selectedProjectId)
            .then((res) => {
                if (seq !== episodeReqSeqRef.current) return;
                const list = res.list ?? [];
                setEpisodes(list);
                setSelectedEpisodeId(list[0]?.id ?? null);
            })
            .catch((err) => {
                if (seq !== episodeReqSeqRef.current) return;
                setError(err instanceof Error ? err.message : "加载分集失败");
            });
    }, [isOpen, selectedProjectId]);

    const refreshPipelineAndShots = useCallback(async (epId: number) => {
        try {
            const [pipeRes, sbRes] = await Promise.all([
                getEpisodePipeline(epId),
                listDirectorStoryboards(epId),
            ]);
            setSteps(pipeRes.steps ?? []);
            setStoryboards(sbRes.list ?? []);
        } catch (err) {
            setError(err instanceof Error ? err.message : "读取流水线状态失败");
        }
    }, []);

    useEffect(() => {
        if (!isOpen || selectedEpisodeId === null) return;
        void refreshPipelineAndShots(selectedEpisodeId);
    }, [isOpen, selectedEpisodeId, refreshPipelineAndShots]);

    const anyRunning = steps.some((s) => s.running);
    useEffect(() => {
        if (!isOpen || selectedEpisodeId === null || !anyRunning) return;
        let cancelled = false;
        let timerId: number | undefined;
        const schedule = () => {
            timerId = window.setTimeout(() => {
                void refreshPipelineAndShots(selectedEpisodeId).finally(() => {
                    if (!cancelled) schedule();
                });
            }, 4000);
        };
        schedule();
        return () => {
            cancelled = true;
            if (timerId !== undefined) window.clearTimeout(timerId);
        };
    }, [isOpen, selectedEpisodeId, anyRunning, refreshPipelineAndShots]);

    const runAction = async (fn: () => Promise<void>) => {
        setBusy(true);
        setError("");
        setNotice("");
        try {
            await fn();
        } catch (err) {
            setError(err instanceof Error ? err.message : "操作失败");
        } finally {
            setBusy(false);
        }
    };

    const currentEpisode = episodes.find((e) => e.id === selectedEpisodeId);

    return (
        <div className="flex flex-col gap-2.5 text-xs">
            <div className="flex items-center gap-1.5">
                <select
                    className="flex-1 rounded-md border border-border bg-background px-2 py-1"
                    value={selectedProjectId ?? ""}
                    onChange={(e) => setSelectedProjectId(e.target.value ? Number(e.target.value) : null)}
                >
                    <option value="">选择项目…</option>
                    {projects.map((p) => (
                        <option key={p.id} value={p.id}>
                            {p.title}
                        </option>
                    ))}
                </select>
                <select
                    className="flex-1 rounded-md border border-border bg-background px-2 py-1"
                    value={selectedEpisodeId ?? ""}
                    onChange={(e) => setSelectedEpisodeId(e.target.value ? Number(e.target.value) : null)}
                >
                    <option value="">选择分集…</option>
                    {episodes.map((ep) => (
                        <option key={ep.id} value={ep.id}>
                            第{ep.episodeNumber}集 · {ep.title}
                        </option>
                    ))}
                </select>
                <button
                    type="button"
                    className="rounded border border-border px-2 py-1 hover:bg-muted"
                    onClick={() => setShowCreate((v) => !v)}
                >
                    {showCreate ? "取消" : "+ 新建"}
                </button>
            </div>

            {showCreate && (
                <div className="flex flex-col gap-1.5 rounded-md border border-border bg-muted/30 p-2">
                    <input
                        className="rounded border border-border bg-background px-2 py-1"
                        placeholder="项目/分集标题"
                        value={newTitle}
                        onChange={(e) => setNewTitle(e.target.value)}
                    />
                    <textarea
                        className="min-h-[60px] rounded border border-border bg-background p-1.5"
                        placeholder="录入原始剧本或故事大纲…"
                        value={newContent}
                        onChange={(e) => setNewContent(e.target.value)}
                    />
                    <button
                        type="button"
                        disabled={busy || !newTitle.trim() || !newContent.trim()}
                        className="rounded bg-primary px-2.5 py-1 text-primary-foreground disabled:opacity-50"
                        onClick={() =>
                            void runAction(async () => {
                                let pid = selectedProjectId;
                                if (pid === null) {
                                    const proj = await createDirectorProject(newTitle.trim());
                                    pid = proj.id;
                                    setSelectedProjectId(pid);
                                }
                                const ep = await createDirectorEpisode({
                                    projectId: pid,
                                    episodeNumber: episodes.length + 1,
                                    title: newTitle.trim(),
                                    content: newContent.trim(),
                                });
                                setShowCreate(false);
                                setNewTitle("");
                                setNewContent("");
                                await refreshProjects();
                                setSelectedEpisodeId(ep.id);
                                setNotice("已创建分集");
                            })
                        }
                    >
                        保存并进入流水线
                    </button>
                </div>
            )}

            {error && (
                <div className="rounded-md border border-destructive/40 bg-destructive/10 px-2.5 py-1.5 text-destructive">
                    {error}
                </div>
            )}
            {notice && (
                <div className="rounded-md border border-emerald-500/40 bg-emerald-500/10 px-2.5 py-1.5 text-emerald-600">
                    {notice}
                </div>
            )}

            {selectedEpisodeId !== null && (
                <>
                    <div className="grid grid-cols-2 gap-1 rounded-md border border-border bg-muted/20 p-2">
                        {steps.map((s) => (
                            <div key={s.key} className="flex items-center justify-between rounded bg-background px-2 py-1">
                                <span className="truncate">{s.name}</span>
                                <span
                                    className={
                                        s.taskError
                                            ? "text-destructive"
                                            : s.running
                                              ? "text-amber-500"
                                              : s.done
                                                ? "text-emerald-600"
                                                : "text-muted-foreground"
                                    }
                                    title={s.taskError || ""}
                                >
                                    {s.running ? "执行中" : `${s.finished}/${s.total}`}
                                </span>
                            </div>
                        ))}
                    </div>

                    <div className="flex flex-wrap gap-1.5">
                        <button
                            type="button"
                            disabled={busy}
                            className="rounded border border-border px-2 py-1 hover:bg-muted disabled:opacity-50"
                            onClick={() =>
                                void runAction(async () => {
                                    await rewriteEpisode(selectedEpisodeId);
                                    await refreshPipelineAndShots(selectedEpisodeId);
                                    setNotice("已触发 AI 改写");
                                })
                            }
                        >
                            AI 改写
                        </button>
                        <button
                            type="button"
                            disabled={busy}
                            className="rounded border border-border px-2 py-1 hover:bg-muted disabled:opacity-50"
                            onClick={() =>
                                void runAction(async () => {
                                    await extractEpisodeEntities(selectedEpisodeId);
                                    await refreshPipelineAndShots(selectedEpisodeId);
                                    setNotice("已触发提取角色/场景/道具");
                                })
                            }
                        >
                            提取角色/场景/道具
                        </button>
                        <button
                            type="button"
                            disabled={busy}
                            className="rounded border border-border px-2 py-1 hover:bg-muted disabled:opacity-50"
                            onClick={() =>
                                void runAction(async () => {
                                    await splitEpisodeStoryboards(selectedEpisodeId);
                                    await refreshPipelineAndShots(selectedEpisodeId);
                                    setNotice("已触发 AI 拆分镜");
                                })
                            }
                        >
                            AI 拆分镜
                        </button>
                        <button
                            type="button"
                            disabled={busy || storyboards.length === 0}
                            className="ml-auto rounded bg-primary px-2.5 py-1 text-primary-foreground disabled:opacity-50"
                            onClick={() =>
                                void runAction(async () => {
                                    await syncDirectorEpisodeToCanvas(
                                        canvasId,
                                        currentEpisode?.title ?? "云导演分镜",
                                        storyboards,
                                    );
                                    setNotice(`已同步 ${storyboards.length} 条分镜到当前画布`);
                                })
                            }
                        >
                            一键同步到当前画布
                        </button>
                    </div>

                    {storyboards.length > 0 && (
                        <div className="max-h-44 space-y-1.5 overflow-y-auto rounded-md border border-border p-1.5">
                            {storyboards.map((sb) => (
                                <div key={sb.id} className="rounded border border-border/60 bg-background p-1.5">
                                    <div className="flex items-center justify-between gap-2">
                                        <span className="font-medium">
                                            #{sb.storyboardNumber} {sb.title || "未命名镜头"} ({sb.duration || 5}s)
                                        </span>
                                        <span className="text-[10px] text-muted-foreground">{sb.status || "pending"}</span>
                                    </div>
                                    <div className="mt-1 flex gap-1">
                                        <button
                                            type="button"
                                            disabled={busy}
                                            className="rounded border border-border px-1.5 py-0.5 text-[10px] hover:bg-muted"
                                            onClick={() =>
                                                void runAction(async () => {
                                                    await generateStoryboardPrompt(sb.id);
                                                    await refreshPipelineAndShots(selectedEpisodeId);
                                                })
                                            }
                                        >
                                            提示词
                                        </button>
                                        <button
                                            type="button"
                                            disabled={
                                                busy ||
                                                submittingShots[`img:${sb.id}`] ||
                                                sb.status === "generating" ||
                                                sb.status === "running"
                                            }
                                            className="rounded border border-border px-1.5 py-0.5 text-[10px] hover:bg-muted disabled:opacity-50"
                                            onClick={() => {
                                                const keyName = `img:${sb.id}`;
                                                const idemKey =
                                                    shotActionKeysRef.current[keyName] ?? crypto.randomUUID();
                                                shotActionKeysRef.current[keyName] = idemKey;
                                                setSubmittingShots((prev) => ({ ...prev, [keyName]: true }));
                                                void runAction(async () => {
                                                    try {
                                                        await generateStoryboardImage(sb.id, idemKey);
                                                        delete shotActionKeysRef.current[keyName];
                                                        await refreshPipelineAndShots(selectedEpisodeId);
                                                    } finally {
                                                        setSubmittingShots((prev) => {
                                                            const next = { ...prev };
                                                            delete next[keyName];
                                                            return next;
                                                        });
                                                    }
                                                });
                                            }}
                                        >
                                            {submittingShots[`img:${sb.id}`] ? "提交中…" : "出图"}
                                        </button>
                                        <button
                                            type="button"
                                            disabled={
                                                busy ||
                                                submittingShots[`vid:${sb.id}`] ||
                                                sb.status === "generating" ||
                                                sb.status === "running"
                                            }
                                            className="rounded border border-border px-1.5 py-0.5 text-[10px] hover:bg-muted disabled:opacity-50"
                                            onClick={() => {
                                                const keyName = `vid:${sb.id}`;
                                                const idemKey =
                                                    shotActionKeysRef.current[keyName] ?? crypto.randomUUID();
                                                shotActionKeysRef.current[keyName] = idemKey;
                                                setSubmittingShots((prev) => ({ ...prev, [keyName]: true }));
                                                void runAction(async () => {
                                                    try {
                                                        await generateStoryboardVideo(sb.id, idemKey);
                                                        delete shotActionKeysRef.current[keyName];
                                                        await refreshPipelineAndShots(selectedEpisodeId);
                                                    } finally {
                                                        setSubmittingShots((prev) => {
                                                            const next = { ...prev };
                                                            delete next[keyName];
                                                            return next;
                                                        });
                                                    }
                                                });
                                            }}
                                        >
                                            {submittingShots[`vid:${sb.id}`] ? "提交中…" : "出视频"}
                                        </button>
                                    </div>
                                </div>
                            ))}
                        </div>
                    )}
                </>
            )}
        </div>
    );
}
