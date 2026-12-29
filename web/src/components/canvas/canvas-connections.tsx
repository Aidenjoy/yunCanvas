import React, { useMemo } from "react";
import type { MouseEvent as ReactMouseEvent } from "react";

import { canvasThemes } from "@/lib/canvas-theme";
import { useActiveTheme } from "@/stores/canvas/use-canvas-theme-store";
import { STORYBOARD_HEADER_HEIGHT, STORYBOARD_ROW_HEIGHT, storyboardTableHeight } from "@/lib/canvas/canvas-storyboard-layout";
import { batchReferenceHandleY } from "@/lib/canvas/canvas-batch-table";
import type { CanvasConnection, CanvasNodeData, ConnectionHandle, Position } from "@/types/canvas";
import "./canvas-connections.css";

export const CONNECTION_FLOW_CONFIG = {
    pathLength: 100,
    cycleLength: 140,
    normalDurationMs: 1100,
    generatingDurationMs: 650,
    layers: {
        glow: { dasharray: "32 108", strokeWidth: 4.5 },
        beam: { dasharray: "22 118", strokeWidth: 2.2 },
        core: { dasharray: "10 130", strokeWidth: 1.2 },
    },
} as const;

export function resolveConnectionFlowPalette(isDark: boolean, isGenerating: boolean) {
    if (isDark) {
        return {
            baseEmphasizedStroke: isGenerating ? "rgba(203, 213, 225, 0.64)" : "rgba(203, 213, 225, 0.56)",
            glowStroke: isGenerating ? "rgba(125, 211, 252, 0.26)" : "rgba(147, 197, 253, 0.18)",
            beamStroke: isGenerating ? "rgba(125, 211, 252, 0.82)" : "rgba(186, 230, 253, 0.62)",
            coreStroke: isGenerating ? "rgba(240, 249, 255, 0.98)" : "rgba(248, 250, 252, 0.92)",
            portGlowColor: isGenerating ? "rgba(125, 211, 252, 0.34)" : "rgba(147, 197, 253, 0.24)",
            portFillColor: isGenerating ? "rgba(125, 211, 252, 0.96)" : "rgba(186, 230, 253, 0.88)",
        };
    }
    return {
        baseEmphasizedStroke: isGenerating ? "rgba(100, 116, 139, 0.56)" : "rgba(100, 116, 139, 0.48)",
        glowStroke: isGenerating ? "rgba(79, 70, 229, 0.24)" : "rgba(99, 102, 241, 0.16)",
        beamStroke: isGenerating ? "rgba(37, 99, 235, 0.78)" : "rgba(59, 130, 246, 0.58)",
        coreStroke: isGenerating ? "rgba(255, 255, 255, 0.98)" : "rgba(255, 255, 255, 0.9)",
        portGlowColor: isGenerating ? "rgba(79, 70, 229, 0.3)" : "rgba(99, 102, 241, 0.22)",
        portFillColor: isGenerating ? "rgba(37, 99, 235, 0.96)" : "rgba(59, 130, 246, 0.88)",
    };
}

export function computeConnectionPhaseDelayMs(connectionId: string, durationMs: number) {
    let hash = 2166136261;
    for (let i = 0; i < connectionId.length; i += 1) {
        hash = Math.imul(hash ^ connectionId.charCodeAt(i), 16777619);
    }
    return (hash >>> 0) % Math.max(1, durationMs);
}

