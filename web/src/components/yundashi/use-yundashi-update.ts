import { useCallback, useEffect, useState } from "react";
import {
    checkYundashiUpdate,
    downloadYundashiUpdate,
    fetchYundashiUpdateStatus,
    installYundashiUpdate,
    type UpdateRequestError,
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

    // 请求失败时优先采用后端随错误返回的快照（例如安装包失效后已回退到 available），
    // 没有快照就重新拉一次状态，避免按钮停留在已经失效的「打开安装包并退出」。
    const applyFailure = useCallback(
        (err: unknown, fallback: string) => {
            const failed = err as UpdateRequestError<YundashiUpdateSnapshot> | undefined;
            if (failed?.snapshot) {
                setSnapshot(failed.snapshot);
            } else {
                void refresh();
            }
            setHint(err instanceof Error ? err.message : fallback);
        },
        [refresh],
    );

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
            applyFailure(err, "检查更新失败");
        } finally {
            setBusy(false);
        }
    }, [enabled, busy, applyFailure]);

    const download = useCallback(async () => {
        if (!enabled || busy) return;
        setBusy(true);
        setHint("");
        try {
            const next = await downloadYundashiUpdate();
            setSnapshot(next);
        } catch (err) {
            applyFailure(err, "下载更新失败");
        } finally {
            setBusy(false);
        }
    }, [enabled, busy, applyFailure]);

    const install = useCallback(async () => {
        if (!enabled || busy) return;
        setBusy(true);
        setHint("");
        try {
            const res = await installYundashiUpdate();
            setSnapshot(res.snapshot);
            if (res.msg) setHint(res.msg);
        } catch (err) {
            applyFailure(err, "启动安装失败");
        } finally {
            setBusy(false);
        }
    }, [enabled, busy, applyFailure]);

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
