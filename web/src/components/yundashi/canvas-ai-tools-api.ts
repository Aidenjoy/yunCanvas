import { executeWorkspaceOperation } from "@/services/api/operations";
import { http } from "@/services/api/request";
import type { StoryboardRow } from "@/types/canvas";

export type CanvasScriptShot = {
    title: string;
    description: string;
    dialogue: string;
    narration: string;
    duration: number;
};

export type CanvasDraftNode = {
    type: "text" | "image" | "video";
    title: string;
    prompt: string;
    content: string;
};

export type CanvasDraftConnection = {
    from: number;
    to: number;
};

export type CanvasAgentDraft = {
    nodes: CanvasDraftNode[];
    connections: CanvasDraftConnection[];
};

export async function optimizeCanvasPrompt(prompt: string): Promise<{ prompt: string }> {
    return http.post<{ prompt: string }>("/yundashi/canvas/prompt/optimize", { prompt }, { timeout: 90_000 });
}

export async function splitCanvasScript(input: {
    script: string;
    totalDuration?: number;
    perShotDuration?: number;
}): Promise<{ shots: CanvasScriptShot[] }> {
    return http.post<{ shots: CanvasScriptShot[] }>("/yundashi/canvas/script/split", input, { timeout: 90_000 });
}

export async function generateCanvasAgentDraft(prompt: string, model?: string): Promise<CanvasAgentDraft> {
    return http.post<CanvasAgentDraft>(
        "/yundashi/canvas/agent/draft",
        model ? { prompt, model } : { prompt },
        { timeout: 120_000 },
    );
}

export function mapShotsToStoryboardRows(shots: CanvasScriptShot[]): StoryboardRow[] {
    return shots.map((shot, idx) => ({
        id: `shot-${typeof crypto !== "undefined" && crypto.randomUUID ? crypto.randomUUID().slice(0, 8) : `${idx + 1}`}`,
        shotNumber: idx + 1,
        durationSeconds: shot.duration > 0 ? shot.duration : 5,
        plotDescription: [shot.title, shot.description].filter(Boolean).join("\n"),
        dialogue: shot.dialogue ?? "",
        characters: [],
        narrativeIntent: "",
        viewerPOV: "",
        performanceBlocking: "",
        shotSize: "",
        emotion: "",
        lightingAndAtmosphere: "",
        audioEffects: shot.narration ?? "",
        camera: "",
        motion: "",
        timeBeats: "",
        imageGenerationPrompt: "",
        videoMotionPrompt: shot.description ?? "",
        assets: [],
        assetBindings: [],
        mustHave: [],
        optionalDetails: [],
        continuityOut: "",
        negativePrompt: "",
    }));
}

type CanvasRevisionLike = {
    revision?: number;
    result?: {
        revision?: number;
        canvas?: { revision?: number };
    };
};

export function extractCanvasRevision(res: CanvasRevisionLike | null | undefined): number | undefined {
    const candidates = [res?.result?.canvas?.revision, res?.result?.revision, res?.revision];
    for (const val of candidates) {
        if (typeof val === "number" && Number.isInteger(val) && val > 0) {
            return val;
        }
    }
    return undefined;
}

async function getCanvasRevision(canvasId: string): Promise<number> {
    const res = await executeWorkspaceOperation<CanvasRevisionLike["result"]>("canvas.get", {
        params: { canvasId },
    });
    const rev = extractCanvasRevision(res as CanvasRevisionLike);
    if (!rev) {
        throw new Error("无法获取当前画布版本号，请刷新画布后重试");
    }
    return rev;
}

function notifyCanvasRefresh(canvasId: string): void {
    if (typeof window === "undefined") return;
    window.dispatchEvent(new CustomEvent("canvas:refresh", { detail: { canvasId } }));
    window.dispatchEvent(new Event("focus"));
}

export async function createTextNodeOnCanvas(canvasId: string, title: string, text: string): Promise<void> {
    const expectedRevision = await getCanvasRevision(canvasId);
    const nodeId = `node-${crypto.randomUUID().slice(0, 8)}`;
    await executeWorkspaceOperation("canvas.nodes.create", {
        opId: crypto.randomUUID(),
        params: {
            canvasId,
            expectedRevision,
            nodes: [
                {
                    id: nodeId,
                    type: "text",
                    position: { x: 180, y: 180 },
                    data: { title, content: text, text },
                },
            ],
        },
    });
    notifyCanvasRefresh(canvasId);
}

export async function createScriptNodeOnCanvas(canvasId: string, shots: CanvasScriptShot[]): Promise<void> {
    const expectedRevision = await getCanvasRevision(canvasId);
    const rows = mapShotsToStoryboardRows(shots);
    const nodeId = `script-${crypto.randomUUID().slice(0, 8)}`;
    await executeWorkspaceOperation("canvas.nodes.create", {
        opId: crypto.randomUUID(),
        params: {
            canvasId,
            expectedRevision,
            nodes: [
                {
                    id: nodeId,
                    type: "script",
                    position: { x: 200, y: 160 },
                    data: {
                        title: `AI 拆分分镜 (${rows.length} 镜)`,
                        rows,
                    },
                },
            ],
        },
    });
    notifyCanvasRefresh(canvasId);
}

