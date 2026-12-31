import { channelForId } from "@/lib/channel-identity";
import { imagePresetValue, imageSizePresets, imageTierAvailable } from "@/lib/image-size-presets";
import {
    defaultImageCapabilityConfig,
    modelCapabilityConfigFor,
    videoDurationAllowed,
    videoResolutionRequest,
    type ImageCapabilityConfig,
    type VideoCapabilityConfig,
} from "@/lib/model-capabilities";
import { defaultVideoCapabilityConfig } from "@/lib/model-capabilities-video";
import { isVolcengineArkVideoProtocol } from "@/lib/model-protocols";
import { mergedImageCapabilityConfig } from "@/lib/model-selection";
import { isSeedanceVideoModel } from "@/lib/seedance-video";
import { seedreamFamily, seedreamResolutionTiers, seedreamSizePresets } from "@/lib/seedream-image";
import { isVideoResolutionMatch } from "@/lib/video-generation-options";
import { savedVideoSettings, useCreationPreferencesStore, type CreationVideoPreferences } from "@/stores/use-creation-preferences-store";
import {
    decodeChannelModel,
    encodeChannelModel,
    modelOptionName,
    normalizeModelOptionValue,
    resolveModelRequestConfig,
    type AiConfig,
} from "@/stores/use-config-store";
import type { CanvasGenerationMode, CanvasNodeData, CanvasNodeMetadata } from "@/types/canvas";

type ComposerImageCapability = {
    modelId: string;
    profile: ImageCapabilityConfig;
    merged: ImageCapabilityConfig;
};

type ComposerVideoCapability = {
    modelId: string;
    profile: VideoCapabilityConfig;
};

type ImageSwitchSource = Pick<CanvasNodeMetadata, "size" | "quality" | "transparentBackground" | "seedreamMode">;

type ComposerImageSwitchParams = {
    model: string;
    size: string;
    quality: string;
    transparentBackground: string;
};

/**
 * 画布 Composer 模型 ID 的唯一规范化入口：带或不带 `beeftv::` 渠道前缀、
 * 旧渠道 ID、重复前缀、模型别名都归到当前目录里的 `channelId::model`。
 * 任何情况下都不会重复拼接前缀，也绝不依赖命中失败后的模型名猜测。
 */
export function normalizeComposerModelId(model: string, config: Pick<AiConfig, "channels">): string {
    const raw = String(model || "").trim();
    if (!raw) return "";
    const channels = config.channels || [];
    const direct = normalizeModelOptionValue(raw, channels);
    if (direct) return direct;

    const decoded = decodeChannelModel(raw);
    const bare = bareModelName(raw, channels);
    if (!bare) return "";
    const channel = (decoded && channelForId(channels, decoded.channelId))
        || channels.find((item) => item.enabled !== false && (item.models.includes(bare) || Boolean(item.modelAliases?.[bare])));
    if (!channel) return "";
    const resolved = channel.modelAliases?.[bare] || bare;
    return channel.models.includes(resolved) ? encodeChannelModel(channel.id, resolved) : "";
}

function bareModelName(value: string, channels: AiConfig["channels"]): string {
    let current = value.trim();
    for (let depth = 0; depth < 4; depth++) {
        const decoded = decodeChannelModel(current);
        if (!decoded || !channelForId(channels, decoded.channelId)) break;
        current = decoded.model.trim();
    }
    return current || modelOptionName(value).trim();
}

/** 读取生图能力：返回目录能力的深拷贝，绝不原地修改 catalog 配置。 */
export function resolveComposerImageCapability(config: AiConfig, model: string): ComposerImageCapability {
    const modelId = normalizeComposerModelId(model, config);
    const candidate = modelId || model;
    const profile = structuredClone(modelCapabilityConfigFor(config, candidate).image || defaultImageCapabilityConfig());
    const merged = structuredClone(mergedImageCapabilityConfig(config, candidate));
    return { modelId, profile, merged };
}

/** 读取生视频能力：缺少 video 字段时安全兜底默认视频能力（同样深拷贝）。 */
export function resolveComposerVideoCapability(config: AiConfig, model: string): ComposerVideoCapability {
    const modelId = normalizeComposerModelId(model, config);
    const candidate = modelId || model;
    const video = modelCapabilityConfigFor(config, candidate).video;
    const profile = structuredClone(video || defaultVideoCapabilityConfig());
    return { modelId, profile };
}

/** UI 尺寸选择器实际可选项（与 SeedreamSizePicker / ImageSizePicker 同源）。 */
export function composerImageSizeOptions(profile: ImageCapabilityConfig): string[] {
    if (profile.size.parameter === "none") return [];
    const tiers = seedreamResolutionTiers(profile);
    if (tiers.length > 0) {
        const seedreamOptions = new Set<string>([...tiers, ...seedreamSizePresets(tiers).map((preset) => preset.size)]);
        if (profile.size.values.includes("auto")) seedreamOptions.add("auto");
        return Array.from(seedreamOptions);
    }
    const presets = imageSizePresets(profile).filter((preset) => imageTierAvailable(profile, preset.tier));
    const options = new Set(presets.map((preset) => imagePresetValue(profile, preset)));
    if (profile.size.values.includes("auto")) options.add("auto");
    return Array.from(options).filter((value) => Boolean(value) && value !== "*");
}

