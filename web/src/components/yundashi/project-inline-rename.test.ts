// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { patchCanvasDocument } from "@/services/api/operations";
import { http } from "@/services/api/request";

describe("/projects 行内重命名持久化", () => {
    test("patchCanvasDocument 发送 canvas.document.patch 并携带 fields.title", async () => {
        const originalPost = http.post;
        let capturedUrl = "";
        let capturedBody: any = null;
        http.post = (async (url: string, body?: unknown) => {
            capturedUrl = url;
            capturedBody = body;
            return { canvasId: "proj-1", revision: 2, title: "新画布标题" };
        }) as typeof http.post;

        try {
            const res = await patchCanvasDocument({
                canvasId: "proj-1",
                baseRevision: 1,
                fields: { title: "新画布标题" },
                operationId: "op-rename-1",
            });
            expect(capturedUrl).toBe("/ops/canvas.document.patch");
            expect(capturedBody?.params?.canvasId).toBe("proj-1");
            expect(capturedBody?.params?.baseRevision).toBe(1);
            expect(capturedBody?.params?.fields).toEqual({ title: "新画布标题" });
            expect(res.title).toBe("新画布标题");
        } finally {
            http.post = originalPost;
        }
    });
});
