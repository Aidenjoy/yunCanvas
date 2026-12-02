import { useCallback, useEffect, useState } from "react";
import {
    checkYundashiUpdate,
    downloadYundashiUpdate,
    fetchYundashiUpdateStatus,
    installYundashiUpdate,
    type YundashiUpdateSnapshot,
} from "./update-api";

export function useYundashiUpdate(enabled: boolean) {
    const [snapshot, setSnapshot] = useState<YundashiUpdateSnapshot | null>(null);
    const [busy, setBusy] = useState(false);
    const [hint, setHint] = useState<string>("");

    const refresh = useCallback(async () => {
        if (!enabled) return;
        try {
            const next = await fetchYundashiUpdateStatus();
            setSnapshot(next);
        } catch {
            // Ignore transient polling errors
        }
    }, [enabled]);

    useEffect(() => {
        if (!enabled) return;
        void refresh();
    }, [enabled, refresh]);

    useEffect(() => {
        if (!enabled || !snapshot) return;
        if (snapshot.phase !== "downloading" && snapshot.phase !== "checking") return;
        const timer = window.setInterval(() => {
            void refresh();
        }, 400);
        return () => window.clearInterval(timer);
    }, [enabled, snapshot?.phase, refresh]);

    const check = useCallback(async () => {
        if (!enabled || busy) return;
        setBusy(true);
        setHint("");
        try {
            const res = await checkYundashiUpdate();
            setSnapshot(res.snapshot);
            if (res.snapshot.phase === "current") {
                setHint("当前已是最新版本");
            }
        } catch (err) {
            setHint(err instanceof Error ? err.message : "检查更新失败");
        } finally {
            setBusy(false);
        }
    }, [enabled, busy]);

    const download = useCallback(async () => {
        if (!enabled || busy) return;
        setBusy(true);
        setHint("");
        try {
            const next = await downloadYundashiUpdate();
            setSnapshot(next);
        } catch (err) {
            setHint(err instanceof Error ? err.message : "下载更新失败");
        } finally {
            setBusy(false);
        }
    }, [enabled, busy]);

    const install = useCallback(async () => {
        if (!enabled || busy) return;
        setBusy(true);
        setHint("");
        try {
            const res = await installYundashiUpdate();
            setSnapshot(res.snapshot);
            if (res.msg) setHint(res.msg);
        } catch (err) {
            setHint(err instanceof Error ? err.message : "启动安装失败");
        } finally {
            setBusy(false);
        }
    }, [enabled, busy]);

    return {
        snapshot,
        busy,
        hint,
        refresh,
        check,
        download,
        install,
    };
}
