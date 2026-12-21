import { apiClient, http } from "@/services/api/request";

export type PointsBucketType = "membership" | "recharge" | "free";
export type PointsLedgerTab = "earned" | "consumed" | "refunded";
export type CashierScene = "mall" | "membership" | "topup";

export type PointsBucket = {
    type: PointsBucketType;
    label: string;
    balance: number;
    expiringSoon?: number;
    nextExpireAt?: string;
};

export type MembershipEntitlement = {
    tierCode: string;
    tierName: string;
    active: boolean;
    expiresAt?: string;
    maxConcurrency?: number;
    storageQuotaMb?: number;
    storageUsedMb?: number;
};

export type PointsSummary = {
    stale?: boolean;
    mockMode?: boolean;
    fetchedAt?: string;
    total: number;
    buckets: PointsBucket[];
    membership: MembershipEntitlement;
    links?: {
        supportUrl?: string;
    };
};

export type DeductionOrderData = {
    order: PointsBucketType[];
    defaultOrder: PointsBucketType[];
    lockedBuckets?: PointsBucketType[];
    updatedAt?: string;
};

export type PointsLedgerItem = {
    id: string;
    createdAt: string;
    tab: PointsLedgerTab;
    points: number;
    bucketType: PointsBucketType;
    bucketLabel: string;
    sourceType?: string;
    effectiveAt?: string;
    expireAt?: string;
    projectName?: string;
    taskType?: string;
    model?: string;
    specSummary?: string;
    taskId?: string;
    orderNo?: string;
    balanceAfter?: number;
    remark?: string;
};

export type PointsLedgerResponse = {
    tab: PointsLedgerTab;
    items: PointsLedgerItem[];
    total: number;
    page: number;
    pageSize: number;
    summary: {
        totalPoints: number;
    };
};

export type PointsLedgerQuery = {
    tab: PointsLedgerTab;
    startDate?: string;
    endDate?: string;
    taskType?: string;
    model?: string;
    page?: number;
    pageSize?: number;
};

export type CashierLaunchResult = {
    scene: CashierScene;
    opened: boolean;
    checkoutUrl?: string;
    tradeNo?: string;
    mockMode?: boolean;
    message?: string;
};

export const DEFAULT_DEDUCTION_ORDER: PointsBucketType[] = ["free", "membership", "recharge"];

export const BUCKET_LABEL_MAP: Record<PointsBucketType, string> = {
    membership: "会员订购积分",
    recharge: "通用充值积分",
    free: "免费积分",
};

export function fetchPointsSummary(options?: { refresh?: boolean; signal?: AbortSignal }) {
    return http.get<PointsSummary>("/yundashi/points/summary", {
        params: options?.refresh ? { refresh: "1" } : undefined,
        signal: options?.signal,
        timeout: 15_000,
    });
}

export function fetchDeductionOrder(signal?: AbortSignal) {
    return http.get<DeductionOrderData>("/yundashi/points/deduction-order", {
        signal,
        timeout: 15_000,
    });
}

export function saveDeductionOrder(order: PointsBucketType[]) {
    return http.put<DeductionOrderData>("/yundashi/points/deduction-order", { order }, { timeout: 15_000 });
}

export function resetDeductionOrder() {
    return http.post<DeductionOrderData>("/yundashi/points/deduction-order/reset", undefined, { timeout: 15_000 });
}

export function fetchPointsLedger(query: PointsLedgerQuery, signal?: AbortSignal) {
    return http.get<PointsLedgerResponse>("/yundashi/points/ledger", {
        params: {
            tab: query.tab || "earned",
            startDate: query.startDate || undefined,
            endDate: query.endDate || undefined,
            taskType: query.taskType && query.taskType !== "all" ? query.taskType : undefined,
            model: query.model?.trim() || undefined,
            page: query.page ?? 1,
            pageSize: query.pageSize ?? 20,
        },
        signal,
        timeout: 20_000,
    });
}

export async function downloadPointsLedgerCsv(query: Omit<PointsLedgerQuery, "page" | "pageSize">) {
    const response = await apiClient.get<Blob>("/yundashi/points/ledger/export", {
        params: {
            tab: query.tab || "earned",
            startDate: query.startDate || undefined,
            endDate: query.endDate || undefined,
            taskType: query.taskType && query.taskType !== "all" ? query.taskType : undefined,
            model: query.model?.trim() || undefined,
        },
        responseType: "blob",
        timeout: 30_000,
    });
    const disposition = String(response.headers?.["content-disposition"] || "");
    const match = disposition.match(/filename="?([^";]+)"?/i);
    const filename = match?.[1] || `yundashi-points-${query.tab || "earned"}.csv`;

    const blob = response.data instanceof Blob ? response.data : new Blob([response.data], { type: "text/csv;charset=utf-8" });
    const objectUrl = URL.createObjectURL(blob);
    try {
        const anchor = document.createElement("a");
        anchor.href = objectUrl;
        anchor.download = filename;
        document.body.appendChild(anchor);
        anchor.click();
        anchor.remove();
    } finally {
        window.setTimeout(() => URL.revokeObjectURL(objectUrl), 10_000);
    }
    return filename;
}

export function launchPointsCashier(scene: CashierScene, source = "topbar") {
    return http.post<CashierLaunchResult>(
        "/yundashi/points/cashier-launch",
        { scene, source },
        { timeout: 15_000 },
    );
}

export function triggerMockPointsTopUp(points = 500, bucketType: PointsBucketType = "recharge") {
    return http.post<PointsSummary>(
        "/yundashi/points/mock/topup",
        { points, bucketType },
        { timeout: 10_000 },
    );
}

export function formatPointsNumber(value: number | null | undefined): string {
    if (typeof value !== "number" || !Number.isFinite(value)) return "—";
    return Math.max(0, Math.round(value)).toLocaleString("zh-CN");
}

export function formatPointsDate(iso?: string, withTime = false): string {
    if (!iso) return "—";
    const parsed = new Date(iso);
    if (Number.isNaN(parsed.getTime())) return iso;
    const yyyy = parsed.getFullYear();
    const mm = String(parsed.getMonth() + 1).padStart(2, "0");
    const dd = String(parsed.getDate()).padStart(2, "0");
    if (!withTime) return `${yyyy}-${mm}-${dd}`;
    const hh = String(parsed.getHours()).padStart(2, "0");
    const mi = String(parsed.getMinutes()).padStart(2, "0");
    return `${yyyy}-${mm}-${dd} ${hh}:${mi}`;
}
