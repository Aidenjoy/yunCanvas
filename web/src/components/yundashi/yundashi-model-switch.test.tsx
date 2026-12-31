import assert from "node:assert/strict";
import test, { describe } from "node:test";
import { renderToStaticMarkup } from "react-dom/server";

import { CanvasImageSettingsPopover } from "@/components/canvas/canvas-image-settings-popover";
import { CanvasVideoSettingsPopover } from "@/components/canvas/canvas-video-settings-popover";
import { ImageSizePicker } from "@/components/image-size-picker";
import { SeedreamSizePicker } from "@/components/seedream-size-picker";
import {
    canRenderComposerImageSettings,
    canRenderComposerImageSizePicker,
    canRenderComposerVideoSettings,
    composeComposerImageSwitchParams,
    composeComposerModelSwitchPatch,
    composerImageSizeOptions,
    normalizeComposerModelId,
    resolveComposerImageCapability,
    resolveComposerVideoCapability,
} from "@/components/yundashi/yundashi-model-switch";
import { VideoSettingsPanel } from "@/components/video-settings-panel";
import { buildGenerationConfig } from "@/lib/canvas/canvas-generation-config";
import { applyNodeConfigPatch } from "@/lib/canvas/canvas-project-domain";
import { canvasThemes } from "@/lib/canvas-theme";
import { imagePresetValue, imageSizePresets, imageTierAvailable } from "@/lib/image-size-presets";
import { defaultImageCapabilityConfig } from "@/lib/model-capabilities";
import type { ImageCapabilityConfig } from "@/lib/model-capabilities";
import { defaultVideoCapabilityConfig } from "@/lib/model-capabilities-video";
import { mergedImageCapabilityConfig } from "@/lib/model-selection";
import { isVideoResolutionMatch } from "@/lib/video-generation-options";
import { savedVideoSettings, useCreationPreferencesStore } from "@/stores/use-creation-preferences-store";
import { createModelChannel, defaultConfig, selectableModelsByCapability, type AiConfig, type ModelChannel } from "@/stores/use-config-store";
import { CanvasNodeType, type CanvasNodeData, type CanvasNodeMetadata } from "@/types/canvas";

const SEEDREAM_MODEL = "doubao-seedream-5-0-260128";
const SEEDREAM_ID = `beeftv::${SEEDREAM_MODEL}`;
const ASPECT_MODEL = "gemini-2.5-flash-image";
const ASPECT_ID = `beeftv::${ASPECT_MODEL}`;
const NO_SIZE_MODEL = "no-size-image";
const NO_SIZE_ID = `beeftv::${NO_SIZE_MODEL}`;
const GENERIC_IMAGE_MODEL = "gpt-image-1";
const GENERIC_IMAGE_ID = `beeftv::${GENERIC_IMAGE_MODEL}`;
const WAN_VIDEO_MODEL = "wan3.0-video";
const WAN_VIDEO_ID = `beeftv::${WAN_VIDEO_MODEL}`;
const VL_2K_ID = "beeftv::vid-2k";
const VL_1440_ID = "beeftv::vid-1440";
const VL_4K_PIXEL_ID = "beeftv::vid-2160";
const VL_4K_LABEL_ID = "beeftv::vid-4k-label";
const BROKEN_VIDEO_ID = "beeftv::broken-video";
const ARK_VIDEO_ID = "ark::doubao-seedance-2.0";

function imageCapabilityConfig(image: ImageCapabilityConfig): { version: number; image: ImageCapabilityConfig } {
    return { version: 1, image };
}

function seedreamImageCapability(): ImageCapabilityConfig {
    const capability = defaultImageCapabilityConfig("openai-image", SEEDREAM_MODEL);
    assert.equal(capability.size.parameter, "size");
    assert.equal(capability.size.allowCustom, true);
    assert.deepEqual(capability.size.values, ["2K", "3K", "4K"]);
    assert.equal(capability.size.default, "2K");
    return capability;
}

