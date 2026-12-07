import { cn } from "@/lib/utils";
import { useUserStore } from "@/stores/use-user-store";
import "./yundashi-brand.css";

export function useBrandName(): string {
    return useUserStore((state) => state.brand?.productName || "BeefTV");
}

export function useIsBranded(): boolean {
    return useUserStore((state) => Boolean(state.brand?.productName));
}

export function YundashiBrandMark({ className, alt }: { className?: string; alt?: string }) {
    const brandName = useBrandName();
    return (
        <img
            src="/logo.svg"
            alt={alt ?? brandName}
            className={cn("yundashi-brand-mark block object-contain", className)}
            // The canvas topbar inverts the upstream monochrome mark; our SVG is already brand-colored.
            style={{ filter: "none" }}
            draggable={false}
        />
    );
}

export function YundashiLoadingLogo({ className }: { className?: string }) {
    const brandName = useBrandName();
    return (
        <div className={cn("flex flex-col items-center justify-center gap-3", className)}>
            <img
                src="/loading-logo.svg"
                alt={brandName}
                className="h-12 w-12 animate-pulse object-contain"
                draggable={false}
            />
            <span className="text-xs font-medium tracking-wide text-muted-foreground">{brandName}</span>
        </div>
    );
}