/** 对齐 CanvasImageSettingsPopover 的 hasSettings 条件（必须读取合并后的能力）。 */
export function canRenderComposerImageSettings(config: AiConfig, model: string): boolean {
    const { merged } = resolveComposerImageCapability(config, model);
    return merged.size.parameter !== "none"
        || merged.quality.supported
        || merged.transparentBackground.supported
        || merged.maxOutputs > 1;
}

/** 对齐 ImageSettingsPanel / ImageSizePicker / SeedreamSizePicker 的真实可渲染条件。 */
export function canRenderComposerImageSizePicker(config: AiConfig, model: string): boolean {
    const { modelId, merged } = resolveComposerImageCapability(config, model);
    const resolvedModel = modelId || model;
    if (seedreamFamily(resolvedModel) && seedreamResolutionTiers(merged).length > 0) return true;
    if (merged.size.parameter === "none") return false;
    return imageSizePresets(merged).some((preset) => imageTierAvailable(merged, preset.tier));
}

/** 对齐底栏视频比例/分辨率设置入口的可见条件。 */
export function canRenderComposerVideoSettings(config: AiConfig, model: string): boolean {
    const { profile } = resolveComposerVideoCapability(config, model);
    return profile.ratios.length > 0 || profile.resolutions.length > 0;
}

function defaultImageSize(profile: ImageCapabilityConfig, options: string[]): string {
    if (profile.size.parameter === "none") return "auto";
    const preferred = profile.size.default !== "*" ? profile.size.default.trim() : "";
    const matched = preferred ? options.find((option) => option.toLowerCase() === preferred.toLowerCase()) : undefined;
    if (matched) return matched;
    if (preferred && profile.size.values.includes(preferred) && (profile.size.parameter === "aspect_ratio" || preferred.toLowerCase() === "auto" || isPixelSizeValue(preferred))) {
        return preferred;
    }
    return options.find((option) => option.toLowerCase() !== "auto") || options[0] || "auto";
}

function isPixelSizeValue(value: string): boolean {
    const match = value.trim().match(/^(\d{1,5})\s*[x×]\s*(\d{1,5})$/i);
    if (!match) return false;
    const width = Number(match[1]);
    const height = Number(match[2]);
    return Number.isSafeInteger(width) && Number.isSafeInteger(height) && width > 0 && height > 0;
}

function isRatioValue(value: string): boolean {
    const match = value.trim().match(/^(\d{1,5})\s*[:：]\s*(\d{1,5})$/);
    if (!match) return false;
    return Number(match[1]) > 0 && Number(match[2]) > 0;
}

/**
 * 旧值是否属于目标模型的合法尺寸。
 * `allowCustom: true` 不等于任意字符串合法：仅接受真实预设或与目标体系匹配的严格格式，
 * `"auto"` 必须显式出现在选项内，纯比例串不能冒充 `size` 档位/像素规格。
 */
function legalImageSize(profile: ImageCapabilityConfig, value: string | undefined): string | undefined {
    if (profile.size.parameter === "none") return undefined;
    const raw = String(value ?? "").trim();
    if (!raw) return undefined;
    const options = composerImageSizeOptions(profile);
    if (raw.toLowerCase() === "auto") {
        return options.includes("auto") ? "auto" : undefined;
    }
    const exact = options.find((option) => option.toLowerCase() === raw.toLowerCase());
    if (exact) return exact;
    const tiers = seedreamResolutionTiers(profile);
    if (tiers.length > 0) {
        if (!profile.size.allowCustom) return undefined;
        return isPixelSizeValue(raw) ? raw : undefined;
    }
    if (!profile.size.allowCustom) return undefined;
    if (profile.size.parameter === "size") return isPixelSizeValue(raw) ? raw : undefined;
    if (profile.size.parameter === "aspect_ratio") return isRatioValue(raw) ? raw : undefined;
    return undefined;
}

/**
 * 生图模型切换参数解析：保留仍合法的用户选择，非法/空值回填目标模型默认合法值。
 * 局部重绘弹窗与画布 Composer 共用这一处入口。
 */
export function composeComposerImageSwitchParams(
    config: AiConfig,
    targetModel: string,
    previous: ImageSwitchSource = {},
): ComposerImageSwitchParams {
    const { modelId, profile, merged } = resolveComposerImageCapability(config, targetModel);
    const resolvedModel = modelId || targetModel;
    const seedream = Boolean(seedreamFamily(resolvedModel));
    const keptSize = legalImageSize(merged, previous.size);
    const size = previous.size?.trim() === "auto" && seedream && previous.seedreamMode === "layers"
        ? "auto"
        : keptSize || defaultImageSize(profile, composerImageSizeOptions(merged));
    const quality = profile.quality.supported
        ? (previous.quality && profile.quality.values.includes(previous.quality) ? previous.quality : profile.quality.default || "auto")
        : "auto";
    const transparentBackground = profile.transparentBackground.supported && previous.transparentBackground === "true" ? "true" : "false";
    return { model: resolvedModel, size, quality, transparentBackground };
}