export const ConnectionPath = React.memo(function ConnectionPath({
    connection,
    from,
    to,
    fromScrollTop = 0,
    toScrollTop = 0,
    active,
    spotlight = false,
    visualMode = "full",
    hideVisual = false,
    onSelect,
    onContextMenu,
}: {
    connection: CanvasConnection;
    from: CanvasNodeData;
    to: CanvasNodeData;
    fromScrollTop?: number;
    toScrollTop?: number;
    active: boolean;
    spotlight?: boolean;
    visualMode?: "full" | "hover-only";
    hideVisual?: boolean;
    onSelect: (connectionId: string) => void;
    onContextMenu?: (event: ReactMouseEvent<SVGPathElement>, connectionId: string) => void;
}) {
    const themeName = useActiveTheme();
    const theme = canvasThemes[themeName];
    const isDark = themeName === "dark";
    const { pathD, startX, startY, endX, endY } = useMemo(
        () => canvasConnectionPath(connection, from, to, fromScrollTop, toScrollTop),
        [connection, from, to, fromScrollTop, toScrollTop],
    );
    const isGenerating = to.metadata?.status === "loading";
    const emphasized = (active && !spotlight) || isGenerating;
    // The public read-only LibTV overview uses hairline, low-contrast graph
    // wires at 10% zoom. Keep the fixture's wires visually faithful without
    // changing the normal interactive connection treatment.
    const denseReadonlyWire = connection.id.startsWith("libtv-dense-");
    // Hover-only paths stay mounted so crossing a wire never rebuilds SVG
    // filters/gradients or invalidates the live-drag geometry.
    const showVisual = !hideVisual;
    const showEmphasis = !hideVisual && emphasized && !denseReadonlyWire;
    const flowDurationMs = isGenerating
        ? CONNECTION_FLOW_CONFIG.generatingDurationMs
        : CONNECTION_FLOW_CONFIG.normalDurationMs;
    const phaseDelayMs = useMemo(
        () => computeConnectionPhaseDelayMs(connection.id, flowDurationMs),
        [connection.id, flowDurationMs],
    );
    const palette = resolveConnectionFlowPalette(isDark, isGenerating);

    return (
        <g
            data-canvas-connection-id={connection.id}
            data-connection-visual-mode={visualMode}
            data-connection-active={active || isGenerating ? "true" : undefined}
            data-connection-generating={isGenerating ? "true" : undefined}
            data-connection-spotlight={spotlight ? "true" : undefined}
            data-connection-dense={denseReadonlyWire ? "true" : undefined}
            style={{ "--connection-hover-color": palette.baseEmphasizedStroke } as React.CSSProperties}
        >
            <path
                data-connection-id={connection.id}
                data-connection-active={active ? "true" : "false"}
                d={pathD}
                stroke="transparent"
                strokeWidth="16"
                vectorEffect="non-scaling-stroke"
                fill="none"
                style={{ cursor: "pointer", pointerEvents: "stroke" }}
                onClick={(event) => {
                    event.stopPropagation();
                    onSelect(connection.id);
                }}
                onContextMenu={(event) => {
                    event.preventDefault();
                    event.stopPropagation();
                    onContextMenu?.(event, connection.id);
                }}
            />
            {/* 1. 中性细底线：激活态保持克制灰白细线，突出单道冰银冷光彗星流光 */}
            {showVisual ? <path
                className="canvas-connection-line"
                d={pathD}
                stroke={showEmphasis ? palette.baseEmphasizedStroke : spotlight ? theme.accent.primary : theme.node.muted}
                strokeWidth={denseReadonlyWire ? 0.75 : spotlight ? 1.8 : emphasized ? 1.5 : 1.5}
                vectorEffect="non-scaling-stroke"
                strokeOpacity={denseReadonlyWire ? 0.16 : spotlight ? 0.52 : emphasized ? 1 : 0.52}
                fill="none"
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeDasharray={denseReadonlyWire ? "2 12" : undefined}
                style={{ pointerEvents: "none" }}
            /> : null}
            {/* 2. 外层柔光拖尾（pathLength=100 归一化，总周期 140 > 100 保证每条线同一时刻最多 1 道流光） */}
            {showEmphasis ? <path
                className="canvas-connection-pulse-glow"
                d={pathD}
                pathLength={CONNECTION_FLOW_CONFIG.pathLength}
                stroke={palette.glowStroke}
                strokeWidth={CONNECTION_FLOW_CONFIG.layers.glow.strokeWidth}
                vectorEffect="non-scaling-stroke"
                strokeDasharray={CONNECTION_FLOW_CONFIG.layers.glow.dasharray}
                fill="none"
                strokeLinecap="round"
                style={{ pointerEvents: "none", animationDelay: `-${phaseDelayMs}ms` }}
            /> : null}
            {/* 3. 中层主体流光（头部与外层对齐，模拟头亮尾淡拖尾质感） */}
            {showEmphasis ? <path
                className="canvas-connection-pulse-beam"
                d={pathD}
                pathLength={CONNECTION_FLOW_CONFIG.pathLength}
                stroke={palette.beamStroke}
                strokeWidth={CONNECTION_FLOW_CONFIG.layers.beam.strokeWidth}
                vectorEffect="non-scaling-stroke"
                strokeDasharray={CONNECTION_FLOW_CONFIG.layers.beam.dasharray}
                fill="none"
                strokeLinecap="round"
                style={{ pointerEvents: "none", animationDelay: `-${phaseDelayMs}ms` }}
            /> : null}
            {/* 4. 内层高光锋头（紧贴流光前端 10 单位，纯矢量无滤镜） */}
            {showEmphasis ? <path
                className="canvas-connection-pulse-core"
                d={pathD}
                pathLength={CONNECTION_FLOW_CONFIG.pathLength}
                stroke={palette.coreStroke}
                strokeWidth={CONNECTION_FLOW_CONFIG.layers.core.strokeWidth}
                vectorEffect="non-scaling-stroke"
                strokeDasharray={CONNECTION_FLOW_CONFIG.layers.core.dasharray}
                fill="none"
                strokeLinecap="round"
                style={{ pointerEvents: "none", animationDelay: `-${phaseDelayMs}ms` }}
            /> : null}
            {/* 端口微光点 */}
            {showVisual ? <>
                {showEmphasis ? <>
                    <circle cx={startX} cy={startY} r={5} fill={palette.portGlowColor} vectorEffect="non-scaling-stroke" style={{ pointerEvents: "none" }} />
                    <circle cx={endX} cy={endY} r={5} fill={palette.portGlowColor} vectorEffect="non-scaling-stroke" style={{ pointerEvents: "none" }} />
                </> : null}
                <circle cx={startX} cy={startY} r={denseReadonlyWire ? 0.35 : spotlight ? 2.5 : emphasized ? 2.8 : 2} fill={showEmphasis ? palette.portFillColor : spotlight ? theme.accent.primary : theme.node.muted} fillOpacity={denseReadonlyWire ? 0.12 : spotlight ? 0.56 : emphasized ? 0.94 : 0.54} vectorEffect="non-scaling-stroke" style={{ pointerEvents: "none" }} />
                <circle cx={endX} cy={endY} r={denseReadonlyWire ? 0.35 : spotlight ? 2.5 : emphasized ? 2.8 : 2} fill={showEmphasis ? palette.portFillColor : spotlight ? theme.accent.primary : theme.node.muted} fillOpacity={denseReadonlyWire ? 0.12 : spotlight ? 0.56 : emphasized ? 0.94 : 0.54} vectorEffect="non-scaling-stroke" style={{ pointerEvents: "none" }} />
            </> : null}
        </g>
    );
});

