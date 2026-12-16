import { http } from "@/services/api/request";

export type ArkVirtualAssetStatus = "Processing" | "Active" | "Failed";

const ARK_SIGNATURE_EXACT_PARAMS = new Set([
    "ossaccesskeyid",
    "expires",
    "signature",
    "security-token",
    "q-ak",
    "q-key-time",
    "q-signature",
    "q-header-list",
    "q-url-param-list",
    "token",
]);

function isArkSignatureQueryParam(name: string): boolean {
    const lower = name.trim().toLowerCase();
    if (
        lower.startsWith("x-tos-") ||
        lower.startsWith("x-amz-") ||
        lower.startsWith("x-oss-") ||
        lower.startsWith("q-sign-")
    ) {
        return true;
    }
    return ARK_SIGNATURE_EXACT_PARAMS.has(lower);
}

export function normalizeArkSourceUrl(raw?: string): string {
    const trimmed = raw?.trim() || "";
    if (!trimmed) return "";
    try {
        const u = new URL(trimmed);
        const keptPairs: Array<[string, string]> = [];
        u.searchParams.forEach((value, key) => {
            if (!isArkSignatureQueryParam(key)) {
                keptPairs.push([key, value]);
            }
        });
        keptPairs.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
        const base = `${u.protocol.toLowerCase()}//${u.host.toLowerCase()}${u.pathname}`;
        if (keptPairs.length === 0) return base;
        const qs = new URLSearchParams(keptPairs).toString();
        return `${base}?${qs}`;
    } catch {
        return trimmed;
    }
}

export type ArkVirtualAssetRecord = {
    userId: number;
    key: string;
    sourceAssetId?: string;
    sourceUrl: string;
    arkAssetId: string;
    groupId: string;
    name: string;
    assetType: string;
    status: ArkVirtualAssetStatus;
    error?: string;
    updatedAt: number;
};

export type ArkListedAssetItem = {
    Id: string;
    Name: string;
    AssetType: string;
    URL: string;
    SourceAssetId?: string;
    Model?: string;
    GroupId: string;
    Status: ArkVirtualAssetStatus;
    CreateTime?: string;
    Error?: {
        Code?: string;
        Message?: string;
    };
};

function rethrowWithFriendlyTimeout(err: unknown): never {
    const code = (err as { code?: string } | null)?.code;
    const msg = err instanceof Error ? err.message : "";
    if (
        code === "ECONNABORTED" ||
        code === "ETIMEDOUT" ||
        /timeout\s+of\s+.*exceeded|ECONNABORTED|ETIMEDOUT/i.test(msg)
    ) {
        throw new Error("上传或提交审核超时，请稍后重试");
    }
    throw err;
}

export async function syncYundashiArkAsset(payload: {
    url: string;
    sha256?: string;
    sourceAssetId?: string;
    name?: string;
    assetType?: string;
    model?: string;
    forceRetry?: boolean;
}): Promise<ArkVirtualAssetRecord> {
    try {
        return await http.post<ArkVirtualAssetRecord>("/yundashi/ark/assets/sync", payload, { timeout: 120_000 });
    } catch (err) {
        rethrowWithFriendlyTimeout(err);
    }
}

export async function getYundashiArkAssetStatus(id: string): Promise<ArkVirtualAssetRecord> {
    return http.get<ArkVirtualAssetRecord>(`/yundashi/ark/assets/status?id=${encodeURIComponent(id)}`);
}

export async function listYundashiArkAssets(
    page = 1,
    pageSize = 50,
    options?: { refresh?: boolean; verifyActive?: boolean },
): Promise<ArkListedAssetItem[]> {
    const params = new URLSearchParams({
        page: String(page),
        pageSize: String(pageSize),
    });
    if (options?.refresh) params.set("refresh", "true");
    if (options?.verifyActive) params.set("verifyActive", "true");
    try {
        const res = await http.get<{ items?: ArkListedAssetItem[] }>(
            `/yundashi/ark/assets/list?${params.toString()}`,
            { timeout: 60_000 },
        );
        return Array.isArray(res?.items) ? res.items : [];
    } catch (err) {
        rethrowWithFriendlyTimeout(err);
    }
}

export async function removeLocalYundashiArkAsset(id: string): Promise<{ deleted: boolean }> {
    return http.delete<{ deleted: boolean }>(`/yundashi/ark/assets/${encodeURIComponent(id)}`);
}
