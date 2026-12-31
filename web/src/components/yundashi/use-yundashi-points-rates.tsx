import { useEffect, type CSSProperties } from "react";
import { create } from "zustand";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { isBeefTVAuthenticated } from "@/services/api/beeftv-connection";
import { useActiveTheme } from "@/stores/canvas/use-canvas-theme-store";
import { useUserStore } from "@/stores/use-user-store";

import {
    fetchPointsRates,
    resolveModelRateMultiplier,
    type PointsRateItem,
} from "./points-api";

type PointsRatesState = {
    items: PointsRateItem[];
    revision: number;
    loaded: boolean;
    loading: boolean;
    ensureLoaded: () => Promise<void>;
    reset: () => void;
};

let inflightRates: Promise<void> | null = null;

export const useYundashiPointsRatesStore = create<PointsRatesState>((set, get) => ({
    items: [],
    revision: 0,
    loaded: false,
    loading: false,

    ensureLoaded: async () => {
        if (get().loaded) return;
        if (inflightRates) return inflightRates;
        set({ loading: true });
        inflightRates = fetchPointsRates()
            .then((data) => {
                set({
                    items: data.items || [],
                    revision: data.revision || 0,
                    loaded: true,
                    loading: false,
                });
            })
            .catch(() => {
                set({ loading: false });
            })
            .finally(() => {
                inflightRates = null;
            });
        return inflightRates;
    },

    reset: () => set({ items: [], revision: 0, loaded: false, loading: false }),
}));

/**
 * Formats a multiplier string/number into a compact label like "0.4x" or "1x",
 * stripping redundant trailing decimal zeros (e.g. "1.0" -> "1x", "0.50" -> "0.5x").
 */
export function formatModelRateMultiplier(raw: string | number | null | undefined): string | null {
    if (raw === null || raw === undefined) return null;
    const trimmed = String(raw).trim();
    if (!trimmed) return null;
    const num = Number(trimmed);
    if (!Number.isFinite(num) || num <= 0) return null;
    const normalized = trimmed.includes(".")
        ? trimmed.replace(/(\.\d*?[1-9])0+$/, "$1").replace(/\.0+$/, "")
        : String(num);
    return `${normalized || "1"}x`;
}

/**
 * Returns true when a model belongs to PLAVO/managed channel (beeftv:: or bare model id),
 * excluding user-defined custom channels (e.g. "custom_xxx::model").
 */
export function isPlavoRateModel(model?: string | null): boolean {
    const trimmed = (model || "").trim();
    if (!trimmed) return false;
    if (!trimmed.includes("::")) return true;
    return /^beeftv::/i.test(trimmed);
}

export function getModelRateBadgeStyle(label: string, isDark: boolean): CSSProperties {
    const isOneX = label === "1x";
    if (isOneX) {
        return {
            display: "inline-flex",
            alignItems: "center",
            width: "fit-content",
            flexShrink: 0,
            padding: "2px 6px",
            borderRadius: "4px",
            fontSize: "10px",
            fontWeight: 600,
            lineHeight: 1.2,
            fontVariantNumeric: "tabular-nums",
            whiteSpace: "nowrap",
            background: isDark ? "rgba(148, 163, 184, 0.16)" : "rgba(15, 23, 42, 0.06)",
            color: isDark ? "#cbd5e1" : "#475569",
            border: isDark ? "1px solid rgba(148, 163, 184, 0.26)" : "1px solid rgba(15, 23, 42, 0.12)",
        };
    }
    return {
        display: "inline-flex",
        alignItems: "center",
        width: "fit-content",
        flexShrink: 0,
        padding: "2px 6px",
        borderRadius: "4px",
        fontSize: "10px",
        fontWeight: 600,
        lineHeight: 1.2,
        fontVariantNumeric: "tabular-nums",
        whiteSpace: "nowrap",
        background: isDark ? "rgba(245, 158, 11, 0.18)" : "rgba(245, 158, 11, 0.14)",
        color: isDark ? "#fbbf24" : "#b45309",
        border: isDark ? "1px solid rgba(245, 158, 11, 0.34)" : "1px solid rgba(217, 119, 6, 0.3)",
    };
}

export function YundashiModelRateBadge({ model, spec }: { model?: string; spec?: string }) {
    const brand = useUserStore((state) => state.brand);
    const beeftv = useOptionalBeefTVConnection();
    const connected = isBeefTVAuthenticated(beeftv?.connection);
    const themeName = useActiveTheme();
    const isDark = themeName === "dark";
    const items = useYundashiPointsRatesStore((state) => state.items);
    const ensureLoaded = useYundashiPointsRatesStore((state) => state.ensureLoaded);

    useEffect(() => {
        if (brand && connected) {
            void ensureLoaded();
        }
    }, [brand, connected, ensureLoaded]);

    if (!brand || !connected || !isPlavoRateModel(model)) return null;
    const rawMultiplier = resolveModelRateMultiplier(items, model, spec);
    const label = formatModelRateMultiplier(rawMultiplier) || "1x";

    return (
        <span
            data-testid="yundashi-model-rate-badge"
            data-rate-tier={label === "1x" ? "standard" : "discount"}
            style={getModelRateBadgeStyle(label, isDark)}
            title={`计费倍率 ${label}`}
        >
            {label}
        </span>
    );
}
