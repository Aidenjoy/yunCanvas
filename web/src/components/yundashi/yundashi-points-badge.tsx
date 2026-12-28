import { useEffect, useState } from "react";
import { Button, Popover, Tag } from "antd";
import { ArrowUpDown, Crown, Headphones, ListOrdered, RefreshCw, ShoppingBag, Zap } from "lucide-react";
import { yundashiToast } from "./yundashi-toast";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { isBeefTVAuthenticated } from "@/services/api/beeftv-connection";
import { useUserStore } from "@/stores/use-user-store";

import {
    BUCKET_LABEL_MAP,
    formatPointsAmount,
    formatShanghaiUnix,
    launchPointsCashierAndOpen,
    MEMBERSHIP_CYCLE_LABEL_MAP,
    triggerMockPointsTopUp,
    type CashierScene,
    type PointsBucketType,
} from "./points-api";
import {
    useYundashiPointsStore,
    YUNDASHI_POINTS_REFRESH_EVENT,
} from "./use-yundashi-points-store";
import { YundashiPointsLedgerModal } from "./yundashi-points-ledger-modal";
import { YundashiPointsOrderModal } from "./yundashi-points-order-modal";
import { YUNDASHI_SESSION_EXPIRED_EVENT } from "./yundashi-session-events";
import "./yundashi-points.css";

const BUCKET_DISPLAY_ORDER: PointsBucketType[] = ["free", "member", "recharge"];

