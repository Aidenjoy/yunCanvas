import { create } from "zustand";

import {
    fetchPointsSummary,
    type PointsSummary,
} from "./points-api";

export const YUNDASHI_POINTS_REFRESH_EVENT = "yundashi:points-refresh";

type PointsStoreState = {
    accountId: string | null;
    summary: PointsSummary | null;
    loading: boolean;
    stale: boolean;
    error: string | null;
    lastFetchedAt: number;
    ledgerModalOpen: boolean;
    orderModalOpen: boolean;
    syncAccount: (accountId: string | null) => void;
    refreshSummary: (options?: { force?: boolean; silent?: boolean }) => Promise<PointsSummary | null>;
    applySummary: (summary: PointsSummary) => void;
    setLedgerModalOpen: (open: boolean) => void;
    setOrderModalOpen: (open: boolean) => void;
    reset: () => void;
};

let inflightPromise: Promise<PointsSummary | null> | null = null;
const MIN_REFRESH_GAP_MS = 2_000;

export const useYundashiPointsStore = create<PointsStoreState>((set, get) => ({
    accountId: null,
    summary: null,
    loading: false,
    stale: false,
    error: null,
    lastFetchedAt: 0,
    ledgerModalOpen: false,
    orderModalOpen: false,

    syncAccount: (nextAccountId) => {
        const current = get().accountId;
        if (current === nextAccountId) return;
        if (!nextAccountId) {
            get().reset();
            return;
        }
        set({
            accountId: nextAccountId,
            summary: null,
            stale: false,
            error: null,
            lastFetchedAt: 0,
        });
        void get().refreshSummary({ force: true, silent: true });
    },

    refreshSummary: async (options) => {
        const force = Boolean(options?.force);
        const now = Date.now();
        const state = get();
        if (!force && state.summary && now - state.lastFetchedAt < MIN_REFRESH_GAP_MS) {
            return state.summary;
        }
        if (inflightPromise) return inflightPromise;

        if (!options?.silent) {
            set({ loading: true, error: null });
        } else {
            set({ error: null });
        }

        const targetAccountId = get().accountId;
        inflightPromise = fetchPointsSummary({ refresh: force })
            .then((data) => {
                // 切号或登出后丢弃过期响应
                if (get().accountId !== targetAccountId) return null;
                set({
                    summary: data,
                    loading: false,
                    stale: Boolean(data.stale),
                    error: null,
                    lastFetchedAt: Date.now(),
                });
                return data;
            })
            .catch((err) => {
                if (get().accountId !== targetAccountId) return null;
                // 防归零：请求失败时保留上一次可信 summary，仅标记 stale=true
                const prev = get().summary;
                set({
                    loading: false,
                    stale: Boolean(prev),
                    error: err instanceof Error ? err.message : "刷新积分失败",
                });
                return prev;
            })
            .finally(() => {
                inflightPromise = null;
            });

        return inflightPromise;
    },

    applySummary: (summary) => {
        set({
            summary,
            stale: Boolean(summary.stale),
            error: null,
            lastFetchedAt: Date.now(),
        });
    },

    setLedgerModalOpen: (open) => set({ ledgerModalOpen: open }),
    setOrderModalOpen: (open) => set({ orderModalOpen: open }),

    reset: () => {
        set({
            accountId: null,
            summary: null,
            loading: false,
            stale: false,
            error: null,
            lastFetchedAt: 0,
            ledgerModalOpen: false,
            orderModalOpen: false,
        });
    },
}));

export function dispatchYundashiPointsRefresh(force = true) {
    if (typeof window === "undefined") return;
    window.dispatchEvent(new CustomEvent(YUNDASHI_POINTS_REFRESH_EVENT, { detail: { force } }));
}
