import { LogIn, ShoppingBag } from "lucide-react";
import { useState } from "react";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { disconnectBeefTVConnection, startBeefTVConnection } from "@/services/api/beeftv-connection";

import { launchPointsCashierAndOpen } from "./points-api";
import { yundashiToast } from "./yundashi-toast";

function isBrandedDesktop() {
    return typeof window !== "undefined" && Boolean((window as { __YUNCANVAS_BRAND__?: unknown }).__YUNCANVAS_BRAND__);
}

export async function triggerYundashiRelogin(
    connection: {
        connection?: { state?: string } | null;
        applySummary?: (summary: any) => void;
        connect?: () => Promise<void>;
    },
    deps?: {
        disconnect?: typeof disconnectBeefTVConnection;
        start?: typeof startBeefTVConnection;
    },
): Promise<void> {
    const disconnectFn = deps?.disconnect ?? disconnectBeefTVConnection;
    const startFn = deps?.start ?? startBeefTVConnection;
    const currentState = connection.connection?.state;
    // 无论当前是 connected / catalog_failed / pending / expired / revoked，均先清理旧连接再强制发起新登录，
    // 避免 beeftv.Service.Start() 因残留凭证或旧 pending 状态直接返回而不唤起登录页。
    if (currentState && currentState !== "disconnected") {
        await disconnectFn();
    }
    const summary = await startFn();
    connection.applySummary?.(summary);
    if (summary?.state === "connection_error" || summary?.errorReason) {
        yundashiToast.error(summary.errorReason || "无法拉起登录页，请检查网络后重试");
        return;
    }
    if (summary?.state === "pending" && summary?.verificationUri) {
        yundashiToast.info("已在浏览器打开登录页，请完成授权");
    }
}

export function YundashiReloginAction({ category }: { category?: string }) {
    const connection = useOptionalBeefTVConnection();
    const [busy, setBusy] = useState(false);

    if (!isBrandedDesktop()) {
        return null;
    }

    if (category === "quota_user") {
        const handleTopUp = async () => {
            if (busy) return;
            setBusy(true);
            try {
                await launchPointsCashierAndOpen("mall", "error_402", yundashiToast);
            } finally {
                setBusy(false);
            }
        };

        return (
            <button
                type="button"
                data-canvas-no-zoom
                draggable={false}
                className="generation-failure-button"
                disabled={busy}
                onClick={(event) => {
                    event.stopPropagation();
                    void handleTopUp();
                }}
                onMouseDown={(event) => event.stopPropagation()}
                onPointerDown={(event) => event.stopPropagation()}
            >
                <ShoppingBag className="size-3.5 shrink-0" aria-hidden />
                {busy ? "正在打开..." : "去补分"}
            </button>
        );
    }

    if (category !== "auth" || !connection) {
        return null;
    }

    const handleRelogin = async () => {
        if (busy) return;
        setBusy(true);
        try {
            await triggerYundashiRelogin(connection);
        } catch (err) {
            yundashiToast.error(err instanceof Error ? err.message : "重新登录失败，请稍后重试");
        } finally {
            setBusy(false);
        }
    };

    return (
        <button
            type="button"
            data-canvas-no-zoom
            data-testid="yundashi-relogin-button"
            draggable={false}
            className="generation-failure-button"
            disabled={busy}
            onClick={(event) => {
                event.stopPropagation();
                void handleRelogin();
            }}
            onMouseDown={(event) => event.stopPropagation()}
            onPointerDown={(event) => event.stopPropagation()}
        >
            <LogIn className="size-3.5 shrink-0" aria-hidden />
            {busy ? "正在打开..." : "重新登录"}
        </button>
    );
}
