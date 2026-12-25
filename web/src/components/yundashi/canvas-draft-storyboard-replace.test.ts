// @ts-nocheck
import { describe, expect, spyOn, test } from "bun:test";

import { applyInitialReplacementUploadPlaceholder, buildSettledUploadNodeMetadata } from "@/lib/canvas/canvas-file-upload";
import { UPLOAD_REPLACEMENT_RESET_KEYS } from "@/lib/canvas/canvas-node-metadata-contract";
import { http } from "@/services/api/request";
import { applyAgentDraftToCanvas } from "./canvas-ai-tools-api";

describe("image replacement preserves prompt, model params, and references", () => {
    test("UPLOAD_REPLACEMENT_RESET_KEYS no longer clears prompt, model, or references", () => {
        const keySet = new Set<string>(UPLOAD_REPLACEMENT_RESET_KEYS as readonly string[]);
        expect(keySet.has("prompt")).toBe(false);
        expect(keySet.has("model")).toBe(false);
        expect(keySet.has("references")).toBe(false);
        expect(keySet.has("composerContent")).toBe(false);
        expect(keySet.has("richText")).toBe(false);
    });

    test("buildSettledUploadNodeMetadata(replace=true) updates media while keeping prompt, params, and references", () => {
        const before = {
            prompt: "赛博朋克雨夜少女",
            composerContent: "赛博朋克雨夜少女 @图1",
            model: "doubao-seedream-4.0",
            ratio: "16:9",
            quality: "2K",
            references: [{ id: "ref-1", nodeId: "node-a", label: "图1" }],
            content: "https://old.example.com/old.png",
            storageKey: "old-key",
            taskId: "task-old",
        };
        const uploaded = {
            content: "https://new.example.com/new.png",
            storageKey: "new-key",
            naturalWidth: 1024,
            naturalHeight: 1024,
            status: "success",
        };
        const settled = buildSettledUploadNodeMetadata(before as any, uploaded as any, {
            replace: true,
            attemptId: "att-1",
        });

        expect(settled.content).toBe("https://new.example.com/new.png");
        expect(settled.storageKey).toBe("new-key");
        expect(settled.prompt).toBe("赛博朋克雨夜少女");
        expect(settled.composerContent).toBe("赛博朋克雨夜少女 @图1");
        expect(settled.model).toBe("doubao-seedream-4.0");
        expect(settled.ratio).toBe("16:9");
        expect(settled.quality).toBe("2K");
        expect(settled.references).toEqual([{ id: "ref-1", nodeId: "node-a", label: "图1" }]);
        expect((settled as any).taskId).toBeUndefined();
    });

    test("applyInitialReplacementUploadPlaceholder preserves metadata.size", () => {
        const nodes = [
            {
                id: "img-1",
                type: "image",
                title: "镜头1",
                position: { x: 0, y: 0 },
                width: 320,
                height: 180,
                metadata: { size: "16:9", prompt: "rain", model: "doubao-seedream-4.0" },
            },
        ];
        const next = applyInitialReplacementUploadPlaceholder(nodes as any, "img-1", "att-2");
        expect(next[0].metadata?.size).toBe("16:9");
        expect(next[0].metadata?.prompt).toBe("rain");
    });

    test("applyAgentDraftToCanvas reads real result.canvas.revision and chains expectedRevision 1 -> 2 -> 3", async () => {
        const calls: Array<{ url: string; body: any }> = [];
        let edgeSeq = 0;
        const spy = spyOn(http, "post").mockImplementation(async (url: string, body: any) => {
            calls.push({ url, body });
            if (url.includes("canvas.get")) {
                return { result: { canvas: { revision: 1 }, canvasId: "canvas-123" } } as any;
            }
            if (url.includes("canvas.nodes.create")) {
                return {
                    result: {
                        canvas: { revision: 2 },
                        created: [
                            { id: "real-node-0", title: "脚本", type: "text" },
                            { id: "real-node-1", title: "镜头1", type: "image" },
                            { id: "real-node-2", title: "镜头2", type: "video" },
                        ],
                    },
                } as any;
            }
            if (url.includes("canvas.edge.create")) {
                edgeSeq += 1;
                return { result: { canvas: { revision: 2 + edgeSeq } } } as any;
            }
            return {} as any;
        });

        try {
            await applyAgentDraftToCanvas("canvas-123", {
                nodes: [
                    { type: "text", title: "脚本", prompt: "", content: "赛博雨夜故事" },
                    { type: "image", title: "镜头1", prompt: "neon rain city", content: "" },
                    { type: "video", title: "镜头2", prompt: "camera pan", content: "" },
                ],
                connections: [
                    { from: 0, to: 1 },
                    { from: 1, to: 2 },
                ],
            });

            const createCall = calls.find((c) => c.url.includes("canvas.nodes.create"));
            expect(createCall).toBeDefined();
            expect(createCall!.body.params.expectedRevision).toBe(1);
            const createdNodes = createCall!.body.params.nodes;
            expect(createdNodes).toEqual([
                { title: "脚本", type: "text", prompt: "赛博雨夜故事" },
                { title: "镜头1", type: "image", prompt: "neon rain city" },
                { title: "镜头2", type: "video", prompt: "camera pan" },
            ]);
            expect(createdNodes[0].id).toBeUndefined();
            expect(createdNodes[0].position).toBeUndefined();
            expect(createdNodes[0].data).toBeUndefined();

            const edgeCalls = calls.filter((c) => c.url.includes("canvas.edge.create"));
            expect(edgeCalls).toHaveLength(2);
            expect(edgeCalls[0].body.params).toEqual({
                canvasId: "canvas-123",
                expectedRevision: 2,
                fromNodeId: "real-node-0",
                toNodeId: "real-node-1",
            });
            expect(edgeCalls[1].body.params).toEqual({
                canvasId: "canvas-123",
                expectedRevision: 3,
                fromNodeId: "real-node-1",
                toNodeId: "real-node-2",
            });
            expect(edgeCalls[0].body.params.source).toBeUndefined();
            expect(edgeCalls[0].body.params.target).toBeUndefined();
        } finally {
            spy.mockRestore();
        }
    });

    test("supports 13 nodes + 21 connections with sequential revision increment and deduplicates edges", async () => {
        const calls: Array<{ op: string; body: Record<string, unknown> }> = [];
        let rev = 5;
        const spy = spyOn(http, "post").mockImplementation(async (url, body) => {
            const op = String(url).replace(/^\/ops\//, "");
            calls.push({ op, body: body as Record<string, unknown> });
            if (op === "canvas.get") {
                return { result: { canvas: { revision: rev }, canvasId: "canvas-13" } } as never;
            }
            if (op === "canvas.nodes.create") {
                rev += 1;
                const params = (body as { params: { nodes: unknown[] } }).params;
                return {
                    result: {
                        revision: rev,
                        created: params.nodes.map((_, idx) => ({ id: `node-${idx}` })),
                    },
                } as never;
            }
            if (op === "canvas.edge.create") {
                rev += 1;
                return { result: { revision: rev } } as never;
            }
            return { result: {} } as never;
        });

        try {
            const nodes = Array.from({ length: 13 }, (_, idx) => ({
                type: idx === 0 ? ("text" as const) : ("image" as const),
                title: `节点 ${idx + 1}`,
                prompt: `prompt-${idx + 1}`,
                content: idx === 0 ? "script" : "",
            }));
            // 21 unique connections + 1 duplicate + 1 self-loop
            const connections = [
                ...Array.from({ length: 12 }, (_, idx) => ({ from: 0, to: idx + 1 })),
                ...Array.from({ length: 9 }, (_, idx) => ({ from: idx + 1, to: idx + 2 })),
                { from: 0, to: 1 }, // duplicate -> filtered
                { from: 2, to: 2 }, // self-loop -> filtered
            ];

            await applyAgentDraftToCanvas("canvas-13", { nodes, connections });

            const createCall = calls.find((c) => c.op === "canvas.nodes.create");
            expect(createCall).toBeDefined();
            expect((createCall!.body.params as { expectedRevision: number }).expectedRevision).toBe(5);

            const edgeCalls = calls.filter((c) => c.op === "canvas.edge.create");
            expect(edgeCalls.length).toBe(21);
            expect((edgeCalls[0].body.params as { expectedRevision: number }).expectedRevision).toBe(6);
            expect((edgeCalls[20].body.params as { expectedRevision: number }).expectedRevision).toBe(26);
        } finally {
            spy.mockRestore();
        }
    });

    test("throws a clear Chinese error instead of silently returning when canvasId is empty", async () => {
        let caught: unknown = null;
        try {
            await applyAgentDraftToCanvas("   ", {
                nodes: [{ type: "text", title: "剧本", prompt: "", content: "hello" }],
                connections: [],
            });
        } catch (err) {
            caught = err;
        }
        expect(caught).toBeInstanceOf(Error);
        expect((caught as Error).message).toContain("未识别到当前画布");
    });
});
