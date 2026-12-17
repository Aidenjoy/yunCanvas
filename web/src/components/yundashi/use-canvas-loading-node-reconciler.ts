import { useEffect, useRef, type Dispatch, type MutableRefObject, type SetStateAction } from "react";

import { canCanvasNodeAcceptGenerationTask } from "@/lib/canvas/canvas-generation-task-sync";
import { notChargedTaskOutcome, readTaskOutcome } from "@/lib/task-outcome";
import { listGenerationTasks, queryGenerationTask, type GenerationTask } from "@/services/api/task-center";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";

const LOADING_RECONCILE_INTERVAL_MS = 8_000;

function isLoadingMediaNode(node: CanvasNodeData): boolean {
    if (node.type !== CanvasNodeType.Image && node.type !== CanvasNodeType.Video && node.type !== CanvasNodeType.Audio) {
        return false;
    }
    return node.metadata?.status === "loading";
}

function isTerminalTaskStatus(status: GenerationTask["status"]): boolean {
    return status === "succeeded" || status === "failed" || status === "cancelled";
}

export function useCanvasLoadingNodeReconciler(params: {
    projectId: string;
    projectLoaded: boolean;
    localMode: boolean;
    nodes: CanvasNodeData[];
    nodesRef: MutableRefObject<CanvasNodeData[]>;
    setNodes: Dispatch<SetStateAction<CanvasNodeData[]>>;
    applyGenerationTaskResult: (nodeId: string, task: GenerationTask) => Promise<void>;
}) {
    const { projectId, projectLoaded, localMode, nodes, nodesRef, setNodes, applyGenerationTaskResult } = params;
    const hasLoadingMediaNodes = nodes.some(isLoadingMediaNode);
    const inFlightRef = useRef(false);

    useEffect(() => {
        if (!projectId || !projectLoaded || localMode || !hasLoadingMediaNodes) {
            return;
        }
        let disposed = false;

        const applyTerminalTask = async (node: CanvasNodeData, task: GenerationTask, resolvedIds: Set<string>) => {
            if (disposed) return;
            if (task.status === "succeeded") {
                await applyGenerationTaskResult(node.id, task).catch(() => {});
                resolvedIds.add(node.id);
                return;
            }
            if (task.status === "failed" || task.status === "cancelled") {
                const detail = task.error || (task.status === "cancelled" ? "任务已取消" : "生成失败");
                setNodes((current) => {
                    let changed = false;
                    const next = current.map((item) => {
                        if (item.id !== node.id || item.metadata?.status !== "loading") return item;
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
                resolvedIds.add(node.id);
            }
        };

        const reconcile = async () => {
            if (disposed || inFlightRef.current) return;
            const loadingNodes = nodesRef.current.filter(isLoadingMediaNode);
            if (!loadingNodes.length) return;
            inFlightRef.current = true;
            try {
                const resolvedIds = new Set<string>();
                for (const node of loadingNodes) {
                    if (disposed) return;
                    const taskId = node.metadata?.taskId;
                    if (!taskId) continue;
                    const task = await queryGenerationTask(taskId).catch(() => null);
                    if (task && isTerminalTaskStatus(task.status)) {
                        await applyTerminalTask(node, task, resolvedIds);
                    }
                }
                const remaining = loadingNodes.filter((node) => !resolvedIds.has(node.id));
                if (!remaining.length || disposed) return;
                const tasks = await listGenerationTasks(50, { projectId, activeOnly: false }).catch(() => null);
                if (!tasks?.length || disposed) return;
                for (const node of remaining) {
                    if (disposed) return;
                    const nodeTaskId = node.metadata?.taskId;
                    const matched = nodeTaskId
                        ? tasks.find((task) => task.id === nodeTaskId)
                        : tasks.find((task) => task.clientContext?.nodeId === node.id);
                    if (matched && isTerminalTaskStatus(matched.status)) {
                        await applyTerminalTask(node, matched, resolvedIds);
                    }
                }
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
    }, [applyGenerationTaskResult, hasLoadingMediaNodes, localMode, nodesRef, projectId, projectLoaded, setNodes]);
}
