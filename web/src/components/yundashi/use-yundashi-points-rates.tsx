import { useEffect } from "react";
import { create } from "zustand";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { isBeefTVAuthenticated } from "@/services/api/beeftv-connection";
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

export function YundashiModelRateBadge({ model, spec }: { model?: string; spec?: string }) {
    const brand = useUserStore((state) => state.brand);
    const beeftv = useOptionalBeefTVConnection();
    const connected = isBeefTVAuthenticated(beeftv?.connection);
    const items = useYundashiPointsRatesStore((state) => state.items);
    const ensureLoaded = useYundashiPointsRatesStore((state) => state.ensureLoaded);

    useEffect(() => {
        if (brand && connected) {
            void ensureLoaded();
        }
    }, [brand, connected, ensureLoaded]);

    if (!brand || !connected || !model) return null;
    const multiplier = resolveModelRateMultiplier(items, model, spec);
    if (!multiplier || multiplier === "1") return null;

    return (
        <span
            className="ml-1.5 inline-flex shrink-0 items-center rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-medium text-amber-600 tabular-nums dark:text-amber-400"
            title={`计费倍率 ${multiplier}x`}
        >
            {multiplier}x
        </span>
    );
}
