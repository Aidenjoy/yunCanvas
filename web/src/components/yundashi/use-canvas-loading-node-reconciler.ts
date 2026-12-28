import { useEffect, useRef, type Dispatch, type MutableRefObject, type SetStateAction } from "react";

import { canCanvasNodeAcceptGenerationTask, generationTaskInput, generationTaskNodeId } from "@/lib/canvas/canvas-generation-task-sync";
import { syncDiscoveredCanvasNodeHistory } from "@/lib/canvas/canvas-image-history";
import { discoverNodeImageHistoryFromTasks } from "@/lib/canvas/canvas-image-history-tasks";
import { notChargedTaskOutcome, readNodeTaskOutcome, readTaskOutcome, readyTaskOutcome } from "@/lib/task-outcome";
import { clearGenerationTaskTelemetry } from "@/stores/use-generation-task-telemetry";
import { listGenerationTasks, queryGenerationTask, type GenerationTask } from "@/services/api/task-center";
import { dismissTaskReferenceProgress } from "@/services/task-reference-progress";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import { reconcileTerminalTaskPointsOnce } from "./points-api";

const LOADING_RECONCILE_INTERVAL_MS = 5_000;

function isLoadingMediaNode(node: CanvasNodeData): boolean {
    if (node.type !== CanvasNodeType.Image && node.type !== CanvasNodeType.Video && node.type !== CanvasNodeType.Audio) {
        return false;
    }
    if (node.metadata?.status === "loading") {
        return true;
    }
    const phase = readNodeTaskOutcome(node.metadata)?.phase;
    return phase === "running" || phase === "fetching";
}

function isSettledMediaNode(node: CanvasNodeData): boolean {
    if (node.type !== CanvasNodeType.Image && node.type !== CanvasNodeType.Video && node.type !== CanvasNodeType.Audio) {
        return false;
    }
    return node.metadata?.status === "success" && Boolean(node.metadata?.content?.trim());
}

function isTerminalTaskStatus(status: GenerationTask["status"]): boolean {
    return status === "succeeded" || status === "failed" || status === "cancelled";
}

function taskMatchesLoadingNode(task: GenerationTask, node: CanvasNodeData): boolean {
    const nodeTaskId = node.metadata?.taskId?.trim();
    if (nodeTaskId) {
        return task.id === nodeTaskId;
    }
    const nodeOpId = node.metadata?.taskClientOperationId?.trim();
    if (nodeOpId) {
        return task.clientOperationId?.trim() === nodeOpId;
    }
    const targetNodeId = task.clientContext?.nodeId || generationTaskNodeId(task);
    const input = generationTaskInput(task);
    const meta = input?.metadata && typeof input.metadata === "object" ? (input.metadata as Record<string, unknown>) : undefined;
    const outputIds = Array.isArray(meta?.outputNodeIds) ? meta.outputNodeIds : [];
    return (
        targetNodeId === node.id ||
        (outputIds.length === 1 && outputIds[0] === node.id) ||
        (outputIds.length === 0 && meta?.sourceNodeId === node.id)
    );
}

export function shouldEnableCanvasLoadingReconciler(params: {
    projectId: string;
    projectLoaded: boolean;
    localMode?: boolean;
    hasLoadingMediaNodes: boolean;
}): boolean {
    return Boolean(params.projectId && params.projectLoaded && params.hasLoadingMediaNodes);
}

