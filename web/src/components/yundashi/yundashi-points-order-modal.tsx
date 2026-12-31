import { useEffect, useState } from "react";
import { Button, Modal } from "antd";
import { ArrowDown, ArrowUp, GripVertical, RotateCcw } from "lucide-react";
import { yundashiToast } from "./yundashi-toast";

import {
    BUCKET_LABEL_MAP,
    DEFAULT_POINTS_ORDER,
    formatPointsAmount,
    resetPointsOrder,
    savePointsOrder,
    type PointsBucketType,
} from "./points-api";
import { useYundashiPointsStore } from "./use-yundashi-points-store";

const BUCKET_DESC_MAP: Record<PointsBucketType, string> = {
    free: "注册礼、每日登录等免费积分，建议优先消耗以免过期",
    member: "随会员周期发放的会员积分，按周期有效期扣减",
    recharge: "积分超市充值所得积分，自充值起按有效期扣减",
};

export function YundashiPointsOrderModal({ open, onClose }: { open: boolean; onClose: () => void }) {
    const panel = useYundashiPointsStore((state) => state.panel);
    const refreshPanel = useYundashiPointsStore((state) => state.refreshPanel);
    const [saving, setSaving] = useState(false);
    const [order, setOrder] = useState<PointsBucketType[]>([...DEFAULT_POINTS_ORDER]);
    const [initialOrder, setInitialOrder] = useState<PointsBucketType[]>([...DEFAULT_POINTS_ORDER]);
    const [dragIndex, setDragIndex] = useState<number | null>(null);
    const [dragOverIndex, setDragOverIndex] = useState<number | null>(null);

    useEffect(() => {
        if (!open) return;
        const currentOrder = panel?.order?.length === 3 ? [...panel.order] : [...DEFAULT_POINTS_ORDER];
        setOrder(currentOrder);
        setInitialOrder(currentOrder);
    }, [open, panel?.order]);

    const isDirty = order.join(",") !== initialOrder.join(",");
    const isDefault = order.join(",") === DEFAULT_POINTS_ORDER.join(",");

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
        const previousOrder = [...initialOrder];
        setSaving(true);
        try {
            const res = await savePointsOrder(order);
            const nextOrder = res.order?.length === 3 ? res.order : order;
            setOrder(nextOrder);
            setInitialOrder(nextOrder);
            void refreshPanel({ force: true, silent: true });
            yundashiToast.success("积分扣费顺序已保存");
            onClose();
        } catch (err) {
            setOrder(previousOrder);
            yundashiToast.error(err instanceof Error ? err.message : "保存失败，已恢复原顺序");
        } finally {
            setSaving(false);
        }
    };

    const handleReset = async () => {
        const previousOrder = [...initialOrder];
        setSaving(true);
        try {
            const res = await resetPointsOrder();
            const nextOrder = res.order?.length === 3 ? res.order : [...DEFAULT_POINTS_ORDER];
            setOrder(nextOrder);
            setInitialOrder(nextOrder);
            void refreshPanel({ force: true, silent: true });
            yundashiToast.success("已恢复默认扣费顺序");
        } catch (err) {
            setOrder(previousOrder);
            yundashiToast.error(err instanceof Error ? err.message : "恢复默认失败，请重试");
        } finally {
            setSaving(false);
        }
    };

    return (
        <Modal
            title="积分扣费顺序设置"
            open={open}
            onCancel={onClose}
            width={500}
            destroyOnHidden
            footer={
                <div className="flex items-center justify-between gap-2">
                    <Button
                        icon={<RotateCcw className="size-3.5" />}
                        disabled={saving || isDefault}
                        onClick={() => void handleReset()}
                    >
                        恢复默认顺序
                    </Button>
                    <div className="flex items-center gap-2">
                        <Button onClick={onClose} disabled={saving}>取消</Button>
                        <Button type="primary" loading={saving} disabled={!isDirty} onClick={() => void handleSave()}>
                            保存设置
                        </Button>
                    </div>
                </div>
            }
        >
            <p className="text-xs opacity-75">
                发起后续生成任务时将按以下优先级依次扣除积分；拖拽卡片或点击上下移动按钮可调整顺序。
            </p>
            <div className="yundashi-points-order-list" role="list" aria-label="积分扣费优先级列表">
                {order.map((bucketType, index) => {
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
                                            余额 {formatPointsAmount(panel?.balance?.[bucketType])}
                                        </span>
                                    </div>
                                    <div className="mt-0.5 text-xs opacity-65">
                                        {BUCKET_DESC_MAP[bucketType]}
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
        </Modal>
    );
}
