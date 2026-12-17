// @ts-nocheck
import { describe, expect, test } from "bun:test";
import type { SetStateAction } from "react";

import type { GenerationTask } from "@/services/api/task-center";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import { reconcileCanvasLoadingNodes, shouldEnableCanvasLoadingReconciler } from "./use-canvas-loading-node-reconciler";

function createStatePair(initial: CanvasNodeData[]) {
    const nodesRef = { current: initial };
    const setNodes = (updater: SetStateAction<CanvasNodeData[]>) => {
        nodesRef.current = typeof updater === "function" ? updater(nodesRef.current) : updater;
    };
    return { nodesRef, setNodes };
}

function makeLoadingImageNode(id: string, taskId?: string): CanvasNodeData {
    return {
        id,
        type: CanvasNodeType.Image,
        title: "测试图片",
        position: { x: 0, y: 0 },
        width: 300,
        height: 200,
        metadata: {
            status: "loading",
            ...(taskId ? { taskId } : {}),
        },
    };
}

function makeSucceededImageTask(id: string, nodeId: string): GenerationTask {
    return {
        id,
        type: "canvas_image",
        status: "succeeded",
        prompt: "test prompt",
        projectId: "proj-1",
        clientContext: { nodeId },
        resultJson: JSON.stringify({
            images: [{ url: "https://example.com/result.png", storageKey: "resource:res-1", width: 1024, height: 1024 }],
        }),
        createdAt: "2026-12-17T00:00:00Z",
        updatedAt: "2026-12-17T00:01:00Z",
    };
}

describe("useCanvasLoadingNodeReconciler", () => {
    test("localMode 为 true 时仍启用对账并正常触发 applyGenerationTaskResult", async () => {
        expect(
            shouldEnableCanvasLoadingReconciler({
                projectId: "proj-1",
                projectLoaded: true,
                localMode: true,
                hasLoadingMediaNodes: true,
            }),
        ).toBe(true);

        const node = makeLoadingImageNode("node-1", "task-1");
        const task = makeSucceededImageTask("task-1", "node-1");
        const { nodesRef, setNodes } = createStatePair([node]);
        const applied: string[] = [];

        await reconcileCanvasLoadingNodes({
            projectId: "proj-1",
            nodesRef,
            setNodes,
            applyGenerationTaskResult: async (nodeId, received) => {
                applied.push(`${nodeId}:${received.id}`);
                setNodes((current) =>
                    current.map((item) =>
                        item.id === nodeId ? { ...item, metadata: { ...item.metadata, status: "success", content: "https://example.com/result.png" } } : item,
                    ),
                );
            },
            queryTask: async () => task,
            listTasks: async () => [],
        });

        expect(applied).toEqual(["node-1:task-1"]);
        expect(nodesRef.current[0]?.metadata?.status).toBe("success");
    });

    test("applyGenerationTaskResult 抛出 AbortError 时图片任务走兜底写回脱离 loading 态", async () => {
        const node = makeLoadingImageNode("node-2", "task-2");
        const task = makeSucceededImageTask("task-2", "node-2");
        const { nodesRef, setNodes } = createStatePair([node]);

        await reconcileCanvasLoadingNodes({
            projectId: "proj-1",
            nodesRef,
            setNodes,
            applyGenerationTaskResult: async () => {
                throw new DOMException("The canvas operation was abandoned", "AbortError");
            },
            queryTask: async () => task,
            listTasks: async () => [],
        });

        const updated = nodesRef.current[0]!;
        expect(updated.metadata?.status).toBe("success");
        expect(updated.metadata?.content).toBe("https://example.com/result.png");
        expect(updated.metadata?.storageKey).toBe("resource:res-1");
        expect(updated.metadata?.imageHistory?.length).toBeGreaterThan(0);
    });
});
