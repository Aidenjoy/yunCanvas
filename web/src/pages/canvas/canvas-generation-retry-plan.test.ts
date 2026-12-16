import assert from "node:assert/strict";
import { describe, it } from "node:test";

import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import { resolveRetrySubmissionContext } from "./canvas-generation-retry-plan";

function makeNode(metadata: CanvasNodeData["metadata"]): CanvasNodeData {
    return {
        id: "node-1",
        type: CanvasNodeType.Image,
        title: "node-1",
        position: { x: 0, y: 0 },
        metadata,
    } as unknown as CanvasNodeData;
}

describe("resolveRetrySubmissionContext", () => {
    it("reuses taskClientOperationId when generationSubmissionState is submitting", async () => {
        const res = await resolveRetrySubmissionContext({
            nodeType: CanvasNodeType.Image,
            primaryTarget: makeNode({
                taskClientOperationId: "op-old",
                generationSubmissionState: "submitting",
            }),
            storedVideoFallbackError: null,
            skipStoredVideoRetry: false,
        });
        assert.deepEqual(res, { clientOperationId: "op-old" });
    });

    it("reuses taskClientOperationId when generationSubmissionState is unknown", async () => {
        const res = await resolveRetrySubmissionContext({
            nodeType: CanvasNodeType.Image,
            primaryTarget: makeNode({
                taskClientOperationId: "op-old",
                generationSubmissionState: "unknown",
            }),
            storedVideoFallbackError: null,
            skipStoredVideoRetry: false,
        });
        assert.deepEqual(res, { clientOperationId: "op-old" });
    });

    it("generates a new clientOperationId when generationSubmissionState is rejected", async () => {
        const res = await resolveRetrySubmissionContext({
            nodeType: CanvasNodeType.Image,
            primaryTarget: makeNode({
                taskClientOperationId: "op-old",
                generationSubmissionState: "rejected",
            }),
            storedVideoFallbackError: null,
            skipStoredVideoRetry: false,
        });
        assert.ok(res.clientOperationId);
        assert.notEqual(res.clientOperationId, "op-old");
    });
});
