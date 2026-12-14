import { executeWorkspaceOperation } from "@/services/api/operations";
import { http } from "@/services/api/request";
import type { StoryboardRow } from "@/types/canvas";

export type DirectorProject = {
    id: number;
    title: string;
    category?: string;
    description?: string;
    status?: string;
};

export type DirectorEpisode = {
    id: number;
    projectId: number;
    episodeNumber: number;
    title: string;
    content?: string;
    scriptContent?: string;
    status?: string;
};

export type PipelineStep = {
    key: string;
    name: string;
    total: number;
    finished: number;
    done: boolean;
    running: boolean;
    taskError?: string;
};

export type EpisodePipelineResponse = {
    episode: DirectorEpisode;
    steps: PipelineStep[];
};

export type DirectorCharacter = {
    id: number;
    name: string;
    role?: string;
    prompt?: string;
    imageUrl?: string;
};

export type DirectorStoryboard = {
    id: number;
    episodeId: number;
    sceneId?: number | null;
    storyboardNumber: number;
    title?: string;
    location?: string;
    time?: string;
    shotType?: string;
    angle?: string;
    movement?: string;
    result?: string;
    imagePrompt?: string;
    videoPrompt?: string;
    bgmPrompt?: string;
    duration?: number;
    firstFrameImage?: string;
    videoUrl?: string;
    status?: string;
    characters?: DirectorCharacter[];
};

export async function listDirectorProjects(): Promise<{ list: DirectorProject[] }> {
    return http.get<{ list: DirectorProject[] }>("/yundashi/director/project/list?p=1&page_size=50");
}

export async function createDirectorProject(title: string, category = "drama"): Promise<DirectorProject> {
    return http.post<DirectorProject>("/yundashi/director/project", { title, category });
}

export async function listDirectorEpisodes(projectId: number): Promise<{ list: DirectorEpisode[] }> {
    return http.get<{ list: DirectorEpisode[] }>(`/yundashi/director/episode/list?projectId=${projectId}&p=1&page_size=50`);
}

export async function createDirectorEpisode(input: {
    projectId: number;
    episodeNumber: number;
    title: string;
    content: string;
}): Promise<DirectorEpisode> {
    return http.post<DirectorEpisode>("/yundashi/director/episode", input);
}

export async function getEpisodePipeline(episodeId: number): Promise<EpisodePipelineResponse> {
    return http.get<EpisodePipelineResponse>(`/yundashi/director/episode/pipeline?id=${episodeId}`);
}

export async function rewriteEpisode(episodeId: number): Promise<unknown> {
    return http.post("/yundashi/director/episode/rewrite", { episodeId });
}

export async function extractEpisodeEntities(episodeId: number): Promise<unknown> {
    return http.post("/yundashi/director/episode/extract", { episodeId });
}

export async function splitEpisodeStoryboards(episodeId: number): Promise<unknown> {
    return http.post("/yundashi/director/episode/splitStoryboards", { episodeId });
}

export async function listDirectorStoryboards(episodeId: number): Promise<{ list: DirectorStoryboard[] }> {
    return http.get<{ list: DirectorStoryboard[] }>(`/yundashi/director/storyboard/list?episodeId=${episodeId}&p=1&page_size=100`);
}

export async function generateStoryboardPrompt(storyboardId: number): Promise<unknown> {
    return http.post("/yundashi/director/storyboard/prompt", { id: storyboardId });
}

export async function generateStoryboardImage(storyboardId: number, idempotencyKey?: string): Promise<unknown> {
    return http.post(
        "/yundashi/director/storyboard/image",
        { id: storyboardId },
        idempotencyKey ? { headers: { "Idempotency-Key": idempotencyKey } } : undefined,
    );
}

export async function generateStoryboardVideo(storyboardId: number, idempotencyKey?: string): Promise<unknown> {
    return http.post(
        "/yundashi/director/storyboard/video",
        { id: storyboardId },
        idempotencyKey ? { headers: { "Idempotency-Key": idempotencyKey } } : undefined,
    );
}

export function mapDirectorStoryboardsToRows(storyboards: DirectorStoryboard[]): StoryboardRow[] {
    return storyboards.map((sb, idx) => ({
        id: `dir-shot-${sb.id || idx + 1}`,
        shotNumber: sb.storyboardNumber || idx + 1,
        durationSeconds: sb.duration && sb.duration > 0 ? sb.duration : 5,
        plotDescription: [sb.title, sb.result, [sb.location, sb.time].filter(Boolean).join(" · ")].filter(Boolean).join("\n"),
        dialogue: "",
        characters: (sb.characters ?? []).map((c) => ({
            characterName: c.name,
            characterAssetId: String(c.id),
            characterDescription: c.prompt ?? "",
        })),
        narrativeIntent: "",
        viewerPOV: "",
        performanceBlocking: "",
        shotSize: sb.shotType ?? "",
        emotion: "",
        lightingAndAtmosphere: "",
        audioEffects: sb.bgmPrompt ?? "",
        camera: sb.angle ?? "",
        motion: sb.movement ?? "",
        timeBeats: "",
        imageGenerationPrompt: sb.imagePrompt ?? "",
        videoMotionPrompt: sb.videoPrompt ?? "",
        assets: [],
        assetBindings: [],
        mustHave: [],
        optionalDetails: [],
        continuityOut: "",
        negativePrompt: "",
    }));
}

export async function syncDirectorEpisodeToCanvas(
    canvasId: string,
    episodeTitle: string,
    storyboards: DirectorStoryboard[],
): Promise<void> {
    const getRes = await executeWorkspaceOperation<{ revision?: number }>("canvas.get", {
        params: { canvasId },
    });
    const expectedRevision = typeof getRes.revision === "number" ? getRes.revision : (getRes.result?.revision ?? 0);
    const rows = mapDirectorStoryboardsToRows(storyboards);
    await executeWorkspaceOperation("canvas.nodes.create", {
        opId: crypto.randomUUID(),
        params: {
            canvasId,
            expectedRevision,
            nodes: [
                {
                    id: `director-script-${crypto.randomUUID().slice(0, 8)}`,
                    type: "script",
                    position: { x: 220, y: 180 },
                    data: {
                        title: `${episodeTitle || "云导演分镜"} (${rows.length} 镜)`,
                        rows,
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
