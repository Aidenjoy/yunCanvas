import { LogIn, ShoppingBag } from "lucide-react";
import { useState } from "react";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";

import { launchPointsCashierAndOpen } from "./points-api";
import { yundashiToast } from "./yundashi-toast";

function isBrandedDesktop() {
    return typeof window !== "undefined" && Boolean((window as { __YUNCANVAS_BRAND__?: unknown }).__YUNCANVAS_BRAND__);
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
                className="generation-failure-button"
                disabled={busy}
                onClick={(event) => {
                    event.stopPropagation();
                    void handleTopUp();
                }}
                onMouseDown={(event) => event.stopPropagation()}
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
            if (connection.connection?.state === "connected") {
                await connection.disconnect();
            }
            await connection.connect();
        } finally {
            setBusy(false);
        }
    };

    return (
        <button
            type="button"
            className="generation-failure-button"
            disabled={busy}
            onClick={(event) => {
                event.stopPropagation();
                void handleRelogin();
            }}
            onMouseDown={(event) => event.stopPropagation()}
        >
            <LogIn className="size-3.5 shrink-0" aria-hidden />
            {busy ? "正在打开..." : "重新登录"}
        </button>
    );
}
