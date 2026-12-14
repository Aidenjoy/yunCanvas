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
    return http.post<{ prompt: string }>("/yundashi/canvas/prompt/optimize", { prompt });
}

export async function splitCanvasScript(input: {
    script: string;
    totalDuration?: number;
    perShotDuration?: number;
}): Promise<{ shots: CanvasScriptShot[] }> {
    return http.post<{ shots: CanvasScriptShot[] }>("/yundashi/canvas/script/split", input);
}

export async function generateCanvasAgentDraft(prompt: string): Promise<CanvasAgentDraft> {
    return http.post<CanvasAgentDraft>("/yundashi/canvas/agent/draft", { prompt });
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

async function getCanvasRevision(canvasId: string): Promise<number> {
    const res = await executeWorkspaceOperation<{ revision?: number }>("canvas.get", {
        params: { canvasId },
    });
    return typeof res.revision === "number" ? res.revision : (res.result?.revision ?? 0);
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

export async function applyAgentDraftToCanvas(canvasId: string, draft: CanvasAgentDraft): Promise<void> {
    if (!draft || !Array.isArray(draft.nodes) || draft.nodes.length === 0) {
        throw new Error("草案节点为空，无法应用到画布");
    }
    if (draft.nodes.length > 12) {
        throw new Error(`草案节点数 (${draft.nodes.length}) 超过上限 12`);
    }
    for (let i = 0; i < draft.nodes.length; i += 1) {
        const n = draft.nodes[i];
        if (!n || !ALLOWED_DRAFT_NODE_TYPES.has(n.type)) {
            throw new Error(`第 ${i + 1} 个草案节点类型无效：${String(n?.type)}`);
        }
    }
    const rawConnections = Array.isArray(draft.connections) ? draft.connections : [];
    if (rawConnections.length > 24) {
        throw new Error(`草案连线数 (${rawConnections.length}) 超过上限 24`);
    }
    const validConnections = rawConnections.filter(
        (edge) =>
            Number.isInteger(edge?.from) &&
            Number.isInteger(edge?.to) &&
            edge.from >= 0 &&
            edge.to >= 0 &&
            edge.from < draft.nodes.length &&
            edge.to < draft.nodes.length &&
            edge.from !== edge.to,
    );

    let expectedRevision = await getCanvasRevision(canvasId);
    const nodeIds = draft.nodes.map(() => `draft-${crypto.randomUUID().slice(0, 8)}`);

    // Compute topological depth for clean left-to-right layered layout.
    const depths = new Array<number>(draft.nodes.length).fill(0);
    for (let pass = 0; pass < draft.nodes.length; pass += 1) {
        for (const edge of validConnections) {
            depths[edge.to] = Math.max(depths[edge.to], depths[edge.from] + 1);
        }
    }
    const rowCounters = new Map<number, number>();
    const nodesPayload = draft.nodes.map((n, idx) => {
        const col = depths[idx] ?? 0;
        const row = rowCounters.get(col) ?? 0;
        rowCounters.set(col, row + 1);
        return {
            id: nodeIds[idx],
            type: n.type,
            position: { x: 140 + col * 360, y: 140 + row * 240 },
            data: {
                title: n.title || `节点 ${idx + 1}`,
                prompt: n.prompt ?? "",
                content: n.content ?? "",
            },
        };
    });

    const createRes = await executeWorkspaceOperation<{ revision?: number }>("canvas.nodes.create", {
        opId: crypto.randomUUID(),
        params: {
            canvasId,
            expectedRevision,
            nodes: nodesPayload,
        },
    });
    if (typeof createRes.revision === "number") {
        expectedRevision = createRes.revision;
    }

    let createdEdges = 0;
    for (let i = 0; i < validConnections.length; i += 1) {
        const edge = validConnections[i];
        const source = nodeIds[edge.from];
        const target = nodeIds[edge.to];
        try {
            const edgeRes = await executeWorkspaceOperation<{ revision?: number }>("canvas.edge.create", {
                opId: crypto.randomUUID(),
                params: {
                    canvasId,
                    expectedRevision,
                    source,
                    target,
                },
            });
            if (typeof edgeRes.revision === "number") {
                expectedRevision = edgeRes.revision;
            }
            createdEdges += 1;
        } catch (err) {
            notifyCanvasRefresh(canvasId);
            const detail = err instanceof Error ? err.message : "未知错误";
            throw new Error(
                `已创建 ${nodesPayload.length} 个节点与 ${createdEdges}/${validConnections.length} 条连线，第 ${i + 1} 条连线失败：${detail}`,
            );
        }
    }
    notifyCanvasRefresh(canvasId);
}
