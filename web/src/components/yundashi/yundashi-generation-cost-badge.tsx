import { useEffect, useState } from "react";
import { Zap } from "lucide-react";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { isBeefTVAuthenticated } from "@/services/api/beeftv-connection";
import type { AiConfig } from "@/stores/use-config-store";
import { useUserStore } from "@/stores/use-user-store";

import {
    buildPointsUsage,
    formatPointsAmount,
    launchPointsCashierAndOpen,
    normalizePointsModelName,
    PointsApiError,
    quotePoints,
    resolveSpecForMode,
    type PointsEstimate,
} from "./points-api";
import { useYundashiPointsStore } from "./use-yundashi-points-store";
import { yundashiToast } from "./yundashi-toast";

type QuoteState =
    | { kind: "idle" }
    | { kind: "ok"; estimate: PointsEstimate }
    | { kind: "insufficient"; estimatePoints?: string; estimatedPoints?: string; availablePoints?: string }
    | { kind: "unavailable" };

function parseNonNegativePoints(raw?: string | null): bigint | null {
    const trimmed = String(raw ?? "").trim();
    if (!/^\d+$/.test(trimmed)) return null;
    try {
        return BigInt(trimmed);
    } catch {
        return null;
    }
}

export type InsufficientCostDisplay = {
    label: string;
    title: string;
    requiredPoints?: string;
    availablePoints?: string;
    shortfallPoints?: string;
};

/**
 * 解析余额不足时的费用徽标展示：
 * - 始终优先展示真实所需积分（`estimated_points` 或严格大于当前余额的 `points`）；
 * - 当上游 `allocateCanvasMoney` 将 `points` 截断为当前可用余额（`points <= available`）时，
 *   严禁误将当前余额当作「需 X 分」展示，回退为「积分不足，去补分」并在 tooltip 提示余额信息。
 */
export function resolveCostBadgeInsufficientDisplay(input: {
    estimatePoints?: string | null;
    estimatedPoints?: string | null;
    availablePoints?: string | null;
}): InsufficientCostDisplay {
    const available = parseNonNegativePoints(input.availablePoints);
    const explicitEstimated = parseNonNegativePoints(input.estimatedPoints);
    const rawEstimate = parseNonNegativePoints(input.estimatePoints);

    const zero = BigInt(0);
    let required: bigint | null = null;
    if (explicitEstimated !== null && explicitEstimated > zero) {
        required = explicitEstimated;
    } else if (rawEstimate !== null && rawEstimate > zero) {
        if (available === null || rawEstimate > available) {
            required = rawEstimate;
        }
    }

    if (required !== null) {
        const requiredStr = required.toString();
        const label = `需 ${formatPointsAmount(requiredStr)} 分 · 积分不足，去补分`;
        if (available !== null) {
            const availableStr = available.toString();
            const shortfall = required > available ? required - available : zero;
            const shortfallStr = shortfall.toString();
            return {
                label,
                title: `预计消耗 ${formatPointsAmount(requiredStr)} 分，当前可用 ${formatPointsAmount(availableStr)} 分，还差 ${formatPointsAmount(shortfallStr)} 分`,
                requiredPoints: requiredStr,
                availablePoints: availableStr,
                shortfallPoints: shortfallStr,
            };
        }
        return {
            label,
            title: `预计消耗 ${formatPointsAmount(requiredStr)} 分，可用积分不足，点击前往补分`,
            requiredPoints: requiredStr,
        };
    }

    if (available !== null) {
        const availableStr = available.toString();
        return {
            label: "积分不足，去补分",
            title: `本次生成所需积分超过当前可用余额（${formatPointsAmount(availableStr)} 分），点击前往补分`,
            availablePoints: availableStr,
        };
    }

    return {
        label: "积分不足，去补分",
        title: "可用积分不足，点击前往补分",
    };
}

export function YundashiGenerationCostBadge({
    mode,
    config,
    hasReferenceInput = false,
}: {
    mode: string;
    config: AiConfig;
    hasReferenceInput?: boolean;
}) {
    const brand = useUserStore((state) => state.brand);
    const beeftv = useOptionalBeefTVConnection();
    const connected = isBeefTVAuthenticated(beeftv?.connection);
    const panelAvailablePoints = useYundashiPointsStore((state) => state.panel?.balance?.total);

    const isSupportedMode = mode === "image" || mode === "video";
    const model = normalizePointsModelName(config.model);
    const vquality = config.vquality;
    const spec = isSupportedMode ? resolveSpecForMode(mode, config) : "";
    const count = mode === "image" ? Math.max(1, Number(config.count) || 1) : 1;
    const seconds = mode === "video" ? Math.max(1, Number(config.videoSeconds) || 5) : 0;

    const [state, setState] = useState<QuoteState>({ kind: "idle" });

    useEffect(() => {
        if (!brand || !connected || !isSupportedMode || !model) {
            setState({ kind: "idle" });
            return;
        }
        const controller = new AbortController();
        const timer = window.setTimeout(() => {
            const usage = buildPointsUsage({
                mode,
                count,
                seconds,
                hasReferenceInput,
            });
            void quotePoints({ model, spec, usage }, controller.signal)
                .then((estimate) => {
                    if (controller.signal.aborted) return;
                    if (!estimate.sufficient) {
                        setState({
                            kind: "insufficient",
                            estimatePoints: estimate.points,
                            estimatedPoints: estimate.estimated_points,
                            availablePoints: estimate.available_points,
                        });
                    } else {
                        setState({ kind: "ok", estimate });
                    }
                })
                .catch((err) => {
                    if (controller.signal.aborted) return;
                    if (err instanceof PointsApiError) {
                        if (err.code === "INSUFFICIENT_POINTS") {
                            setState({ kind: "insufficient" });
                            return;
                        }
                        if (err.status === 422 && (err.code === "PRICE_UNAVAILABLE" || err.code === "RULE_PENDING")) {
                            setState({ kind: "unavailable" });
                            return;
                        }
                    }
                    setState({ kind: "idle" });
                });
        }, 350);

        return () => {
            window.clearTimeout(timer);
            controller.abort();
        };
    }, [brand, connected, isSupportedMode, model, vquality, spec, count, seconds, hasReferenceInput]);

    if (!brand || !connected || !isSupportedMode || state.kind === "idle" || state.kind === "unavailable") {
        return null;
    }

    if (state.kind === "insufficient") {
        const display = resolveCostBadgeInsufficientDisplay({
            estimatePoints: state.estimatePoints,
            estimatedPoints: state.estimatedPoints,
            availablePoints: state.availablePoints ?? panelAvailablePoints,
        });
        return (
            <button
                type="button"
                className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-600 hover:bg-amber-500/25 dark:text-amber-400"
                title={display.title}
                onClick={(event) => {
                    event.stopPropagation();
                    void launchPointsCashierAndOpen("mall", "error_402", yundashiToast);
                }}
                onMouseDown={(event) => event.stopPropagation()}
            >
                <Zap className="size-3 shrink-0" />
                <span>{display.label}</span>
            </button>
        );
    }

    return (
        <span
            className="inline-flex shrink-0 items-center gap-0.5 rounded-md bg-black/[0.05] px-1.5 py-0.5 text-[11px] font-medium tabular-nums opacity-80 dark:bg-white/[0.08]"
            title={`预计消耗 ${formatPointsAmount(state.estimate.points)} 积分（仅供参考，以实际结算为准）`}
        >
            <Zap className="size-3 shrink-0 text-amber-500" />
            <span>{formatPointsAmount(state.estimate.points)}</span>
        </span>
    );
}
