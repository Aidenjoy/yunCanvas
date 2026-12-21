import { useCallback, useEffect, useMemo, useState } from "react";
import { App, Button, Input, Modal, Pagination, Select, Table, Tabs, Tag } from "antd";
import type { ColumnsType } from "antd/es/table";
import { Copy, Download, RotateCcw, Search } from "lucide-react";

import {
    BUCKET_LABEL_MAP,
    downloadPointsLedgerCsv,
    fetchPointsLedger,
    formatPointsDate,
    formatPointsNumber,
    type PointsLedgerItem,
    type PointsLedgerTab,
} from "./points-api";

const TASK_TYPE_OPTIONS = [
    { value: "all", label: "全部任务类型" },
    { value: "image", label: "生图" },
    { value: "video", label: "生视频" },
    { value: "text", label: "文本/对话" },
    { value: "director", label: "云导演" },
    { value: "audio", label: "音频" },
];

const TASK_TYPE_LABEL_MAP: Record<string, string> = {
    image: "生图",
    video: "生视频",
    text: "文本/对话",
    director: "云导演",
    audio: "音频",
    other: "其他",
};

function defaultDateRange(): { startDate: string; endDate: string } {
    const end = new Date();
    const start = new Date();
    start.setDate(end.getDate() - 30);
    const fmt = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    return { startDate: fmt(start), endDate: fmt(end) };
}

