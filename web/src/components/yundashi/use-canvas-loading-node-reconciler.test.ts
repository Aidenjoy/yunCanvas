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

    test("兜底写回按节点 taskOutputIndex 选择对应输出图片", async () => {
        const node = makeLoadingImageNode("node-3", "task-3");
        node.metadata = { ...node.metadata, taskOutputIndex: 1 };
        const task = makeSucceededImageTask("task-3", "node-3");
        task.resultJson = JSON.stringify({
            images: [
                { url: "https://example.com/first.png", storageKey: "resource:res-a" },
                { url: "https://example.com/second.png", storageKey: "resource:res-b" },
            ],
        });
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
        expect(updated.metadata?.content).toBe("https://example.com/second.png");
        expect(updated.metadata?.storageKey).toBe("resource:res-b");
    });

    test("兜底写回不会覆盖非生成来源的上传/素材节点", async () => {
        const node = makeLoadingImageNode("node-4", "task-4");
        node.metadata = { ...node.metadata, resultOrigin: "upload" };
        const task = makeSucceededImageTask("task-4", "node-4");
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
        expect(updated.metadata?.status).toBe("loading");
        expect(updated.metadata?.content).toBeUndefined();
    });

    test("无 taskId 时按 outputNodeIds 匹配列表摘要并补拉完整任务后写回", async () => {
        const baseNode = makeLoadingImageNode("node-3");
        const node: CanvasNodeData = { ...baseNode, metadata: { ...baseNode.metadata, resultOrigin: "generated" } };
        const summaryTask: GenerationTask = {
            id: "task-3",
            type: "canvas_image",
            status: "succeeded",
            prompt: "test prompt",
            projectId: "proj-1",
            inputJson: JSON.stringify({ mode: "image", metadata: { outputNodeIds: ["node-3"] } }),
            createdAt: "2026-12-17T00:00:00Z",
            updatedAt: "2026-12-17T00:01:00Z",
        };
        const fullTask = makeSucceededImageTask("task-3", "node-3");
        const { nodesRef, setNodes } = createStatePair([node]);
        const queriedIds: string[] = [];

        await reconcileCanvasLoadingNodes({
            projectId: "proj-1",
            nodesRef,
            setNodes,
            applyGenerationTaskResult: async () => {
                throw new DOMException("The canvas operation was abandoned", "AbortError");
            },
            queryTask: async (id) => {
                queriedIds.push(id);
                return fullTask;
            },
            listTasks: async () => [summaryTask],
        });

        expect(queriedIds).toEqual(["task-3"]);
        const updated = nodesRef.current[0]!;
        expect(updated.metadata?.status).toBe("success");
        expect(updated.metadata?.content).toBe("https://example.com/result.png");
    });

    test("status 非 loading 但 taskOutcome.phase 为 running 且带上传参考图中时仍触发对账并清理 taskStage", async () => {
        const node: CanvasNodeData = {
            ...makeLoadingImageNode("node-4", "task-4"),
            metadata: {
                status: "success",
                taskId: "task-4",
                taskStage: "上传参考图中",
                taskOutcome: { phase: "running", regenerate: "blocked", reason: "in_progress" },
                resultOrigin: "generated",
            },
        };
        const task = makeSucceededImageTask("task-4", "node-4");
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
        expect(updated.metadata?.taskStage).toBeUndefined();
        expect(updated.metadata?.taskOutcome?.phase).toBe("ready");
        expect(updated.metadata?.content).toBe("https://example.com/result.png");
    });

    test("taskClientOperationId 不匹配的旧任务不会抢占匹配并跳过当前任务", async () => {
        const baseNode = makeLoadingImageNode("node-5");
        const node: CanvasNodeData = {
            ...baseNode,
            metadata: { ...baseNode.metadata, taskClientOperationId: "op-current", resultOrigin: "generated" },
        };
        const staleTask: GenerationTask = {
            ...makeSucceededImageTask("task-stale", "node-5"),
            clientOperationId: "op-stale",
            resultJson: JSON.stringify({ images: [{ url: "https://example.com/stale.png", storageKey: "resource:res-stale" }] }),
        };
        const currentTask: GenerationTask = {
            ...makeSucceededImageTask("task-current", "node-5"),
            clientOperationId: "op-current",
        };
        const { nodesRef, setNodes } = createStatePair([node]);

        await reconcileCanvasLoadingNodes({
            projectId: "proj-1",
            nodesRef,
            setNodes,
            applyGenerationTaskResult: async () => {
                throw new DOMException("The canvas operation was abandoned", "AbortError");
            },
            queryTask: async () => {
                throw new Error("unexpected direct query");
            },
            listTasks: async () => [staleTask, currentTask],
        });

        const updated = nodesRef.current[0]!;
        expect(updated.metadata?.content).toBe("https://example.com/result.png");
        expect(updated.metadata?.status).toBe("success");
    });

    test("已成功成图的图片节点被身份校验拒绝写入时兜底清理陈旧遮罩且下一轮不再轮询", async () => {
        const baseNode = makeLoadingImageNode("node-6");
        const node: CanvasNodeData = {
            ...baseNode,
            metadata: {
                status: "success",
                content: "https://example.com/existing.png",
                taskOutcome: { phase: "running", regenerate: "blocked", reason: "in_progress" },
                taskStage: "上传参考图中",
                resultOrigin: "generated",
            },
        };
        const task = makeSucceededImageTask("task-6", "node-6");
        const { nodesRef, setNodes } = createStatePair([node]);
        let queryCalls = 0;
        let listCalls = 0;

        await reconcileCanvasLoadingNodes({
            projectId: "proj-1",
            nodesRef,
            setNodes,
            applyGenerationTaskResult: async () => {
                throw new DOMException("The canvas operation was abandoned", "AbortError");
            },
            queryTask: async () => {
                queryCalls += 1;
                return task;
            },
            listTasks: async () => {
                listCalls += 1;
                return [task];
            },
        });

        const updated = nodesRef.current[0]!;
        expect(updated.metadata?.status).toBe("success");
        expect(updated.metadata?.content).toBe("https://example.com/existing.png");
        expect(updated.metadata?.taskStage).toBeUndefined();
        expect(updated.metadata?.taskOutcome?.phase).toBe("ready");
        expect(updated.metadata?.taskStatus).toBe("succeeded");

        queryCalls = 0;
        listCalls = 0;
        await reconcileCanvasLoadingNodes({
            projectId: "proj-1",
            nodesRef,
            setNodes,
            applyGenerationTaskResult: async () => {
                throw new Error("should not apply again");
            },
            queryTask: async () => {
                queryCalls += 1;
                return task;
            },
            listTasks: async () => {
                listCalls += 1;
                return [task];
            },
        });

        expect(queryCalls).toBe(0);
        expect(listCalls).toBe(0);
    });

    test("已成功成图的视频节点残留遮罩态时兜底清理 taskStage 与 taskOutcome", async () => {
        const baseNode = makeLoadingImageNode("node-7", "task-7");
        const node: CanvasNodeData = {
            ...baseNode,
            type: CanvasNodeType.Video,
            metadata: {
                status: "success",
                content: "https://example.com/existing.mp4",
                taskId: "task-7",
                taskOutcome: { phase: "running", regenerate: "blocked", reason: "in_progress" },
                taskStage: "上传参考图中",
                resultOrigin: "generated",
            },
        };
        const task = makeSucceededImageTask("task-7", "node-7");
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
        expect(updated.metadata?.content).toBe("https://example.com/existing.mp4");
        expect(updated.metadata?.taskStage).toBeUndefined();
        expect(updated.metadata?.taskOutcome?.phase).toBe("ready");
        expect(updated.metadata?.taskStatus).toBe("succeeded");
    });
});
