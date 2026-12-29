import { useEffect, useState } from "react";
import { Button, Tag } from "antd";
import { ArrowUpDown, Crown, ListOrdered, ReceiptText, RefreshCw, ShoppingBag, Zap } from "lucide-react";
import { yundashiToast } from "./yundashi-toast";

import {
    BUCKET_LABEL_MAP,
    formatPointsAmount,
    formatShanghaiUnix,
    launchPointsCashierAndOpen,
    type CashierScene,
    type PointsBucketType,
} from "./points-api";
import { useYundashiPointsStore } from "./use-yundashi-points-store";
import { YundashiPointsLedgerModal } from "./yundashi-points-ledger-modal";
import { YundashiPointsOrderModal } from "./yundashi-points-order-modal";

const BUCKET_ORDER: PointsBucketType[] = ["free", "member", "recharge"];

export function YundashiAccountPointsPane({ connected, busy }: { connected: boolean; busy: boolean }) {
    const panel = useYundashiPointsStore((state) => state.panel);
    const loading = useYundashiPointsStore((state) => state.loading);
    const ledgerModalOpen = useYundashiPointsStore((state) => state.ledgerModalOpen);
    const orderModalOpen = useYundashiPointsStore((state) => state.orderModalOpen);
    const refreshPanel = useYundashiPointsStore((state) => state.refreshPanel);
    const setLedgerModalOpen = useYundashiPointsStore((state) => state.setLedgerModalOpen);
    const setOrderModalOpen = useYundashiPointsStore((state) => state.setOrderModalOpen);
    const [launchingScene, setLaunchingScene] = useState<CashierScene | null>(null);

    useEffect(() => {
        if (!connected) return;
        void refreshPanel({ force: false, silent: true });
    }, [connected, refreshPanel]);

    const handleLaunch = async (scene: CashierScene) => {
        if (launchingScene) return;
        setLaunchingScene(scene);
        try {
            await launchPointsCashierAndOpen(scene, "account", yundashiToast);
        } finally {
            setLaunchingScene(null);
        }
    };

    const totalPoints = connected && panel ? formatPointsAmount(panel.balance.total) : "—";
    const isZero = connected && panel && Number(panel.balance.total || "0") <= 0;
    const isMemberActive = Boolean(panel && panel.membership.status === "active");

    return (
        <>
            <div className="account-balance-overview">
                <div>
                    <span className="account-balance-label">可用积分</span>
                    <div className="account-balance-value" style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
                        <Zap size={18} aria-hidden="true" />
                        <span>{totalPoints}</span>
                    </div>
                    {!connected ? (
                        <p>登录后查看账户积分与会员权益</p>
                    ) : isZero ? (
                        <p>当前可用积分为 0，获取积分后即可继续生成</p>
                    ) : null}
                </div>
                <Button
                    icon={<RefreshCw size={14} />}
                    loading={loading}
                    disabled={!connected || busy}
                    onClick={() => void refreshPanel({ force: true })}
                >
                    刷新积分
                </Button>
            </div>

            {connected && panel ? (
                <section className="account-recharge" aria-label="积分与会员">
                    <div className="account-recharge-heading">
                        <h3>积分明细与会员</h3>
                        {isMemberActive ? (
                            <Tag color="gold" icon={<Crown size={12} style={{ marginRight: 4, verticalAlign: -1 }} />}>
                                {panel.membership.name || "会员"}
                                {panel.membership.expires_at ? ` · 至 ${formatShanghaiUnix(panel.membership.expires_at)}` : ""}
                            </Tag>
                        ) : (
                            <span>未开通会员</span>
                        )}
                    </div>
                    <div style={{ display: "grid", gridTemplateColumns: "repeat(3, minmax(0, 1fr))", gap: 8, marginBottom: 12 }}>
                        {BUCKET_ORDER.map((bucket) => (
                            <div
                                key={bucket}
                                style={{
                                    padding: "8px 10px",
                                    borderRadius: 8,
                                    background: "rgba(148, 163, 184, 0.08)",
                                    border: "1px solid rgba(148, 163, 184, 0.16)",
                                }}
                            >
                                <div style={{ fontSize: 12, opacity: 0.7 }}>{BUCKET_LABEL_MAP[bucket]}</div>
                                <div style={{ fontSize: 15, fontWeight: 600, marginTop: 2 }}>
                                    {formatPointsAmount(panel.balance[bucket])}
                                </div>
                            </div>
                        ))}
                    </div>
                    <div style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
                        <Button
                            type="primary"
                            icon={<ShoppingBag size={14} />}
                            loading={launchingScene === "mall"}
                            disabled={busy}
                            onClick={() => void handleLaunch("mall")}
                        >
                            积分超市
                        </Button>
                        <Button
                            icon={<Crown size={14} />}
                            loading={launchingScene === "membership"}
                            disabled={busy}
                            onClick={() => void handleLaunch("membership")}
                        >
                            {isMemberActive ? "管理会员" : "开通会员"}
                        </Button>
                        <Button
                            icon={<ListOrdered size={14} />}
                            disabled={busy}
                            onClick={() => setLedgerModalOpen(true)}
                        >
                            积分明细
                        </Button>
                        <Button
                            icon={<ReceiptText size={14} />}
                            loading={launchingScene === "orders"}
                            disabled={busy}
                            onClick={() => void handleLaunch("orders")}
                        >
                            订单记录
                        </Button>
                        <Button
                            icon={<ArrowUpDown size={14} />}
                            disabled={busy}
                            onClick={() => setOrderModalOpen(true)}
                        >
                            扣费顺序
                        </Button>
                    </div>
                </section>
            ) : null}

            <YundashiPointsLedgerModal open={ledgerModalOpen} onClose={() => setLedgerModalOpen(false)} />
            <YundashiPointsOrderModal open={orderModalOpen} onClose={() => setOrderModalOpen(false)} />
        </>
    );
}