export function YundashiPointsBadge({ compact = false }: { compact?: boolean }) {
    const brand = useUserStore((state) => state.brand);
    const beeftv = useOptionalBeefTVConnection();
    const connected = isBeefTVAuthenticated(beeftv?.connection);
    const accountId = connected ? String(beeftv?.connection?.account?.id || "connected") : null;

    const panel = useYundashiPointsStore((state) => state.panel);
    const loading = useYundashiPointsStore((state) => state.loading);
    const stale = useYundashiPointsStore((state) => state.stale);
    const ledgerModalOpen = useYundashiPointsStore((state) => state.ledgerModalOpen);
    const orderModalOpen = useYundashiPointsStore((state) => state.orderModalOpen);
    const syncAccount = useYundashiPointsStore((state) => state.syncAccount);
    const refreshPanel = useYundashiPointsStore((state) => state.refreshPanel);
    const applyPanel = useYundashiPointsStore((state) => state.applyPanel);
    const setLedgerModalOpen = useYundashiPointsStore((state) => state.setLedgerModalOpen);
    const setOrderModalOpen = useYundashiPointsStore((state) => state.setOrderModalOpen);

    const [popoverOpen, setPopoverOpen] = useState(false);
    const [launchingScene, setLaunchingScene] = useState<CashierScene | null>(null);

    useEffect(() => {
        if (!brand) return;
        syncAccount(accountId);
    }, [brand, accountId, syncAccount]);

    useEffect(() => {
        if (!brand || !connected) return;
        const onRefreshEvent = (event: Event) => {
            const detail = (event as CustomEvent<{ force?: boolean }>).detail;
            void refreshPanel({ force: detail?.force ?? true, silent: true });
        };
        const onWindowFocus = () => {
            void refreshPanel({ force: false, silent: true });
        };
        const onSessionExpired = () => {
            syncAccount(null);
        };
        window.addEventListener(YUNDASHI_POINTS_REFRESH_EVENT, onRefreshEvent);
        window.addEventListener("focus", onWindowFocus);
        window.addEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, onSessionExpired);
        return () => {
            window.removeEventListener(YUNDASHI_POINTS_REFRESH_EVENT, onRefreshEvent);
            window.removeEventListener("focus", onWindowFocus);
            window.removeEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, onSessionExpired);
        };
    }, [brand, connected, refreshPanel, syncAccount]);

    if (!brand || !connected) return null;

    const handleLaunchCashier = async (scene: CashierScene) => {
        if (launchingScene) return;
        setLaunchingScene(scene);
        try {
            await launchPointsCashierAndOpen(scene, "topbar", yundashiToast);
        } finally {
            setLaunchingScene(null);
        }
    };

    const handleMockTopUp = async () => {
        try {
            const next = await triggerMockPointsTopUp(500, "recharge");
            applyPanel(next);
            yundashiToast.success("Mock 模拟充值 +500 充值积分已到账");
        } catch (err) {
            yundashiToast.error(err instanceof Error ? err.message : "模拟充值失败");
        }
    };

    const membership = panel?.membership;
    const isActiveMember = membership?.status === "active";
    const isExpiredMember = membership?.status === "expired";
    const cycleLabel = membership?.cycle ? MEMBERSHIP_CYCLE_LABEL_MAP[membership.cycle] : "";
    const memberTierDisplay = isActiveMember
        ? `${membership.name || "会员"}${cycleLabel ? ` · ${cycleLabel}` : ""}`
        : isExpiredMember
            ? `${membership.name || "会员"}（已过期）`
            : "免费版";
    const memberCtaLabel = isActiveMember ? (membership.name || "会员") : "开通会员";
    const storageGb = membership?.storage_gb && membership.storage_gb > 0 ? membership.storage_gb : 3;
    const concurrencyText = membership?.concurrency && membership.concurrency > 0 ? `并发 ${membership.concurrency}` : null;

    const supportQrUrl = panel?.support?.qr_url?.trim() || "";
    const supportEmail = panel?.support?.email?.trim() || "";
    const hasSupport = Boolean(supportQrUrl || supportEmail);

    const popoverContent = (
        <div className="yundashi-points-popover-card" data-canvas-no-zoom>
            <div className="yundashi-points-popover-header">
                <div>
                    <div className="flex items-center gap-1.5 text-xs opacity-70">
                        <span>当前可用总积分</span>
                        {stale ? <Tag color="warning" bordered={false} className="yundashi-points-mini-tag">缓存数据</Tag> : null}
                        {panel?.mockMode ? <Tag color="blue" bordered={false} className="yundashi-points-mini-tag">Mock</Tag> : null}
                    </div>
                    <div className="yundashi-points-total-value mt-1 flex items-center gap-1.5">
                        <Zap className="size-5 text-amber-500" />
                        <span>{formatPointsAmount(panel?.balance?.total)}</span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs opacity-75">
                        <Crown className="size-3.5 text-amber-500" />
                        <span>{memberTierDisplay}</span>
                        {membership && membership.expires_at > 0 ? (
                            <span>· {formatShanghaiUnix(membership.expires_at)} 到期</span>
                        ) : null}
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] opacity-60">
                        <span>云存储 {storageGb} GB</span>
                        {concurrencyText ? <span>· {concurrencyText}</span> : null}
                    </div>
                </div>
                <div className="flex flex-col items-end gap-1.5">
                    <Button
                        size="small"
                        type="text"
                        icon={<RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />}
                        onClick={() => void refreshPanel({ force: true })}
                        aria-label="刷新积分余额"
                    />
                    <Button
                        size="small"
                        type="primary"
                        loading={launchingScene === "mall"}
                        onClick={() => void handleLaunchCashier("mall")}
                    >
                        去充值
                    </Button>
                </div>
            </div>

            <div className="yundashi-points-bucket-list">
                {BUCKET_DISPLAY_ORDER.map((bucketKey) => (
                    <div key={bucketKey} className="yundashi-points-bucket-row">
                        <div className="yundashi-points-bucket-meta">
                            <span className="yundashi-points-bucket-label">
                                {BUCKET_LABEL_MAP[bucketKey]}
                            </span>
                        </div>
                        <span className="yundashi-points-bucket-value">
                            {formatPointsAmount(panel?.balance?.[bucketKey])}
                        </span>
                    </div>
                ))}
            </div>

            <div className="rounded-lg bg-black/[0.03] px-2.5 py-2 text-xs dark:bg-white/[0.04]">
                <div className="mb-1 flex items-center gap-1.5 font-medium opacity-80">
                    <Headphones className="size-3.5" />
                    <span>联系客服</span>
                </div>
                {hasSupport ? (
                    <div className="flex items-center gap-2.5">
                        {supportQrUrl ? (
                            <img
                                src={supportQrUrl}
                                alt="客服二维码"
                                className="size-14 rounded border border-black/10 object-cover"
                            />
                        ) : null}
                        {supportEmail ? (
                            <div className="min-w-0 break-all opacity-75">{supportEmail}</div>
                        ) : null}
                    </div>
                ) : (
                    <div className="opacity-55">暂未配置</div>
                )}
            </div>

            {panel?.mockMode ? (
                <div className="flex items-center justify-between rounded-lg bg-blue-500/10 px-2.5 py-1.5 text-xs">
                    <span className="opacity-80">联调快捷操作</span>
                    <Button size="small" type="link" className="yundashi-points-mock-link text-xs" onClick={() => void handleMockTopUp()}>
                        模拟到账 +500
                    </Button>
                </div>
            ) : null}

            <div className="yundashi-points-footer-links">
                <button
                    type="button"
                    className="yundashi-points-footer-btn"
                    onClick={() => {
                        setPopoverOpen(false);
                        setLedgerModalOpen(true);
                    }}
                >
                    <ListOrdered className="size-3.5" />
                    <span>积分明细</span>
                </button>
                <button
                    type="button"
                    className="yundashi-points-footer-btn"
                    onClick={() => {
                        setPopoverOpen(false);
                        setOrderModalOpen(true);
                    }}
                >
                    <ArrowUpDown className="size-3.5" />
                    <span>扣费顺序</span>
                </button>
            </div>
        </div>
    );

    return (
        <>
            <div className="yundashi-points-bar" data-canvas-no-zoom>
                {!compact ? (
                    <>
                        <button
                            type="button"
                            className="yundashi-points-bar-btn"
                            disabled={launchingScene !== null}
                            onClick={() => void handleLaunchCashier("mall")}
                            aria-label="积分超市"
                        >
                            <ShoppingBag className="size-3.5" />
                            <span>积分超市</span>
                        </button>
                        <button
                            type="button"
                            className="yundashi-points-bar-btn is-member-cta"
                            disabled={launchingScene !== null}
                            onClick={() => void handleLaunchCashier("membership")}
                            aria-label={memberCtaLabel}
                        >
                            <Crown className="size-3.5" />
                            <span>{memberCtaLabel}</span>
                        </button>
                    </>
                ) : null}

                <Popover
                    open={popoverOpen}
                    onOpenChange={(next) => {
                        setPopoverOpen(next);
                        if (next) void refreshPanel({ force: false, silent: true });
                    }}
                    trigger={["hover", "click"]}
                    placement="bottomRight"
                    content={popoverContent}
                >
                    <button
                        type="button"
                        className="yundashi-points-pill"
                        aria-label={`当前积分 ${formatPointsAmount(panel?.balance?.total)}`}
                    >
                        <Zap className="size-3.5 text-amber-500" />
                        <span>{formatPointsAmount(panel?.balance?.total)}</span>
                        {stale ? <span className="yundashi-points-pill-stale-dot" title="缓存余额，点击刷新" /> : null}
                    </button>
                </Popover>
            </div>

            <YundashiPointsLedgerModal open={ledgerModalOpen} onClose={() => setLedgerModalOpen(false)} />
            <YundashiPointsOrderModal open={orderModalOpen} onClose={() => setOrderModalOpen(false)} />
        </>
    );
}
