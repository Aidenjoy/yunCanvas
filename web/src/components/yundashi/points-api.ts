import axios from "axios";

import { apiClient } from "@/services/api/request";

export type PointsBucketType = "free" | "member" | "recharge";
export type PointsDetailTab = "earned" | "spent" | "expired";
export type PointsSource = "register" | "login" | "member" | "recharge";
export type PointsTaskType = "image" | "video" | "text" | "audio" | "batch";
export type PointsMembershipStatus = "none" | "active" | "expired";
export type PointsMembershipCycle = "none" | "year" | "quarter" | "month";
export type CashierScene = "mall" | "membership" | "topup" | "orders" | "details";

export type PointsBalance = {
    total: string;
    free: string;
    member: string;
    recharge: string;
};

export type PointsMembership = {
    status: PointsMembershipStatus;
    plan_id: string;
    name: string;
    cycle: PointsMembershipCycle;
    expires_at: number;
    auto_renew: boolean;
    concurrency: number;
    storage_gb: number;
    models: string[];
};

export type PointsSupport = {
    qr_url: string;
    email: string;
};

export type PointsPanel = {
    balance: PointsBalance;
    membership: PointsMembership;
    support: PointsSupport;
    order: PointsBucketType[];
    zone: string;
    server_time: number;
    stale?: boolean;
    mockMode?: boolean;
};

export type PointsOrderData = {
    order: PointsBucketType[];
};

export type PointsDetailItem = {
    id: string;
    time: number;
    batch_id: string;
    points: string;
    source?: PointsSource | string;
    detail?: string;
    effective_at?: number;
    expires_at?: number;
    action?: "debit" | "refund" | string;
    task_type?: PointsTaskType | string;
    task_id?: string;
    project?: string;
    model?: string;
    record_id?: string;
    original_id?: string;
    original_points?: string;
};

export type PointsDetailsResponse = {
    page: number;
    page_size: number;
    total: number;
    items: PointsDetailItem[];
};

export type PointsDetailsQuery = {
    tab: PointsDetailTab;
    from?: number;
    until?: number;
    task_type?: PointsTaskType | string;
    model?: string;
    source?: PointsSource | string;
    page?: number;
    page_size?: number;
};

export type CashierLaunchResult = {
    scene: CashierScene;
    opened: boolean;
    checkoutUrl?: string;
    tradeNo?: string;
    mockMode?: boolean;
    message?: string;
};

export type PointsRateItem = {
    model: string;
    spec: string;
    multiplier: string;
};

export type PointsRatesResponse = {
    revision: number;
    items: PointsRateItem[];
};

export type PointsUsage = {
    input: number;
    output: number;
    cache_read: number;
    cache_write: number;
    video_with_input: number;
    video_without_input: number;
};

export type PointsQuoteRequest = {
    model: string;
    spec: string;
    usage: PointsUsage;
};

export type PointsEstimate = {
    revision: number;
    model: string;
    spec: string;
    usage: PointsUsage;
    multiplier: string;
    amount: string;
    points: string;
    estimated_points?: string;
    available_points?: string;
    sufficient: boolean;
};

export type PointsChargeStatus = "frozen" | "settled" | "refunded" | "partial" | "review";

export type PointsCharge = {
    task_id: string;
    status: PointsChargeStatus;
    charged_points: string;
    returned_points: string;
    estimate: PointsEstimate;
};

type PointsEnvelope<T> = {
    success?: boolean;
    message?: string;
    code?: string;
    data?: T;
};

export class PointsApiError extends Error {
    status?: number;
    code?: string;

    constructor(message: string, options?: { status?: number; code?: string }) {
        super(message);
        this.name = "PointsApiError";
        this.status = options?.status;
        this.code = options?.code;
    }
}

export const DEFAULT_POINTS_ORDER: PointsBucketType[] = ["free", "member", "recharge"];

export const BUCKET_LABEL_MAP: Record<PointsBucketType, string> = {
    free: "免费积分",
    member: "会员积分",
    recharge: "充值积分",
};

export const MEMBERSHIP_CYCLE_LABEL_MAP: Record<PointsMembershipCycle, string> = {
    none: "",
    month: "月付",
    quarter: "季付",
    year: "年付",
};

export const SOURCE_LABEL_MAP: Record<string, string> = {
    register: "注册礼",
    login: "每日登录",
    member: "会员发放",
    recharge: "充值到账",
};

