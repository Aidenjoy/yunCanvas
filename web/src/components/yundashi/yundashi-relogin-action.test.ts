// @ts-nocheck
import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { shouldSyncManagedBeefTVRevision } from "@/components/layout/beeftv-connection-provider";
import { triggerYundashiRelogin } from "./yundashi-relogin-action";
import { clearYundashiToasts } from "./yundashi-toast";

function createMockDocument() {
    class MockEl {
        tagName: string;
        id = "";
        attrs: Record<string, string> = {};
        style: Record<string, string> = {};
        children: MockEl[] = [];
        parentNode: MockEl | null = null;
        textContent = "";
        onclick: (() => void) | null = null;
        dataset: Record<string, string> = {};
        classList = { contains: () => false };
        constructor(tag: string) {
            this.tagName = tag.toUpperCase();
        }
        setAttribute(k: string, v: string) {
            this.attrs[k] = v;
        }
        appendChild(child: MockEl) {
            child.parentNode = this;
            this.children.push(child);
            return child;
        }
        removeChild(child: MockEl) {
            this.children = this.children.filter((c) => c !== child);
            child.parentNode = null;
            return child;
        }
        set innerHTML(val: string) {
            if (val === "") this.children = [];
        }
        querySelector(sel: string): MockEl | null {
            const walk = (node: MockEl): MockEl | null => {
                for (const c of node.children) {
                    if (sel === '[role="alert"]' && c.attrs.role === "alert") return c;
                    const nested = walk(c);
                    if (nested) return nested;
                }
                return null;
            };
            return walk(this);
        }
    }
    const body = new MockEl("body");
    const documentElement = new MockEl("html");
    return {
        body,
        documentElement,
        createElement: (tag: string) => new MockEl(tag),
        getElementById: (id: string) => body.children.find((c) => c.id === id) ?? null,
        querySelector: (sel: string) => body.querySelector(sel),
    };
}

describe("YundashiReloginAction & 0-model catalog sync", () => {
    test("triggers disconnect + start + applySummary even when current state is connected or catalog_failed", async () => {
        const prevDoc = globalThis.document;
        globalThis.document = createMockDocument() as unknown as Document;
        try {
            clearYundashiToasts();
            const calls: string[] = [];
            let applied: any = null;

            await triggerYundashiRelogin(
                {
                    connection: { state: "connected" },
                    applySummary: (s) => {
                        applied = s;
                    },
                },
                {
                    disconnect: async () => {
                        calls.push("disconnect");
                        return { state: "disconnected" };
                    },
                    start: async () => {
                        calls.push("start");
                        return { state: "pending", verificationUri: "https://plavo.yundashi.com/login" };
                    },
                },
            );

            expect(calls).toEqual(["disconnect", "start"]);
            expect(applied?.state).toBe("pending");
            const alert = document.querySelector('[role="alert"]');
            expect(alert?.children?.[0]?.textContent).toContain("已在浏览器打开登录页");
        } finally {
            clearYundashiToasts();
            globalThis.document = prevDoc;
        }
    });

    test("surfaces visible yundashiToast alert when relogin start returns connection_error", async () => {
        const prevDoc = globalThis.document;
        globalThis.document = createMockDocument() as unknown as Document;
        try {
            clearYundashiToasts();
            await triggerYundashiRelogin(
                { connection: { state: "revoked" }, applySummary: () => {} },
                {
                    disconnect: async () => ({ state: "disconnected" }),
                    start: async () => ({ state: "connection_error", errorReason: "无法连接认证服务" }),
                },
            );
            const alert = document.querySelector('[role="alert"]');
            expect(alert).not.toBeNull();
            expect(alert?.children?.[0]?.textContent).toContain("无法连接认证服务");
        } finally {
            clearYundashiToasts();
            globalThis.document = prevDoc;
        }
    });

    test("relogin button blocks pointerDown/mouseDown drag capture and triggers catalog sync on reconnect", () => {
        const src = readFileSync(resolve(import.meta.dir, "./yundashi-relogin-action.tsx"), "utf8");
        expect(src).toContain("onPointerDown={(event) => event.stopPropagation()}");
        expect(src).toContain("onMouseDown={(event) => event.stopPropagation()}");
        expect(src).toContain("data-canvas-no-zoom");
        expect(src).toContain("draggable={false}");

        expect(shouldSyncManagedBeefTVRevision("revoked", { state: "connected", catalogConfigRevision: 2 }, 1, 1)).toBe(true);
        expect(shouldSyncManagedBeefTVRevision("disconnected", { state: "connected", catalogConfigRevision: 1 }, null, 1)).toBe(true);
    });
});
