import { useMemo, useState } from "react";
import { Button, Modal } from "antd";
import { CloudUpload } from "lucide-react";
import type { TimelineProject } from "@/types/timeline";
import { convertTimelineProjectToEditTimeline } from "./director-edit-api";
import { DirectorEditPanel } from "./director-edit-panel";

function extractCanvasIdFromLocation(): string {
    if (typeof window === "undefined") return "";
    const match = window.location.pathname.match(/^\/(?:canvas|projects)\/([^/]+)/);
    return match?.[1] ? decodeURIComponent(match[1]) : "";
}

export function YundashiCloudRenderButton({
    draft,
    disabled,
}: {
    draft: TimelineProject;
    disabled?: boolean;
}) {
    const [open, setOpen] = useState(false);
    const converted = useMemo(
        () => (open ? convertTimelineProjectToEditTimeline(draft) : null),
        [open, draft],
    );
    const canvasId = extractCanvasIdFromLocation();

    return (
        <>
            <Button
                size="small"
                icon={<CloudUpload className="size-3.5" />}
                disabled={disabled}
                onClick={() => setOpen(true)}
            >
                云端增强渲染
            </Button>
            <Modal
                title="云端增强渲染（转场 / 变速 / 滤镜）"
                open={open}
                onCancel={() => setOpen(false)}
                footer={null}
                width={620}
                destroyOnHidden
            >
                <DirectorEditPanel
                    canvasId={canvasId}
                    isOpen={open}
                    initialTimeline={converted?.timeline}
                    initialWarnings={converted?.warnings}
                />
            </Modal>
        </>
    );
}