export const TASK_TYPE_LABEL_MAP: Record<string, string> = {
    image: "生图",
    video: "生视频",
    text: "文本",
    audio: "音频",
    batch: "批量",
};

async function unwrapPointsRequest<T>(promise: Promise<{ data: PointsEnvelope<T>; status?: number }>): Promise<T> {
    try {
        const resp = await promise;
        const payload = resp.data;
        if (!payload || payload.success !== true || payload.data === undefined) {
            throw new PointsApiError(payload?.message || "请求失败", {
                status: resp.status,
                code: payload?.code,
            });
        }
        return payload.data;
    } catch (error) {
        if (error instanceof PointsApiError) throw error;
        if (error instanceof DOMException && error.name === "AbortError") throw error;
        if (axios.isCancel(error) || (axios.isAxiosError(error) && error.code === axios.AxiosError.ERR_CANCELED)) {
            throw new DOMException("请求已取消", "AbortError");
        }
        if (axios.isAxiosError<PointsEnvelope<unknown>>(error)) {
            const status = error.response?.status;
            const data = error.response?.data;
            throw new PointsApiError(data?.message || error.message || "请求失败", {
                status,
                code: data?.code,
            });
        }
        throw new PointsApiError(error instanceof Error ? error.message : "请求失败");
    }
}

export function fetchPointsPanel(options?: { refresh?: boolean; signal?: AbortSignal }) {
    return unwrapPointsRequest<PointsPanel>(
        apiClient.get<PointsEnvelope<PointsPanel>>("/yundashi/points/panel", {
            params: options?.refresh ? { refresh: "1" } : undefined,
            signal: options?.signal,
            timeout: 15_000,
        }),
    );
}

export function savePointsOrder(order: PointsBucketType[]) {
    return unwrapPointsRequest<PointsOrderData>(
        apiClient.put<PointsEnvelope<PointsOrderData>>("/yundashi/points/order", { order }, { timeout: 15_000 }),
    );
}

export function resetPointsOrder() {
    return savePointsOrder([...DEFAULT_POINTS_ORDER]);
}

export function buildPointsDetailsParams(query: PointsDetailsQuery, forExport = false): Record<string, string | number> {
    const tab: PointsDetailTab = query.tab || "earned";
    const params: Record<string, string | number> = { tab };

    if (query.from && query.from > 0 && (!query.until || query.until > query.from)) {
        params.from = Math.floor(query.from);
    }
    if (query.until && query.until > 0 && (!query.from || query.until > query.from)) {
        params.until = Math.floor(query.until);
    }

    if (tab === "spent") {
        if (query.task_type && query.task_type !== "all") {
            params.task_type = query.task_type;
        }
        if (query.model?.trim()) {
            params.model = query.model.trim();
        }
    } else if (tab === "expired") {
        if (query.source && query.source !== "all") {
            params.source = query.source;
        }
    }

    if (!forExport) {
        params.page = Math.max(1, query.page ?? 1);
        params.page_size = Math.min(100, Math.max(1, query.page_size ?? 20));
    }
    return params;
}

export function fetchPointsDetails(query: PointsDetailsQuery, signal?: AbortSignal) {
    return unwrapPointsRequest<PointsDetailsResponse>(
        apiClient.get<PointsEnvelope<PointsDetailsResponse>>("/yundashi/points/details", {
            params: buildPointsDetailsParams(query, false),
            signal,
            timeout: 20_000,
        }),
    );
}

export async function downloadPointsDetailsCsv(query: Omit<PointsDetailsQuery, "page" | "page_size">) {
    const tab: PointsDetailTab = query.tab || "earned";
    try {
        const response = await apiClient.get<Blob>("/yundashi/points/export", {
            params: buildPointsDetailsParams({ ...query, tab }, true),
            responseType: "blob",
            timeout: 30_000,
        });
        const contentType = String(response.headers?.["content-type"] || "").toLowerCase();
        if (contentType.includes("application/json")) {
            const text = await (response.data instanceof Blob ? response.data.text() : Promise.resolve(String(response.data)));
            const parsed = JSON.parse(text) as PointsEnvelope<unknown>;
            throw new PointsApiError(parsed?.message || "导出失败", {
                status: response.status,
                code: parsed?.code,
            });
        }

        const disposition = String(response.headers?.["content-disposition"] || "");
        const match = disposition.match(/filename="?([^";]+)"?/i);
        const filename = match?.[1] || `points-${tab}.csv`;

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
    } catch (error) {
        if (error instanceof PointsApiError) throw error;
        if (axios.isAxiosError(error) && error.response?.data instanceof Blob) {
            try {
                const text = await error.response.data.text();
                const parsed = JSON.parse(text) as PointsEnvelope<unknown>;
                throw new PointsApiError(parsed?.message || "导出失败", {
                    status: error.response.status,
                    code: parsed?.code,
                });
            } catch (parseErr) {
                if (parseErr instanceof PointsApiError) throw parseErr;
            }
        }
        throw new PointsApiError(error instanceof Error ? error.message : "导出失败");
    }
}

