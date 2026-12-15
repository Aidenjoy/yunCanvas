import { http } from "@/services/api/request";

export type ArkVirtualAssetStatus = "Processing" | "Active" | "Failed";

export type ArkVirtualAssetRecord = {
    userId: number;
    key: string;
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
    Model?: string;
    GroupId: string;
    Status: ArkVirtualAssetStatus;
    CreateTime?: string;
    Error?: {
        Code?: string;
        Message?: string;
    };
};

export async function syncYundashiArkAsset(payload: {
    url: string;
    sha256?: string;
    name?: string;
    assetType?: string;
    model?: string;
    forceRetry?: boolean;
}): Promise<ArkVirtualAssetRecord> {
    return http.post<ArkVirtualAssetRecord>("/yundashi/ark/assets/sync", payload);
}

export async function getYundashiArkAssetStatus(id: string): Promise<ArkVirtualAssetRecord> {
    return http.get<ArkVirtualAssetRecord>(`/yundashi/ark/assets/status?id=${encodeURIComponent(id)}`);
}

export async function listYundashiArkAssets(page = 1, pageSize = 50): Promise<ArkListedAssetItem[]> {
    const res = await http.get<{ items?: ArkListedAssetItem[] }>(
        `/yundashi/ark/assets/list?page=${page}&pageSize=${pageSize}`,
    );
    return Array.isArray(res?.items) ? res.items : [];
}