export function canvasConnectionPath(connection: CanvasConnection, from: CanvasNodeData, to: CanvasNodeData, fromScrollTop = 0, toScrollTop = 0) {
    if (connection.pathD) return { pathD: connection.pathD, startX: from.position.x + from.width, startY: from.position.y + from.height / 2, endX: to.position.x, endY: to.position.y + to.height / 2 };
    const startX = from.position.x + from.width;
    const startY = connectionHandleY(from, connection.fromHandleId, fromScrollTop);
    const endX = to.position.x;
    const endY = connectionHandleY(to, connection.toHandleId, toScrollTop);
    const dx = Math.abs(endX - startX);
    const curvature = Math.max(dx * 0.5, 50);
    return { pathD: `M ${startX} ${startY} C ${startX + curvature} ${startY}, ${endX - curvature} ${endY}, ${endX} ${endY}`, startX, startY, endX, endY };
}

export function activeConnectionPath(node: CanvasNodeData | undefined, handle: ConnectionHandle, mouseWorld: Position, target?: CanvasNodeData, nodeScrollTop = 0) {
    if (!node) return "";
    const startX = handle.handleType === "source" ? node.position.x + node.width : mouseWorld.x;
    const startY = handle.handleType === "source" ? connectionHandleY(node, handle.handleId, nodeScrollTop) : mouseWorld.y;
    const endX = handle.handleType === "source" ? mouseWorld.x : node.position.x;
    const endY = handle.handleType === "source" ? mouseWorld.y : connectionHandleY(node, handle.handleId, nodeScrollTop);
    const snappedStartX = handle.handleType === "target" && target ? target.position.x + target.width : startX;
    const snappedStartY = handle.handleType === "target" && target ? connectionHandleY(target) : startY;
    const snappedEndX = handle.handleType === "source" && target ? target.position.x : endX;
    const snappedEndY = handle.handleType === "source" && target ? connectionHandleY(target) : endY;
    const distance = Math.abs(snappedEndX - snappedStartX);
    return `M ${snappedStartX} ${snappedStartY} C ${snappedStartX + distance * 0.5} ${snappedStartY}, ${snappedEndX - distance * 0.5} ${snappedEndY}, ${snappedEndX} ${snappedEndY}`;
}

/**
 * 连线在节点上的接入 Y。
 *
 * 单端口的一侧（左右各一个出入口，除分镜脚本外都是）**永远取边的正中**：
 * 之前按鼠标落点比例取 Y，多条线接同一个端口就会沿着边散开，视觉上像节点有很多端口。
 * 真正的多端口只存在于分镜脚本的 `row:` 句柄；普通节点始终连接到边缘
 * 垂直中心，避免同一个节点因鼠标落点产生漂移的“伪端口”。
 */
export function connectionHandleY(node: CanvasNodeData, handleId?: string, scrollTop = 0) {
    const batchY = batchReferenceHandleY(node, handleId);
    if (batchY !== undefined) return batchY;
    if (handleId === "storyboard:context") return node.position.y + node.height - (node.metadata?.storyboardComposerHeight || 104) / 2;
    if (!handleId?.startsWith("row:")) return node.position.y + node.height / 2;
    const rowId = handleId.slice(4);
    const index = (node.metadata?.storyboard?.rows || []).findIndex((row) => row.id === rowId);
    if (index < 0) return node.position.y + node.height / 2;
    const tableHeight = storyboardTableHeight(node.height, node.metadata?.storyboardComposerHeight);
    const localY = Math.min(Math.max(index * STORYBOARD_ROW_HEIGHT + STORYBOARD_ROW_HEIGHT / 2 - scrollTop, 4), tableHeight - 4);
    return node.position.y + STORYBOARD_HEADER_HEIGHT + localY;
}
