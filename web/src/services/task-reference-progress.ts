import type { GenerationTask } from "@/services/api/task-center";
import { startOperation } from "@/stores/use-operation-progress";
import { generationTaskNodeId } from "@/lib/canvas/canvas-generation-task-identity";
import { formatReferenceUploadProgressDetail } from "@/lib/operation-progress";

type ReferenceObservationEntry = {
    observation: ReturnType<typeof startOperation>;
    projectId?: string;
};

const observations = new Map<string, ReferenceObservationEntry>();
const latestRequests = new Map<string, number>();
let requestSequence = 0;
export const beginTaskReferenceObservation = () => ++requestSequence;

export function dismissTaskReferenceProgress(target: { taskId?: string }) {
    const taskId = target.taskId?.trim();
    if (!taskId) return;
    const entry = observations.get(taskId);
    if (!entry) return;
    entry.observation.dismiss();
    observations.delete(taskId);
}

export function reconcileActiveTaskReferenceProgress(projectId: string, activeTaskIds: Iterable<string>) {
    const trimmedProjectId = projectId.trim();
    if (!trimmedProjectId) return;
    const activeSet = new Set(activeTaskIds);
    for (const [key, entry] of observations.entries()) {
        if (entry.projectId?.trim() === trimmedProjectId && !activeSet.has(key)) {
            entry.observation.dismiss();
            observations.delete(key);
        }
    }
}

export function publishTaskReferenceProgress(task: GenerationTask, request = beginTaskReferenceObservation()) {
    const key = task.id;
    if (request < (latestRequests.get(key) ?? 0)) return;
    latestRequests.set(key, request);
    let entry = observations.get(key);
    const progress = task.referenceProgress;
    const nodeId = generationTaskNodeId(task);
    const target = task.projectId && nodeId ? { projectId: task.projectId, nodeId, taskId: task.id } : undefined;
    if (progress && task.status === "running") {
        if (!entry) {
            entry = {
                observation: startOperation("上传参考素材", { target }),
                projectId: task.projectId,
            };
            observations.set(key, entry);
        } else {
            entry.projectId = task.projectId;
        }
        entry.observation.update({ ...progress, detail: formatReferenceUploadProgressDetail(progress.phase, progress.label) });
    } else if (entry) {
        if (target) entry.observation.dismiss();
        else if (task.status === "failed") entry.observation.fail("生成任务未完成，请查看任务详情");
        else if (task.status === "succeeded") entry.observation.done("参考素材已确认");
        // A missing snapshot can also be a retry or a lost worker lease.
        // Only a confirmed terminal success is enough to show completion.
        else entry.observation.dismiss();
        observations.delete(key);
    }
}