function aspectRatioImageCapability(): ImageCapabilityConfig {
    return {
        ...defaultImageCapabilityConfig("openai-image", ASPECT_MODEL),
        size: { parameter: "aspect_ratio", values: ["1:1", "16:9", "9:16"], default: "1:1", allowCustom: false },
        quality: { supported: true, values: ["1k", "2k"], default: "1k" },
        transparentBackground: { supported: false, default: false },
        maxOutputs: 1,
    };
}

function noSizeImageCapability(): ImageCapabilityConfig {
    return {
        ...defaultImageCapabilityConfig("openai-image", NO_SIZE_MODEL),
        size: { parameter: "none", values: [], default: "", allowCustom: false },
        quality: { supported: false, values: [], default: "auto" },
        transparentBackground: { supported: false, default: false },
        maxOutputs: 1,
    };
}

function videoCapabilityConfig(options: {
    ratios: string[];
    defaultRatio: string;
    resolutions: string[];
    defaultResolution: string;
    durationValues: number[];
    durationDefault?: number;
    controls?: { seed?: boolean };
}) {
    const capability = defaultVideoCapabilityConfig();
    return {
        version: 1,
        video: {
            ...capability,
            duration: { selection: "enum" as const, values: options.durationValues, default: options.durationDefault ?? options.durationValues[0] ?? 5 },
            ratios: options.ratios,
            defaultRatio: options.defaultRatio,
            resolutions: options.resolutions,
            defaultResolution: options.defaultResolution,
            generateAudio: { supported: false, default: false },
            watermark: { supported: false, default: false },
            ...(options.controls ? { controls: options.controls } : {}),
        },
    };
}

function makeCatalog(): AiConfig {
    const beeftv = createModelChannel({
        id: "beeftv",
        name: "云大师",
        baseUrl: "http://127.0.0.1:18080",
        apiKey: "test",
        apiFormat: "openai",
        scope: "system",
        pinned: true,
        enabled: true,
        legacyIds: ["old-beeftv"],
        models: [
            SEEDREAM_MODEL,
            ASPECT_MODEL,
            NO_SIZE_MODEL,
            GENERIC_IMAGE_MODEL,
            WAN_VIDEO_MODEL,
            "vid-2k",
            "vid-1440",
            "vid-2160",
            "vid-4k-label",
            "broken-video",
        ],
        modelAliases: { "seedream-5.0": SEEDREAM_MODEL, "alias-2k": "vid-2k" },
        modelProfiles: [
            { model: SEEDREAM_MODEL, capability: "image", protocol: "openai-image", imageCapabilitiesVersion: "v1", capabilityConfig: imageCapabilityConfig(seedreamImageCapability()) },
            { model: ASPECT_MODEL, capability: "image", protocol: "openai-image", imageCapabilitiesVersion: "v1", capabilityConfig: imageCapabilityConfig(aspectRatioImageCapability()) },
            { model: NO_SIZE_MODEL, capability: "image", protocol: "openai-image", imageCapabilitiesVersion: "v1", capabilityConfig: imageCapabilityConfig(noSizeImageCapability()) },
            { model: GENERIC_IMAGE_MODEL, capability: "image", protocol: "openai-image", imageCapabilitiesVersion: "v1", capabilityConfig: imageCapabilityConfig(defaultImageCapabilityConfig("openai-image", GENERIC_IMAGE_MODEL)) },
            { model: WAN_VIDEO_MODEL, capability: "video", protocol: "openai-videos", videoCapabilitiesVersion: "v1", capabilityConfig: videoCapabilityConfig({ ratios: ["16:9", "9:16", "1:1"], defaultRatio: "16:9", resolutions: ["480p", "720p", "1080p"], defaultResolution: "720p", durationValues: [5, 10] }) },
            { model: "vid-2k", capability: "video", protocol: "openai-videos", videoCapabilitiesVersion: "v1", capabilityConfig: videoCapabilityConfig({ ratios: ["16:9", "9:16"], defaultRatio: "16:9", resolutions: ["768p", "1080p", "2K"], defaultResolution: "1080p", durationValues: [5, 10] }) },
            { model: "vid-1440", capability: "video", protocol: "openai-videos", videoCapabilitiesVersion: "v1", capabilityConfig: videoCapabilityConfig({ ratios: ["16:9", "9:16"], defaultRatio: "16:9", resolutions: ["480p", "720p", "1440p"], defaultResolution: "720p", durationValues: [5] }) },
            { model: "vid-2160", capability: "video", protocol: "openai-videos", videoCapabilitiesVersion: "v1", capabilityConfig: videoCapabilityConfig({ ratios: ["16:9"], defaultRatio: "16:9", resolutions: ["2160p"], defaultResolution: "2160p", durationValues: [5] }) },
            { model: "vid-4k-label", capability: "video", protocol: "openai-videos", videoCapabilitiesVersion: "v1", capabilityConfig: videoCapabilityConfig({ ratios: ["16:9"], defaultRatio: "16:9", resolutions: ["4K"], defaultResolution: "4K", durationValues: [5] }) },
            {
                model: "broken-video",
                capability: "video",
                protocol: "openai-videos",
                imageCapabilitiesVersion: "v1",
                capabilityConfig: imageCapabilityConfig(aspectRatioImageCapability()),
            },
        ],
    });
    const ark = createModelChannel({
        id: "ark",
        name: "方舟",
        baseUrl: "https://ark.cn-beijing.volces.com/api/v3",
        apiKey: "test",
        apiFormat: "openai",
        interfaceType: "volcengine-ark-video",
        enabled: true,
        models: ["doubao-seedance-2.0"],
        modelProfiles: [
            {
                model: "doubao-seedance-2.0",
                capability: "video",
                protocol: "volcengine-ark-video",
                videoCapabilitiesVersion: "v1",
                capabilityConfig: videoCapabilityConfig({ ratios: ["16:9", "9:16"], defaultRatio: "16:9", resolutions: ["480p", "720p", "1080p"], defaultResolution: "720p", durationValues: [5, 10], controls: { seed: true } }),
            },
        ],
    });
    const channels: ModelChannel[] = [beeftv, ark];
    return {
        ...defaultConfig,
        channels,
        imageModel: SEEDREAM_ID,
        videoModel: WAN_VIDEO_ID,
        models: channels.flatMap((channel) => channel.models.map((model) => `${channel.id}::${model}`)),
    };
}

