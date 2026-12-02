import { http } from "@/services/api/request";

export type YundashiPromptTemplateItem = {
    id: string;
    title: string;
    content: string;
    description: string;
    tags: string[];
    visibility: string;
    useCount: number;
    updatedAt: number;
};

export type YundashiPromptTemplatesResponse = {
    authenticated: boolean;
    reason?: string;
    items: YundashiPromptTemplateItem[];
    total: number;
    page: number;
    pageSize: number;
};

export async function listYundashiPrompts(
    params: { page?: number; pageSize?: number; scope?: string; tag?: string; keyword?: string } = {},
    signal?: AbortSignal,
): Promise<YundashiPromptTemplatesResponse> {
    const query = new URLSearchParams();
    if (params.page) query.set("page", String(params.page));
    if (params.pageSize) query.set("page_size", String(params.pageSize));
    if (params.scope && params.scope !== "all") query.set("scope", params.scope);
    if (params.tag?.trim()) query.set("tag", params.tag.trim());
    if (params.keyword?.trim()) query.set("keyword", params.keyword.trim());
    const qs = query.toString();
    return http.get<YundashiPromptTemplatesResponse>(qs ? `/yundashi/prompts?${qs}` : "/yundashi/prompts", { signal });
}
