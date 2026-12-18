import { create } from "zustand";

export type LocalUser = {
    id: string;
    username: string;
    email?: string;
    displayName: string;
    avatarUrl?: string;
    identityProvider?: string;
    identityId?: string;
    identityUsername?: string;
    role: "admin" | "user";
    status: "active" | "disabled";
    lastLoginAt?: string;
    createdAt?: string;
    updatedAt?: string;
};

export type RuntimeLimits = {
    activeTaskLimit: number;
    resourceUploadMB: number;
    recycleBinRetentionDays?: number;
};

export type FeatureAvailability = {
    shortDramaEnabled: boolean;
    taskCenterEnabled: boolean;
    customChannelsEnabled: boolean;
    frontendModelsEnabled: boolean;
    pluginCenterEnabled: boolean;
    systemPluginsVisibleToUsers: boolean;
    configured?: boolean;
    updatedBy?: string;
    updatedAt?: string;
};

export const defaultFeatureAvailability: FeatureAvailability = {
    shortDramaEnabled: true,
    taskCenterEnabled: true,
    customChannelsEnabled: true,
    frontendModelsEnabled: false,
    pluginCenterEnabled: true,
    systemPluginsVisibleToUsers: true,
};

export type DesktopBrand = {
    productName: string;
    slug?: string;
    utokenOnly: boolean;
    hideUpstreamLinks: boolean;
    managedOrigin?: string;
};

function readInitialBrand(): DesktopBrand | null {
    const raw = (globalThis as { __YUNCANVAS_BRAND__?: DesktopBrand }).__YUNCANVAS_BRAND__;
    return raw && typeof raw.productName === "string" && raw.productName ? raw : null;
}

type UserStore = {
    hydrated: boolean;
    user: LocalUser | null;
    storageMode: "local" | "remote";
    runtimeLimits: RuntimeLimits;
    features: FeatureAvailability;
    brand: DesktopBrand | null;
    setUser: (user: LocalUser | null) => void;
    setStorageMode: (mode: "local" | "remote") => void;
    setRuntimeLimits: (limits?: RuntimeLimits) => void;
    setFeatures: (features?: FeatureAvailability) => void;
    setBrand: (brand?: DesktopBrand | null) => void;
    setHydrated: (hydrated: boolean) => void;
    clearSession: () => void;
};

export const useUserStore = create<UserStore>()((set) => ({
    hydrated: false,
    user: null,
    storageMode: "remote",
    runtimeLimits: { activeTaskLimit: 5, resourceUploadMB: 50, recycleBinRetentionDays: 30 },
    features: defaultFeatureAvailability,
    brand: readInitialBrand(),
    setUser: (user) => set({ user }),
    setStorageMode: (storageMode) => set({ storageMode }),
    setRuntimeLimits: (runtimeLimits) => set({ runtimeLimits: runtimeLimits || { activeTaskLimit: 5, resourceUploadMB: 50, recycleBinRetentionDays: 30 } }),
    setFeatures: (features) => set({ features: features ? { ...defaultFeatureAvailability, ...features } : defaultFeatureAvailability }),
    setBrand: (brand) => set({ brand: brand ?? null }),
    setHydrated: (hydrated) => set({ hydrated }),
    clearSession: () => set({ user: null, storageMode: "remote", runtimeLimits: { activeTaskLimit: 5, resourceUploadMB: 50, recycleBinRetentionDays: 30 }, features: defaultFeatureAvailability, brand: readInitialBrand() }),
}));
