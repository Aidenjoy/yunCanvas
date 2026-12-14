import { useEffect, useRef, useState } from "react";
import { Button } from "antd";
import {
    correctEditSubtitles,
    createDefaultFilter,
    EDIT_FILTER_PRESETS,
    EDIT_TRANSITIONS,
    getEditProject,
    getEditRenderProgress,
    importVideoUrlToCanvas,
    MAX_DIRECTOR_UPLOAD_BYTES,
    saveEditProject,
    submitEditRender,
    uploadDirectorFile,
    type EditClip,
    type EditSubtitle,
    type EditTimeline,
} from "./director-edit-api";

export function DirectorEditPanel({
    canvasId,
    isOpen,
    initialTimeline,
    initialWarnings,
}: {
    canvasId: string;
    isOpen: boolean;
    initialTimeline?: EditTimeline;
    initialWarnings?: string[];
}) {
    const [episodeId, setEpisodeId] = useState<number>(0);
    const [projectId, setProjectId] = useState<number | null>(null);
    const [projectName, setProjectName] = useState("桌面端云剪辑工程");
    const [timeline, setTimeline] = useState<EditTimeline>(() =>
        initialTimeline ?? {
            clips: [],
            subtitles: [],
            audio: { bgmUrl: "", bgmVolume: 0.8, voiceVolume: 1 },
            stickers: [],
            aspectRatio: "",
        },
    );
    const [warnings, setWarnings] = useState<string[]>(() => initialWarnings ?? []);
    const [correctedSubs, setCorrectedSubs] = useState<EditSubtitle[] | null>(null);
    const [renderStatus, setRenderStatus] = useState<{
        rendering: boolean;
        pollPaused: boolean;
        progress: number;
        message: string;
        outputUrl?: string;
    }>({ rendering: false, pollPaused: false, progress: 0, message: "" });
    const [speedDrafts, setSpeedDrafts] = useState<Record<number, string>>({});
    const renderIdempotencyKeyRef = useRef<string | null>(null);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [notice, setNotice] = useState("");

    useEffect(() => {
        if (!initialTimeline) return;
        setTimeline(initialTimeline);
        setWarnings(initialWarnings ?? []);
    }, [initialTimeline, initialWarnings]);

    useEffect(() => {
        if (!isOpen || !renderStatus.rendering || renderStatus.pollPaused || projectId === null) return;
        let cancelled = false;
        let timerId: number | undefined;
        let failCount = 0;

        const poll = async () => {
            try {
                const prog = await getEditRenderProgress(projectId);
                if (cancelled) return;
                failCount = 0;
                const done = prog.stage === "done" || prog.progress >= 100;
                const failed = prog.stage === "failed" || prog.stage === "error";
                if (done) {
                    const proj = await getEditProject(episodeId);
                    if (cancelled) return;
                    renderIdempotencyKeyRef.current = null;
                    setRenderStatus({
                        rendering: false,
                        pollPaused: false,
                        progress: 100,
                        message: prog.message || "渲染完成",
                        outputUrl: proj.outputUrl,
                    });
                    return;
                }
                if (failed) {
                    renderIdempotencyKeyRef.current = null;
                    setRenderStatus({
                        rendering: false,
                        pollPaused: false,
                        progress: prog.progress,
                        message: prog.message || "渲染失败",
                    });
                    setError(prog.message || "云端渲染失败");
                    return;
                }
                setRenderStatus((prev) => ({
                    ...prev,
                    progress: prog.progress,
                    message: prog.message || "渲染中…",
                }));
                timerId = window.setTimeout(() => void poll(), 3500);
            } catch (err) {
                if (cancelled) return;
                failCount += 1;
                if (failCount >= 5) {
                    setRenderStatus((prev) => ({
                        ...prev,
                        pollPaused: true,
                        message: "进度查询暂时中断",
                    }));
                    setError(err instanceof Error ? err.message : "查询渲染进度失败，请点击「继续查询进度」");
                    return;
                }
                const delay = Math.min(15000, 3500 * Math.pow(1.5, failCount));
                timerId = window.setTimeout(() => void poll(), delay);
            }
        };

        timerId = window.setTimeout(() => void poll(), 3500);
        return () => {
            cancelled = true;
            if (timerId !== undefined) window.clearTimeout(timerId);
        };
    }, [isOpen, renderStatus.rendering, renderStatus.pollPaused, projectId, episodeId]);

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

    const updateClip = (idx: number, patch: Partial<EditClip>) => {
        setTimeline((prev) => ({
            ...prev,
            clips: prev.clips.map((c, i) => (i === idx ? { ...c, ...patch } : c)),
        }));
    };

    return (
        <div className="flex flex-col gap-2.5 text-xs">
            <div className="flex flex-wrap items-center gap-1.5">
                <button
                    type="button"
                    disabled={busy}
                    className="rounded border border-border px-2 py-1 hover:bg-muted disabled:opacity-50"
                    onClick={() =>
                        void runAction(async () => {
                            const proj = await getEditProject(episodeId);
                            setProjectId(proj.id || null);
                            if (proj.episodeId) setEpisodeId(proj.episodeId);
                            if (proj.name) setProjectName(proj.name);
                            if (proj.timeline) {
                                try {
                                    const parsed = JSON.parse(proj.timeline) as EditTimeline;
                                    if (parsed && Array.isArray(parsed.clips)) {
                                        setTimeline(parsed);
                                    }
                                } catch {
                                    // ignore invalid draft json
                                }
                            }
                            if (proj.outputUrl) {
                                setRenderStatus({
                                    rendering: false,
                                    pollPaused: false,
                                    progress: 100,
                                    message: "已有成片",
                                    outputUrl: proj.outputUrl,
                                });
                            }
                            setWarnings([]);
                            setNotice("已加载云端剪辑工程");
                        })
                    }
                >
                    加载云端工程
                </button>
                <label className="cursor-pointer rounded border border-border px-2 py-1 hover:bg-muted">
                    上传视频片段
                    <input
                        type="file"
                        accept="video/*"
                        className="hidden"
                        onChange={(e) => {
                            const file = e.target.files?.[0];
                            if (!file) return;
                            if (file.size > MAX_DIRECTOR_UPLOAD_BYTES) {
                                setError("上传文件大小不能超过 200MB");
                                return;
                            }
                            void runAction(async () => {
                                const res = await uploadDirectorFile(file);
                                setTimeline((prev) => ({
                                    ...prev,
                                    clips: [
                                        ...prev.clips,
                                        {
                                            storyboardId: 0,
                                            srcUrl: res.url,
                                            start: 0,
                                            end: 5,
                                            speed: 1,
                                            volume: 1,
                                            muted: false,
                                            transition: { type: "", duration: 0.5 },
                                            rotate: 0,
                                            flip: "",
                                            crop: null,
                                            filter: createDefaultFilter(),
                                        },
                                    ],
                                }));
                                setNotice(`已上传并添加片段：${file.name}`);
                            });
                        }}
                    />
                </label>
            </div>

            {warnings.length > 0 && (
                <div className="rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-amber-600">
                    {warnings.map((w, i) => (
                        <div key={i}>• {w}</div>
                    ))}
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

            <div className="max-h-48 space-y-2 overflow-y-auto rounded-md border border-border p-2">
                {timeline.clips.length === 0 ? (
                    <div className="py-4 text-center text-muted-foreground">暂无视频片段，请先上传视频片段或加载云端工程</div>
                ) : (
                    timeline.clips.map((clip, idx) => (
                        <div key={idx} className="space-y-1.5 rounded border border-border/60 bg-background p-2">
                            <div className="flex items-center justify-between">
                                <span className="font-medium">片段 #{idx + 1}</span>
                                <span className="max-w-[180px] truncate text-[10px] text-muted-foreground">
                                    {clip.srcUrl}
                                </span>
                            </div>
                            <div className="grid grid-cols-3 gap-1.5">
                                <label className="flex flex-col gap-0.5">
                                    <span className="text-[10px] text-muted-foreground">转场</span>
                                    <select
                                        className="rounded border border-border bg-background px-1 py-0.5"
                                        value={clip.transition.type}
                                        onChange={(e) =>
                                            updateClip(idx, {
                                                transition: { ...clip.transition, type: e.target.value },
                                            })
                                        }
                                    >
                                        {EDIT_TRANSITIONS.map((t) => (
                                            <option key={t || "none"} value={t}>
                                                {t || "无转场"}
                                            </option>
                                        ))}
                                    </select>
                                </label>
                                <label className="flex flex-col gap-0.5">
                                    <span className="text-[10px] text-muted-foreground">变速 (0.25-10)</span>
                                    <input
                                        type="text"
                                        inputMode="decimal"
                                        className="rounded border border-border bg-background px-1 py-0.5"
                                        value={speedDrafts[idx] ?? String(clip.speed)}
                                        onChange={(e) =>
                                            setSpeedDrafts((prev) => ({ ...prev, [idx]: e.target.value }))
                                        }
                                        onBlur={() => {
                                            const raw = speedDrafts[idx];
                                            const parsed = Number(raw);
                                            const clamped =
                                                Number.isFinite(parsed) && parsed > 0
                                                    ? Math.min(10, Math.max(0.25, parsed))
                                                    : clip.speed || 1;
                                            updateClip(idx, { speed: clamped });
                                            setSpeedDrafts((prev) => {
                                                const next = { ...prev };
                                                delete next[idx];
                                                return next;
                                            });
                                        }}
                                    />
                                </label>
                                <label className="flex flex-col gap-0.5">
                                    <span className="text-[10px] text-muted-foreground">滤镜预设</span>
                                    <select
                                        className="rounded border border-border bg-background px-1 py-0.5"
                                        value={clip.filter.preset}
                                        onChange={(e) =>
                                            updateClip(idx, {
                                                filter: { ...clip.filter, preset: e.target.value },
                                            })
                                        }
                                    >
                                        {EDIT_FILTER_PRESETS.map((p) => (
                                            <option key={p || "none"} value={p}>
                                                {p || "原色"}
                                            </option>
                                        ))}
                                    </select>
                                </label>
                            </div>
                            <div className="grid grid-cols-3 gap-1.5">
                                <label className="flex flex-col gap-0.5">
                                    <span className="text-[10px] text-muted-foreground">旋转</span>
                                    <select
                                        className="rounded border border-border bg-background px-1 py-0.5"
                                        value={clip.rotate}
                                        onChange={(e) => updateClip(idx, { rotate: Number(e.target.value) })}
                                    >
                                        {[0, 90, 180, 270].map((deg) => (
                                            <option key={deg} value={deg}>
                                                {deg}°
                                            </option>
                                        ))}
                                    </select>
                                </label>
                                <label className="flex flex-col gap-0.5">
                                    <span className="text-[10px] text-muted-foreground">翻转</span>
                                    <select
                                        className="rounded border border-border bg-background px-1 py-0.5"
                                        value={clip.flip}
                                        onChange={(e) => updateClip(idx, { flip: e.target.value })}
                                    >
                                        <option value="">无</option>
                                        <option value="h">水平</option>
                                        <option value="v">垂直</option>
                                        <option value="hv">双向</option>
                                    </select>
                                </label>
                                <label className="flex items-center gap-1 pt-3">
                                    <input
                                        type="checkbox"
                                        checked={clip.muted}
                                        onChange={(e) => updateClip(idx, { muted: e.target.checked })}
                                    />
                                    <span>静音</span>
                                </label>
                            </div>
                        </div>
                    ))
                )}
            </div>

            {timeline.subtitles.length > 0 && (
                <div className="flex flex-col gap-1.5 rounded-md border border-border bg-muted/20 p-2">
                    <div className="flex items-center justify-between">
                        <span className="font-medium">字幕 ({timeline.subtitles.length} 条)</span>
                        <button
                            type="button"
                            disabled={busy}
                            className="rounded border border-border px-2 py-0.5 hover:bg-muted"
                            onClick={() =>
                                void runAction(async () => {
                                    const res = await correctEditSubtitles({
                                        episodeId,
                                        subtitles: timeline.subtitles,
                                    });
                                    setCorrectedSubs(res.subtitles ?? []);
                                })
                            }
                        >
                            AI 字幕纠错
                        </button>
                    </div>
                    {correctedSubs && (
                        <div className="space-y-1 rounded border border-border bg-background p-1.5">
                            <div className="text-[10px] text-muted-foreground">纠错对比预览：</div>
                            {correctedSubs.slice(0, 3).map((sub, i) => (
                                <div key={i} className="truncate">
                                    {timeline.subtitles[i]?.text} → <strong>{sub.text}</strong>
                                </div>
                            ))}
                            <button
                                type="button"
                                className="rounded bg-primary px-2 py-0.5 text-primary-foreground"
                                onClick={() => {
                                    setTimeline((prev) => ({ ...prev, subtitles: correctedSubs }));
                                    setCorrectedSubs(null);
                                    setNotice("已应用 AI 纠错字幕");
                                }}
                            >
                                一键应用纠错结果
                            </button>
                        </div>
                    )}
                </div>
            )}

            <div className="flex items-center gap-2">
                <Button
                    type="primary"
                    block
                    loading={busy}
                    disabled={renderStatus.rendering || timeline.clips.length === 0}
                    onClick={() =>
                        void runAction(async () => {
                            const idemKey = renderIdempotencyKeyRef.current ?? crypto.randomUUID();
                            renderIdempotencyKeyRef.current = idemKey;
                            const saved = await saveEditProject({
                                episodeId,
                                name: projectName,
                                timeline,
                            });
                            if (saved.episodeId) setEpisodeId(saved.episodeId);
                            const renderRes = await submitEditRender(saved.episodeId || episodeId, idemKey);
                            if (!renderRes || typeof renderRes.projectId !== "number" || renderRes.projectId <= 0) {
                                renderIdempotencyKeyRef.current = null;
                                setRenderStatus({
                                    rendering: false,
                                    pollPaused: false,
                                    progress: 0,
                                    message: "",
                                });
                                throw new Error("云端渲染提交失败：未返回有效的剪辑工程 ID");
                            }
                            setProjectId(renderRes.projectId);
                            setRenderStatus({
                                rendering: true,
                                pollPaused: false,
                                progress: 10,
                                message: "已提交云端渲染…",
                            });
                        })
                    }
                >
                    {renderStatus.rendering
                        ? renderStatus.pollPaused
                            ? "进度查询已暂停（防重复提交保护中）"
                            : `云端渲染中 (${renderStatus.progress}%)…`
                        : "保存并提交云端渲染"}
                </Button>
                {renderStatus.pollPaused && (
                    <button
                        type="button"
                        className="rounded-md border border-border px-2.5 py-1.5 font-medium hover:bg-muted"
                        onClick={() => {
                            setError("");
                            setRenderStatus((prev) => ({ ...prev, pollPaused: false, message: "继续查询进度…" }));
                        }}
                    >
                        继续查询进度
                    </button>
                )}
            </div>

            {renderStatus.outputUrl && (
                <div className="flex items-center justify-between gap-2 rounded-md border border-emerald-500/40 bg-emerald-500/10 p-2">
                    <a
                        href={renderStatus.outputUrl}
                        target="_blank"
                        rel="noreferrer"
                        className="truncate text-emerald-700 underline"
                    >
                        成片已就绪（点击下载/预览）
                    </a>
                    <button
                        type="button"
                        disabled={busy}
                        className="shrink-0 rounded bg-primary px-2 py-1 text-primary-foreground"
                        onClick={() =>
                            void runAction(async () => {
                                await importVideoUrlToCanvas(canvasId, projectName, renderStatus.outputUrl!);
                                setNotice("已导入为当前画布视频节点");
                            })
                        }
                    >
                        导入画布视频节点
                    </button>
                </div>
            )}
        </div>
    );
}
