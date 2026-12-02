import { http } from "@/services/api/request";
import { uploadResourceFile } from "@/services/api/resources";
import type { Asset } from "@/stores/use-asset-store";
import type { YundashiSourceAssetImportResponse } from "./source-assets-api";

export type YundashiDirectorProjectItem = {
    id: string;
    title: string;
    category: string;
    thumbnail: string;
};

export type YundashiDirectorProjectsResponse = {
    authenticated: boolean;
    reason?: string;
    items: YundashiDirectorProjectItem[];
};

export type YundashiDirectorAssetItem = {
    id: string;
    projectId: string;
    category: "character" | "scene" | "prop";
    name: string;
    subtitle: string;
    prompt: string;
    thumbnailUrl: string;
    sourceUrl: string;
    createdAt: number;
};

export type YundashiDirectorAssetsResponse = {
    authenticated: boolean;
    reason?: string;
    items: YundashiDirectorAssetItem[];
};

export async function listYundashiDirectorProjects(signal?: AbortSignal): Promise<YundashiDirectorProjectsResponse> {
    return http.get<YundashiDirectorProjectsResponse>("/yundashi/director/projects", { signal });
}

export async function listYundashiDirectorAssets(
    params: { projectId?: string; category?: string; keyword?: string } = {},
    signal?: AbortSignal,
): Promise<YundashiDirectorAssetsResponse> {
    const query = new URLSearchParams();
    if (params.projectId) query.set("project_id", params.projectId);
    if (params.category && params.category !== "all") query.set("category", params.category);
    if (params.keyword?.trim()) query.set("keyword", params.keyword.trim());
    const qs = query.toString();
    return http.get<YundashiDirectorAssetsResponse>(
        qs ? `/yundashi/director/assets?${qs}` : "/yundashi/director/assets",
        { signal },
    );
}

export async function importYundashiDirectorAssetToLocal(
    item: Pick<YundashiDirectorAssetItem, "id" | "name" | "sourceUrl">,
    signal?: AbortSignal,
): Promise<Asset> {
    const downloaded = await http.post<YundashiSourceAssetImportResponse>(
        "/yundashi/director/assets/import",
        { sourceUrl: item.sourceUrl, name: item.name },
        { signal },
    );
    const binary = atob(downloaded.dataBase64);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) {
        bytes[i] = binary.charCodeAt(i);
    }
    const file = new File([bytes], downloaded.filename || item.name || "director-asset.png", {
        type: downloaded.contentType || "image/png",
    });
    const resource = await uploadResourceFile(file, "image", { fileName: file.name });
    const now = new Date().toISOString();
    return {
        id: resource.id,
        kind: "image",
        url: resource.publicUrl || "",
        storageKey: (resource as { storageKey?: string }).storageKey,
        prompt: item.name || file.name,
        createdAt: now,
        updatedAt: now,
    } as unknown as Asset;
}
