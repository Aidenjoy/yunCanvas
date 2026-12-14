import { Tooltip } from "antd";
import { WandSparkles } from "lucide-react";

export function YundashiInlineOptimizeButton({
    canOptimize,
    hasPrompt,
    onOpen,
}: {
    canOptimize: boolean;
    hasPrompt: boolean;
    onOpen: () => void;
}) {
    if (!canOptimize) return null;
    return (
        <Tooltip title={hasPrompt ? "提示词优化" : "请先输入提示词"}>
            <button
                type="button"
                aria-label="提示词优化"
                disabled={!hasPrompt}
                onClick={onOpen}
                className="inline-flex h-7 shrink-0 items-center justify-center rounded-md px-1.5 text-xs opacity-75 transition hover:bg-black/5 hover:opacity-100 disabled:cursor-not-allowed disabled:opacity-35 dark:hover:bg-white/10"
            >
                <WandSparkles className="size-3.5" />
            </button>
        </Tooltip>
    );
}
