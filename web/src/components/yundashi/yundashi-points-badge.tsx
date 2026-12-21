import { useEffect, useState } from "react";
import { App, Button, Popover, Tag } from "antd";
import { ArrowUpDown, Crown, Headphones, ListOrdered, RefreshCw, ShoppingBag, Zap } from "lucide-react";

import { useOptionalBeefTVConnection } from "@/components/layout/beeftv-connection-provider";
import { isBeefTVAuthenticated } from "@/services/api/beeftv-connection";
import { useUserStore } from "@/stores/use-user-store";

import {
    BUCKET_LABEL_MAP,
    formatPointsDate,
    formatPointsNumber,
    launchPointsCashier,
    triggerMockPointsTopUp,
    type CashierScene,
    type PointsBucket,
} from "./points-api";
import {
    useYundashiPointsStore,
    YUNDASHI_POINTS_REFRESH_EVENT,
} from "./use-yundashi-points-store";
import { YundashiPointsLedgerModal } from "./yundashi-points-ledger-modal";
import { YundashiPointsOrderModal } from "./yundashi-points-order-modal";
import "./yundashi-points.css";

function renderBucketExpiryHint(bucket: PointsBucket): string {
    if (bucket.expiringSoon && bucket.expiringSoon > 0 && bucket.nextExpireAt) {
        return `即将过期 ${formatPointsNumber(bucket.expiringSoon)} · 最近到期 ${formatPointsDate(bucket.nextExpireAt)}`;
    }
    if (bucket.nextExpireAt) {
        return `最近到期 ${formatPointsDate(bucket.nextExpireAt)}`;
    }
    return "暂无即将过期记录";
}

