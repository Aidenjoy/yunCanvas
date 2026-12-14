import { useState } from "react";
import { Button, Modal } from "antd";
import { Clapperboard } from "lucide-react";
import { DirectorPipelinePanel } from "./director-pipeline-drawer";

function extractCanvasIdFromLocation(): string {
    if (typeof window === "undefined") return "";
    const match = window.location.pathname.match(/^\/(?:canvas|projects)\/([^/]+)/);
    return match?.[1] ? decodeURIComponent(match[1]) : "";
}

export function YundashiDirectorEntry({ compact = false }: { compact?: boolean }) {
    const [open, setOpen] = useState(false);
    const canvasId = extractCanvasIdFromLocation();

    return (
        <>
            <Button
                size={compact ? "small" : "middle"}
                icon={<Clapperboard className="size-3.5" />}
                onClick={() => setOpen(true)}
            >
                {compact ? "云导演" : "云导演 10 步流水线"}
            </Button>
            <Modal
                title="云导演 10 步流水线"
                open={open}
                onCancel={() => setOpen(false)}
                footer={null}
                width={640}
                destroyOnHidden
            >
                <DirectorPipelinePanel canvasId={canvasId} isOpen={open} />
            </Modal>
        </>
    );
}
