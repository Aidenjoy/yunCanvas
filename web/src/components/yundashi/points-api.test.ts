import { describe, expect, test } from "bun:test";

import {
    BUCKET_LABEL_MAP,
    DEFAULT_DEDUCTION_ORDER,
    formatPointsDate,
    formatPointsNumber,
} from "./points-api";

describe("yundashi points helpers", () => {
    test("formats numbers safely and never shows NaN", () => {
        expect(formatPointsNumber(1280)).toBe("1,280");
        expect(formatPointsNumber(0)).toBe("0");
        expect(formatPointsNumber(-5)).toBe("0");
        expect(formatPointsNumber(null)).toBe("—");
        expect(formatPointsNumber(undefined)).toBe("—");
    });

    test("formats ISO dates with and without time", () => {
        const sample = "2026-12-21T02:05:00.000Z";
        expect(formatPointsDate(sample, false)).toMatch(/^\d{4}-\d{2}-\d{2}$/);
        expect(formatPointsDate(sample, true)).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
        expect(formatPointsDate("")).toBe("—");
    });

    test("keeps canonical 3-bucket deduction order and labels", () => {
        expect(DEFAULT_DEDUCTION_ORDER).toEqual(["free", "membership", "recharge"]);
        expect(BUCKET_LABEL_MAP.membership).toBe("会员订购积分");
        expect(BUCKET_LABEL_MAP.recharge).toBe("通用充值积分");
        expect(BUCKET_LABEL_MAP.free).toBe("免费积分");
    });
});
