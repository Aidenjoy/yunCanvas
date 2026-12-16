import { App, Button, Tooltip } from "antd";
import { CloudUpload } from "lucide-react";
import { useRef, useState } from "react";

import { useUserStore } from "@/stores/use-user-store";
import { syncYundashiArkAsset } from "./ark-assets-api";
import { importLocalImageToYundashiCloud } from "./source-assets-api";

type SyncToCloudAssetButtonProps = {
    url?: string;
    storageKey?: string;
    name?: string;
    className?: string;
    style?: React.CSSProperties;
};

export function SyncToCloudAssetButton({ url, storageKey, name, className, style }: SyncToCloudAssetButtonProps) {
    const brand = useUserStore((state) => state.brand);
    const { message, notification } = App.useApp();
    const [submitting, setSubmitting] = useState(false);
    const inFlightRef = useRef(false);

    if (!brand) {
        return null;
    }

    const handleClick = async (event: React.MouseEvent) => {
        event.stopPropagation();
        if (inFlightRef.current || submitting) return;
        inFlightRef.current = true;
        setSubmitting(true);
        try {
            const res = await importLocalImageToYundashiCloud({ url, storageKey, name });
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
                                    message.success("已通过方舟审核，Seedance 生视频时将自动复用");
                                } else if (rec.status === "Failed") {
                                    message.error(`方舟审核失败：${rec.error || "审核未通过"}`);
                                } else {
                                    message.success("已提交方舟审核（审核中），可在「方舟素材库」查看进度");
                                }
                            } catch (err) {
                                message.error(err instanceof Error ? err.message : "提交方舟审核失败");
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
                message.warning("请先登录账号后再存入云端素材库");
            } else {
                message.error(msg || "存入云端素材库失败");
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
                style={style}
                disabled={submitting}
                aria-label={`存入云端素材库 ${name || ""}`.trim()}
                onClick={(event) => void handleClick(event)}
            >
                <CloudUpload className={`size-4 ${submitting ? "animate-pulse" : ""}`} />
            </button>
        </Tooltip>
    );
}
