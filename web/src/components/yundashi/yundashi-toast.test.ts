// @ts-nocheck
import { describe, expect, test } from "bun:test";

import { categoryFromHttpStatus, categoryFromProviderMessage, CATEGORY_COPY } from "@/lib/generation-error-classifiers";
import { clearYundashiToasts, dismissYundashiToast, yundashiToast } from "./yundashi-toast";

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
        getAttribute(k: string) {
            return this.attrs[k] ?? null;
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
        click() {
            this.onclick?.();
        }
        set innerHTML(val: string) {
            if (val === "") this.children = [];
        }
        querySelector(sel: string): MockEl | null {
            const walk = (node: MockEl): MockEl | null => {
                for (const c of node.children) {
                    if (sel === '[role="alert"]' && c.attrs.role === "alert") return c;
                    const mAttr = sel.match(/^\[([^=]+)="([^"]+)"\]$/);
                    if (mAttr && c.attrs[mAttr[1]] === mAttr[2]) return c;
                    if (sel === 'button[aria-label="关闭提示"]' && c.tagName === "BUTTON" && c.attrs["aria-label"] === "关闭提示") return c;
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

describe("yundashi Portal Toast (visible outside hidden .ant-message)", () => {
    test("renders role=alert with z-index 2300, supports manual close and auto-dismiss", async () => {
        const prevDoc = globalThis.document;
        globalThis.document = createMockDocument() as unknown as Document;

        try {
            clearYundashiToasts();
            const id = yundashiToast.error("文件大小超过 100MB 限制，请压缩后重试", 40);
            const root = document.getElementById("yundashi-toast-root");
            expect(root).not.toBeNull();
            expect(root?.style.zIndex).toBe("2300");

            const alert = document.querySelector('[role="alert"]');
            expect(alert).not.toBeNull();
            expect(alert?.children?.[0]?.textContent).toContain("文件大小超过 100MB 限制，请压缩后重试");

            // Manual close
            const closeBtn = alert?.querySelector('button[aria-label="关闭提示"]');
            expect(closeBtn).not.toBeNull();
            closeBtn?.click();
            expect(document.querySelector('[role="alert"]')).toBeNull();

            // Auto-dismiss
            const id2 = yundashiToast.success("已保存", 25);
            expect(document.querySelector(`[data-yundashi-toast-id="${id2}"]`)).not.toBeNull();
            await new Promise((r) => setTimeout(r, 50));
            expect(document.querySelector(`[data-yundashi-toast-id="${id2}"]`)).toBeNull();
            dismissYundashiToast(id);
        } finally {
            clearYundashiToasts();
            globalThis.document = prevDoc;
        }
    });

    test("caps visible toasts at 4 and evicts oldest on burst", () => {
        const prevDoc = globalThis.document;
        globalThis.document = createMockDocument() as unknown as Document;

        try {
            clearYundashiToasts();
            const ids = [1, 2, 3, 4, 5, 6].map((n) => yundashiToast.info(`消息 ${n}`, 5000));
            const root = document.getElementById("yundashi-toast-root");
            expect(root?.children.length).toBe(4);
            expect(document.querySelector(`[data-yundashi-toast-id="${ids[0]}"]`)).toBeNull();
            expect(document.querySelector(`[data-yundashi-toast-id="${ids[1]}"]`)).toBeNull();
            expect(document.querySelector(`[data-yundashi-toast-id="${ids[2]}"]`)).not.toBeNull();
            expect(document.querySelector(`[data-yundashi-toast-id="${ids[5]}"]`)).not.toBeNull();
        } finally {
            clearYundashiToasts();
            globalThis.document = prevDoc;
        }
    });
});

describe("generation-error-classifiers P1-2 points fallback", () => {
    test("maps bare HTTP 402 and plain-text 可用积分不足 to quota_user (never generic provider billing copy)", () => {
        expect(categoryFromHttpStatus(402)).toBe("quota_user");
        expect(categoryFromProviderMessage("可用积分不足")).toBe("quota_user");
        expect(categoryFromProviderMessage("当前账号可用积分不足，请充值")).toBe("quota_user");
        expect(categoryFromProviderMessage("insufficient_points")).toBe("quota_user");
        expect(categoryFromProviderMessage("PRICE_UNAVAILABLE")).toBe("provider_unavailable");
        expect(categoryFromProviderMessage("RULE_PENDING")).toBe("provider_unavailable");

        // Ensure quota_user copy never uses the generic provider billing wording
        expect(CATEGORY_COPY.quota_user.reason).not.toContain("模型服务拒绝了计费或额度相关请求");
    });
});
