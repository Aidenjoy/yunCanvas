import { executeWorkspaceOperation } from "@/services/api/operations";
import { http } from "@/services/api/request";
import type { TimelineProject } from "@/types/timeline";

export const EDIT_TRANSITIONS = [
    "",
    "fade",
    "fadeblack",
    "fadewhite",
    "dissolve",
    "wipeleft",
    "wiperight",
    "slideup",
    "slidedown",
] as const;

export const EDIT_FILTER_PRESETS = ["", "vivid", "soft", "film", "bw", "warm", "cool"] as const;

export type EditTransition = {
    type: string;
    duration: number;
};

export type EditCrop = {
    x: number;
    y: number;
    w: number;
    h: number;
};

export type EditFilter = {
    brightness: number;
    contrast: number;
    saturation: number;
    temperature: number;
    preset: string;
    sharpen: boolean;
};

export type EditClip = {
    storyboardId: number;
    srcUrl: string;
    start: number;
    end: number;
    speed: number;
    volume: number;
    muted: boolean;
    transition: EditTransition;
    rotate: number;
    flip: string;
    crop: EditCrop | null;
    filter: EditFilter;
};

export type EditSubtitle = {
    text: string;
    start: number;
    end: number;
    style: {
        fontFamily: string;
        fontSize: number;
        color: string;
        position: string;
        animation: string;
    };
};

export type EditAudio = {
    bgmUrl: string;
    bgmVolume: number;
    voiceVolume: number;
};

export type EditSticker = {
    url: string;
    x: number;
    y: number;
    width: number;
    start: number;
    end: number;
};

export type EditTimeline = {
    clips: EditClip[];
    subtitles: EditSubtitle[];
    audio: EditAudio;
    stickers: EditSticker[];
    aspectRatio: string;
};

export type EditProject = {
    id: number;
    episodeId: number;
    name: string;
    timeline: string;
    status: string;
    outputUrl?: string;
    errorMsg?: string;
    progress?: number;
};

export type EditRenderProgress = {
    stage: string;
    progress: number;
    message: string;
};

export function createDefaultFilter(): EditFilter {
    return {
        brightness: 0,
        contrast: 1,
        saturation: 1,
        temperature: 0,
        preset: "",
        sharpen: false,
    };
}

export function convertTimelineProjectToEditTimeline(project: TimelineProject): {
    timeline: EditTimeline;
    warnings: string[];
} {
    const warnings: string[] = [];
    const videoTracks = project.tracks.filter((t) => t.kind === "video");
    const audioTracks = project.tracks.filter((t) => t.kind === "audio");
    if (videoTracks.length > 1) {
        warnings.push(`检测到 ${videoTracks.length} 条视频轨，云端剪辑仅支持单主视频轨顺序拼接，已按时间顺序展平。`);
    }
    if (audioTracks.length > 1) {
        warnings.push(`检测到 ${audioTracks.length} 条音频轨，云端剪辑仅支持 1 条背景音乐轨，已选取首条音频。`);
    }

    const videoClips = project.clips
        .filter((c) => c.kind === "video")
        .sort((a, b) => a.startMs - b.startMs);

    const clips: EditClip[] = videoClips.map((c) => {
        const start = Math.max(0, (c.sourceStartMs ?? 0) / 1000);
        const dur = Math.max(0.1, c.durationMs / 1000);
        return {
            storyboardId: 0,
            srcUrl: c.directMedia?.url ?? "",
            start,
            end: start + dur,
            speed: 1,
            volume: typeof c.volume === "number" ? c.volume : 1,
            muted: false,
            transition: { type: "", duration: 0.5 },
            rotate: 0,
            flip: "",
            crop: null,
            filter: createDefaultFilter(),
        };
    });

    const audioClip = project.clips.find((c) => c.kind === "audio");
    const audio: EditAudio = {
        bgmUrl: audioClip?.directMedia?.url ?? "",
        bgmVolume: typeof audioClip?.volume === "number" ? audioClip.volume : 0.8,
        voiceVolume: 1,
    };

    const subtitleClips = project.clips.filter((c) => c.kind === "subtitle");
    const subtitles: EditSubtitle[] = subtitleClips.map((c) => ({
        text: c.text ?? "",
        start: Math.max(0, c.startMs / 1000),
        end: Math.max(0.1, (c.startMs + c.durationMs) / 1000),
        style: {
            fontFamily: "PingFang SC",
            fontSize: 18,
            color: "#ffffff",
            position: "bottom",
            animation: "",
        },
    }));

    const textStickers = project.clips.filter((c) => c.kind === "text");
    if (textStickers.length > 0) {
        warnings.push(`检测到 ${textStickers.length} 个纯文本贴纸片段，云端渲染暂不支持独立文本贴纸，已忽略。`);
    }

    const imageClips = project.clips.filter((c) => c.kind === "image" && c.directMedia?.url);
    const stickers: EditSticker[] = imageClips.map((c) => ({
        url: c.directMedia?.url ?? "",
        x: 40,
        y: 40,
        width: 240,
        start: Math.max(0, c.startMs / 1000),
        end: Math.max(0.1, (c.startMs + c.durationMs) / 1000),
    }));

    return {
        timeline: {
            clips,
            subtitles,
            audio,
            stickers,
            aspectRatio: "",
        },
        warnings,
    };
}

