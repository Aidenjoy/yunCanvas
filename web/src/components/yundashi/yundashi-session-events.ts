export const YUNDASHI_SESSION_EXPIRED_EVENT = "yundashi:session-expired";

export function notifyYundashiSessionExpired(): void {
    if (typeof window !== "undefined") {
        window.dispatchEvent(new CustomEvent(YUNDASHI_SESSION_EXPIRED_EVENT));
    }
}