function makeNode(type: CanvasNodeType.Image | CanvasNodeType.Video, metadata: Partial<CanvasNodeMetadata>): CanvasNodeData {
    return {
        id: "node-1",
        type,
        title: type === CanvasNodeType.Image ? "图片" : "视频",
        position: { x: 0, y: 0 },
        width: 320,
        height: 180,
        metadata: { ...metadata },
    };
}

function resetVideoPreferences(preferences: Parameters<typeof savedVideoSettings>[0] = {}) {
    useCreationPreferencesStore.setState({ preferences });
}

describe("画布 Composer 模型多轮来回切换（尺寸设置不消失）", () => {
    test("生图：真实 Seedream 5.0（allowCustom）不回填 auto / 16:9 脏值，精确回填 2K", () => {
        const config = makeCatalog();
        const catalogSnapshot = JSON.stringify(config.channels);

        const fromNone = composeComposerImageSwitchParams(config, SEEDREAM_ID, { size: "auto" });
        assert.equal(fromNone.model, SEEDREAM_ID);
        assert.equal(fromNone.size, "2K");
        assert.equal(fromNone.quality, "auto");

        const fromAspect = composeComposerImageSwitchParams(config, SEEDREAM_ID, { size: "16:9", quality: "1k" });
        assert.equal(fromAspect.size, "2K");
        assert.equal(fromAspect.quality, "auto");

        const fromPixels = composeComposerImageSwitchParams(config, "seedream-5.0", { size: "2048x2048" });
        assert.equal(fromPixels.model, SEEDREAM_ID);
        assert.equal(fromPixels.size, "2048x2048");

        assert.equal(JSON.stringify(config.channels), catalogSnapshot);
    });

    test("生图：none / aspect_ratio / Seedream 多轮切换，控件可见且真实 ImageSizePicker 有可选项", () => {
        const config = makeCatalog();
        const catalogSnapshot = JSON.stringify(config.channels);
        const imageOptions = selectableModelsByCapability(config, "image");
        assert.ok(imageOptions.includes(SEEDREAM_ID));
        assert.ok(imageOptions.includes(ASPECT_ID));

        let node = makeNode(CanvasNodeType.Image, { model: ASPECT_ID, size: "16:9", quality: "2k" });
        const chain: Array<{ target: string; visibleSettings: boolean; visiblePicker: boolean; expectSize: string; label: string }> = [
            { target: SEEDREAM_ID, visibleSettings: true, visiblePicker: true, expectSize: "2K", label: "从 aspect_ratio 16:9 切到 Seedream" },
            { target: NO_SIZE_ID, visibleSettings: false, visiblePicker: false, expectSize: "auto", label: "切到无尺寸模型" },
            { target: SEEDREAM_ID, visibleSettings: true, visiblePicker: true, expectSize: "2K", label: "从 none(auto) 切回 Seedream" },
            { target: ASPECT_ID, visibleSettings: true, visiblePicker: true, expectSize: "1:1", label: "从 Seedream 2K 切到 aspect_ratio" },
            { target: "no-size-image", visibleSettings: false, visiblePicker: false, expectSize: "auto", label: "裸 ID 切到无尺寸模型" },
            { target: "seedream-5.0", visibleSettings: true, visiblePicker: true, expectSize: "2K", label: "别名切回 Seedream" },
            { target: "old-beeftv::gemini-2.5-flash-image", visibleSettings: true, visiblePicker: true, expectSize: "1:1", label: "旧渠道前缀切到 aspect_ratio" },
            { target: SEEDREAM_ID, visibleSettings: true, visiblePicker: true, expectSize: "2K", label: "再次切回 Seedream" },
        ];

        for (const step of chain) {
            const patch = composeComposerModelSwitchPatch(config, node, step.target, "image");
            node = applyNodeConfigPatch(node, patch);
            const generation = buildGenerationConfig(config, node, "image");
            const merged = mergedImageCapabilityConfig(config, generation.model);
            const { modelId, merged: helperMerged } = resolveComposerImageCapability(config, generation.model);
            const options = composerImageSizeOptions(helperMerged);
            const realPickerPresets = imageSizePresets(merged).filter((preset) => imageTierAvailable(merged, preset.tier));
            const seedreamTiers = helperMerged.size.values.filter((value) => /^\d+(?:\.\d+)?K$/i.test(value));

            assert.equal(patch.model, modelId, step.label);
            assert.ok(imageOptions.includes(patch.model), step.label);
            assert.equal(canRenderComposerImageSettings(config, generation.model), step.visibleSettings, step.label);
            assert.equal(canRenderComposerImageSizePicker(config, generation.model), step.visiblePicker, step.label);
            assert.equal(node.metadata?.size, step.expectSize, step.label);

            if (step.visiblePicker) {
                assert.ok(options.length > 0, `${step.label}: helper options 非空`);
                assert.ok(realPickerPresets.length > 0 || seedreamTiers.length > 0, `${step.label}: 真实 ImageSizePicker/SeedreamSizePicker 有可选项`);
                const pickerValues = realPickerPresets.map((preset) => imagePresetValue(merged, preset));
                if (seedreamTiers.length === 0) {
                    assert.ok(pickerValues.includes(generation.size), `${step.label}: 当前值落在真实预设集合内`);
                }
            }
            assert.equal(JSON.stringify(config.channels), catalogSnapshot, `${step.label}: catalog 未被原地修改`);
        }
    });

    test("生图：真实组件渲染断言（CanvasImageSettingsPopover / ImageSizePicker / SeedreamSizePicker）", () => {
        const config = makeCatalog();
        const seedreamMerged = mergedImageCapabilityConfig(config, SEEDREAM_ID);
        const seedreamMarkup = renderToStaticMarkup(<SeedreamSizePicker profile={seedreamMerged} size="2K" layers={false} onChange={() => undefined} />);
        assert.ok(seedreamMarkup.includes("2K"));
        assert.ok(seedreamMarkup.includes("3K"));
        assert.ok(seedreamMarkup.includes("4K"));
        assert.ok(seedreamMarkup.includes("自适应"));

        const aspectMerged = mergedImageCapabilityConfig(config, ASPECT_ID);
        const aspectMarkup = renderToStaticMarkup(<ImageSizePicker profile={aspectMerged} size="1:1" quality="1k" onChange={() => undefined} presetsOnly />);
        assert.ok(aspectMarkup.includes("1:1"));
        assert.ok(aspectMarkup.includes("16:9"));
        assert.ok(!aspectMarkup.includes("未配置预设尺寸"));

        const seedreamConfig: AiConfig = { ...config, model: SEEDREAM_ID, imageModel: SEEDREAM_ID, size: "2K" };
        const seedreamPopover = renderToStaticMarkup(<CanvasImageSettingsPopover config={seedreamConfig} onConfigChange={() => undefined} />);
        assert.ok(seedreamPopover.includes("canvas-generation-settings-trigger"));
        assert.ok(seedreamPopover.includes("2K"));

        const aspectConfig: AiConfig = { ...config, model: ASPECT_ID, imageModel: ASPECT_ID, size: "16:9", quality: "2k" };
        const aspectPopover = renderToStaticMarkup(<CanvasImageSettingsPopover config={aspectConfig} onConfigChange={() => undefined} />);
        assert.ok(aspectPopover.includes("canvas-generation-settings-trigger"));
        assert.ok(aspectPopover.includes("16:9"));

        const noneConfig: AiConfig = { ...config, model: NO_SIZE_ID, imageModel: NO_SIZE_ID, size: "auto" };
        assert.equal(renderToStaticMarkup(<CanvasImageSettingsPopover config={noneConfig} onConfigChange={() => undefined} />), "");
    });

    test("生图：默认能力 allowCustom 不把跨体系比例串/auto 盲放行", () => {
        const config = makeCatalog();
        const merged = mergedImageCapabilityConfig(config, GENERIC_IMAGE_ID);
        const options = composerImageSizeOptions(merged);
        assert.ok(options.length > 0);
        assert.ok(options.includes("auto"));

        const fromAspect = composeComposerImageSwitchParams(config, GENERIC_IMAGE_ID, { size: "16:9" });
        assert.notEqual(fromAspect.size, "16:9");
        assert.ok(options.includes(fromAspect.size));

        const fromAuto = composeComposerImageSwitchParams(config, GENERIC_IMAGE_ID, { size: "auto" });
        assert.equal(fromAuto.size, "auto");

        const fromPixels = composeComposerImageSwitchParams(config, GENERIC_IMAGE_ID, { size: "1536x1024" });
        assert.equal(fromPixels.size, "1536x1024");
    });

    test("生图：局部重绘共用切换入口，parameter none 写入 auto 而非 1:1", () => {
        const config = makeCatalog();
        const toNone = composeComposerImageSwitchParams(config, NO_SIZE_ID, { size: "16:9", quality: "high" });
        assert.equal(toNone.model, NO_SIZE_ID);
        assert.equal(toNone.size, "auto");
        assert.equal(toNone.quality, "auto");
        assert.equal(toNone.transparentBackground, "false");

        const backToSeedream = composeComposerImageSwitchParams(config, "seedream-5.0", { size: "auto" });
        assert.equal(backToSeedream.size, "2K");
    });
});