export function resolvePointsCashierPath(scene: CashierScene): string {
    if (scene === "membership") return "/rewards?tab=plans";
    if (scene === "details") return "/rewards?tab=points";
    // 单一配置点：待「订阅管理 - 购买记录」路由合入 utoken 后仅改此行与后端 resolvePointsCashierPath
    if (scene === "orders") return "/rewards?tab=orders";
    return "/rewards?tab=shop";
}

export function resolvePointsCashierUrl(baseUrl: string, scene: CashierScene): string {
    const trimmed = baseUrl.trim().replace(/\/+$/, "");
    return `${trimmed}${resolvePointsCashierPath(scene)}`;
}

export function launchPointsCashier(scene: CashierScene, source = "topbar") {
    return unwrapPointsRequest<CashierLaunchResult>(
        apiClient.post<PointsEnvelope<CashierLaunchResult>>(
            "/yundashi/points/cashier-launch",
            { scene, source },
            { timeout: 15_000 },
        ),
    );
}

type CashierNotifier = {
    info?: (msg: string) => void;
    success?: (msg: string) => void;
    warning?: (msg: string) => void;
    error?: (msg: string) => void;
};

/**
 * Unified cashier launcher shared by topbar badge, cost badge, and failure notice.
 */
export async function launchPointsCashierAndOpen(
    scene: CashierScene,
    source = "topbar",
    notify?: CashierNotifier,
): Promise<CashierLaunchResult | null> {
    try {
        const res = await launchPointsCashier(scene, source);
        if (res.mockMode) {
            notify?.info?.(res.message || "Mock 模式：已模拟拉起 H5 收银台");
            return res;
        }
        if (res.opened) {
            notify?.success?.("已在浏览器中打开收银台，支付完成后将自动刷新积分");
            return res;
        }
        if (res.checkoutUrl) {
            window.open(res.checkoutUrl, "_blank", "noopener,noreferrer");
            return res;
        }
        if (res.message) {
            notify?.warning?.(res.message);
        }
        return res;
    } catch (err) {
        notify?.error?.(err instanceof Error ? err.message : "打开收银台失败，请稍后重试");
        return null;
    }
}

/**
 * Resolves the billing spec string for image/video quote requests.
 * Video mode reads vquality/resolution first (ignoring image quality="auto");
 * returns "" when empty or "auto".
 */
export function resolveSpecForMode(
    mode: "image" | "video",
    config: { vquality?: string; resolution?: string; quality?: string; size?: string },
): string {
    const clean = (v?: string) => {
        const s = String(v || "").trim();
        return !s || s.toLowerCase() === "auto" ? "" : s;
    };
    if (mode === "video") {
        const raw = clean(config.vquality) || clean(config.resolution);
        if (!raw) return "";
        if (/^\d{3,4}$/.test(raw)) return `${raw}p`;
        return raw.toLowerCase();
    }
    return clean(config.quality) || clean(config.size);
}

export function triggerMockPointsTopUp(points = 500, bucketType: PointsBucketType = "recharge") {
    return unwrapPointsRequest<PointsPanel>(
        apiClient.post<PointsEnvelope<PointsPanel>>(
            "/yundashi/points/mock/topup",
            { points, bucketType },
            { timeout: 10_000 },
        ),
    );
}

export function fetchPointsRates(options?: { refresh?: boolean; signal?: AbortSignal }) {
    return unwrapPointsRequest<PointsRatesResponse>(
        apiClient.get<PointsEnvelope<PointsRatesResponse>>("/yundashi/points/rates", {
            params: options?.refresh ? { refresh: "1" } : undefined,
            signal: options?.signal,
            timeout: 15_000,
        }),
    );
}

export function quotePoints(req: PointsQuoteRequest, signal?: AbortSignal) {
    return unwrapPointsRequest<PointsEstimate>(
        apiClient.post<PointsEnvelope<PointsEstimate>>("/yundashi/points/quote", req, {
            signal,
            timeout: 10_000,
        }),
    );
}

