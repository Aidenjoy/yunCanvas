import { Dropdown } from "antd";
import type { MenuProps } from "antd";
import { AlertCircle, FolderOpen, LoaderCircle, Plus, Upload, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";

import { AssetLibraryPickerModal, type AssetLibraryPickerItem } from "@/components/assets/asset-library-picker-modal";
import { useCanvasNodeActions } from "@/components/canvas/canvas-node-action-context";
import { ASSET_CATEGORY_LABELS, normalizeAssetCategory } from "@/lib/asset-category";
import type { CanvasResourceReference } from "@/lib/canvas/canvas-resource-references";
import { modelCapabilityConfigFor } from "@/lib/model-capabilities";
import { isWorkspacePersonalLibraryAsset } from "@/services/workspace-asset-read";
import { useAssetStore, type Asset, type ImageAsset } from "@/stores/use-asset-store";
import type { AiConfig } from "@/stores/use-config-store";
import type { CanvasGenerationMode, CanvasNodeData } from "@/types/canvas";
import { checkReferenceImageQuota } from "./yundashi-composer-upload-utils";

const CATEGORY_LABELS: Record<string, string> = { all: "全部素材", ...ASSET_CATEGORY_LABELS };
const NOTICE_AUTO_HIDE_MS = 3500;

export function YundashiComposerUploadNotice({
    notice,
    onClose,
}: {
    notice: { type: "warning" | "error"; text: string } | null;
    onClose?: () => void;
}) {
    if (!notice) return null;
    const isError = notice.type === "error";
    return (
        <div
            role="alert"
            aria-live="assertive"
            data-testid="yundashi-composer-upload-alert"
            className="fixed left-1/2 top-5 flex max-w-[90vw] -translate-x-1/2 items-center gap-2 rounded-xl border px-3.5 py-2.5 text-xs font-medium text-white shadow-2xl backdrop-blur-xl"
            style={{
                zIndex: 2300,
                background: isError ? "rgba(127, 29, 29, 0.94)" : "rgba(32, 32, 36, 0.95)",
                borderColor: isError ? "rgba(248, 113, 113, 0.5)" : "rgba(251, 191, 36, 0.55)",
            }}
            onMouseDown={(event) => event.stopPropagation()}
            onPointerDown={(event) => event.stopPropagation()}
        >
            <AlertCircle className={`size-4 shrink-0 ${isError ? "text-red-300" : "text-amber-300"}`} />
            <span className="leading-snug">{notice.text}</span>
            {onClose ? (
                <button
                    type="button"
                    aria-label="关闭提示"
                    onClick={onClose}
                    className="ml-1 grid size-5 shrink-0 place-items-center rounded-md text-white/70 transition hover:bg-white/10 hover:text-white"
                >
                    <X className="size-3.5" />
                </button>
            ) : null}
        </div>
    );
}

type YundashiComposerUploadMenuProps = {
    node: CanvasNodeData;
    mode: CanvasGenerationMode;
    config: AiConfig;
    activeReferences: CanvasResourceReference[];
    disabled?: boolean;
};

export function YundashiComposerUploadMenu({
    node,
    mode,
    config,
    activeReferences,
    disabled,
}: YundashiComposerUploadMenuProps) {
    const { attachReferenceFiles, attachReferenceAssets } = useCanvasNodeActions();
    const assets = useAssetStore((state) => state.assets);
    const fileInputRef = useRef<HTMLInputElement>(null);
    const [assetPickerOpen, setAssetPickerOpen] = useState(false);
    const [uploading, setUploading] = useState(false);
    const [notice, setNotice] = useState<{ type: "warning" | "error"; text: string } | null>(null);
    const noticeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const dismissNotice = useCallback(() => {
        if (noticeTimerRef.current) {
            clearTimeout(noticeTimerRef.current);
            noticeTimerRef.current = null;
        }
        setNotice(null);
    }, []);

    const showNotice = useCallback((type: "warning" | "error", text: string) => {
        if (noticeTimerRef.current) {
            clearTimeout(noticeTimerRef.current);
        }
        setNotice({ type, text });
        noticeTimerRef.current = setTimeout(() => {
            noticeTimerRef.current = null;
            setNotice(null);
        }, NOTICE_AUTO_HIDE_MS);
    }, []);

    useEffect(() => () => {
        if (noticeTimerRef.current) clearTimeout(noticeTimerRef.current);
    }, []);

    const imageAssets = useMemo(
        () =>
            assets.filter(
                (asset): asset is ImageAsset =>
                    asset.status !== "archived" &&
                    asset.kind === "image" &&
                    isWorkspacePersonalLibraryAsset(asset),
            ),
        [assets],
    );

    const pickerItems = useMemo<AssetLibraryPickerItem[]>(
        () =>
            imageAssets.map((asset) => ({
                id: asset.id,
                title: asset.title,
                category: normalizeAssetCategory(asset.category),
                archived: false,
                kindLabel: "图片",
                mediaKind: "image",
                folderId: asset.folderId,
                asset,
                searchText: (asset.tags || []).join(" "),
            })),
        [imageAssets],
    );

    if (mode !== "image" && mode !== "video") return null;
    if (!attachReferenceFiles && !attachReferenceAssets) return null;

    const currentImageRefCount = activeReferences.filter((ref) => ref.kind === "image").length;
    const capability = modelCapabilityConfigFor(config, config.model);
    const maxImages = mode === "video"
        ? capability.video?.references?.maxImages
        : capability.image?.references?.maxImages;

    const verifyQuota = (incomingCount: number): boolean => {
        const result = checkReferenceImageQuota(currentImageRefCount, incomingCount, maxImages);
        if (!result.ok) {
            showNotice("warning", result.message);
            return false;
        }
        return true;
    };

    const handleFilesSelected = async (fileList: FileList | null) => {
        if (!fileList || fileList.length === 0 || !attachReferenceFiles) return;
        const files = Array.from(fileList).filter((f) => !f.type || f.type.startsWith("image/"));
        if (files.length === 0) {
            showNotice("warning", "请选择图片文件");
            return;
        }
        if (!verifyQuota(files.length)) return;
        setUploading(true);
        try {
            await attachReferenceFiles(node.id, files);
        } catch (err) {
            showNotice("error", err instanceof Error ? err.message : "上传参考图失败，请重试");
        } finally {
            setUploading(false);
        }
    };

    const handleAssetsConfirm = async (_ids: string[], selectedItems: AssetLibraryPickerItem[]) => {
        if (!attachReferenceAssets) return;
        const selectedAssets: Asset[] = selectedItems
            .map((item) => item.asset)
            .filter((asset): asset is Asset => Boolean(asset && asset.kind === "image"));
        if (selectedAssets.length === 0) {
            setAssetPickerOpen(false);
            return;
        }
        if (!verifyQuota(selectedAssets.length)) return;
        setUploading(true);
        try {
            await attachReferenceAssets(node.id, selectedAssets);
            setAssetPickerOpen(false);
        } catch (err) {
            showNotice("error", err instanceof Error ? err.message : "添加资产库参考图失败");
        } finally {
            setUploading(false);
        }
    };

    const menuItems: MenuProps["items"] = [
        ...(attachReferenceFiles
            ? [{
                  key: "local",
                  icon: <Upload className="size-3.5" />,
                  label: "本地上传",
                  onClick: () => fileInputRef.current?.click(),
              }]
            : []),
        ...(attachReferenceAssets
            ? [{
                  key: "asset-library",
                  icon: <FolderOpen className="size-3.5" />,
                  label: "资产库上传",
                  onClick: () => setAssetPickerOpen(true),
              }]
            : []),
    ];

    return (
        <span
            data-canvas-no-drag
            data-canvas-no-zoom
            className="inline-flex shrink-0 items-center"
            onMouseDown={(event) => event.stopPropagation()}
            onPointerDown={(event) => event.stopPropagation()}
            onWheel={(event) => event.stopPropagation()}
        >
            <input
                ref={fileInputRef}
                type="file"
                accept="image/*"
                multiple
                className="hidden"
                onChange={(event) => {
                    const files = event.target.files;
                    void handleFilesSelected(files);
                    event.target.value = "";
                }}
            />
            <Dropdown
                trigger={["click"]}
                menu={{ items: menuItems }}
                disabled={disabled || uploading}
                placement="bottomLeft"
                styles={{ root: { zIndex: 2100 } }}
            >
                <button
                    type="button"
                    disabled={disabled || uploading}
                    aria-label="上传参考图"
                    className="canvas-node-composer-header-action inline-flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-xs disabled:opacity-50"
                >
                    {uploading ? <LoaderCircle className="size-3 animate-spin" /> : <Plus className="size-3" />}
                    <span className="font-medium">{uploading ? "上传中…" : "上传"}</span>
                </button>
            </Dropdown>
            <AssetLibraryPickerModal
                remoteLibrary
                remoteKind="image"
                open={assetPickerOpen}
                mediaKinds={["image"]}
                items={pickerItems}
                categoryLabels={CATEGORY_LABELS}
                multiple
                title="从资产库选择参考图"
                confirmLabel={(count) => `作为参考图添加${count ? `（${count}）` : ""}`}
                emptyTitle="暂无可用图片资产"
                emptyDescription="请先在资产管理中上传或保存图片资产。"
                onClose={() => setAssetPickerOpen(false)}
                onConfirm={handleAssetsConfirm}
            />
            {notice && typeof document !== "undefined"
                ? createPortal(<YundashiComposerUploadNotice notice={notice} onClose={dismissNotice} />, document.body)
                : null}
        </span>
    );
}
