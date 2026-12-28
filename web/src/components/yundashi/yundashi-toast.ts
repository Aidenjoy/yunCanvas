export type YundashiToastLevel = "info" | "success" | "warning" | "error";

const CONTAINER_ID = "yundashi-toast-root";
const DEFAULT_DURATION_MS = 3500;
const MAX_VISIBLE_TOASTS = 4;

let nextToastId = 1;
const activeTimers = new Map<string, ReturnType<typeof setTimeout>>();
const visibleToastIds: string[] = [];

function isDarkMode(): boolean {
    if (typeof document === "undefined") return true;
    if (document.documentElement.classList.contains("dark")) return true;
    if (document.documentElement.dataset.theme === "dark") return true;
    return false;
}

function paletteFor(level: YundashiToastLevel, dark: boolean): { bg: string; border: string; text: string } {
    if (dark) {
        switch (level) {
            case "success":
                return { bg: "rgba(16, 42, 32, 0.96)", border: "rgba(52, 211, 153, 0.55)", text: "#a7f3d0" };
            case "warning":
                return { bg: "rgba(50, 35, 14, 0.96)", border: "rgba(251, 191, 36, 0.55)", text: "#fde68a" };
            case "error":
                return { bg: "rgba(56, 20, 24, 0.96)", border: "rgba(248, 113, 113, 0.6)", text: "#fecaca" };
            default:
                return { bg: "rgba(15, 29, 48, 0.96)", border: "rgba(56, 189, 248, 0.55)", text: "#bae6fd" };
        }
    }
    switch (level) {
        case "success":
            return { bg: "#ecfdf5", border: "#34d399", text: "#065f46" };
        case "warning":
            return { bg: "#fffbeb", border: "#f59e0b", text: "#92400e" };
        case "error":
            return { bg: "#fef2f2", border: "#f87171", text: "#991b1b" };
        default:
            return { bg: "#f0f9ff", border: "#38bdf8", text: "#075985" };
    }
}

function ensureToastContainer(): HTMLElement | null {
    if (typeof document === "undefined" || !document.body) return null;
    let container = document.getElementById(CONTAINER_ID);
    if (!container) {
        container = document.createElement("div");
        container.id = CONTAINER_ID;
        container.style.position = "fixed";
        container.style.top = "18px";
        container.style.left = "50%";
        container.style.transform = "translateX(-50%)";
        container.style.zIndex = "2300";
        container.style.pointerEvents = "none";
        container.style.display = "flex";
        container.style.flexDirection = "column";
        container.style.alignItems = "center";
        container.style.gap = "8px";
        container.style.maxWidth = "min(92vw, 520px)";
        document.body.appendChild(container);
    }
    return container;
}

export function dismissYundashiToast(id: string): void {
    const timer = activeTimers.get(id);
    if (timer !== undefined) {
        clearTimeout(timer);
        activeTimers.delete(id);
    }
    const idx = visibleToastIds.indexOf(id);
    if (idx !== -1) {
        visibleToastIds.splice(idx, 1);
    }
    if (typeof document === "undefined") return;
    const node = document.querySelector(`[data-yundashi-toast-id="${id}"]`);
    if (node && node.parentNode) {
        node.parentNode.removeChild(node);
    }
}

export function clearYundashiToasts(): void {
    for (const id of [...activeTimers.keys()]) {
        dismissYundashiToast(id);
    }
    visibleToastIds.length = 0;
    if (typeof document === "undefined") return;
    const container = document.getElementById(CONTAINER_ID);
    if (container) {
        container.innerHTML = "";
    }
}

export function showYundashiToast(level: YundashiToastLevel, content: string, durationMs = DEFAULT_DURATION_MS): string {
    const text = String(content || "").trim();
    const id = `yd-toast-${nextToastId++}`;
    if (!text) return id;
    const container = ensureToastContainer();
    if (!container) return id;

    const colors = paletteFor(level, isDarkMode());
    const item = document.createElement("div");
    item.setAttribute("role", "alert");
    item.setAttribute("data-testid", "yundashi-toast-item");
    item.setAttribute("data-toast-level", level);
    item.setAttribute("data-yundashi-toast-id", id);
    item.style.pointerEvents = "auto";
    item.style.display = "inline-flex";
    item.style.alignItems = "center";
    item.style.gap = "10px";
    item.style.padding = "9px 14px";
    item.style.borderRadius = "10px";
    item.style.border = `1px solid ${colors.border}`;
    item.style.background = colors.bg;
    item.style.color = colors.text;
    item.style.fontSize = "13px";
    item.style.fontWeight = "500";
    item.style.lineHeight = "1.4";
    item.style.boxShadow = "0 10px 28px rgba(0, 0, 0, 0.28)";

    const msgEl = document.createElement("span");
    msgEl.textContent = text;
    item.appendChild(msgEl);

    const closeBtn = document.createElement("button");
    closeBtn.type = "button";
    closeBtn.setAttribute("aria-label", "关闭提示");
    closeBtn.textContent = "×";
    closeBtn.style.background = "transparent";
    closeBtn.style.border = "none";
    closeBtn.style.color = "inherit";
    closeBtn.style.cursor = "pointer";
    closeBtn.style.fontSize = "15px";
    closeBtn.style.lineHeight = "1";
    closeBtn.style.padding = "0 2px";
    closeBtn.style.opacity = "0.75";
    closeBtn.onclick = () => dismissYundashiToast(id);
    item.appendChild(closeBtn);

    while (visibleToastIds.length >= MAX_VISIBLE_TOASTS) {
        const oldest = visibleToastIds[0];
        if (!oldest) break;
        dismissYundashiToast(oldest);
    }
    visibleToastIds.push(id);
    container.appendChild(item);

    if (durationMs > 0) {
        const timer = setTimeout(() => {
            dismissYundashiToast(id);
        }, durationMs);
        activeTimers.set(id, timer);
    }

    return id;
}

export const yundashiToast = {
    info: (content: string, durationMs?: number) => showYundashiToast("info", content, durationMs),
    success: (content: string, durationMs?: number) => showYundashiToast("success", content, durationMs),
    warning: (content: string, durationMs?: number) => showYundashiToast("warning", content, durationMs),
    error: (content: string, durationMs?: number) => showYundashiToast("error", content, durationMs),
};
