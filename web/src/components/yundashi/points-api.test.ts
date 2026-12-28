// @ts-nocheck
import { describe, expect, test } from "bun:test";

import { resolveAppliedBalanceState } from "@/components/layout/beeftv-connection-provider";
import {
    BUCKET_LABEL_MAP,
    buildPointsDetailsParams,
    buildPointsUsage,
    dateRangeToShanghaiUnix,
    DEFAULT_POINTS_ORDER,
    formatPointsAmount,
    formatShanghaiUnix,
    isYhTaskId,
    resolveModelRateMultiplier,
    resolveSpecForMode,
} from "./points-api";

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

    test("converts YYYY-MM-DD range to Asia/Shanghai [from, until)", () => {
        const range = dateRangeToShanghaiUnix("2026-12-22", "2026-12-22");
        expect(range.from).toBe(1797868800); // 2026-12-22 00:00:00 +08:00
        expect(range.until).toBe(1797868800 + 86400); // 2026-12-23 00:00:00 +08:00
        // invalid inverted range returns empty
        expect(dateRangeToShanghaiUnix("2026-12-23", "2026-12-22")).toEqual({});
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