const ALLOWED_DRAFT_NODE_TYPES = new Set(["text", "image", "video"]);
export const CANVAS_DRAFT_MAX_NODES = 30;
export const CANVAS_DRAFT_MAX_CONNECTIONS = 60;

export async function applyAgentDraftToCanvas(canvasId: string, draft: CanvasAgentDraft): Promise<void> {
    const normalizedCanvasId = canvasId.trim();
    if (!normalizedCanvasId) {
        throw new Error("未识别到当前画布，请先打开一个画布后再应用");
    }
    if (!draft || !Array.isArray(draft.nodes) || draft.nodes.length === 0) {
        throw new Error("草案节点为空，无法应用到画布");
    }
    if (draft.nodes.length > CANVAS_DRAFT_MAX_NODES) {
        throw new Error(`草案节点数 (${draft.nodes.length}) 超过上限 ${CANVAS_DRAFT_MAX_NODES}`);
    }
    for (let i = 0; i < draft.nodes.length; i += 1) {
        const n = draft.nodes[i];
        if (!n || !ALLOWED_DRAFT_NODE_TYPES.has(n.type)) {
            throw new Error(`第 ${i + 1} 个草案节点类型无效：${String(n?.type)}`);
        }
    }
    const rawConnections = Array.isArray(draft.connections) ? draft.connections : [];
    if (rawConnections.length > CANVAS_DRAFT_MAX_CONNECTIONS) {
        throw new Error(`草案连线数 (${rawConnections.length}) 超过上限 ${CANVAS_DRAFT_MAX_CONNECTIONS}`);
    }
    const seenEdges = new Set<string>();
    const validConnections = rawConnections.filter((edge) => {
        if (
            !Number.isInteger(edge?.from) ||
            !Number.isInteger(edge?.to) ||
            edge.from < 0 ||
            edge.to < 0 ||
            edge.from >= draft.nodes.length ||
            edge.to >= draft.nodes.length ||
            edge.from === edge.to
        ) {
            return false;
        }
        const key = `${edge.from}->${edge.to}`;
        if (seenEdges.has(key)) return false;
        seenEdges.add(key);
        return true;
    });

    let expectedRevision = await getCanvasRevision(normalizedCanvasId);
    const nodesPayload = draft.nodes.map((n, idx) => ({
        title: n.title?.trim() || `节点 ${idx + 1}`,
        type: n.type,
        prompt: n.type === "text" ? (n.content || n.prompt || "") : (n.prompt || n.content || ""),
    }));

    type CreatedNodeRef = { id?: string };
    type CreateNodesResult = { revision?: number; created?: CreatedNodeRef[] };
    const createRes = await executeWorkspaceOperation<CreateNodesResult>("canvas.nodes.create", {
        opId: crypto.randomUUID(),
        params: {
            canvasId: normalizedCanvasId,
            expectedRevision,
            nodes: nodesPayload,
        },
    });
    const nextRev = extractCanvasRevision(createRes as CanvasRevisionLike);
    if (nextRev !== undefined) {
        expectedRevision = nextRev;
    }

    const createdList = Array.isArray(createRes.result?.created)
        ? createRes.result.created
        : Array.isArray((createRes as unknown as CreateNodesResult).created)
            ? (createRes as unknown as CreateNodesResult).created!
            : [];
    const realNodeIds = createdList.map((item) => String(item?.id || "").trim());

    let createdEdges = 0;
    for (let i = 0; i < validConnections.length; i += 1) {
        const edge = validConnections[i];
        const fromNodeId = realNodeIds[edge.from];
        const toNodeId = realNodeIds[edge.to];
        if (!fromNodeId || !toNodeId) {
            continue;
        }
        try {
            const edgeRes = await executeWorkspaceOperation<{ revision?: number }>("canvas.edge.create", {
                opId: crypto.randomUUID(),
                params: {
                    canvasId: normalizedCanvasId,
                    expectedRevision,
                    fromNodeId,
                    toNodeId,
                },
            });
            const edgeRev = extractCanvasRevision(edgeRes as CanvasRevisionLike);
            if (edgeRev !== undefined) {
                expectedRevision = edgeRev;
            }
            createdEdges += 1;
        } catch (err) {
            notifyCanvasRefresh(normalizedCanvasId);
            const detail = err instanceof Error ? err.message : "未知错误";
            throw new Error(
                `已创建 ${nodesPayload.length} 个节点与 ${createdEdges}/${validConnections.length} 条连线，第 ${i + 1} 条连线失败：${detail}`,
            );
        }
    }
    notifyCanvasRefresh(normalizedCanvasId);
}
