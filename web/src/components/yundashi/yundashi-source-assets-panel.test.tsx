// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { YUNDASHI_SESSION_EXPIRED_EVENT, notifyYundashiSessionExpired } from "./yundashi-session-events";

describe("yundashi session expired event & visible source-asset error contract", () => {
    test("dispatches yundashi:session-expired custom event on window", () => {
        const listeners: Record<string, Array<(ev: Event) => void>> = {};
        const prevWindow = (globalThis as { window?: unknown }).window;
        (globalThis as { window?: unknown }).window = {
            addEventListener(type: string, fn: (ev: Event) => void) {
                (listeners[type] ||= []).push(fn);
            },
            removeEventListener(type: string, fn: (ev: Event) => void) {
                listeners[type] = (listeners[type] || []).filter((item) => item !== fn);
            },
            dispatchEvent(ev: Event) {
                for (const fn of listeners[ev.type] || []) fn(ev);
                return true;
            },
        };
        try {
            let fired = 0;
            window.addEventListener(YUNDASHI_SESSION_EXPIRED_EVENT, () => {
                fired += 1;
            });
            notifyYundashiSessionExpired();
            expect(fired).toBe(1);
        } finally {
            (globalThis as { window?: unknown }).window = prevWindow;
        }
    });

    test("source-assets and ark panels render visible role=alert banners (not hidden .ant-message only)", async () => {
        const fs = await import("node:fs");
        const path = await import("node:path");
        const srcPanel = fs.readFileSync(path.resolve(import.meta.dir, "yundashi-source-assets-panel.tsx"), "utf8");
        const arkPanel = fs.readFileSync(path.resolve(import.meta.dir, "yundashi-ark-assets-panel.tsx"), "utf8");

        expect(srcPanel).toContain('role="alert"');
        expect(srcPanel).toContain('data-testid="yundashi-source-error-alert"');
        expect(srcPanel).toContain("showVisibleError(");
        expect(srcPanel).toContain("YUNDASHI_SESSION_EXPIRED_EVENT");

        expect(arkPanel).toContain('role="alert"');
        expect(arkPanel).toContain('data-testid="yundashi-ark-error-alert"');
        expect(arkPanel).toContain("showVisibleError(");
        expect(arkPanel).toContain("notifyYundashiSessionExpired()");
    });
});
