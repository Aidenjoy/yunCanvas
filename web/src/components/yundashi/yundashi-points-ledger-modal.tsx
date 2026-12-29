import { useCallback, useEffect, useMemo, useState } from "react";
import { Button, Empty, Input, Modal, Pagination, Select, Table, Tabs, Tag } from "antd";
import type { ColumnsType } from "antd/es/table";
import { Copy, Download, RotateCcw, Search } from "lucide-react";
import { yundashiToast } from "./yundashi-toast";

import {
    dateRangeToShanghaiUnix,
    downloadPointsDetailsCsv,
    fetchPointsDetails,
    filterPointsDetailsByDateRange,
    formatPointsAmount,
    formatShanghaiUnix,
    PointsApiError,
    SOURCE_LABEL_MAP,
    TASK_TYPE_LABEL_MAP,
    type PointsDetailItem,
    type PointsDetailTab,
} from "./points-api";

const TASK_TYPE_OPTIONS = [
    { value: "all", label: "全部任务类型" },
    { value: "image", label: "生图" },
    { value: "video", label: "生视频" },
    { value: "text", label: "文本" },
    { value: "audio", label: "音频" },
    { value: "batch", label: "批量" },
];

const SOURCE_OPTIONS = [
    { value: "all", label: "全部来源" },
    { value: "register", label: "注册礼" },
    { value: "login", label: "每日登录" },
    { value: "member", label: "会员发放" },
    { value: "recharge", label: "充值到账" },
];

function defaultDateRange(): { startDate: string; endDate: string } {
    const end = new Date();
    const start = new Date();
    start.setDate(end.getDate() - 30);
    const fmt = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    return { startDate: fmt(start), endDate: fmt(end) };
}

