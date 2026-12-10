import { Button } from "antd";
import { ArrowUpCircle } from "lucide-react";
import { useUserStore } from "@/stores/use-user-store";
import { useYundashiUpdate } from "./use-yundashi-update";

function useBrandDisplayName(): string {
    const storeBrand = useUserStore((s) => s.brand?.productName);
    if (storeBrand) return storeBrand;
    if (typeof window !== "undefined") {
        const winBrand = (window as { __YUNCANVAS_BRAND__?: { productName?: string } }).__YUNCANVAS_BRAND__?.productName;
        if (winBrand) return winBrand;
    }
    return "BeefTV";
}

function formatBytes(bytes: number): string {
    if (!bytes || bytes <= 0) return "0 B";
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

// 构建期品牌契约里的更新开关：profile 的 update.feedUrl 为空时由 brand-overlay 注入 false，
// 更新入口与横幅整体下线，不留点了就报错的死按钮。
function brandUpdatesEnabled(): boolean {
    if (typeof window === "undefined") return false;
    const flag = (window as { __YUNCANVAS_BRAND__?: { updatesEnabled?: boolean } }).__YUNCANVAS_BRAND__?.updatesEnabled;
    return flag !== false;
}

export function YundashiUpdateBadge({ collapsed, onOpenSettings }: { collapsed: boolean; onOpenSettings: () => void }) {
    const brand = useUserStore((s) => s.brand);
    const updatesEnabled = brandUpdatesEnabled();
    const { snapshot } = useYundashiUpdate(Boolean(brand) && updatesEnabled);

    if (!brand || !updatesEnabled || !snapshot) return null;
    if (snapshot.phase !== "available" && snapshot.phase !== "ready" && snapshot.phase !== "downloading") {
        return null;
    }

    const pct =
        snapshot.totalBytes > 0 ? Math.min(100, Math.round((snapshot.receivedBytes / snapshot.totalBytes) * 100)) : null;
    const label =
        snapshot.phase === "ready"
            ? `新版本 ${snapshot.latestVersion ?? ""} 已就绪`
            : snapshot.phase === "downloading"
              ? pct !== null
                  ? `正在下载更新 ${pct}%`
                  : "正在下载更新..."
              : `发现新版本 ${snapshot.latestVersion ?? ""}`;

    return (
        <button
            type="button"
            onClick={onOpenSettings}
            title={label}
            aria-label={label}
            className="mb-1 flex w-full items-center gap-2 rounded-[var(--r-md)] bg-primary/10 px-2.5 py-1.5 text-left text-xs font-medium text-primary hover:bg-primary/15"
        >
            <ArrowUpCircle className="size-3.5 shrink-0" />
            {!collapsed ? <span className="truncate">{label}</span> : null}
        </button>
    );
}

export function YundashiUpdateSection() {
    const brand = useUserStore((s) => s.brand);
    const brandName = useBrandDisplayName();
    const updatesEnabled = brandUpdatesEnabled();
    const { snapshot, busy, hint, check, download, install } = useYundashiUpdate(Boolean(brand) && updatesEnabled);

    if (!brand || !updatesEnabled) return null;

    const phase = snapshot?.phase ?? "idle";
    const pct =
        snapshot && snapshot.totalBytes > 0
            ? Math.min(100, Math.round((snapshot.receivedBytes / snapshot.totalBytes) * 100))
            : 0;

    return (
        <section className="mt-4 rounded-lg border border-border/60 bg-surface/40 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                    <h4 className="text-sm font-medium text-foreground">{brandName} 版本更新</h4>
                    <p className="mt-0.5 text-xs text-foreground/65">
                        当前版本：{snapshot?.currentVersion || "—"}
                        {snapshot?.latestVersion ? ` · 最新版本：${snapshot.latestVersion}` : ""}
                    </p>
                </div>
                <div className="flex items-center gap-2">
                    <Button size="small" loading={busy || phase === "checking"} onClick={() => void check()}>
                        检查更新
                    </Button>
                    {phase === "available" ? (
                        <Button size="small" type="primary" loading={busy} onClick={() => void download()}>
                            下载更新
                        </Button>
                    ) : null}
                    {phase === "ready" ? (
                        <Button size="small" type="primary" loading={busy} onClick={() => void install()}>
                            {!snapshot?.installSupported
                                ? "查看安装包"
                                : snapshot?.platform === "darwin"
                                  ? "打开安装包并退出"
                                  : "安装并重启"}
                        </Button>
                    ) : null}
                </div>
            </div>

            {phase === "downloading" && snapshot ? (
                <div className="mt-3">
                    <div className="mb-1 flex justify-between text-xs text-foreground/70">
                        <span>正在下载安装包...</span>
                        <span>
                            {formatBytes(snapshot.receivedBytes)}
                            {snapshot.totalBytes > 0 ? ` / ${formatBytes(snapshot.totalBytes)} (${pct}%)` : ""}
                        </span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded bg-border/50">
                        <div className="h-full bg-primary transition-all" style={{ width: `${pct}%` }} />
                    </div>
                </div>
            ) : null}

            {snapshot?.notes && (phase === "available" || phase === "ready") ? (
                <p className="mt-2 whitespace-pre-wrap text-xs text-foreground/70">{snapshot.notes}</p>
            ) : null}

            {snapshot?.error ? <p className="mt-2 text-xs text-red-500">{snapshot.error}</p> : null}
            {hint ? <p className="mt-2 text-xs text-foreground/75">{hint}</p> : null}
            {phase === "ready" && snapshot?.installSupported && snapshot?.platform === "darwin" && !hint ? (
                <p className="mt-2 text-xs text-foreground/70">打开 DMG 后请将应用拖入「应用程序」文件夹完成替换。</p>
            ) : null}
            {phase === "ready" && snapshot?.downloadedPath && !snapshot.installSupported && !hint ? (
                <p className="mt-2 break-all text-xs text-foreground/70">安装包已下载至：{snapshot.downloadedPath}</p>
            ) : null}
        </section>
    );
}