export const MAX_DIRECTOR_UPLOAD_BYTES = 200 * 1024 * 1024; // 200MB

export async function uploadDirectorFile(file: File, projectId?: number): Promise<{ url: string }> {
    if (file.size > MAX_DIRECTOR_UPLOAD_BYTES) {
        throw new Error("上传文件大小不能超过 200MB");
    }
    const form = new FormData();
    form.append("file", file);
    if (projectId && projectId > 0) {
        form.append("projectId", String(projectId));
    }
    return http.post<{ url: string }>("/yundashi/director/upload", form);
}

export async function getEditProject(episodeId?: number): Promise<EditProject> {
    const qs = episodeId && episodeId > 0 ? `?episodeId=${episodeId}` : "";
    return http.get<EditProject>(`/yundashi/director/edit/project${qs}`);
}

export async function saveEditProject(input: {
    episodeId?: number;
    name: string;
    timeline: EditTimeline;
}): Promise<EditProject> {
    return http.put<EditProject>("/yundashi/director/edit/project", {
        episodeId: input.episodeId ?? 0,
        name: input.name,
        timeline: JSON.stringify(input.timeline),
    });
}

export async function submitEditRender(episodeId?: number, idempotencyKey?: string): Promise<{ projectId: number }> {
    return http.post<{ projectId: number }>(
        "/yundashi/director/edit/render",
        { episodeId: episodeId ?? 0 },
        idempotencyKey ? { headers: { "Idempotency-Key": idempotencyKey } } : undefined,
    );
}

export async function getEditRenderProgress(projectId: number): Promise<EditRenderProgress> {
    return http.get<EditRenderProgress>(`/yundashi/director/edit/renderProgress?projectId=${projectId}`);
}

export async function correctEditSubtitles(input: {
    episodeId?: number;
    subtitles: EditSubtitle[];
}): Promise<{ subtitles: EditSubtitle[] }> {
    return http.post<{ subtitles: EditSubtitle[] }>("/yundashi/director/edit/subtitleCorrect", {
        episodeId: input.episodeId ?? 0,
        subtitles: input.subtitles,
    });
}

export async function importVideoUrlToCanvas(canvasId: string, title: string, videoUrl: string): Promise<void> {
    const getRes = await executeWorkspaceOperation<{ revision?: number }>("canvas.get", {
        params: { canvasId },
    });
    const expectedRevision = typeof getRes.revision === "number" ? getRes.revision : (getRes.result?.revision ?? 0);
    await executeWorkspaceOperation("canvas.nodes.create", {
        opId: crypto.randomUUID(),
        params: {
            canvasId,
            expectedRevision,
            nodes: [
                {
                    id: `edit-video-${crypto.randomUUID().slice(0, 8)}`,
                    type: "video",
                    position: { x: 260, y: 200 },
                    data: {
                        title: title || "云剪辑成片",
                        url: videoUrl,
                        videoUrl,
                    },
                },
            ],
        },
    });
    if (typeof window !== "undefined") {
        window.dispatchEvent(new CustomEvent("canvas:refresh", { detail: { canvasId } }));
        window.dispatchEvent(new Event("focus"));
    }
}
