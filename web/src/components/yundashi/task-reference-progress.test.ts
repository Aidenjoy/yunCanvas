// @ts-nocheck
import { afterEach, expect, test } from "bun:test";

import type { GenerationTask } from "@/services/api/task-center";
import { dismissTaskReferenceProgress, publishTaskReferenceProgress, reconcileActiveTaskReferenceProgress } from "@/services/task-reference-progress";
import { useOperationProgress } from "@/stores/use-operation-progress";

afterEach(() => useOperationProgress.setState({ entries: {} }));

function runningReferenceTask(id: string, projectId: string, nodeId: string): GenerationTask {
    return {
        id,
        projectId,
        status: "running",
        clientContext: { nodeId },
        referenceProgress: { label: "参考视频 1", phase: "transferring", loadedBytes: 512, totalBytes: 1024, bytesPerSecond: 256, startedAt: 1000, updatedAt: 3000 },
    } as GenerationTask;
}

const currentTaskIds = () => Object.values(useOperationProgress.getState().entries).map((entry) => entry.target?.taskId).sort();

test("终态清理只按 taskId 精确命中，不会误删同节点新任务的参考上传", () => {
    const settledTask = runningReferenceTask("settled-task", "canvas-a", "video-node");
    const freshTask = runningReferenceTask("fresh-task", "canvas-a", "video-node");
    publishTaskReferenceProgress(settledTask);
    publishTaskReferenceProgress(freshTask);
    expect(currentTaskIds()).toEqual(["fresh-task", "settled-task"]);

    dismissTaskReferenceProgress({});
    dismissTaskReferenceProgress({ taskId: "  " });
    expect(currentTaskIds()).toEqual(["fresh-task", "settled-task"]);

    dismissTaskReferenceProgress({ taskId: " settled-task " });
    expect(currentTaskIds()).toEqual(["fresh-task"]);

    dismissTaskReferenceProgress({ taskId: "fresh-task" });
    expect(currentTaskIds()).toEqual([]);
});

test("活跃任务对账清理离开列表的参考上传，保留活跃任务与其他项目", () => {
    publishTaskReferenceProgress(runningReferenceTask("active-task", "canvas-a", "node-a"));
    publishTaskReferenceProgress(runningReferenceTask("stale-task", "canvas-a", "node-b"));
    publishTaskReferenceProgress(runningReferenceTask("other-project-task", "canvas-b", "node-c"));
    expect(currentTaskIds()).toEqual(["active-task", "other-project-task", "stale-task"]);

    reconcileActiveTaskReferenceProgress(" canvas-a ", ["active-task"]);
    expect(currentTaskIds()).toEqual(["active-task", "other-project-task"]);

    reconcileActiveTaskReferenceProgress("canvas-a", []);
    expect(currentTaskIds()).toEqual(["other-project-task"]);

    dismissTaskReferenceProgress({ taskId: "active-task" });
    dismissTaskReferenceProgress({ taskId: "other-project-task" });
    expect(currentTaskIds()).toEqual([]);
});