export function YundashiPointsLedgerModal({ open, onClose }: { open: boolean; onClose: () => void }) {
    const { message } = App.useApp();
    const initialRange = useMemo(() => defaultDateRange(), []);

    // 默认 Tab 为 earned（已获取）
    const [tab, setTab] = useState<PointsLedgerTab>("earned");
    const [startDate, setStartDate] = useState(initialRange.startDate);
    const [endDate, setEndDate] = useState(initialRange.endDate);
    const [taskType, setTaskType] = useState("all");
    const [modelKeyword, setModelKeyword] = useState("");
    const [appliedModel, setAppliedModel] = useState("");
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(20);

    const [loading, setLoading] = useState(false);
    const [exporting, setExporting] = useState(false);
    const [items, setItems] = useState<PointsLedgerItem[]>([]);
    const [total, setTotal] = useState(0);
    const [totalPoints, setTotalPoints] = useState(0);

    const loadLedger = useCallback(
        async (signal?: AbortSignal) => {
            setLoading(true);
            try {
                const res = await fetchPointsLedger(
                    {
                        tab,
                        startDate,
                        endDate,
                        taskType: tab === "earned" ? undefined : taskType,
                        model: tab === "earned" ? undefined : appliedModel,
                        page,
                        pageSize,
                    },
                    signal,
                );
                if (signal?.aborted) return;
                setItems(res.items || []);
                setTotal(res.total || 0);
                setTotalPoints(res.summary?.totalPoints || 0);
            } catch (err) {
                if (!signal?.aborted) {
                    message.error(err instanceof Error ? err.message : "加载积分明细失败");
                }
            } finally {
                if (!signal?.aborted) setLoading(false);
            }
        },
        [tab, startDate, endDate, taskType, appliedModel, page, pageSize, message],
    );

    useEffect(() => {
        if (!open) return;
        const controller = new AbortController();
        void loadLedger(controller.signal);
        return () => controller.abort();
    }, [open, loadLedger]);

    const handleTabChange = (next: string) => {
        setTab(next as PointsLedgerTab);
        setPage(1);
    };

    const handleResetFilters = () => {
        const range = defaultDateRange();
        setStartDate(range.startDate);
        setEndDate(range.endDate);
        setTaskType("all");
        setModelKeyword("");
        setAppliedModel("");
        setPage(1);
    };

    const handleExport = async () => {
        if (total === 0) {
            message.info("当前筛选条件下暂无可导出记录");
            return;
        }
        setExporting(true);
        try {
            const filename = await downloadPointsLedgerCsv({
                tab,
                startDate,
                endDate,
                taskType: tab === "earned" ? undefined : taskType,
                model: tab === "earned" ? undefined : appliedModel,
            });
            message.success(`已导出 ${filename}`);
        } catch (err) {
            message.error(err instanceof Error ? err.message : "导出失败，请重试");
        } finally {
            setExporting(false);
        }
    };

    const copyTaskId = async (taskId?: string) => {
        if (!taskId) return;
        try {
            await navigator.clipboard.writeText(taskId);
            message.success("已复制任务 ID");
        } catch {
            message.warning("复制失败，请手动复制");
        }
    };

    const columns = useMemo<ColumnsType<PointsLedgerItem>>(() => {
        if (tab === "earned") {
            return [
                {
                    title: "获取时间",
                    dataIndex: "createdAt",
                    key: "createdAt",
                    width: 148,
                    render: (v: string) => <span className="tabular-nums text-xs">{formatPointsDate(v, true)}</span>,
                },
                {
                    title: "获取来源",
                    dataIndex: "sourceType",
                    key: "sourceType",
                    width: 140,
                    render: (v?: string) => v || "积分发放",
                },
                {
                    title: "积分类型",
                    dataIndex: "bucketType",
                    key: "bucketType",
                    width: 112,
                    render: (v: PointsLedgerItem["bucketType"], row) => (
                        <Tag bordered={false}>{row.bucketLabel || BUCKET_LABEL_MAP[v] || v}</Tag>
                    ),
                },
                {
                    title: "变动积分",
                    dataIndex: "points",
                    key: "points",
                    width: 96,
                    align: "right",
                    render: (v: number) => <span className="font-semibold text-emerald-500 tabular-nums">+{formatPointsNumber(v)}</span>,
                },
                {
                    title: "生效时间",
                    dataIndex: "effectiveAt",
                    key: "effectiveAt",
                    width: 112,
                    render: (v?: string) => <span className="tabular-nums text-xs">{formatPointsDate(v)}</span>,
                },
                {
                    title: "到期时间",
                    dataIndex: "expireAt",
                    key: "expireAt",
                    width: 112,
                    render: (v?: string) => <span className="tabular-nums text-xs">{formatPointsDate(v)}</span>,
                },
                {
                    title: "订单号 / 备注",
                    key: "orderRemark",
                    ellipsis: true,
                    render: (_, row) => (
                        <span className="text-xs opacity-80">
                            {[row.orderNo, row.remark].filter(Boolean).join(" · ") || "—"}
                        </span>
                    ),
                },
            ];
        }

        if (tab === "refunded") {
            return [
                {
                    title: "返还时间",
                    dataIndex: "createdAt",
                    key: "createdAt",
                    width: 148,
                    render: (v: string) => <span className="tabular-nums text-xs">{formatPointsDate(v, true)}</span>,
                },
                {
                    title: "项目名称",
                    dataIndex: "projectName",
                    key: "projectName",
                    width: 140,
                    ellipsis: true,
                    render: (v?: string) => v || "—",
                },
                {
                    title: "返还原因",
                    dataIndex: "sourceType",
                    key: "sourceType",
                    width: 150,
                    ellipsis: true,
                    render: (v?: string) => v || "任务失败自动返还",
                },
                {
                    title: "任务 / 模型",
                    key: "taskModel",
                    width: 180,
                    ellipsis: true,
                    render: (_, row) => (
                        <div className="text-xs">
                            <span>{TASK_TYPE_LABEL_MAP[row.taskType || ""] || row.taskType || "—"}</span>
                            {row.model ? <span className="ml-1.5 opacity-70">{row.model}</span> : null}
                        </div>
                    ),
                },
                {
                    title: "返还积分池",
                    dataIndex: "bucketType",
                    key: "bucketType",
                    width: 112,
                    render: (v: PointsLedgerItem["bucketType"], row) => (
                        <Tag bordered={false}>{row.bucketLabel || BUCKET_LABEL_MAP[v] || v}</Tag>
                    ),
                },
                {
                    title: "变动积分",
                    dataIndex: "points",
                    key: "points",
                    width: 92,
                    align: "right",
                    render: (v: number) => <span className="font-semibold text-emerald-500 tabular-nums">+{formatPointsNumber(v)}</span>,
                },
                {
                    title: "任务 ID",
                    dataIndex: "taskId",
                    key: "taskId",
                    width: 132,
                    render: (v?: string) =>
                        v ? (
                            <button
                                type="button"
                                className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs opacity-75 hover:opacity-100 cursor-pointer"
                                onClick={() => void copyTaskId(v)}
                                title="点击复制任务 ID"
                            >
                                <span className="max-w-[96px] truncate font-mono">{v}</span>
                                <Copy className="size-3 shrink-0" />
                            </button>
                        ) : (
                            "—"
                        ),
                },
            ];
        }

        // consumed
        return [
            {
                title: "消耗时间",
                dataIndex: "createdAt",
                key: "createdAt",
                width: 148,
                render: (v: string) => <span className="tabular-nums text-xs">{formatPointsDate(v, true)}</span>,
            },
            {
                title: "项目名称",
                dataIndex: "projectName",
                key: "projectName",
                width: 140,
                ellipsis: true,
                render: (v?: string) => v || "—",
            },
            {
                title: "任务类型",
                dataIndex: "taskType",
                key: "taskType",
                width: 88,
                render: (v?: string) => TASK_TYPE_LABEL_MAP[v || ""] || v || "—",
            },
            {
                title: "模型 / 规格",
                key: "modelSpec",
                width: 210,
                ellipsis: true,
                render: (_, row) => (
                    <div className="text-xs">
                        <div className="truncate font-medium">{row.model || "—"}</div>
                        {row.specSummary ? <div className="truncate opacity-65">{row.specSummary}</div> : null}
                    </div>
                ),
            },
            {
                title: "消耗积分池",
                dataIndex: "bucketType",
                key: "bucketType",
                width: 112,
                render: (v: PointsLedgerItem["bucketType"], row) => (
                    <Tag bordered={false}>{row.bucketLabel || BUCKET_LABEL_MAP[v] || v}</Tag>
                ),
            },
            {
                title: "变动积分",
                dataIndex: "points",
                key: "points",
                width: 92,
                align: "right",
                render: (v: number) => <span className="font-semibold text-amber-500 tabular-nums">-{formatPointsNumber(v)}</span>,
            },
            {
                title: "任务 ID",
                dataIndex: "taskId",
                key: "taskId",
                width: 132,
                render: (v?: string) =>
                    v ? (
                        <button
                            type="button"
                            className="inline-flex items-center gap-1 border-0 bg-transparent p-0 text-xs opacity-75 hover:opacity-100 cursor-pointer"
                            onClick={() => void copyTaskId(v)}
                            title="点击复制任务 ID"
                        >
                            <span className="max-w-[96px] truncate font-mono">{v}</span>
                            <Copy className="size-3 shrink-0" />
                        </button>
                    ) : (
                        "—"
                    ),
            },
        ];
    }, [tab]);

    const summaryPrefix = tab === "consumed" ? "-" : "+";

    return (
        <Modal
            title="积分管理与明细"
            open={open}
            onCancel={onClose}
            footer={null}
            width={960}
            destroyOnHidden
        >
            <Tabs
                activeKey={tab}
                onChange={handleTabChange}
                items={[
                    { key: "earned", label: "已获取" },
                    { key: "consumed", label: "已消耗" },
                    { key: "refunded", label: "已返还" },
                ]}
                tabBarExtraContent={
                    <Button
                        size="small"
                        icon={<Download className="size-3.5" />}
                        loading={exporting}
                        disabled={total === 0}
                        onClick={() => void handleExport()}
                    >
                        导出当前筛选明细
                    </Button>
                }
            />

            <div className="yundashi-points-ledger-filters">
                <label className="inline-flex items-center gap-1.5 text-xs">
                    <span className="opacity-70">开始</span>
                    <input
                        type="date"
                        value={startDate}
                        onChange={(e) => {
                            setStartDate(e.target.value);
                            setPage(1);
                        }}
                        className="h-7 rounded-md border border-border bg-transparent px-2 text-xs"
                    />
                </label>
                <label className="inline-flex items-center gap-1.5 text-xs">
                    <span className="opacity-70">结束</span>
                    <input
                        type="date"
                        value={endDate}
                        onChange={(e) => {
                            setEndDate(e.target.value);
                            setPage(1);
                        }}
                        className="h-7 rounded-md border border-border bg-transparent px-2 text-xs"
                    />
                </label>

                {tab !== "earned" ? (
                    <>
                        <Select
                            size="small"
                            value={taskType}
                            onChange={(v) => {
                                setTaskType(v);
                                setPage(1);
                            }}
                            style={{ width: 132 }}
                            options={TASK_TYPE_OPTIONS}
                        />
                        <Input
                            size="small"
                            allowClear
                            value={modelKeyword}
                            onChange={(e) => setModelKeyword(e.target.value)}
                            onPressEnter={() => {
                                setAppliedModel(modelKeyword.trim());
                                setPage(1);
                            }}
                            placeholder="筛选模型名称"
                            style={{ width: 170 }}
                            suffix={<Search className="size-3.5 opacity-50" />}
                        />
                        <Button
                            size="small"
                            onClick={() => {
                                setAppliedModel(modelKeyword.trim());
                                setPage(1);
                            }}
                        >
                            筛选
                        </Button>
                    </>
                ) : null}

                <Button size="small" type="text" icon={<RotateCcw className="size-3.5" />} onClick={handleResetFilters}>
                    重置
                </Button>
            </div>

            <div className="yundashi-points-ledger-summary">
                <span>共 {total} 条记录</span>
                <span className="tabular-nums font-medium">
                    当前筛选合计：{summaryPrefix}
                    {formatPointsNumber(totalPoints)} 积分
                </span>
            </div>

            <Table<PointsLedgerItem>
                rowKey="id"
                size="small"
                loading={loading}
                columns={columns}
                dataSource={items}
                pagination={false}
                scroll={{ x: 820, y: 360 }}
                locale={{ emptyText: "当前筛选条件下暂无积分记录" }}
            />

            <div className="mt-3 flex justify-end">
                <Pagination
                    size="small"
                    current={page}
                    pageSize={pageSize}
                    total={total}
                    showSizeChanger
                    pageSizeOptions={[20, 50, 100]}
                    onChange={(nextPage, nextSize) => {
                        setPage(nextPage);
                        setPageSize(nextSize);
                    }}
                />
            </div>
        </Modal>
    );
}
