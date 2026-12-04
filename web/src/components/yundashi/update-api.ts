export type YundashiUpdatePhase =
    | "idle"
    | "checking"
    | "current"
    | "available"
    | "downloading"
    | "ready"
    | "installing"
    | "error";

export interface YundashiUpdateSnapshot {
    phase: YundashiUpdatePhase;
    platform?: string;
    currentVersion: string;
    latestVersion?: string;
    notes?: string;
    publishedAt?: string;
    downloadUrl?: string;
    fileName?: string;
    downloadedPath?: string;
    receivedBytes: number;
    totalBytes: number;
    installSupported: boolean;
    error?: string;
    checkedAt?: string;
}

interface ApiEnvelope<T> {
    code: number;
    data: T;
    msg?: string;
}

async function requestUpdate<T>(url: string, method: "GET" | "POST"): Promise<{ data: T; msg?: string }> {
    const resp = await fetch(url, {
        method,
        headers: { Accept: "application/json" },
    });
    const json = (await resp.json()) as ApiEnvelope<T>;
    if (!resp.ok) {
        throw new Error(json?.msg || `HTTP ${resp.status}`);
    }
    return { data: json.data, msg: json.msg };
}

export async function fetchYundashiUpdateStatus(): Promise<YundashiUpdateSnapshot> {
    const res = await requestUpdate<YundashiUpdateSnapshot>("/api/yundashi/update/status", "GET");
    return res.data;
}

export async function checkYundashiUpdate(): Promise<{ snapshot: YundashiUpdateSnapshot; msg?: string }> {
    const res = await requestUpdate<YundashiUpdateSnapshot>("/api/yundashi/update/check", "POST");
    return { snapshot: res.data, msg: res.msg };
}

export async function downloadYundashiUpdate(): Promise<YundashiUpdateSnapshot> {
    const res = await requestUpdate<YundashiUpdateSnapshot>("/api/yundashi/update/download", "POST");
    return res.data;
}

export async function installYundashiUpdate(): Promise<{ snapshot: YundashiUpdateSnapshot; msg?: string }> {
    const res = await requestUpdate<YundashiUpdateSnapshot>("/api/yundashi/update/install", "POST");
    return { snapshot: res.data, msg: res.msg };
}
