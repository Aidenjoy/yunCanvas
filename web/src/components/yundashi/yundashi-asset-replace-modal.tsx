import { useEffect, useMemo, useState, type Dispatch, type MutableRefObject, type SetStateAction } from "react";

import {
    AssetLibraryPickerContent,
    type AssetLibraryPickerItem,
} from "@/components/assets/asset-library-picker-modal";
import { AppModal } from "@/components/ui/product/app-modal";
import { ASSET_CATEGORY_LABELS, normalizeAssetCategory } from "@/lib/asset-category";
import { isWorkspacePersonalLibraryAsset } from "@/services/workspace-asset-read";
import type { CanvasPageUiStoreHook } from "@/stores/canvas/use-canvas-page-ui-store";
import { useAssetStore, type ImageAsset } from "@/stores/use-asset-store";
import { CanvasNodeType, type CanvasNodeData } from "@/types/canvas";
import {
    buildAssetReplacedImageNode,
    useYundashiAssetReplaceStore,
} from "./yundashi-asset-replace-utils";
import { yundashiToast } from "./yundashi-toast";

/** 严格高于画布悬浮工具栏、Composer（150–1101）及生成历史浮层（2150），低于 Toast（2300）。 */
export const ASSET_REPLACE_MODAL_Z_INDEX = 2200;

const CATEGORY_LABELS: Record<string, string> = { all: "全部素材", ...ASSET_CATEGORY_LABELS };

type YundashiAssetReplaceModalProps = {
    nodesRef: MutableRefObject<CanvasNodeData[]>;
    setNodes: Dispatch<SetStateAction<CanvasNodeData[]>>;
    pageUi: CanvasPageUiStoreHook;
    readOnly?: boolean;
};

export function YundashiAssetReplaceModal({
    nodesRef,
    setNodes,
    pageUi,
    readOnly = false,
}: YundashiAssetReplaceModalProps) {
    const targetNodeId = useYundashiAssetReplaceStore((state) => state.targetNodeId);
    const close = useYundashiAssetReplaceStore((state) => state.close);
    const assets = useAssetStore((state) => state.assets);
    const [working, setWorking] = useState(false);

    const open = Boolean(targetNodeId && !readOnly);

    useEffect(() => {
        if (!open) setWorking(false);
    }, [open]);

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

    const handleConfirm = async (_ids: string[], selectedItems: AssetLibraryPickerItem[]) => {
        const selected = selectedItems[0];
        if (!targetNodeId || !selected) {
            close();
            return;
        }
        const targetNode = nodesRef.current.find((node) => node.id === targetNodeId);
        if (!targetNode || targetNode.type !== CanvasNodeType.Image) {
            yundashiToast.error("目标图片节点已不存在，无法替换");
            close();
            return;
        }
        try {
            // 先校验可构造替换节点（若素材异常直接抛错提示），再通过函数式 setNodes 提交，
            // 严禁在 setNodes 之前手改 nodesRef.current，确保 stampCanvasNodeChanges 正常刷新 updatedAt 防止自动保存/同步回滚。
            buildAssetReplacedImageNode(targetNode, selected);
            setNodes((current) =>
                current.map((node) =>
                    node.id === targetNode.id ? buildAssetReplacedImageNode(node, selected) : node,
                ),
            );
            // 保持目标节点选中态且不关闭提示词面板（dialogNodeId 保持原样）
            pageUi.getState().setSelectedNodeIds(new Set([targetNode.id]));
            yundashiToast.success("已从素材库替换图片");
            close();
        } catch (err) {
            yundashiToast.error(err instanceof Error ? err.message : "从素材库替换图片失败");
        }
    };

    return (
        <AppModal
            zIndex={ASSET_REPLACE_MODAL_Z_INDEX}
            centered
            open={open}
            footer={null}
            title={null}
            destroyOnHidden
            closable={!working}
            mask={{ closable: !working }}
            keyboard={!working}
            onCancel={() => {
                if (!working) close();
            }}
            className="workspace-modal workspace-modal-wide asset-library-picker-modal"
            flush
        >
            <AssetLibraryPickerContent
                remoteLibrary
                remoteKind="image"
                open={open}
                mediaKinds={["image"]}
                items={pickerItems}
                categoryLabels={CATEGORY_LABELS}
                multiple={false}
                title="从素材库替换图片"
                eyebrow="替换图片"
                confirmLabel={(count) => (count ? "替换当前图片" : "请选择图片")}
                emptyTitle="暂无可用图片素材"
                emptyDescription="请先在资产管理中上传或保存图片素材。"
                onClose={close}
                onConfirm={handleConfirm}
                working={working}
                setWorking={setWorking}
            />
        </AppModal>
    );
}