export function fetchPointsCharge(taskId: string, signal?: AbortSignal) {
    return unwrapPointsRequest<PointsCharge>(
        apiClient.get<PointsEnvelope<PointsCharge>>(`/yundashi/points/charges/${encodeURIComponent(taskId)}`, {
            signal,
            timeout: 10_000,
        }),
    );
}

const YH_TASK_ID_RE = /^yh_[1-9][0-9]*$/;

export function isYhTaskId(taskId?: string | null): boolean {
    return typeof taskId === "string" && YH_TASK_ID_RE.test(taskId.trim());
}

/**
 * Strips managed channel prefix (e.g. "beeftv::") for rate/quote lookup.
 */
export function normalizePointsModelName(model?: string | null): string {
    return (model || "").trim().replace(/^beeftv::/i, "");
}

/**
 * Three-tier multiplier lookup: (model, spec) -> (model, "") -> "1".
 */
export function resolveModelRateMultiplier(
    items: PointsRateItem[] | null | undefined,
    model?: string | null,
    spec?: string | null,
): string {
    const cleanModel = normalizePointsModelName(model);
    if (!cleanModel || !items?.length) return "1";
    const cleanSpec = (spec || "").trim().toLowerCase();
    if (cleanSpec) {
        const exact = items.find(
            (item) => item.model.trim() === cleanModel && item.spec.trim().toLowerCase() === cleanSpec,
        );
        if (exact?.multiplier) return exact.multiplier;
    }
    const generic = items.find((item) => item.model.trim() === cleanModel && item.spec.trim() === "");
    if (generic?.multiplier) return generic.multiplier;
    return "1";
}

/**
 * Maps generation parameters to the 6-column integer Usage payload.
 * Enforces video_with_input / video_without_input mutual exclusion.
 */
export function buildPointsUsage(params: {
    mode: "image" | "video" | "text" | "audio";
    count?: number;
    seconds?: number;
    hasReferenceInput?: boolean;
}): PointsUsage {
    if (params.mode === "image") {
        const n = Math.min(128, Math.max(1, Math.trunc(params.count || 1)));
        return {
            input: 0,
            output: n,
            cache_read: 0,
            cache_write: 0,
            video_with_input: 0,
            video_without_input: 0,
        };
    }
    if (params.mode === "video") {
        const sec = Math.min(3600, Math.max(1, Math.trunc(params.seconds || 5)));
        const hasInput = Boolean(params.hasReferenceInput);
        return {
            input: 0,
            output: sec,
            cache_read: 0,
            cache_write: 0,
            video_with_input: hasInput ? sec : 0,
            video_without_input: hasInput ? 0 : sec,
        };
    }
    return {
        input: 0,
        output: 1,
        cache_read: 0,
        cache_write: 0,
        video_with_input: 0,
        video_without_input: 0,
    };
}

const reconciledTerminalTaskIds = new Set<string>();

/**
 * Queries charge state for a terminal yh_* task (silently ignoring 404)
 * and triggers a points panel refresh. Never mutates local balance directly.
 */
export async function reconcileTaskChargeAndRefreshPoints(taskId?: string | null): Promise<PointsCharge | null> {
    let charge: PointsCharge | null = null;
    if (isYhTaskId(taskId)) {
        try {
            charge = await fetchPointsCharge(taskId!.trim());
        } catch (err) {
            if (!(err instanceof PointsApiError && err.status === 404)) {
                // Non-fatal: still refresh authoritative panel
            }
        }
    }
    if (typeof window !== "undefined") {
        window.dispatchEvent(new CustomEvent("yundashi:points-refresh", { detail: { force: true } }));
    }
    return charge;
}

/**
 * Deduplicated terminal-task hook (branded desktop only).
 * Queries /charges/{yh_*} when an upstream yh_* ID is present; otherwise
 * skips charges and still triggers a throttled points panel refresh.
 */
export function reconcileTerminalTaskPointsOnce(localTaskId?: string | null, upstreamTaskId?: string | null): void {
    if (typeof window === "undefined" || !(window as { __YUNCANVAS_BRAND__?: unknown }).__YUNCANVAS_BRAND__) {
        return;
    }
    const dedupeKey = String(localTaskId || upstreamTaskId || "").trim();
    if (!dedupeKey || reconciledTerminalTaskIds.has(dedupeKey)) {
        return;
    }
    reconciledTerminalTaskIds.add(dedupeKey);
    if (reconciledTerminalTaskIds.size > 500) {
        const first = reconciledTerminalTaskIds.values().next().value;
        if (first) reconciledTerminalTaskIds.delete(first);
    }
    const yhId = isYhTaskId(upstreamTaskId) ? upstreamTaskId : isYhTaskId(localTaskId) ? localTaskId : null;
    void reconcileTaskChargeAndRefreshPoints(yhId);
}

