import { useEffect, useMemo, useState } from "react";
import { App, Button, Modal, Spin } from "antd";
import { ArrowDown, ArrowUp, GripVertical, RotateCcw } from "lucide-react";

import {
    BUCKET_LABEL_MAP,
    DEFAULT_DEDUCTION_ORDER,
    fetchDeductionOrder,
    formatPointsDate,
    formatPointsNumber,
    resetDeductionOrder,
    saveDeductionOrder,
    type PointsBucketType,
} from "./points-api";
import { useYundashiPointsStore } from "./use-yundashi-points-store";

const BUCKET_DESC_MAP: Record<PointsBucketType, string> = {
    free: "活动赠送与体验积分，建议优先消耗以免过期",
    membership: "随会员周期发放的订购积分，按周期有效期扣减",
    recharge: "积分超市充值所得通用积分，自充值起 2 年内有效",
};

export function YundashiPointsOrderModal({ open, onClose }: { open: boolean; onClose: () => void }) {
    const { message } = App.useApp();
    const summary = useYundashiPointsStore((state) => state.summary);
    const [loading, setLoading] = useState(false);
    const [saving, setSaving] = useState(false);
    const [order, setOrder] = useState<PointsBucketType[]>([...DEFAULT_DEDUCTION_ORDER]);
    const [initialOrder, setInitialOrder] = useState<PointsBucketType[]>([...DEFAULT_DEDUCTION_ORDER]);
    const [defaultOrder, setDefaultOrder] = useState<PointsBucketType[]>([...DEFAULT_DEDUCTION_ORDER]);
    const [dragIndex, setDragIndex] = useState<number | null>(null);
    const [dragOverIndex, setDragOverIndex] = useState<number | null>(null);

    useEffect(() => {
        if (!open) return;
        const controller = new AbortController();
        setLoading(true);
        void fetchDeductionOrder(controller.signal)
            .then((data) => {
                if (controller.signal.aborted) return;
                const nextOrder = data.order?.length === 3 ? data.order : [...DEFAULT_DEDUCTION_ORDER];
                const nextDefault = data.defaultOrder?.length === 3 ? data.defaultOrder : [...DEFAULT_DEDUCTION_ORDER];
                setOrder(nextOrder);
                setInitialOrder(nextOrder);
                setDefaultOrder(nextDefault);
            })
            .catch((err) => {
                if (!controller.signal.aborted) {
                    message.error(err instanceof Error ? err.message : "读取消耗顺序失败");
                }
            })
            .finally(() => {
                if (!controller.signal.aborted) setLoading(false);
            });
        return () => controller.abort();
    }, [open, message]);

    const bucketMap = useMemo(() => {
        const map = new Map<PointsBucketType, { balance: number; nextExpireAt?: string }>();
        for (const item of summary?.buckets || []) {
            map.set(item.type, { balance: item.balance, nextExpireAt: item.nextExpireAt });
        }
        return map;
    }, [summary]);

    const isDirty = order.join(",") !== initialOrder.join(",");
    const isDefault = order.join(",") === defaultOrder.join(",");

    const moveItem = (from: number, to: number) => {
        if (from === to || to < 0 || to >= order.length) return;
        setOrder((prev) => {
            const next = [...prev];
            const [moved] = next.splice(from, 1);
            next.splice(to, 0, moved);
            return next;
        });
    };

    const handleSave = async () => {
        setSaving(true);
        try {
            const res = await saveDeductionOrder(order);
            const nextOrder = res.order?.length === 3 ? res.order : order;
            setOrder(nextOrder);
            setInitialOrder(nextOrder);
            message.success("积分消耗顺序已保存");
            onClose();
        } catch (err) {
            message.error(err instanceof Error ? err.message : "保存失败，请重试");
        } finally {
            setSaving(false);
        }
    };

    const handleReset = async () => {
        setSaving(true);
        try {
            const res = await resetDeductionOrder();
            const nextOrder = res.order?.length === 3 ? res.order : [...defaultOrder];
            setOrder(nextOrder);
            setInitialOrder(nextOrder);
            message.success("已恢复默认消耗顺序");
        } catch (err) {
            message.error(err instanceof Error ? err.message : "恢复默认失败，请重试");
        } finally {
            setSaving(false);
        }
    };

    return (
        <Modal
            title="积分消耗顺序设置"
            open={open}
            onCancel={onClose}
            width={500}
            destroyOnHidden
            footer={
                <div className="flex items-center justify-between gap-2">
                    <Button
                        icon={<RotateCcw className="size-3.5" />}
                        disabled={loading || saving || isDefault}
                        onClick={() => void handleReset()}
                    >
                        恢复默认顺序
                    </Button>
                    <div className="flex items-center gap-2">
                        <Button onClick={onClose} disabled={saving}>取消</Button>
                        <Button type="primary" loading={saving} disabled={loading || !isDirty} onClick={() => void handleSave()}>
                            保存设置
                        </Button>
                    </div>
                </div>
            }
        >
            <p className="text-xs opacity-75">
                发起生成任务时将按以下优先级依次扣除积分；拖拽卡片或点击上下移动按钮可调整顺序。
            </p>
            <Spin spinning={loading}>
                <div className="yundashi-points-order-list" role="list" aria-label="积分消耗优先级列表">
                    {order.map((bucketType, index) => {
                        const meta = bucketMap.get(bucketType);
                        const isDragging = dragIndex === index;
                        const isDragOver = dragOverIndex === index && dragIndex !== index;
                        return (
                            <div
                                key={bucketType}
                                role="listitem"
                                draggable={!saving}
                                onDragStart={() => setDragIndex(index)}
                                onDragOver={(event) => {
                                    event.preventDefault();
                                    if (dragOverIndex !== index) setDragOverIndex(index);
                                }}
                                onDragLeave={() => {
                                    if (dragOverIndex === index) setDragOverIndex(null);
                                }}
                                onDrop={(event) => {
                                    event.preventDefault();
                                    if (dragIndex !== null) moveItem(dragIndex, index);
                                    setDragIndex(null);
                                    setDragOverIndex(null);
                                }}
                                onDragEnd={() => {
                                    setDragIndex(null);
                                    setDragOverIndex(null);
                                }}
                                className={`yundashi-points-order-card ${isDragging ? "is-dragging" : ""} ${isDragOver ? "is-drag-over" : ""}`}
                            >
                                <div className="flex min-w-0 items-center gap-2.5">
                                    <GripVertical className="size-4 shrink-0 opacity-45" aria-hidden="true" />
                                    <span className="yundashi-points-order-rank">{index + 1}</span>
                                    <div className="min-w-0">
                                        <div className="flex items-center gap-2 text-sm font-medium">
                                            <span>{BUCKET_LABEL_MAP[bucketType]}</span>
                                            <span className="text-xs font-normal opacity-70 tabular-nums">
                                                余额 {formatPointsNumber(meta?.balance)}
                                            </span>
                                        </div>
                                        <div className="mt-0.5 text-xs opacity-65">
                                            {meta?.nextExpireAt
                                                ? `最近到期 ${formatPointsDate(meta.nextExpireAt)} · ${BUCKET_DESC_MAP[bucketType]}`
                                                : BUCKET_DESC_MAP[bucketType]}
                                        </div>
                                    </div>
                                </div>
                                <div className="flex shrink-0 items-center gap-1">
                                    <Button
                                        size="small"
                                        type="text"
                                        aria-label={`上移 ${BUCKET_LABEL_MAP[bucketType]}`}
                                        disabled={index === 0 || saving}
                                        icon={<ArrowUp className="size-3.5" />}
                                        onClick={() => moveItem(index, index - 1)}
                                    />
                                    <Button
                                        size="small"
                                        type="text"
                                        aria-label={`下移 ${BUCKET_LABEL_MAP[bucketType]}`}
                                        disabled={index === order.length - 1 || saving}
                                        icon={<ArrowDown className="size-3.5" />}
                                        onClick={() => moveItem(index, index + 1)}
                                    />
                                </div>
                            </div>
                        );
                    })}
                </div>
            </Spin>
        </Modal>
    );
}
