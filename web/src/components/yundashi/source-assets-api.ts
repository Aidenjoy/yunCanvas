import { http } from "@/services/api/request";
import { uploadResourceFile } from "@/services/api/resources";
import type { Asset } from "@/stores/use-asset-store";

export type YundashiSourceAssetItem = {
    id: string;
    name: string;
    mediaType: "image" | "video" | "audio";
    thumbnailUrl: string;
    sourceUrl: string;
    fileSize: number;
    status: string;
    createdAt: string;
    arkAssetId?: string;
    arkStatus?: "Active" | "Processing" | "Failed";
    arkError?: string;
};

export type YundashiSourceAssetsResponse = {
    authenticated: boolean;
    reason?: string;
    items: YundashiSourceAssetItem[];
    hasMore: boolean;
    nextStartIdx: number;
};

export type YundashiSourceAssetImportResponse = {
    dataBase64: string;
    contentType: string;
    filename: string;
    size: number;
};

export async function listYundashiSourceAssets(
    params: { startIdx?: number; type?: string; keyword?: string } = {},
    signal?: AbortSignal,
): Promise<YundashiSourceAssetsResponse> {
    const query = new URLSearchParams();
    if (params.startIdx) query.set("start_idx", String(params.startIdx));
    if (params.type && params.type !== "all") query.set("type", params.type);
    if (params.keyword?.trim()) query.set("keyword", params.keyword.trim());
    const qs = query.toString();
    return http.get<YundashiSourceAssetsResponse>(
        qs ? `/yundashi/source-assets?${qs}` : "/yundashi/source-assets",
        { signal },
    );
}

export async function importYundashiSourceAssetToLocal(
    item: Pick<YundashiSourceAssetItem, "id" | "name" | "mediaType" | "sourceUrl">,
    signal?: AbortSignal,
): Promise<Asset> {
    const downloaded = await http.post<YundashiSourceAssetImportResponse>(
        "/yundashi/source-assets/import",
        { sourceUrl: item.sourceUrl, name: item.name },
        { signal },
    );
    const binary = atob(downloaded.dataBase64);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) {
        bytes[i] = binary.charCodeAt(i);
    }
    const file = new File([bytes], downloaded.filename || item.name || "source-asset", {
        type: downloaded.contentType || "application/octet-stream",
    });
    const resource = await uploadResourceFile(file, item.mediaType, { fileName: file.name });
    const now = new Date().toISOString();
    const src = resource.publicUrl || "";
    const storageKey = (resource as { storageKey?: string }).storageKey;
    return { id: resource.id, kind: item.mediaType, url: src, storageKey, prompt: item.name || file.name, createdAt: now, updatedAt: now } as unknown as Asset;
}

export type ImportLocalToCloudResponse = {
    sourceAssetId: string;
    url: string;
    sha256?: string;
    item?: YundashiSourceAssetItem;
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

export async function importLocalImageToYundashiCloud(
    payload: { url?: string; storageKey?: string; name?: string },
    signal?: AbortSignal,
): Promise<ImportLocalToCloudResponse> {
    try {
        return await http.post<ImportLocalToCloudResponse>("/yundashi/source-assets/import-local", payload, {
            signal,
            timeout: 120_000,
        });
    } catch (err) {
        rethrowWithFriendlyTimeout(err);
    }
}

export async function uploadYundashiSourceAsset(
    file: File,
    mediaType?: "image" | "video" | "audio",
    signal?: AbortSignal,
): Promise<YundashiSourceAssetItem> {
    const form = new FormData();
    form.append("file", file);
    if (mediaType) form.append("asset_type", mediaType);
    form.append("name", file.name);
    try {
        return await http.post<YundashiSourceAssetItem>("/yundashi/source-assets/upload", form, {
            signal,
            timeout: 120_000,
        });
    } catch (err) {
        rethrowWithFriendlyTimeout(err);
    }
}
