import type { PromptOptimizationInput, PromptOptimizationResult, PromptOptimizerProvider } from "@/lib/plugins/plugin-types";
import { optimizeCanvasPrompt } from "./canvas-ai-tools-api";

function extractReferenceTokens(text: string): string[] {
    const matches = text.match(/@[^\s,，。；;]+|\{\{[^}]+\}\}/g);
    if (!matches) return [];
    return Array.from(new Set(matches));
}

export const yundashiPromptOptimizerProvider: PromptOptimizerProvider = {
    async optimize(input: PromptOptimizationInput): Promise<PromptOptimizationResult> {
        const source = input.prompt.trim();
        const tokens = extractReferenceTokens(source);
        const res = await optimizeCanvasPrompt(source);
        let optimizedPrompt = (res.prompt ?? "").trim();
        const changes: string[] = [];

        const missingTokens = tokens.filter((tok) => !optimizedPrompt.includes(tok));
        if (missingTokens.length > 0) {
            optimizedPrompt = `${missingTokens.join(" ")} ${optimizedPrompt}`.trim();
            changes.push(`已自动保留参考引用标记：${missingTokens.join("、")}`);
        }

        return {
            optimizedPrompt,
            negativePrompt: "",
            changes,
            assumptions: [],
            variants: [],
        };
    },
};
