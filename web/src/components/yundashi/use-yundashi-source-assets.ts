import { useCallback, useEffect, useMemo, useState } from "react";

import type { AssetLibraryPickerFolder, AssetLibraryPickerItem } from "@/components/assets/asset-library-picker-modal";
import type { ExternalAssetSourceState } from "@/hooks/use-external-asset-sources";
import type { ExternalAssetPickerReference } from "@/lib/plugins/plugin-types";
import type { Asset } from "@/stores/use-asset-store";
import {
    importYundashiSourceAssetToLocal,
    listYundashiSourceAssets,
    uploadYundashiSourceAsset,
    type YundashiSourceAssetItem,
} from "./source-assets-api";

const CLOUD_SOURCE_ID = "external:yundashi-cloud";
const CLOUD_FOLDERS: AssetLibraryPickerFolder[] = [
    { id: CLOUD_SOURCE_ID, name: "云端源素材" },
];
const CLOUD_LABELS: Record<string, string> = {
    [CLOUD_SOURCE_ID]: "云端源素材",
};

export function useYundashiSourceAssets(enabled: boolean): ExternalAssetSourceState {
    const [items, setItems] = useState<YundashiSourceAssetItem[]>([]);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState("");

    useEffect(() => {
        if (!enabled) return;
        const controller = new AbortController();
        setLoading(true);
        setError("");
        void listYundashiSourceAssets({}, controller.signal)
            .then((res) => {
                if (controller.signal.aborted) return;
                if (!res.authenticated) {
                    setItems([]);
                    setError("请先登录账号以访问云端源素材");
                    return;
                }
                setItems(res.items);
            })
            .catch((err: unknown) => {
                if (!controller.signal.aborted) {
                    setError(err instanceof Error ? err.message : "加载云端源素材失败");
                }
            })
            .finally(() => {
                if (!controller.signal.aborted) setLoading(false);
            });
        return () => controller.abort();
    }, [enabled]);

    const pickerItems = useMemo<AssetLibraryPickerItem[]>(
        () =>
            items.map((item) => ({
                id: `${CLOUD_SOURCE_ID}:${item.id}`,
                title: item.name || item.id,
                category: CLOUD_SOURCE_ID,
                kindLabel: item.mediaType === "video" ? "视频" : item.mediaType === "audio" ? "音频" : "图片",
                mediaKind: item.mediaType,
                imageUrl: item.thumbnailUrl || item.sourceUrl,
                folderId: CLOUD_SOURCE_ID,
                searchText: item.name,
                external: {
                    sourceId: CLOUD_SOURCE_ID,
                    sourceName: "云端源素材",
                    item: {
                        id: item.id,
                        title: item.name || item.id,
                        kind: item.mediaType,
                        fileUrl: item.sourceUrl,
                        thumbnailUrl: item.thumbnailUrl || item.sourceUrl,
                        bytes: item.fileSize,
                    },
                } as unknown as ExternalAssetPickerReference,
            })),
        [items],
    );

    const importExternalAsset = useCallback(
        async (reference: ExternalAssetPickerReference, signal?: AbortSignal): Promise<Asset> => {
            const refId = (reference.item as { id?: string } | undefined)?.id;
            const matched = items.find((item) => item.id === refId);
            if (!matched) throw new Error("未找到对应的云端源素材");
            return importYundashiSourceAssetToLocal(matched, signal);
        },
        [items],
    );

    const uploadExternalFiles = useCallback(
        async (files: FileList | File[], _folderId?: string, signal?: AbortSignal): Promise<AssetLibraryPickerItem[]> => {
            const uploaded: AssetLibraryPickerItem[] = [];
            for (const file of Array.from(files)) {
                const mediaType = file.type.startsWith("video/") ? "video" : file.type.startsWith("audio/") ? "audio" : "image";
                const item = await uploadYundashiSourceAsset(file, mediaType, signal);
                setItems((prev) => [item, ...prev]);
                uploaded.push({
                    id: `${CLOUD_SOURCE_ID}:${item.id}`,
                    title: item.name || item.id,
                    category: CLOUD_SOURCE_ID,
                    kindLabel: mediaType === "video" ? "视频" : mediaType === "audio" ? "音频" : "图片",
                    mediaKind: mediaType,
                    imageUrl: item.thumbnailUrl || item.sourceUrl,
                    folderId: CLOUD_SOURCE_ID,
                });
            }
            return uploaded;
        },
        [],
    );

    return useMemo(
        () => ({
            items: pickerItems,
            folders: CLOUD_FOLDERS,
            categoryLabels: CLOUD_LABELS,
            loading,
            error,
            importExternalAsset,
            uploadExternalFiles,
        }),
        [pickerItems, loading, error, importExternalAsset, uploadExternalFiles],
    );
}