function normalizeResolutionMetadata(value: string): string {
    return value.trim().replace(/p$/i, "");
}

function legalVideoResolution(profile: VideoCapabilityConfig, value: string | undefined): string {
    const requested = String(value ?? "").trim();
    if (requested) {
        const requestedMatch = videoResolutionRequest(profile, requested);
        const resolved = (requestedMatch && profile.resolutions.includes(requestedMatch) ? requestedMatch : undefined)
            || profile.resolutions.find((resolution) => isVideoResolutionMatch(resolution, requested))
            || (requestedMatch ? profile.resolutions.find((resolution) => isVideoResolutionMatch(resolution, requestedMatch)) : undefined);
        if (resolved) return normalizeResolutionMetadata(resolved);
    }
    const fallback = profile.resolutions.find((resolution) => isVideoResolutionMatch(resolution, profile.defaultResolution))
        || videoResolutionRequest(profile, profile.defaultResolution)
        || profile.defaultResolution
        || profile.resolutions[0]
        || "";
    return normalizeResolutionMetadata(fallback);
}

function boolPreference(value: string | undefined, supported: boolean, defaultValue: boolean): string {
    if (!supported) return "";
    if (value === "true" || value === "false") return value;
    return String(defaultValue);
}

function savedVideoPreferencesForTarget(config: AiConfig, canonicalModelId: string): CreationVideoPreferences | undefined {
    const preferences = useCreationPreferencesStore.getState().preferences;
    const direct = savedVideoSettings(preferences, canonicalModelId, config.videoModel);
    if (direct) return direct;
    const legacyModel = preferences.video?.model;
    if (legacyModel && normalizeComposerModelId(legacyModel, config) === canonicalModelId) return preferences.video;
    for (const [key, value] of Object.entries(preferences.videoByModel || {})) {
        if (normalizeComposerModelId(key, config) === canonicalModelId) return value;
    }
    return undefined;
}

function isArkSeedanceVideoTarget(config: AiConfig, modelId: string): boolean {
    const requestConfig = resolveModelRequestConfig(config, modelId);
    return isVolcengineArkVideoProtocol(requestConfig.interfaceType) && isSeedanceVideoModel(modelOptionName(requestConfig.model || modelId));
}

/**
 * 模型切换参数迁移：仍被目标模型支持的用户选择（或目标模型的 videoByModel 偏好）原样保留；
 * 不支持或此前被清空的值一律回填目标模型的默认合法值，
 * 保证底栏尺寸/比例/分辨率入口不会因脏值或空值消失。
 */
export function composeComposerModelSwitchPatch(
    config: AiConfig,
    node: CanvasNodeData,
    targetModel: string,
    mode: CanvasGenerationMode,
): Partial<CanvasNodeMetadata> {
    const previous = node.metadata || {};
    if (mode === "image") {
        return composeComposerImageSwitchParams(config, targetModel, previous);
    }
    if (mode === "video") {
        const { modelId, profile } = resolveComposerVideoCapability(config, targetModel);
        const resolvedModel = modelId || targetModel;
        const saved = savedVideoPreferencesForTarget(config, resolvedModel);
        const candidateSize = saved?.ratio ?? previous.size;
        const size = profile.ratios.includes(candidateSize || "")
            ? candidateSize!
            : profile.defaultRatio || profile.ratios[0] || "";
        const vquality = legalVideoResolution(profile, saved?.videoQuality ?? previous.vquality);
        const candidateSeconds = saved?.seconds ?? previous.seconds;
        const seconds = profile.durationSupported === false
            ? (candidateSeconds || String(profile.duration.default))
            : candidateSeconds && videoDurationAllowed(profile, Number(candidateSeconds))
              ? candidateSeconds
              : String(profile.duration.default);
        const arkTarget = isArkSeedanceVideoTarget(config, resolvedModel);
        return {
            model: resolvedModel,
            size,
            vquality,
            seconds,
            generateAudio: boolPreference(saved?.generateAudio ?? previous.generateAudio, Boolean(profile.generateAudio.supported), profile.generateAudio.default),
            watermark: boolPreference(saved?.watermark ?? previous.watermark, Boolean(profile.watermark.supported), profile.watermark.default),
            draft: boolPreference(saved?.draft ?? previous.draft, Boolean(profile.draft?.supported), profile.draft?.default ?? false),
            returnLastFrame: boolPreference(saved?.returnLastFrame ?? previous.returnLastFrame, Boolean(profile.returnLastFrame?.supported), profile.returnLastFrame?.default ?? false),
            videoH3Options: saved?.h3Options ?? (profile.controls ? previous.videoH3Options : undefined),
            arkPrivateAssetUpload: saved?.arkPrivateAssetUpload ?? (arkTarget ? previous.arkPrivateAssetUpload : undefined),
        };
    }
    return { model: normalizeComposerModelId(targetModel, config) || targetModel };
}
