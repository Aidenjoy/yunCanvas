// @ts-nocheck
import { describe, expect, test } from "bun:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { App } from "antd";

import { CanvasNodeActionContext } from "@/components/canvas/canvas-node-action-context";
import { CanvasNodeType, type CanvasConnection, type CanvasNodeData } from "@/types/canvas";
import { YundashiComposerUploadMenu, YundashiComposerUploadNotice } from "./yundashi-composer-upload-menu";
import {
    buildAssetReferenceNode,
    buildReferenceConnections,
    buildUploadedImageReferenceNode,
    checkReferenceImageQuota,
    computeLeftReferencePositions,
} from "./yundashi-composer-upload-utils";

describe("yundashi composer upload reference helpers", () => {
    const targetNode: CanvasNodeData = {
        id: "target-vid-1",
        type: CanvasNodeType.Video,
        title: "视频节点",
        position: { x: 600, y: 200 },
        width: 480,
        height: 270,
        metadata: {},
    };

    test("builds uploaded local image reference nodes and connects them to target node", () => {
        const uploaded = {
            url: "/api/resources/res-local-1/file",
            storageKey: "resource:res-local-1",
            width: 1920,
            height: 1080,
            bytes: 123456,
            mimeType: "image/png",
        };
        const pos = computeLeftReferencePositions(targetNode, [targetNode], [], [{ width: 320, height: 180 }]);
        const node = buildUploadedImageReferenceNode("character_ref.png", uploaded, pos[0]);
        const conns = buildReferenceConnections([node], targetNode.id);

        expect(node.type).toBe(CanvasNodeType.Image);
        expect(node.title).toBe("character_ref");
        expect(node.metadata?.storageKey).toBe("resource:res-local-1");
        expect(node.position.x).toBeLessThan(targetNode.position.x);
        expect(conns.length).toBe(1);
        expect(conns[0]).toMatchObject({ fromNodeId: node.id, toNodeId: targetNode.id });
    });

    test("builds asset-library reference node with zero re-upload preserving storageKey and assetId", () => {
        const asset = {
            id: "asset-img-99",
            kind: "image",
            title: "主角设定图",
            data: {
                storageKey: "resource:res-asset-99",
                url: "/api/resources/res-asset-99/file",
                width: 1024,
                height: 1024,
                mimeType: "image/png",
            },
        };
        const node = buildAssetReferenceNode(asset as never, { x: 180, y: 200 });
        expect(node).not.toBeNull();
        expect(node!.metadata?.assetId).toBe("asset-img-99");
        expect(node!.metadata?.storageKey).toBe("resource:res-asset-99");
        expect(node!.metadata?.content).toBe("/api/resources/res-asset-99/file");
        expect(node!.title).toBe("主角设定图");
    });

    test("stacks new left reference nodes vertically below existing left references without overlap", () => {
        const existingLeft: CanvasNodeData = {
            id: "existing-ref-1",
            type: CanvasNodeType.Image,
            title: "已有参考图",
            position: { x: 200, y: 200 },
            width: 300,
            height: 200,
            metadata: {},
        };
        const existingConns: CanvasConnection[] = [
            { id: "c-1", fromNodeId: "existing-ref-1", toNodeId: targetNode.id },
        ];
        const positions = computeLeftReferencePositions(
            targetNode,
            [targetNode, existingLeft],
            existingConns,
            [
                { width: 300, height: 180 },
                { width: 300, height: 180 },
            ],
        );

        expect(positions.length).toBe(2);
        // Must start below existingLeft bottom (200 + 200 = 400) + gap (48)
        expect(positions[0].y).toBe(448);
        // Second node must be strictly below first node (448 + 180 + 48 = 676)
        expect(positions[1].y).toBe(676);
        expect(positions[0].x).toBeLessThan(targetNode.position.x);
    });

    test("enforces model reference image quota with clear Chinese warning", () => {
        expect(checkReferenceImageQuota(2, 2, 5)).toEqual({ ok: true });
        expect(checkReferenceImageQuota(0, 3, undefined)).toEqual({ ok: true });

        const partial = checkReferenceImageQuota(3, 3, 5);
        expect(partial.ok).toBe(false);
        if (!partial.ok) {
            expect(partial.remaining).toBe(2);
            expect(partial.message).toContain("最多支持 5 张参考图");
            expect(partial.message).toContain("最多还可添加 2 张");
        }

        const full = checkReferenceImageQuota(5, 1, 5);
        expect(full.ok).toBe(false);
        if (!full.ok) {
            expect(full.remaining).toBe(0);
            expect(full.message).toContain("已达上限");
        }
    });

    test("renders upload reference button when CanvasNodeActionContext provides attach callbacks and degrades safely without them", () => {
        const mockConfig = { model: "doubao-seedream-5-5", channels: [], models: [] } as never;

        // 1. With Provider callbacks -> renders [aria-label="上传参考图"] for image & video, not for text
        const htmlImage = renderToStaticMarkup(
            React.createElement(
                App,
                null,
                React.createElement(
                    CanvasNodeActionContext.Provider,
                    {
                        value: {
                            attachReferenceFiles: async () => {},
                            attachReferenceAssets: async () => {},
                        },
                    },
                    React.createElement(YundashiComposerUploadMenu, {
                        node: targetNode,
                        mode: "image",
                        config: mockConfig,
                        activeReferences: [],
                    }),
                ),
            ),
        );
        expect(htmlImage).toContain('aria-label="上传参考图"');
        expect(htmlImage).toContain("上传");

        const htmlVideo = renderToStaticMarkup(
            React.createElement(
                App,
                null,
                React.createElement(
                    CanvasNodeActionContext.Provider,
                    {
                        value: {
                            attachReferenceFiles: async () => {},
                            attachReferenceAssets: async () => {},
                        },
                    },
                    React.createElement(YundashiComposerUploadMenu, {
                        node: targetNode,
                        mode: "video",
                        config: mockConfig,
                        activeReferences: [],
                    }),
                ),
            ),
        );
        expect(htmlVideo).toContain('aria-label="上传参考图"');

        const htmlText = renderToStaticMarkup(
            React.createElement(
                App,
                null,
                React.createElement(
                    CanvasNodeActionContext.Provider,
                    {
                        value: {
                            attachReferenceFiles: async () => {},
                            attachReferenceAssets: async () => {},
                        },
                    },
                    React.createElement(YundashiComposerUploadMenu, {
                        node: targetNode,
                        mode: "text",
                        config: mockConfig,
                        activeReferences: [],
                    }),
                ),
            ),
        );
        expect(htmlText).not.toContain('aria-label="上传参考图"');

        // 2. Without callbacks -> degrades safely without throwing or rendering button
        const htmlEmpty = renderToStaticMarkup(
            React.createElement(
                App,
                null,
                React.createElement(
                    CanvasNodeActionContext.Provider,
                    { value: {} },
                    React.createElement(YundashiComposerUploadMenu, {
                        node: targetNode,
                        mode: "image",
                        config: mockConfig,
                        activeReferences: [],
                    }),
                ),
            ),
        );
        expect(htmlEmpty).not.toContain('aria-label="上传参考图"');

        // 3. Quota warning renders visible role="alert" banner independent of hidden .ant-message
        const quota = checkReferenceImageQuota(13, 2, 14);
        expect(quota.ok).toBe(false);
        if (!quota.ok) {
            const alertHtml = renderToStaticMarkup(
                React.createElement(YundashiComposerUploadNotice, {
                    notice: { type: "warning", text: quota.message },
                    onClose: () => {},
                }),
            );
            expect(alertHtml).toContain('role="alert"');
            expect(alertHtml).toContain("z-index:2300");
            expect(alertHtml).toContain("当前模型最多支持 14 张参考图，当前已有 13 张，最多还可添加 1 张");
        }
    });
});