/**
 * Formats an integer points string with thousands separators using string/BigInt
 * arithmetic to avoid IEEE-754 floating-point precision loss.
 */
export function formatPointsAmount(value: string | number | null | undefined): string {
    if (value === null || value === undefined) return "—";
    const raw = typeof value === "number" ? (Number.isFinite(value) ? String(Math.trunc(value)) : "") : String(value).trim();
    if (!raw || !/^-?\d+$/.test(raw)) return "—";
    const negative = raw.startsWith("-");
    const digits = (negative ? raw.slice(1) : raw).replace(/^0+(?=\d)/, "");
    const grouped = digits.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
    return negative && digits !== "0" ? `-${grouped}` : grouped;
}

const SHANGHAI_OFFSET_SEC = 8 * 3600;

/**
 * Formats a Unix timestamp (seconds) in Asia/Shanghai (UTC+8).
 * Returns "—" for 0 / empty / invalid timestamps.
 */
export function formatShanghaiUnix(sec: number | null | undefined, withTime = false): string {
    if (typeof sec !== "number" || !Number.isFinite(sec) || sec <= 0) return "—";
    const shifted = new Date((Math.floor(sec) + SHANGHAI_OFFSET_SEC) * 1000);
    const yyyy = shifted.getUTCFullYear();
    const mm = String(shifted.getUTCMonth() + 1).padStart(2, "0");
    const dd = String(shifted.getUTCDate()).padStart(2, "0");
    if (!withTime) return `${yyyy}-${mm}-${dd}`;
    const hh = String(shifted.getUTCHours()).padStart(2, "0");
    const mi = String(shifted.getUTCMinutes()).padStart(2, "0");
    const ss = String(shifted.getUTCSeconds()).padStart(2, "0");
    return `${yyyy}-${mm}-${dd} ${hh}:${mi}:${ss}`;
}

/**
 * Normalizes YYYY-MM-DD start/end dates so startDate <= endDate (auto-swapping if reversed).
 */
export function normalizeDateRangeOrder(startDate?: string, endDate?: string): { startDate: string; endDate: string } {
    const s = (startDate || "").trim();
    const e = (endDate || "").trim();
    if (s && e && /^\d{4}-\d{2}-\d{2}$/.test(s) && /^\d{4}-\d{2}-\d{2}$/.test(e) && s > e) {
        return { startDate: e, endDate: s };
    }
    return { startDate: s, endDate: e };
}

/**
 * Converts YYYY-MM-DD start/end dates into Asia/Shanghai Unix seconds:
 * - from: startDate 00:00:00 (inclusive)
 * - until: (endDate + 1 day) 00:00:00 (exclusive)
 * Automatically swaps reversed dates instead of silently dropping the date filter.
 */
export function dateRangeToShanghaiUnix(startDate?: string, endDate?: string): { from?: number; until?: number } {
    const parseYMD = (raw?: string): number | undefined => {
        if (!raw) return undefined;
        const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(raw.trim());
        if (!m) return undefined;
        const utcMs = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 0, 0, 0);
        return Math.floor(utcMs / 1000) - SHANGHAI_OFFSET_SEC;
    };
    const normalized = normalizeDateRangeOrder(startDate, endDate);
    const from = parseYMD(normalized.startDate);
    const endStart = parseYMD(normalized.endDate);
    const until = endStart !== undefined ? endStart + 86400 : undefined;
    if (from !== undefined && until !== undefined && until <= from) {
        return { from, until: from + 86400 };
    }
    return { from, until };
}

/**
 * Client-side strict [from, until) filter on PointsDetailItem.time so out-of-range
 * records (e.g. upstream timezone drift) never leak into the visible list or count.
 */
export function filterPointsDetailsByDateRange(
    items: readonly PointsDetailItem[],
    range: { from?: number; until?: number },
): PointsDetailItem[] {
    const { from, until } = range;
    if (!from && !until) return [...items];
    return items.filter((item) => {
        const ts = item?.time;
        if (typeof ts !== "number" || !Number.isFinite(ts) || ts <= 0) return false;
        if (from && ts < from) return false;
        if (until && ts >= until) return false;
        return true;
    });
}
