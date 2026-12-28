import { create } from "zustand";

import {
    fetchPointsPanel,
    type PointsPanel,
} from "./points-api";

export const YUNDASHI_POINTS_REFRESH_EVENT = "yundashi:points-refresh";

type PointsStoreState = {
    accountId: string | null;
    panel: PointsPanel | null;
    loading: boolean;
    stale: boolean;
    error: string | null;
    lastFetchedAt: number;
    ledgerModalOpen: boolean;
    orderModalOpen: boolean;
    syncAccount: (accountId: string | null) => void;
    refreshPanel: (options?: { force?: boolean; silent?: boolean }) => Promise<PointsPanel | null>;
    applyPanel: (panel: PointsPanel) => void;
    setLedgerModalOpen: (open: boolean) => void;
    setOrderModalOpen: (open: boolean) => void;
    reset: () => void;
};

let inflightPromise: Promise<PointsPanel | null> | null = null;
const MIN_REFRESH_GAP_MS = 2_000;

export const useYundashiPointsStore = create<PointsStoreState>((set, get) => ({
    accountId: null,
    panel: null,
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
            panel: null,
            stale: false,
            error: null,
            lastFetchedAt: 0,
        });
        void get().refreshPanel({ force: true, silent: true });
    },

    refreshPanel: async (options) => {
        const force = Boolean(options?.force);
        const now = Date.now();
        const state = get();
        if (!force && state.panel && now - state.lastFetchedAt < MIN_REFRESH_GAP_MS) {
            return state.panel;
        }
        if (inflightPromise) return inflightPromise;

        if (!options?.silent) {
            set({ loading: true, error: null });
        } else {
            set({ error: null });
        }

        const targetAccountId = get().accountId;
        inflightPromise = fetchPointsPanel({ refresh: force })
            .then((data) => {
                if (get().accountId !== targetAccountId) return null;
                set({
                    panel: data,
                    loading: false,
                    stale: Boolean(data.stale),
                    error: null,
                    lastFetchedAt: Date.now(),
                });
                return data;
            })
            .catch((err) => {
                if (get().accountId !== targetAccountId) return null;
                const prev = get().panel;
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

    applyPanel: (panel) => {
        set({
            panel,
            stale: Boolean(panel.stale),
            error: null,
            lastFetchedAt: Date.now(),
        });
    },

    setLedgerModalOpen: (open) => set({ ledgerModalOpen: open }),
    setOrderModalOpen: (open) => set({ orderModalOpen: open }),

    reset: () => {
        set({
            accountId: null,
            panel: null,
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