export async function reconcileCanvasLoadingNodes(params: {
    projectId: string;
    nodesRef: MutableRefObject<CanvasNodeData[]>;
    setNodes: Dispatch<SetStateAction<CanvasNodeData[]>>;
    applyGenerationTaskResult: (nodeId: string, task: GenerationTask) => Promise<void>;
    isDisposed?: () => boolean;
    queryTask?: (id: string) => Promise<GenerationTask>;
    listTasks?: (limit: number, options?: { projectId?: string; activeOnly?: boolean }) => Promise<GenerationTask[]>;
}) {
    const {
        projectId,
        nodesRef,
        setNodes,
        applyGenerationTaskResult,
        isDisposed = () => false,
        queryTask = queryGenerationTask,
        listTasks = listGenerationTasks,
    } = params;

    const loadingNodes = nodesRef.current.filter(isLoadingMediaNode);
    if (!loadingNodes.length || isDisposed()) return;

    const cleanupSettledMaskedNode = (nodeId: string, task: GenerationTask) => {
        setNodes((current) => {
            let changed = false;
            const next = current.map((item) => {
                if (item.id !== nodeId || !isLoadingMediaNode(item) || !isSettledMediaNode(item)) return item;
                if (!taskMatchesLoadingNode(task, item)) return item;
                if (item.metadata?.taskStage === undefined && item.metadata?.taskOutcome?.phase === "ready" && item.metadata?.taskStatus === task.status) return item;
                changed = true;
                return {
                    ...item,
                    metadata: {
                        ...item.metadata,
                        taskStage: undefined,
                        taskOutcome: readyTaskOutcome(),
                        taskStatus: task.status,
                    },
                };
            });
            if (changed) nodesRef.current = next;
            return changed ? next : current;
        });
    };

    const applyTerminalTask = async (node: CanvasNodeData, task: GenerationTask, resolvedIds: Set<string>) => {
        if (isDisposed()) return;
        if (!taskMatchesLoadingNode(task, node)) return;
        clearGenerationTaskTelemetry(task.id);
        reconcileTerminalTaskPointsOnce(task.id, (task as { externalTaskId?: string }).externalTaskId);
        if (task.status === "succeeded") {
            await applyGenerationTaskResult(node.id, task).catch(() => {});
            const liveNode = nodesRef.current.find((item) => item.id === node.id);
            if (
                liveNode &&
                liveNode.type === CanvasNodeType.Image &&
                isLoadingMediaNode(liveNode) &&
                canCanvasNodeAcceptGenerationTask(liveNode, task) &&
                (!liveNode.metadata?.taskId || liveNode.metadata.taskId === task.id)
            ) {
                const discovered = discoverNodeImageHistoryFromTasks(liveNode, [task]);
                if (discovered.length > 0) {
                    setNodes((current) => {
                        let changed = false;
                        const next = current.map((item) => {
                            if (item.id !== node.id || !isLoadingMediaNode(item)) return item;
                            if (!canCanvasNodeAcceptGenerationTask(item, task)) return item;
                            if (item.metadata?.taskId && item.metadata.taskId !== task.id) return item;
                            if (item.metadata?.taskClientOperationId && task.clientOperationId && item.metadata.taskClientOperationId !== task.clientOperationId) return item;
                            const outputIndex = typeof item.metadata?.taskOutputIndex === "number" ? item.metadata.taskOutputIndex : 0;
                            const target = discovered.find((entry) => (entry.outputIndex ?? 0) === outputIndex) || discovered[0]!;
                            const synced = syncDiscoveredCanvasNodeHistory(item, discovered);
                            changed = true;
                            return {
                                ...synced,
                                metadata: {
                                    ...synced.metadata,
                                    status: "success" as const,
                                    content: target.content || synced.metadata?.content,
                                    storageKey: target.storageKey || synced.metadata?.storageKey,
                                    assetId: target.assetId || synced.metadata?.assetId,
                                    taskId: task.id,
                                    taskStatus: task.status,
                                    taskOutcome: readyTaskOutcome(),
                                    taskStage: undefined,
                                    taskUpdatedAt: task.updatedAt || new Date().toISOString(),
                                    errorDetails: undefined,
                                },
                            };
                        });
                        if (changed) nodesRef.current = next;
                        return changed ? next : current;
                    });
                }
            }
            cleanupSettledMaskedNode(node.id, task);
            resolvedIds.add(node.id);
            return;
        }
        if (task.status === "failed" || task.status === "cancelled") {
            const detail = task.error || (task.status === "cancelled" ? "任务已取消" : "生成失败");
            setNodes((current) => {
                let changed = false;
                const next = current.map((item) => {
                    if (item.id !== node.id || !isLoadingMediaNode(item)) return item;
                    if (!canCanvasNodeAcceptGenerationTask(item, task)) return item;
                    if (item.metadata?.taskId && item.metadata.taskId !== task.id) return item;
                    if (item.metadata?.taskClientOperationId && task.clientOperationId && item.metadata.taskClientOperationId !== task.clientOperationId) return item;
                    changed = true;
                    return {
                        ...item,
                        metadata: {
                            ...item.metadata,
                            status: "error" as const,
                            taskId: task.id,
                            taskStatus: task.status,
                            taskOutcome: readTaskOutcome(task) || notChargedTaskOutcome(),
                            taskStage: undefined,
                            taskUpdatedAt: task.updatedAt || new Date().toISOString(),
                            errorDetails: detail,
                        },
                    };
                });
                if (changed) nodesRef.current = next;
                return changed ? next : current;
            });
            cleanupSettledMaskedNode(node.id, task);
            resolvedIds.add(node.id);
        }
    };

    const resolvedIds = new Set<string>();
    for (const node of loadingNodes) {
        if (isDisposed()) return;
        const taskId = node.metadata?.taskId;
        if (!taskId) continue;
        const task = await queryTask(taskId).catch(() => null);
        if (task && isTerminalTaskStatus(task.status)) {
            await applyTerminalTask(node, task, resolvedIds);
        }
    }
    const remaining = loadingNodes.filter((node) => !resolvedIds.has(node.id));
    if (!remaining.length || isDisposed()) return;
    const tasks = await listTasks(50, { projectId, activeOnly: false }).catch(() => null);
    if (!tasks?.length || isDisposed()) return;
    for (const node of remaining) {
        if (isDisposed()) return;
        const matched = tasks.find((task) => taskMatchesLoadingNode(task, node));
        if (matched && isTerminalTaskStatus(matched.status)) {
            if (matched.status === "succeeded" && !matched.resultJson?.trim()) {
                const fullTask = await queryTask(matched.id).catch(() => null);
                await applyTerminalTask(node, fullTask || matched, resolvedIds);
            } else {
                await applyTerminalTask(node, matched, resolvedIds);
            }
        }
    }
}

