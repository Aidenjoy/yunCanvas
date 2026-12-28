import { App, Button, Tooltip } from "antd";
import { CloudUpload, Loader2 } from "lucide-react";
import { useRef, useState } from "react";

import { useUserStore } from "@/stores/use-user-store";
import { syncYundashiArkAsset } from "./ark-assets-api";
import { importLocalImageToYundashiCloud } from "./source-assets-api";
import { yundashiToast } from "./yundashi-toast";

type SyncToCloudAssetButtonProps = {
    url?: string;
    storageKey?: string;
    name?: string;
    className?: string;
    style?: React.CSSProperties;
};

export function SyncToCloudAssetButton({ url, storageKey, name, className, style }: SyncToCloudAssetButtonProps) {
    const brand = useUserStore((state) => state.brand);
    const { notification } = App.useApp();
    const [submitting, setSubmitting] = useState(false);
    const inFlightRef = useRef(false);

    if (!brand) {
        return null;
    }

    const handleClick = async (event: React.MouseEvent) => {
        event.preventDefault();
        event.stopPropagation();
        if (inFlightRef.current || submitting) return;
        const trimmedUrl = url?.trim() || "";
        const trimmedKey = storageKey?.trim() || "";
        if (!trimmedUrl && !trimmedKey) {
            yundashiToast.warning("当前图片缺少可上传的源文件地址");
            return;
        }
        inFlightRef.current = true;
        setSubmitting(true);
        try {
            const res = await importLocalImageToYundashiCloud({
                url: trimmedUrl || undefined,
                storageKey: trimmedKey || undefined,
                name,
            });
            const key = `cloud-sync-${res.sourceAssetId || Date.now()}`;
            notification.success({
                key,
                message: "已存入云端素材库",
                description: "可直接用于云端素材引用，或立即提交方舟审核。",
                btn: (
                    <Button
                        type="primary"
                        size="small"
                        onClick={async () => {
                            notification.destroy(key);
                            try {
                                const rec = await syncYundashiArkAsset({
                                    url: res.url,
                                    sourceAssetId: res.sourceAssetId,
                                    ...(res.sha256 ? { sha256: res.sha256 } : {}),
                                    name,
                                    assetType: "Image",
                                });
                                if (rec.status === "Active") {
                                    yundashiToast.success("已通过方舟审核，Seedance 生视频时将自动复用");
                                } else if (rec.status === "Failed") {
                                    yundashiToast.error(`方舟审核失败：${rec.error || "审核未通过"}`);
                                } else {
                                    yundashiToast.success("已提交方舟审核（审核中），可在「方舟素材库」查看进度");
                                }
                            } catch (err) {
                                yundashiToast.error(err instanceof Error ? err.message : "提交方舟审核失败");
                            }
                        }}
                    >
                        提交方舟审核
                    </Button>
                ),
            });
        } catch (err) {
            const status = (err as { status?: number } | null)?.status;
            const msg = err instanceof Error ? err.message : "";
            if (status === 401 || msg.includes("401") || msg.includes("请先登录") || msg.toLowerCase().includes("unauthenticated")) {
                yundashiToast.warning("请先登录账号后再存入云端素材库");
            } else {
                yundashiToast.error(msg || "存入云端素材库失败");
            }
        } finally {
            inFlightRef.current = false;
            setSubmitting(false);
        }
    };

    return (
        <Tooltip title="存入云端素材库">
            <button
                type="button"
                className={className}
                style={{ zIndex: 5, pointerEvents: "auto", ...style }}
                disabled={submitting}
                aria-label={`存入云端素材库 ${name || ""}`.trim()}
                onMouseDown={(event) => event.stopPropagation()}
                onPointerDown={(event) => event.stopPropagation()}
                onClick={(event) => void handleClick(event)}
            >
                {submitting ? <Loader2 className="size-4 animate-spin" /> : <CloudUpload className="size-4" />}
            </button>
        </Tooltip>
    );
}
