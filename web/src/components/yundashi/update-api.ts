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

// 后端在 400/500 时也会带上最新 snapshot（例如安装包失效后已回退到 available），
// 这里把它挂到 Error 上，调用方可以直接用快照刷新界面，而不是继续显示过期状态。
export type UpdateRequestError<T> = Error & { snapshot?: T };

async function requestUpdate<T>(url: string, method: "GET" | "POST"): Promise<{ data: T; msg?: string }> {
    const resp = await fetch(url, {
        method,
        headers: { Accept: "application/json" },
    });
    const json = (await resp.json()) as ApiEnvelope<T>;
    if (!resp.ok) {
        const err: UpdateRequestError<T> = new Error(json?.msg || `HTTP ${resp.status}`);
        err.snapshot = json?.data;
        throw err;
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