export function useCanvasLoadingNodeReconciler(params: {
    projectId: string;
    projectLoaded: boolean;
    localMode?: boolean;
    nodes: CanvasNodeData[];
    nodesRef: MutableRefObject<CanvasNodeData[]>;
    setNodes: Dispatch<SetStateAction<CanvasNodeData[]>>;
    applyGenerationTaskResult: (nodeId: string, task: GenerationTask) => Promise<void>;
}) {
    const { projectId, projectLoaded, nodes, nodesRef, setNodes, applyGenerationTaskResult } = params;
    const hasLoadingMediaNodes = nodes.some(isLoadingMediaNode);
    const inFlightRef = useRef(false);

    useEffect(() => {
        for (const node of nodes) {
            if (node.type !== CanvasNodeType.Image && node.type !== CanvasNodeType.Video && node.type !== CanvasNodeType.Audio) {
                continue;
            }
            const status = node.metadata?.status;
            const phase = readNodeTaskOutcome(node.metadata)?.phase;
            if (status === "success" || status === "error" || phase === "ready" || phase === "failed") {
                dismissTaskReferenceProgress({ taskId: node.metadata?.taskId });
            }
        }
    }, [nodes]);

    useEffect(() => {
        if (!shouldEnableCanvasLoadingReconciler({ projectId, projectLoaded, hasLoadingMediaNodes })) {
            return;
        }
        let disposed = false;

        const reconcile = async () => {
            if (disposed || inFlightRef.current) return;
            inFlightRef.current = true;
            try {
                await reconcileCanvasLoadingNodes({
                    projectId,
                    nodesRef,
                    setNodes,
                    applyGenerationTaskResult,
                    isDisposed: () => disposed,
                });
            } finally {
                inFlightRef.current = false;
            }
        };

        void reconcile();
        const handleFocus = () => {
            void reconcile();
        };
        const handleVisibilityChange = () => {
            if (document.visibilityState === "visible") void reconcile();
        };
        window.addEventListener("focus", handleFocus);
        document.addEventListener("visibilitychange", handleVisibilityChange);
        const timer = window.setInterval(() => {
            void reconcile();
        }, LOADING_RECONCILE_INTERVAL_MS);

        return () => {
            disposed = true;
            window.removeEventListener("focus", handleFocus);
            document.removeEventListener("visibilitychange", handleVisibilityChange);
            window.clearInterval(timer);
        };
    }, [applyGenerationTaskResult, hasLoadingMediaNodes, nodesRef, projectId, projectLoaded, setNodes]);
}
