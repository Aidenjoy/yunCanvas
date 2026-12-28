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
import { yundashiToast } from "./yundashi-toast";

type QuoteState =
    | { kind: "idle" }
    | { kind: "ok"; estimate: PointsEstimate }
    | { kind: "insufficient"; points?: string }
    | { kind: "unavailable" };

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
                        setState({ kind: "insufficient", points: estimate.points });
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
        return (
            <button
                type="button"
                className="inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-md border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-600 hover:bg-amber-500/25 dark:text-amber-400"
                title="可用积分不足，点击前往补分"
                onClick={(event) => {
                    event.stopPropagation();
                    void launchPointsCashierAndOpen("mall", "error_402", yundashiToast);
                }}
                onMouseDown={(event) => event.stopPropagation()}
            >
                <Zap className="size-3 shrink-0" />
                <span>
                    {state.points ? `需 ${formatPointsAmount(state.points)} · ` : ""}积分不足，去补分
                </span>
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