describe("生视频模型切换：偏好恢复、Ark 清理、分辨率别名与缺失 video 兜底", () => {
    test("resolveComposerVideoCapability 对缺少 video 字段的 profile 安全兜底默认能力", () => {
        const config = makeCatalog();
        const resolved = resolveComposerVideoCapability(config, BROKEN_VIDEO_ID);
        assert.equal(resolved.modelId, BROKEN_VIDEO_ID);
        assert.ok(resolved.profile.ratios.length > 0);
        assert.ok(resolved.profile.resolutions.length > 0);
        assert.equal(canRenderComposerVideoSettings(config, BROKEN_VIDEO_ID), true);

        const patch = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: WAN_VIDEO_ID }), BROKEN_VIDEO_ID, "video");
        assert.equal(patch.model, BROKEN_VIDEO_ID);
        assert.ok(patch.size && resolved.profile.ratios.includes(patch.size));
    });

    test("优先恢复 videoByModel 偏好，切离方舟 Seedance 清理 arkPrivateAssetUpload", () => {
        const config = makeCatalog();
        const catalogSnapshot = JSON.stringify(config.channels);
        const savedPreferences = {
            video: { model: ARK_VIDEO_ID },
            videoByModel: {
                [ARK_VIDEO_ID]: { ratio: "9:16", seconds: "10", videoQuality: "1080p", arkPrivateAssetUpload: "false", h3Options: { seed: 42 } },
                [VL_2K_ID]: { ratio: "9:16", seconds: "10", videoQuality: "2K" },
            },
        };
        resetVideoPreferences(savedPreferences);
        try {
            const savedForArk = savedVideoSettings(useCreationPreferencesStore.getState().preferences, ARK_VIDEO_ID, config.videoModel);
            assert.equal(savedForArk?.ratio, "9:16");

            const to2k = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: WAN_VIDEO_ID }), VL_2K_ID, "video");
            assert.equal(to2k.size, "9:16");
            assert.equal(to2k.seconds, "10");
            assert.equal(to2k.vquality, "2K");
            assert.equal(to2k.model, VL_2K_ID);

            const awayFromArk = composeComposerModelSwitchPatch(
                config,
                makeNode(CanvasNodeType.Video, { model: ARK_VIDEO_ID, arkPrivateAssetUpload: "false", size: "9:16", vquality: "1080", seconds: "10" }),
                WAN_VIDEO_ID,
                "video",
            );
            assert.equal(awayFromArk.model, WAN_VIDEO_ID);
            assert.equal(awayFromArk.arkPrivateAssetUpload, undefined);
            assert.equal(awayFromArk.size, "9:16");
            assert.equal(awayFromArk.vquality, "1080");

            const backToArk = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: WAN_VIDEO_ID }), ARK_VIDEO_ID, "video");
            assert.equal(backToArk.size, "9:16");
            assert.equal(backToArk.seconds, "10");
            assert.equal(backToArk.vquality, "1080");
            assert.equal(backToArk.arkPrivateAssetUpload, "false");
            assert.deepEqual(backToArk.videoH3Options, { seed: 42 });
        } finally {
            resetVideoPreferences();
        }
        assert.equal(JSON.stringify(config.channels), catalogSnapshot);
    });

    test("2K ↔ 1440p、4K ↔ 2160p 分辨率别名切换保留用户选择", () => {
        const config = makeCatalog();
        resetVideoPreferences();
        const from2k = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: VL_2K_ID, size: "16:9", vquality: "2K" }), VL_1440_ID, "video");
        assert.ok(isVideoResolutionMatch(String(from2k.vquality), "1440p"), `expected 1440p alias, got ${from2k.vquality}`);

        const backTo2k = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: VL_1440_ID, size: "16:9", vquality: "1440" }), VL_2K_ID, "video");
        assert.ok(isVideoResolutionMatch(String(backTo2k.vquality), "2K"), `expected 2K alias, got ${backTo2k.vquality}`);

        const from4k = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: VL_4K_LABEL_ID, size: "16:9", vquality: "4K" }), VL_4K_PIXEL_ID, "video");
        assert.ok(isVideoResolutionMatch(String(from4k.vquality), "2160p"), `expected 2160p alias, got ${from4k.vquality}`);

        const backTo4kLabel = composeComposerModelSwitchPatch(config, makeNode(CanvasNodeType.Video, { model: VL_4K_PIXEL_ID, size: "16:9", vquality: "2160" }), VL_4K_LABEL_ID, "video");
        assert.ok(isVideoResolutionMatch(String(backTo4kLabel.vquality), "4K"), `expected 4K alias, got ${backTo4kLabel.vquality}`);
    });

    test("生视频多轮切换：A → B(无) → A → C → A，可见性与值合法，真实 VideoSettingsPanel 可渲染", () => {
        const config = makeCatalog();
        const catalogSnapshot = JSON.stringify(config.channels);
        resetVideoPreferences();
        let node = makeNode(CanvasNodeType.Video, { model: WAN_VIDEO_ID, size: "16:9", vquality: "720", seconds: "10" });
        const chain: Array<{ target: string; visible: boolean; expectSize: string; expectQuality: string }> = [
            { target: VL_1440_ID, visible: true, expectSize: "16:9", expectQuality: "720" },
            { target: VL_2K_ID, visible: true, expectSize: "16:9", expectQuality: "1080" },
            { target: WAN_VIDEO_ID, visible: true, expectSize: "16:9", expectQuality: "1080" },
            { target: VL_4K_LABEL_ID, visible: true, expectSize: "16:9", expectQuality: "4K" },
            { target: WAN_VIDEO_ID, visible: true, expectSize: "16:9", expectQuality: "720" },
        ];
        for (const step of chain) {
            const patch = composeComposerModelSwitchPatch(config, node, step.target, "video");
            node = applyNodeConfigPatch(node, patch);
            const generation = buildGenerationConfig(config, node, "video");
            const { profile } = resolveComposerVideoCapability(config, generation.model);
            assert.equal(canRenderComposerVideoSettings(config, generation.model), step.visible);
            assert.ok(profile.ratios.includes(generation.size), `ratios must contain ${generation.size}`);
            assert.ok(profile.resolutions.some((value) => isVideoResolutionMatch(value, generation.vquality)), `resolutions must contain ${generation.vquality}`);
            assert.equal(node.metadata?.size, step.expectSize);
            assert.equal(node.metadata?.vquality, step.expectQuality);

            const videoConfig: AiConfig = { ...config, model: generation.model, videoModel: generation.model, size: generation.size, vquality: generation.vquality, videoSeconds: String(node.metadata?.seconds ?? "5") };
            const panel = renderToStaticMarkup(<VideoSettingsPanel config={videoConfig} onConfigChange={() => undefined} theme={canvasThemes.dark} showTitle={false} />);
            assert.ok(panel.includes("分辨率"));
            assert.ok(panel.includes("比例") || panel.includes("尺寸"));

            const popover = renderToStaticMarkup(<CanvasVideoSettingsPopover config={videoConfig} onConfigChange={() => undefined} />);
            assert.ok(popover.includes("canvas-generation-settings-trigger"));
            assert.ok(popover.includes("高级设置"));
        }
        assert.equal(JSON.stringify(config.channels), catalogSnapshot);
    });

    test("ID 规范化：旧渠道前缀、重复前缀、别名与裸 ID 均稳定归一到目录键", () => {
        const config = makeCatalog();
        assert.equal(normalizeComposerModelId("seedream-5.0", config), SEEDREAM_ID);
        assert.equal(normalizeComposerModelId("beeftv::seedream-5.0", config), SEEDREAM_ID);
        assert.equal(normalizeComposerModelId(SEEDREAM_ID, config), SEEDREAM_ID);
        assert.equal(normalizeComposerModelId(`beeftv::${SEEDREAM_ID}`, config), SEEDREAM_ID);
        assert.equal(normalizeComposerModelId(`old-beeftv::${SEEDREAM_MODEL}`, config), SEEDREAM_ID);
        assert.equal(normalizeComposerModelId("alias-2k", config), VL_2K_ID);
        assert.equal(normalizeComposerModelId("beeftv::missing-model", config), "");
        assert.equal(normalizeComposerModelId("", config), "");
    });
});
