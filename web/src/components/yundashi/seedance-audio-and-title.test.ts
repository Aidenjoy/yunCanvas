// @ts-nocheck
import fs from "node:fs";
import path from "node:path";
import { describe, expect, test } from "bun:test";

import { buildGenerationConfig } from "@/lib/canvas/canvas-generation-config";
import { buildImageGenerationNodeTitle } from "@/lib/canvas/canvas-generation-title";
import { sanitizeServerVideoCapability } from "@/lib/model-capabilities";
import { defaultVideoCapabilityConfig } from "@/lib/model-capabilities-video";
import { defaultConfig } from "@/stores/use-config-store";
import { CanvasNodeType } from "@/types/canvas";

describe("Seedance 2.x 音频能力与再生成标题继承", () => {
    test("model-capabilities.json 中 Seedance 2.x 完整通过 sanitizeServerVideoCapability 校验", () => {
        const catalogPath = path.resolve(import.meta.dir, "../../../..", "yuncanvas-shell/catalog/model-capabilities.json");
        const catalog = JSON.parse(fs.readFileSync(catalogPath, "utf8"));
        for (const model of ["doubao-seedance-2.0", "doubao-seedance-2.5-flash", "doubao-seedance-2.5"]) {
            const parsed = sanitizeServerVideoCapability(catalog[model]?.videoCapabilities);
            expect(parsed).not.toBeNull();
            expect(parsed.generateAudio).toEqual({ supported: true, default: true });
            expect(parsed.returnLastFrame).toEqual({ supported: false, default: false });
            expect(defaultVideoCapabilityConfig("openai-videos", model).generateAudio).toEqual({ supported: true, default: true });
        }
    });

    test("buildGenerationConfig 清理不支持的布尔能力并保留同模型显式 false", () => {
        const catalogPath = path.resolve(import.meta.dir, "../../../..", "yuncanvas-shell/catalog/model-capabilities.json");
        const catalog = JSON.parse(fs.readFileSync(catalogPath, "utf8"));
        const seedance25Cap = sanitizeServerVideoCapability(catalog["doubao-seedance-2.5"].videoCapabilities);
        const wan3Cap = sanitizeServerVideoCapability(catalog["wan3.0-video"].videoCapabilities);
        const config = {
            ...defaultConfig,
            videoModel: "beeftv::doubao-seedance-2.5",
            channels: [
                {
                    id: "beeftv",
                    name: "beeftv",
                    interfaceType: "openai-videos",
                    apiUrl: "http://127.0.0.1:18080",
                    apiKey: "test",
                    enabled: true,
                    models: ["doubao-seedance-2.5", "wan3.0-video"],
                    modelConfigs: [
                        { id: "doubao-seedance-2.5", name: "doubao-seedance-2.5", capability: "video", enabled: true, videoCapabilitiesVersion: catalog["doubao-seedance-2.5"].videoCapabilitiesVersion, capabilityConfig: { version: 1, video: seedance25Cap } },
                        { id: "wan3.0-video", name: "wan3.0-video", capability: "video", enabled: true, videoCapabilitiesVersion: catalog["wan3.0-video"].videoCapabilitiesVersion, capabilityConfig: { version: 1, video: wan3Cap } },
                    ],
                },
            ],
        };

        const unsupported = buildGenerationConfig(config, {
            id: "v-1",
            type: CanvasNodeType.Video,
            title: "v",
            position: { x: 0, y: 0 },
            width: 300,
            height: 200,
            metadata: { model: "beeftv::wan3.0-video", generateAudio: "false", returnLastFrame: "true" },
        }, "video");
        expect(unsupported.videoGenerateAudio).toBe("");
        expect(unsupported.videoReturnLastFrame).toBe("");

        const seedanceExplicitFalse = buildGenerationConfig(config, {
            id: "v-2",
            type: CanvasNodeType.Video,
            title: "v",
            position: { x: 0, y: 0 },
            width: 300,
            height: 200,
            metadata: { model: "beeftv::doubao-seedance-2.5", generateAudio: "false", returnLastFrame: "true" },
        }, "video");
        expect(seedanceExplicitFalse.videoGenerateAudio).toBe("false");
    });

    test("buildImageGenerationNodeTitle 优先继承源节点自定义标题，默认标题回退提示词前 32 字", () => {
        const customSource = {
            id: "img-1",
            type: CanvasNodeType.Image,
            title: "镜头5 首帧",
            position: { x: 0, y: 0 },
            width: 300,
            height: 200,
            metadata: {},
        };
        expect(buildImageGenerationNodeTitle("很长的一段提示词用来测试不会覆盖自定义标题", customSource)).toBe("镜头5 首帧");

        const defaultSource = {
            ...customSource,
            title: "图片",
        };
        const longPrompt = "12345678901234567890123456789012EXTRA";
        expect(buildImageGenerationNodeTitle(longPrompt, defaultSource)).toBe("12345678901234567890123456789012");
    });
});
