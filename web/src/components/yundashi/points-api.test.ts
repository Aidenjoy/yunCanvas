// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { resolveAppliedBalanceState } from "@/components/layout/beeftv-connection-provider";
import {
    BUCKET_LABEL_MAP,
    buildPointsDetailsParams,
    buildPointsUsage,
    dateRangeToShanghaiUnix,
    DEFAULT_POINTS_ORDER,
    filterPointsDetailsByDateRange,
    formatPointsAmount,
    formatShanghaiUnix,
    isYhTaskId,
    normalizeDateRangeOrder,
    resolveModelRateMultiplier,
    resolvePointsCashierPath,
    resolvePointsCashierUrl,
    resolveSpecForMode,
} from "./points-api";
import { resolveCostBadgeInsufficientDisplay } from "./yundashi-generation-cost-badge";

describe("yundashi points v1.2.0 helpers", () => {
    test("formats string and large integer points without precision loss", () => {
        expect(formatPointsAmount("1280")).toBe("1,280");
        expect(formatPointsAmount("9007199254740993")).toBe("9,007,199,254,740,993");
        expect(formatPointsAmount("0")).toBe("0");
        expect(formatPointsAmount("")).toBe("—");
        expect(formatPointsAmount(null)).toBe("—");
        expect(formatPointsAmount(undefined)).toBe("—");
    });

    test("formats Unix seconds in Asia/Shanghai and handles 0", () => {
        // 1797901200 UTC = 2026-12-22 01:00:00 UTC = 2026-12-22 09:00:00 Asia/Shanghai
        expect(formatShanghaiUnix(1797901200, false)).toBe("2026-12-22");
        expect(formatShanghaiUnix(1797901200, true)).toBe("2026-12-22 09:00:00");
        // login expiry displays expires_at - 1s
        expect(formatShanghaiUnix(1797901200 - 1, true)).toBe("2026-12-22 08:59:59");
        expect(formatShanghaiUnix(0, true)).toBe("—");
        expect(formatShanghaiUnix(undefined)).toBe("—");
    });

    test("converts YYYY-MM-DD range to Asia/Shanghai [from, until) and auto-swaps inverted dates", () => {
        const range = dateRangeToShanghaiUnix("2026-12-22", "2026-12-22");
        expect(range.from).toBe(1797868800); // 2026-12-22 00:00:00 +08:00
        expect(range.until).toBe(1797868800 + 86400); // 2026-12-23 00:00:00 +08:00
        // inverted range auto-swaps instead of silently dropping date filter
        expect(normalizeDateRangeOrder("2026-12-23", "2026-12-22")).toEqual({
            startDate: "2026-12-22",
            endDate: "2026-12-23",
        });
        expect(dateRangeToShanghaiUnix("2026-12-23", "2026-12-22")).toEqual({
            from: 1797868800,
            until: 1797868800 + 2 * 86400,
        });
    });

    test("filters cross-day records strictly by Asia/Shanghai [from, until) and restores all on reset", () => {
        const toUnix = (iso: string) => Math.floor(Date.parse(iso) / 1000);
        const rows = [
            { id: "1", batch_id: "b1", points: "10", time: toUnix("2026-12-28T17:52:00+08:00") },
            { id: "2", batch_id: "b2", points: "20", time: toUnix("2026-12-28T17:54:00+08:00") },
            { id: "3", batch_id: "b3", points: "50", time: toUnix("2026-12-29T10:32:00+08:00") },
        ];

        const onlyDec29 = filterPointsDetailsByDateRange(rows, dateRangeToShanghaiUnix("2026-12-29", "2026-12-29"));
        expect(onlyDec29.map((r) => r.id)).toEqual(["3"]);

        const reset30d = filterPointsDetailsByDateRange(rows, dateRangeToShanghaiUnix("2026-11-29", "2026-12-29"));
        expect(reset30d.map((r) => r.id)).toEqual(["1", "2", "3"]);
    });

    test("keeps v1.2.0 3-bucket order (free, member, recharge) and query filtering", () => {
        expect(DEFAULT_POINTS_ORDER).toEqual(["free", "member", "recharge"]);
        expect(BUCKET_LABEL_MAP.free).toBe("免费赠分");
        expect(BUCKET_LABEL_MAP.member).toBe("会员积分");
        expect(BUCKET_LABEL_MAP.recharge).toBe("充值积分");

        // spent keeps task_type & model, strips source
        expect(
            buildPointsDetailsParams({
                tab: "spent",
                task_type: "video",
                model: "wan3.0-video",
                source: "login",
                page: 2,
                page_size: 20,
            }),
        ).toEqual({
            tab: "spent",
            task_type: "video",
            model: "wan3.0-video",
            page: 2,
            page_size: 20,
        });

        // expired keeps source, strips task_type & model; export strips page & page_size
        expect(
            buildPointsDetailsParams(
                {
                    tab: "expired",
                    task_type: "video",
                    model: "wan3.0-video",
                    source: "login",
                    page: 2,
                    page_size: 20,
                },
                true,
            ),
        ).toEqual({
            tab: "expired",
            source: "login",
        });
    });

    test("resolves 3-tier model rate multiplier and 6-column integer usage", () => {
        const rates = [
            { model: "doubao-seedance-2.5", spec: "1080p", multiplier: "1.5" },
            { model: "doubao-seedance-2.5", spec: "", multiplier: "1.2" },
        ];
        expect(resolveModelRateMultiplier(rates, "beeftv::doubao-seedance-2.5", "1080P")).toBe("1.5");
        expect(resolveModelRateMultiplier(rates, "doubao-seedance-2.5", "720p")).toBe("1.2");
        expect(resolveModelRateMultiplier(rates, "unknown-model", "720p")).toBe("1");

        expect(buildPointsUsage({ mode: "image", count: 4 })).toEqual({
            input: 0,
            output: 4,
            cache_read: 0,
            cache_write: 0,
            video_with_input: 0,
            video_without_input: 0,
        });
        expect(buildPointsUsage({ mode: "video", seconds: 10 })).toEqual({
            input: 0,
            output: 10,
            cache_read: 0,
            cache_write: 0,
            video_with_input: 0,
            video_without_input: 10,
        });
        expect(buildPointsUsage({ mode: "video", seconds: 8, hasReferenceInput: true })).toEqual({
            input: 0,
            output: 8,
            cache_read: 0,
            cache_write: 0,
            video_with_input: 8,
            video_without_input: 0,
        });

        expect(isYhTaskId("yh_701")).toBe(true);
        expect(isYhTaskId("yh_0")).toBe(false);
        expect(isYhTaskId("task_701")).toBe(false);
    });

    test("resolveSpecForMode reads vquality for video and ignores auto", () => {
        // Video with vquality="1080p" and image quality="auto"
        expect(resolveSpecForMode("video", { vquality: "1080p", quality: "auto" })).toBe("1080p");
        // Video switching 480 -> 720 (normalized numeric) and 4k
        expect(resolveSpecForMode("video", { vquality: "480", quality: "auto" })).toBe("480p");
        expect(resolveSpecForMode("video", { vquality: "720", quality: "auto" })).toBe("720p");
        expect(resolveSpecForMode("video", { vquality: "4K", quality: "auto" })).toBe("4k");
        expect(resolveSpecForMode("video", { vquality: "auto", quality: "auto" })).toBe("");
        // Image mode uses quality, falling back to size when quality is auto
        expect(resolveSpecForMode("image", { quality: "2K", size: "16:9" })).toBe("2K");
        expect(resolveSpecForMode("image", { quality: "auto", size: "2048x2048" })).toBe("2048x2048");
        expect(resolveSpecForMode("image", { quality: "auto", size: "auto" })).toBe("");
    });

    test("unifies topbar mall/membership, composer topup, 402 card, and account pane onto real utoken /rewards routes", () => {
        expect(resolvePointsCashierPath("mall")).toBe("/rewards?tab=shop");
        expect(resolvePointsCashierPath("topup")).toBe("/rewards?tab=shop");
        expect(resolvePointsCashierPath("membership")).toBe("/rewards?tab=plans");
        expect(resolvePointsCashierPath("orders")).toBe("/rewards?tab=orders");
        expect(resolvePointsCashierUrl("https://plavo.yundashi.com/", "mall")).toBe(
            "https://plavo.yundashi.com/rewards?tab=shop",
        );
        expect(resolvePointsCashierUrl("https://plavo.yundashi.com", "membership")).toBe(
            "https://plavo.yundashi.com/rewards?tab=plans",
        );
        expect(resolvePointsCashierUrl("https://plavo.yundashi.com", "orders")).toBe(
            "https://plavo.yundashi.com/rewards?tab=orders",
        );

        // Verify account pane separates 订单记录 (orders -> /rewards?tab=orders) from 扣费顺序 (order modal)
        const accountPaneSrc = readFileSync(resolve(import.meta.dir, "./yundashi-account-points-pane.tsx"), "utf8");
        expect(accountPaneSrc).toContain('handleLaunch("orders")');
        expect(accountPaneSrc).toContain("订单记录");
        expect(accountPaneSrc).toContain("扣费顺序");
        expect(accountPaneSrc).not.toMatch(/setOrderModalOpen\(true\)[\s\S]{0,60}订单记录/);

        const entryFiles = [
            "./yundashi-points-badge.tsx",
            "./yundashi-generation-cost-badge.tsx",
            "./yundashi-relogin-action.tsx",
            "./yundashi-account-points-pane.tsx",
        ];
        for (const rel of entryFiles) {
            const src = readFileSync(resolve(import.meta.dir, rel), "utf8");
            expect(src).toContain("launchPointsCashierAndOpen(");
            expect(src).not.toContain("/h5/points-mall");
            expect(src).not.toContain("/h5/membership");
        }
    });

    test("cost badge insufficient display always shows true estimated_points and shortfall, never current balance as required cost", () => {
        // 1. estimated_points = 120, available_points = 58
        const case1 = resolveCostBadgeInsufficientDisplay({
            estimatePoints: "58",
            estimatedPoints: "120",
            availablePoints: "58",
        });
        expect(case1.label).toBe("需 120 分 · 积分不足，去补分");
        expect(case1.label).not.toContain("58");
        expect(case1.title).toContain("预计消耗 120 分");
        expect(case1.title).toContain("当前可用 58 分");
        expect(case1.title).toContain("还差 62 分");

        // 1b. points = 120 (uncapped), available_points = 58
        const case1b = resolveCostBadgeInsufficientDisplay({
            estimatePoints: "120",
            availablePoints: "58",
        });
        expect(case1b.label).toBe("需 120 分 · 积分不足，去补分");
        expect(case1b.shortfallPoints).toBe("62");

        // 2. estimated_points = 80, available_points = 0
        const case2 = resolveCostBadgeInsufficientDisplay({
            estimatePoints: "80",
            availablePoints: "0",
        });
        expect(case2.label).toBe("需 80 分 · 积分不足，去补分");
        expect(case2.title).toContain("预计消耗 80 分");
        expect(case2.title).toContain("当前可用 0 分");
        expect(case2.title).toContain("还差 80 分");

        // 3. utoken allocateCanvasMoney balance-capped response: points === available (58)
        const case3 = resolveCostBadgeInsufficientDisplay({
            estimatePoints: "58",
            availablePoints: "58",
        });
        expect(case3.label).toBe("积分不足，去补分");
        expect(case3.label).not.toContain("需 58");
        expect(case3.title).toContain("58 分");

        // 4. 422 INSUFFICIENT_POINTS with no estimated points
        const case4 = resolveCostBadgeInsufficientDisplay({
            availablePoints: "0",
        });
        expect(case4.label).toBe("积分不足，去补分");
        expect(case4.label).not.toContain("需 0");
    });
});

describe("beeftv-connection-provider resolveAppliedBalanceState", () => {
    test("accepts integer points, decimal CNY, and empty string without silent drop", () => {
        expect(resolveAppliedBalanceState("120")).toEqual({ hasValue: true, normalized: "120", balance: "available" });
        expect(resolveAppliedBalanceState("0")).toEqual({ hasValue: true, normalized: "0", balance: "zero" });
        expect(resolveAppliedBalanceState("0.00")).toEqual({ hasValue: true, normalized: "0.00", balance: "zero" });
        expect(resolveAppliedBalanceState("12.50")).toEqual({ hasValue: true, normalized: "12.50", balance: "available" });
        expect(resolveAppliedBalanceState("")).toEqual({ hasValue: false, normalized: "", balance: "available" });
        expect(resolveAppliedBalanceState("   ")).toEqual({ hasValue: false, normalized: "", balance: "available" });
        expect(resolveAppliedBalanceState("invalid")).toBeNull();
    });
});