export function YundashiPointsBadge({ compact = false }: { compact?: boolean }) {
    const { message } = App.useApp();
    const brand = useUserStore((state) => state.brand);
    const beeftv = useOptionalBeefTVConnection();
    const connected = isBeefTVAuthenticated(beeftv?.connection);
    const accountId = connected ? String(beeftv?.connection?.account?.id || "connected") : null;

    const summary = useYundashiPointsStore((state) => state.summary);
    const loading = useYundashiPointsStore((state) => state.loading);
    const stale = useYundashiPointsStore((state) => state.stale);
    const ledgerModalOpen = useYundashiPointsStore((state) => state.ledgerModalOpen);
    const orderModalOpen = useYundashiPointsStore((state) => state.orderModalOpen);
    const syncAccount = useYundashiPointsStore((state) => state.syncAccount);
    const refreshSummary = useYundashiPointsStore((state) => state.refreshSummary);
    const applySummary = useYundashiPointsStore((state) => state.applySummary);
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
            void refreshSummary({ force: detail?.force ?? true, silent: true });
        };
        const onWindowFocus = () => {
            void refreshSummary({ force: false, silent: true });
        };
        window.addEventListener(YUNDASHI_POINTS_REFRESH_EVENT, onRefreshEvent);
        window.addEventListener("focus", onWindowFocus);
        return () => {
            window.removeEventListener(YUNDASHI_POINTS_REFRESH_EVENT, onRefreshEvent);
            window.removeEventListener("focus", onWindowFocus);
        };
    }, [brand, connected, refreshSummary]);

    // 无品牌契约或未登录时完全不渲染，保证上游零影响
    if (!brand || !connected) return null;

    const handleLaunchCashier = async (scene: CashierScene) => {
        if (launchingScene) return;
        setLaunchingScene(scene);
        try {
            const res = await launchPointsCashier(scene, "topbar");
            if (res.mockMode) {
                message.info(res.message || "Mock 模式：已模拟拉起 H5 收银台");
                return;
            }
            if (res.opened) {
                message.success("已在浏览器中打开收银台，支付完成后将自动刷新积分");
                return;
            }
            if (res.checkoutUrl) {
                window.open(res.checkoutUrl, "_blank", "noopener,noreferrer");
            } else if (res.message) {
                message.warning(res.message);
            }
        } catch (err) {
            message.error(err instanceof Error ? err.message : "打开收银台失败，请稍后重试");
        } finally {
            setLaunchingScene(null);
        }
    };

    const handleOpenSupport = () => {
        const supportUrl = summary?.links?.supportUrl?.trim();
        if (!supportUrl) {
            message.info("暂未配置在线客服链接，请联系企业管理员或稍后重试");
            return;
        }
        window.open(supportUrl, "_blank", "noopener,noreferrer");
    };

    const handleMockTopUp = async () => {
        try {
            const next = await triggerMockPointsTopUp(500, "recharge");
            applySummary(next);
            message.success("Mock 模拟充值 +500 通用积分已到账");
        } catch (err) {
            message.error(err instanceof Error ? err.message : "模拟充值失败");
        }
    };

    const membership = summary?.membership;
    const memberLabel = membership?.active ? (membership.tierName || "会员") : "开通会员";

    const popoverContent = (
        <div className="yundashi-points-popover-card" data-canvas-no-zoom>
            <div className="yundashi-points-popover-header">
                <div>
                    <div className="flex items-center gap-1.5 text-xs opacity-70">
                        <span>当前可用总积分</span>
                        {stale ? <Tag color="warning" bordered={false} className="yundashi-points-mini-tag">缓存数据</Tag> : null}
                        {summary?.mockMode ? <Tag color="blue" bordered={false} className="yundashi-points-mini-tag">Mock</Tag> : null}
                    </div>
                    <div className="yundashi-points-total-value mt-1 flex items-center gap-1.5">
                        <Zap className="size-5 text-amber-500" />
                        <span>{formatPointsNumber(summary?.total)}</span>
                    </div>
                    <div className="mt-1 flex items-center gap-1.5 text-xs opacity-75">
                        <Crown className="size-3.5 text-amber-500" />
                        <span>{membership?.tierName || "免费版"}</span>
                        {membership?.active && membership.expiresAt ? (
                            <span>· {formatPointsDate(membership.expiresAt)} 到期</span>
                        ) : null}
                    </div>
                </div>
                <div className="flex flex-col items-end gap-1.5">
                    <Button
                        size="small"
                        type="text"
                        icon={<RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />}
                        onClick={() => void refreshSummary({ force: true })}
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
                {(summary?.buckets || []).map((bucket) => (
                    <div key={bucket.type} className="yundashi-points-bucket-row">
                        <div className="yundashi-points-bucket-meta">
                            <span className="yundashi-points-bucket-label">
                                {bucket.label || BUCKET_LABEL_MAP[bucket.type]}
                            </span>
                            <span className="yundashi-points-bucket-expire">
                                {renderBucketExpiryHint(bucket)}
                            </span>
                        </div>
                        <span className="yundashi-points-bucket-value">
                            {formatPointsNumber(bucket.balance)}
                        </span>
                    </div>
                ))}
            </div>

            {summary?.mockMode ? (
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
                    <span>积分管理</span>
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
                    <span>消耗顺序</span>
                </button>
                <button
                    type="button"
                    className="yundashi-points-footer-btn"
                    onClick={() => {
                        setPopoverOpen(false);
                        handleOpenSupport();
                    }}
                >
                    <Headphones className="size-3.5" />
                    <span>联系客服</span>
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
                            aria-label={memberLabel}
                        >
                            <Crown className="size-3.5" />
                            <span>{memberLabel}</span>
                        </button>
                    </>
                ) : null}

                <Popover
                    open={popoverOpen}
                    onOpenChange={(next) => {
                        setPopoverOpen(next);
                        if (next) void refreshSummary({ force: false, silent: true });
                    }}
                    trigger={["hover", "click"]}
                    placement="bottomRight"
                    content={popoverContent}
                >
                    <button
                        type="button"
                        className="yundashi-points-pill"
                        aria-label={`当前积分 ${formatPointsNumber(summary?.total)}`}
                    >
                        <Zap className="size-3.5 text-amber-500" />
                        <span>{formatPointsNumber(summary?.total)}</span>
                        {stale ? <span className="yundashi-points-pill-stale-dot" title="缓存余额，点击刷新" /> : null}
                    </button>
                </Popover>
            </div>

            <YundashiPointsLedgerModal open={ledgerModalOpen} onClose={() => setLedgerModalOpen(false)} />
            <YundashiPointsOrderModal open={orderModalOpen} onClose={() => setOrderModalOpen(false)} />
        </>
    );
}