export function YundashiPointsLedgerModal({ open, onClose }: { open: boolean; onClose: () => void }) {
    const initialRange = useMemo(() => defaultDateRange(), []);

    const [tab, setTab] = useState<PointsDetailTab>("earned");
    const [startDate, setStartDate] = useState(initialRange.startDate);
    const [endDate, setEndDate] = useState(initialRange.endDate);
    const [taskType, setTaskType] = useState("all");
    const [modelKeyword, setModelKeyword] = useState("");
    const [appliedModel, setAppliedModel] = useState("");
    const [sourceFilter, setSourceFilter] = useState("all");
    const [page, setPage] = useState(1);
    const [pageSize, setPageSize] = useState(20);

    const [loading, setLoading] = useState(false);
    const [exporting, setExporting] = useState(false);
    const [items, setItems] = useState<PointsDetailItem[]>([]);
    const [total, setTotal] = useState(0);
    const [rulePendingMessage, setRulePendingMessage] = useState<string | null>(null);

    const loadDetails = useCallback(
        async (signal?: AbortSignal) => {
            setLoading(true);
            setRulePendingMessage(null);
            try {
                const { from, until } = dateRangeToShanghaiUnix(startDate, endDate);
                const res = await fetchPointsDetails(
                    {
                        tab,
                        from,
                        until,
                        task_type: tab === "spent" ? taskType : undefined,
                        model: tab === "spent" ? appliedModel : undefined,
                        source: tab === "expired" ? sourceFilter : undefined,
                        page,
                        page_size: pageSize,
                    },
                    signal,
                );
                if (signal?.aborted) return;
                const rawItems = res.items || [];
                const filteredItems = filterPointsDetailsByDateRange(rawItems, { from, until });
                const dropped = rawItems.length - filteredItems.length;
                let nextTotal = res.total || 0;
                if (dropped > 0) {
                    nextTotal = page <= 1 && rawItems.length < pageSize
                        ? filteredItems.length
                        : Math.max(filteredItems.length, nextTotal - dropped);
                }
                setItems(filteredItems);
                setTotal(nextTotal);
            } catch (err) {
                if (signal?.aborted) return;
                if (
                    tab === "expired" &&
                    err instanceof PointsApiError &&
                    (err.status === 422 || err.code === "RULE_PENDING")
                ) {
                    setItems([]);
                    setTotal(0);
                    setRulePendingMessage("过期明细暂未开放");
                    return;
                }
                yundashiToast.error(err instanceof Error ? err.message : "加载积分明细失败");
            } finally {
                if (!signal?.aborted) setLoading(false);
            }
        },
        [tab, startDate, endDate, taskType, appliedModel, sourceFilter, page, pageSize],
    );

    useEffect(() => {
        if (!open) return;
        const controller = new AbortController();
        void loadDetails(controller.signal);
        return () => controller.abort();
    }, [open, loadDetails]);

    const handleTabChange = (next: string) => {
        setTab(next as PointsDetailTab);
        setPage(1);
    };

    const handleResetFilters = () => {
        const range = defaultDateRange();
        setStartDate(range.startDate);
        setEndDate(range.endDate);
        setTaskType("all");
        setModelKeyword("");
        setAppliedModel("");
        setSourceFilter("all");
        setPage(1);
    };

    const handleExport = async () => {
        if (rulePendingMessage) {
            yundashiToast.info(rulePendingMessage);
            return;
        }
        setExporting(true);
        try {
            const { from, until } = dateRangeToShanghaiUnix(startDate, endDate);
            const filename = await downloadPointsDetailsCsv({
                tab,
                from,
                until,
                task_type: tab === "spent" ? taskType : undefined,
                model: tab === "spent" ? appliedModel : undefined,
                source: tab === "expired" ? sourceFilter : undefined,
            });
            yundashiToast.success(`已导出 ${filename}`);
        } catch (err) {
            yundashiToast.error(err instanceof Error ? err.message : "导出失败，请重试");
        } finally {
            setExporting(false);
        }
    };

    const copyText = async (val?: string, label = "任务 ID") => {
        if (!val) return;
        try {
            await navigator.clipboard.writeText(val);
            yundashiToast.success(`已复制${label}`);
        } catch {
            yundashiToast.warning("复制失败，请手动复制");
        }
    };

    const columns = useMemo<ColumnsType<PointsDetailItem>>(() => {
        if (tab === "earned") {
            return [
                {
                    title: "到账时间",
                    dataIndex: "time",
                    key: "time",
                    width: 158,
                    render: (v: number) => <span className="tabular-nums text-xs">{formatShanghaiUnix(v, true)}</span>,
                },
                {
                    title: "来源",
                    dataIndex: "source",
                    key: "source",
                    width: 100,
                    render: (v?: string) => (
                        <Tag bordered={false}>{SOURCE_LABEL_MAP[v || ""] || v || "积分发放"}</Tag>
                    ),
                },
                {
                    title: "详情",
                    dataIndex: "detail",
                    key: "detail",
                    ellipsis: true,
                    render: (v?: string) => <span className="text-xs">{v || "—"}</span>,
                },
                {
                    title: "生效时间",
                    dataIndex: "effective_at",
                    key: "effective_at",
                    width: 158,
                    render: (v?: number) => <span className="tabular-nums text-xs">{formatShanghaiUnix(v, true)}</span>,
                },
                {
                    title: "到期时间",
                    dataIndex: "expires_at",
                    key: "expires_at",
                    width: 158,
                    render: (v: number | undefined, row) => {
                        const displaySec = row.source === "login" && v && v > 0 ? v - 1 : v;
                        return <span className="tabular-nums text-xs">{formatShanghaiUnix(displaySec, true)}</span>;
                    },
                },
                {
                    title: "积分",
                    dataIndex: "points",
                    key: "points",
                    width: 96,
                    align: "right",
                    render: (v: string) => (
                        <span className="font-semibold text-emerald-500 tabular-nums">+{formatPointsAmount(v)}</span>
                    ),
                },
            ];
        }

        if (tab === "expired") {
            return [
                {
                    title: "过期时间",
                    dataIndex: "time",
                    key: "time",
                    width: 158,
                    render: (v: number) => <span className="tabular-nums text-xs">{formatShanghaiUnix(v, true)}</span>,
                },
                {
                    title: "来源",
                    dataIndex: "source",
                    key: "source",
                    width: 100,
                    render: (v?: string) => (
                        <Tag bordered={false}>{SOURCE_LABEL_MAP[v || ""] || v || "—"}</Tag>
                    ),
                },
                {
                    title: "详情",
                    dataIndex: "detail",
                    key: "detail",
                    ellipsis: true,
                    render: (v?: string) => <span className="text-xs">{v || "—"}</span>,
                },
                {
                    title: "原始获取时间",
                    dataIndex: "effective_at",
                    key: "effective_at",
                    width: 158,
                    render: (v?: number) => <span className="tabular-nums text-xs">{formatShanghaiUnix(v, true)}</span>,
                },
                {
                    title: "原始到账分",
                    dataIndex: "original_points",
                    key: "original_points",
                    width: 104,
                    align: "right",
                    render: (v?: string) => <span className="tabular-nums text-xs opacity-75">{formatPointsAmount(v)}</span>,
                },
                {
                    title: "本次过期分",
                    dataIndex: "points",
                    key: "points",
                    width: 104,
                    align: "right",
                    render: (v: string) => (
                        <span className="font-semibold text-neutral-500 tabular-nums">-{formatPointsAmount(v)}</span>
                    ),
                },
            ];
        }

        // spent (debit / refund)
        return [
            {
                title: "发生时间",
                dataIndex: "time",
                key: "time",
                width: 156,
                render: (v: number) => <span className="tabular-nums text-xs">{formatShanghaiUnix(v, true)}</span>,
            },
            {
                title: "项目 / 类型",
                key: "projectTask",
                width: 150,
                ellipsis: true,
                render: (_, row) => (
                    <div className="text-xs">
                        <div className="truncate font-medium">{row.project || "—"}</div>
                        <div className="opacity-65">{TASK_TYPE_LABEL_MAP[row.task_type || ""] || row.task_type || "—"}</div>
                    </div>
                ),
            },
            {
                title: "模型 / 详情",
                key: "modelDetail",
                width: 210,
                ellipsis: true,
                render: (_, row) => (
                    <div className="text-xs">
                        <div className="truncate font-medium">{row.model || "—"}</div>
                        {row.detail ? <div className="truncate opacity-65">{row.detail}</div> : null}
                    </div>
                ),
            },
            {
                title: "操作 / 冲正关联",
                key: "action",
                width: 148,
                render: (_, row) => {
                    const isRefund = row.action === "refund";
                    return (
                        <div className="text-xs">
                            <Tag color={isRefund ? "blue" : "default"} bordered={false}>
                                {isRefund ? "冲正退回" : "扣减"}
                            </Tag>
                            {isRefund && row.original_id ? (
                                <div className="mt-0.5 text-[11px] opacity-65">原流水 #{row.original_id}</div>
                            ) : null}
                        </div>
                    );
                },
            },
            {
                title: "变动积分",
                dataIndex: "points",
                key: "points",
                width: 96,
                align: "right",
                render: (v: string, row) => {
                    const isRefund = row.action === "refund";
                    return (
                        <span className={`font-semibold tabular-nums ${isRefund ? "text-emerald-500" : "text-amber-500"}`}>
                            {isRefund ? "+" : "-"}
                            {formatPointsAmount(v)}
                        </span>
                    );
                },
            },
            {
                title: "任务 ID",
                dataIndex: "task_id",
                key: "task_id",
                width: 124,
                render: (v?: string) =>
                    v ? (
                        <button
                            type="button"
                            className="inline-flex cursor-pointer items-center gap-1 border-0 bg-transparent p-0 text-xs opacity-75 hover:opacity-100"
                            onClick={() => void copyText(v, "任务 ID")}
                            title="点击复制任务 ID"
                        >
                            <span className="max-w-[92px] truncate font-mono">{v}</span>
                            <Copy className="size-3 shrink-0" />
                        </button>
                    ) : (
                        "—"
                    ),
            },
        ];
    }, [tab]);

    return (
        <Modal
            title="积分管理与明细"
            open={open}
            onCancel={onClose}
            footer={null}
            width={980}
            destroyOnHidden
        >
            <Tabs
                activeKey={tab}
                onChange={handleTabChange}
                items={[
                    { key: "earned", label: "已获取" },
                    { key: "spent", label: "已消耗" },
                    { key: "expired", label: "已过期" },
                ]}
                tabBarExtraContent={
                    <Button
                        size="small"
                        icon={<Download className="size-3.5" />}
                        loading={exporting}
                        disabled={Boolean(rulePendingMessage)}
                        onClick={() => void handleExport()}
                    >
                        导出当前筛选 CSV
                    </Button>
                }
            />

            <div className="yundashi-points-ledger-filters">
                <label className="inline-flex items-center gap-1.5 text-xs">
                    <span className="opacity-70">开始</span>
                    <input
                        type="date"
                        data-testid="points-ledger-start-date"
                        value={startDate}
                        onChange={(e) => {
                            const nextStart = e.target.value;
                            setStartDate(nextStart);
                            if (nextStart && endDate && nextStart > endDate) {
                                setEndDate(nextStart);
                            }
                            setPage(1);
                        }}
                        className="rounded border border-black/15 bg-transparent px-2 py-1 text-xs dark:border-white/15"
                    />
                </label>
                <label className="inline-flex items-center gap-1.5 text-xs">
                    <span className="opacity-70">结束</span>
                    <input
                        type="date"
                        data-testid="points-ledger-end-date"
                        value={endDate}
                        onChange={(e) => {
                            const nextEnd = e.target.value;
                            setEndDate(nextEnd);
                            if (nextEnd && startDate && nextEnd < startDate) {
                                setStartDate(nextEnd);
                            }
                            setPage(1);
                        }}
                        className="rounded border border-black/15 bg-transparent px-2 py-1 text-xs dark:border-white/15"
                    />
                </label>

                {tab === "spent" ? (
                    <>
                        <Select
                            size="small"
                            value={taskType}
                            options={TASK_TYPE_OPTIONS}
                            style={{ width: 132 }}
                            onChange={(val) => {
                                setTaskType(val);
                                setPage(1);
                            }}
                        />
                        <Input
                            size="small"
                            placeholder="精确模型名（回车筛选）"
                            value={modelKeyword}
                            style={{ width: 200 }}
                            allowClear
                            onChange={(e) => {
                                setModelKeyword(e.target.value);
                                if (!e.target.value) {
                                    setAppliedModel("");
                                    setPage(1);
                                }
                            }}
                            onPressEnter={() => {
                                setAppliedModel(modelKeyword.trim());
                                setPage(1);
                            }}
                            suffix={
                                <Search
                                    className="size-3.5 cursor-pointer opacity-60"
                                    onClick={() => {
                                        setAppliedModel(modelKeyword.trim());
                                        setPage(1);
                                    }}
                                />
                            }
                        />
                    </>
                ) : null}

                {tab === "expired" ? (
                    <Select
                        size="small"
                        value={sourceFilter}
                        options={SOURCE_OPTIONS}
                        style={{ width: 132 }}
                        onChange={(val) => {
                            setSourceFilter(val);
                            setPage(1);
                        }}
                    />
                ) : null}

                <Button size="small" type="text" icon={<RotateCcw className="size-3.5" />} onClick={handleResetFilters}>
                    重置筛选
                </Button>
            </div>

            {rulePendingMessage ? (
                <div className="py-14">
                    <Empty description={rulePendingMessage} />
                </div>
            ) : (
                <>
                    <Table<PointsDetailItem>
                        size="small"
                        rowKey={(row) => `${row.id}-${row.record_id || row.batch_id}`}
                        loading={loading}
                        columns={columns}
                        dataSource={items}
                        pagination={false}
                        scroll={{ x: 860, y: 380 }}
                        locale={{ emptyText: "当前筛选条件下暂无记录" }}
                    />

                    <div className="mt-3 flex items-center justify-between text-xs">
                        <span className="opacity-70">共 {total} 条记录</span>
                        <Pagination
                            size="small"
                            current={page}
                            pageSize={pageSize}
                            total={total}
                            showSizeChanger
                            pageSizeOptions={[10, 20, 50, 100]}
                            onChange={(nextPage, nextSize) => {
                                setPage(nextSize !== pageSize ? 1 : nextPage);
                                setPageSize(nextSize);
                            }}
                        />
                    </div>
                </>
            )}
        </Modal>
    );
}
