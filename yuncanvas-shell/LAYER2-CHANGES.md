# Layer 2 上游改动登记表 (`yuncanvas-shell/LAYER2-CHANGES.md`)

所有 Layer 2 钩子均遵循以下原则：
1. **未加载 `yuncanvas-runtime.json` 时 100% 退回原版 BeefTV 行为**，确保上游已有 Go / Web 单测全绿；
2. 不修改 `backend/internal/app/`（`appLines <= 8047`）与 `handlersUsingAppService == 0`；
3. 受 `scripts/verify-layer2.mjs` 双向 QUOTA 与 `scripts/structure-budget.mjs` 门禁保护。

| 文件 | 改动目的 | 无契约回退保证 |
| :--- | :--- | :--- |
| `backend/internal/runtimeinfo/runtimeinfo.go` | 数据目录名支持 `yundashi.DataDirName()` 隔离 | 返回空串时回退 `"BeefTV"` |
| `backend/internal/runtimeinfo/path_windows.go` | Windows 运行时描述/锁目录支持 `yundashi.RuntimeDirName()` | 返回空串时回退 `".beeftv"` |
| `backend/internal/channelurl/channelurl.go` | `IsBeefTVHost` / `IsBeefTVManagedDomain` / `CanonicalBeefTVOrigin` 放行契约注入的托管 Origin | `ManagedOrigin()` 为空时仅认 `beeftv.cn`/`beeftv.app` |
| `backend/internal/beeftv/origin.go` | `CanonicalOrigin` 与 `IsManagedBaseURL` 放行 `yundashi.ManagedOrigin()`（含阶段 1B `127.0.0.1` 本地桥） | `ManagedOrigin()` 为空时走原白名单 |
| `backend/internal/beeftv/service.go` | 重启时将持久化连接中的旧 `127.0.0.1:<旧端口>` 刷新为当前 `yundashi.ManagedOrigin()` | `ManagedOrigin()` 为空时不改写 |
| `backend/internal/bootstrap/runtime.go` | `yundashi.Active()` 时启动本地协议桥并在 `Close()` 时优雅关闭 | 未激活时不启动本地桥 |
| `backend/internal/platform/feature_availability.go` | `localMode` 下若 `yundashi.IsUtokenOnly()` 为真则关闭 `CustomChannelsEnabled` | 未激活时保持 `CustomChannelsEnabled = true` |
| `backend/internal/handler/desktop_contract.go` | `LocalDesktopContract()` 在契约激活时下发只读 `brand` 字段 | 未激活时 `Brand` 为 `nil`（`omitempty`） |
| `backend/internal/handler/workspace.go` | `/workspace/bootstrap` 在 `contract.Brand != nil` 时透传 `brand` 字段给前端 | 未激活时不输出 `brand` |
| `web/src/lib/channel-url.ts` | 支持注入 `managedGatewayOrigin` 并在 `isManagedGatewayEndpoint` 放行 | 未注入时仅认 `BEEFTV_OFFICIAL_HOSTS` |
| `web/src/stores/use-user-store.ts` | 存储可选 `brand` 只读契约 | 默认 `null` |
| `web/src/lib/user-session.ts` | 水合后端下发的 `brand` 并同步 `setManagedGatewayOrigin` | 无 `brand` 时不修改任何行为 |
| `web/src/services/api/workspace.ts` | `WorkspaceBootstrapPayload` 增加可选 `brand` 类型 | 可选字段，向后兼容 |
| `web/src/components/brand/brand-logo.tsx` | 品牌态且未自定义 Logo 时渲染 `YundashiBrandMark` | 未激活时走原 `BeefTV` Logo |
| `web/src/components/model-logo.tsx` | 品牌态下将 `beeftv`/`beef` 渠道图标替换为 `/logo.svg` | 未激活时走原图标 |
| `web/src/components/ui/aceternity/full-screen-loader.tsx` | 品牌态时渲染 `YundashiLoadingLogo` | 未激活时走原 `beeftv-loading-logo` |
| `web/src/components/layout/workspace-sidebar-nav.tsx` | `BeefTV MCP` 菜单标题读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/pages/agents/index.tsx` | `BeefTV MCP` 页面标题读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/pages/skills/marketplace.tsx` | `BeefTV 市场` 标签读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/pages/settings/channel-settings-pane.tsx` | 渠道描述读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/components/layout/workspace-sidebar-social-links.tsx` | `hideUpstreamLinks` 为真时隐藏 BeefTV 官网与 GitHub 外链 | 默认 `false`，原样渲染 |
| `web/src/components/layout/workspace-sidebar-account.tsx` | 侧栏账号区读 `brand.productName`，品牌态挂载 `YundashiUpdateBadge` | 默认回退 `"BeefTV"`，`brand === null` 不渲染更新徽标 |
| `web/src/components/beeftv-connection-actions.tsx` | 登录/连接按钮读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/components/account-settings/account-balance-pane.tsx` | 退出账号弹窗文案读 `brand.productName`，品牌态挂载 Layer 1 `YundashiAccountPointsPane`（全积分余额/积分超市/会员/明细/订单）与 `YundashiUpdateSection`，跳过旧人民币充值请求与 `¥`/`$` 充值 UI | 默认回退 `"BeefTV"`，`brand === null` 保持原版余额与充值界面 |
| `web/src/components/account-settings/account-settings-modal.tsx` | 账号设置模型渠道标题读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/components/onboarding/first-creation-guide.tsx` | 欢迎引导结束按钮读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/pages/skills/publishing-panel.tsx` | `hideUpstreamLinks` 为真时不回退 `https://beeftv.cn/skills` | 默认 `false`，保留原回退 |
| `web/src/stores/use-config-store.ts` | `effectiveConfigForCustomChannels` 关闭自定义渠道时保留内置托管渠道；`selectableModelsByCapability` 过滤 `enabled === false` 的渠道，与助手侧栏口径对齐 | `customChannelsEnabled` 为真时原样返回；渠道 `enabled` 未设置时照旧参与 |
| `web/src/pages/settings/model-default-grid.tsx` | 无模型时按 `customChannelsEnabled` 控制「添加模型渠道」入口，渠道标签读 `brand.productName` | 默认 `true` / 回退 `"BeefTV"` |
| `web/src/pages/home/home-dashboard.tsx` | 首页 `agent` 入口与 `aria-label` 动态读 `brand.productName` | 无品牌契约时保留 `"Beef Agent"` / `"BeefTV"` |
| `web/src/pages/canvas/canvas-assistant-sidebar.tsx` | 画布右侧助手面板标题与 `aria-label` 动态读 `brand.productName` | 无品牌契约时回退 `"BeefTV Agent"` |
| `web/src/pages/plugins/index.tsx` | 插件卡片描述将 `BeefTV` 动态替换为 `brand.productName` | 无品牌契约时保留原描述 |
| `web/vite.config.ts` | 开发代理 `/api` 与 `/api/ops` 设为 `changeOrigin: false` 保持同源并按 `VITE_OWNER_TOKEN_FILE` 注入 `X-Beeftv-Owner` | 仅作用于 `vite dev` 代理，生产包不受影响 |
| `web/src/hooks/use-external-asset-sources.ts` | 品牌态下接入 `useYundashiSourceAssets` 云端源素材 | `brand === null` 时返回原版 `createLocalExternalAssetSourceState()` |
| `web/src/pages/assets/index.tsx` | 品牌态下展示「云端源素材」切换按钮与面板，切入云端素材库视图时隐藏顶部本地类型筛选栏并同步标题为「云端素材库」 | `brand === null` 时保持原版个人资产库 |
| `web/src/pages/settings/prompt-preferences-pane.tsx` | 品牌态下展示「云端 Prompt 模板库」面板 | `brand === null` 时保持原版提示词设置 |
| `backend/internal/modelcatalog/admission.go` | `yundashi.IsUtokenOnly()` 下放行内置托管渠道 `beeftv` | 未激活时保持原版校验 |
| `web/src/services/api/web-search.ts` | 联网搜索默认提示读 `brand.productName` | 默认回退 `"BeefTV"` |
| `web/src/components/account-settings/account-builtin-plugins.tsx` | `customChannelsEnabled === false` 时隐藏第三方渠道插件并替换描述中的 `BeefTV` | 默认 `true` / 回退 `"BeefTV"` |
| `web/src/components/channel-headers-editor.tsx` | `hideUpstreamLinks` 为真时隐藏上游 GitHub User-Agent 提示 | 默认 `false`，保留原提示 |
| `plugin-packages/beeftv-plugin-market/client/index.js` | 市场卡片描述中的 `BeefTV` 动态读 `__YUNCANVAS_BRAND__.productName` | 无契约时回退 `"BeefTV"` |
| `backend/internal/handler/appearance.go` | `/api/public/appearance` 品牌契约激活时替换产品名与 Logo | 未激活时返回原版外观配置 |
| `backend/internal/handler/plugin.go` | `/api/plugins` 在 `yundashi.IsUtokenOnly()` 下过滤第三方渠道 protocol 插件 | 未激活时返回完整插件列表 |
| `backend/internal/beeftv/topup.go` | `TopUpCheckoutResult` 透传 `checkoutUrl` 字段供前端兜底跳转；余额刷新失败/响应缺失可信余额时保留本地缓存余额且不覆盖落盘（`normalizeRemoteBalance` / `RefreshBalance`）；支持全积分模式 `points >= 0`（含 0 积分）正常刷新为 `BalanceZero`/`BalanceAvailable`，不再把 0 积分账号误报 502 | 字段为空时保持原行为；上游未携带 `points` 时按原逻辑校验 `balance_cny` / `quota` |
| `backend/internal/beeftv/topup_test.go` | 覆盖 `normalizeRemoteBalance` 回退语义、刷新失败保留缓存余额及 `TestRefreshBalanceAcceptsZeroPointsWithoutBalanceCNY` 0 积分正常刷新单测 | 仅新增测试，不改产品行为 |
| `web/src/services/api/request.ts` | 按路径分级超时：`POST /tasks` 30s、`/yundashi/director/*` 与 `/ops/generation.estimate` 120s，其余沿用原默认超时 | 未匹配路径仍走 `apiClient` 原 4s 默认超时 |
| `web/src/lib/canvas/canvas-batch-download.ts` | 对象 URL 回收延迟从 1s 提高到 60s，避免批量下载被浏览器取消 | 仅调整回收延迟常量，下载逻辑不变 |
| `backend/internal/beeftv/media.go` | `MediaTaskMissingError.Error()` 在契约激活时使用 `yundashi.ProductName()` 替代硬编码品牌名；`Execute`/`Resubmit`/`Query` 响应上限由 `4<<20` 提升至 `historicalReceiptLimit`（64MB）以支持大尺寸 Base64 生图响应 | 未激活时回退 `"BeefTV 查不到这个编号的提交记录"`；仅放宽 JSON 控制响应上限，行为兼容 |
| `backend/internal/beeftv/media_result.go` | `Result()` 当 `output.Metadata["b64_json"]` 非空时跳过 `validURLContext(output.URL)`，直接走原生 `b64_json` 解码落盘（消除无意义占位 URL 与 DNS 依赖） | 纯外链场景（`b64_json` 为空）仍完整执行 `validURLContext` 公网 HTTPS 校验 |
| `web/src/services/api/beeftv-connection.ts` | `BeefTVTopUpCheckoutResult` 增加可选 `checkoutUrl` 类型 | 可选字段，向后兼容 |
| `web/src/lib/assistant-model.ts` | 助手默认模型与品牌兼容适配 | 无契约时保持原版模型选择 |
| `web/src/stores/use-appearance-store.ts` | 初始化时优先读取 `__YUNCANVAS_BRAND__` 防止页面首屏品牌闪烁 | 无契约时回退默认 `"BeefTV"` |
| `backend/cmd/desktop/app.go` | `startup`/`shutdown` 注册与清理 `yundashi.RegisterDesktopQuitHook` 以支持桌面端更新重启 | 无契约时不触发云大师更新退出 |
| `backend/internal/beeftv/origin_yundashi_test.go` | 云大师托管 Origin 放行单测 | 仅测试文件，不影响运行时 |
| `backend/go.sum` | 配合 `backend/go.mod` 本地 `replace github.com/wailsapp/go-webview2` 同步移除旧版条目 | 仅依赖校验文件，无 `replace` 时由 `go mod tidy` 恢复 |
| `backend/internal/modelcatalog/admission_yundashi_test.go` | `IsUtokenOnly()` 渠道准入单测 | 仅测试文件，不影响运行时 |
| `web/public/loading-logo.svg` | 云大师首屏加载 SVG 资源 | 未激活时不使用 |
| `backend/internal/desktopstorage/location.go` | 默认存储根目录 `DefaultRoot` 支持 `yundashi.DataDirName()` 隔离 | 返回空串时回退 `"BeefTV"` |
| `backend/cmd/desktop/auto_download.go` | 自动下载默认子目录支持 `yundashi.DataDirName()` 隔离 | 返回空串时回退 `"BeefTV"` |
| `backend/cmd/desktop/crash_resilience.go` | 崩溃诊断包文件名前缀支持 `yundashi.AppSlug()` 隔离 | 返回空串时保留 `"beeftv-"` |
| `backend/cmd/desktop/main.go` | Wails 原生窗口标题支持 `yundashi.ProductName()` | 返回空串时回退 `"BeefTV"` |
| `web/src/components/layout/workspace-sidebar-update.tsx` | 品牌态隐藏上游禁用更新按钮（由 `YundashiUpdateBadge` 接管） | 无契约时保持原版更新按钮 |
| `web/src/components/model-provider-menu.tsx` | 未选过供应商或已选供应商不存在时，合成「全部供应商」分组（`groups.flatMap`），并在弹层顶部提供该选项；`groups.length > 1` 时才出现 | 单供应商或已显式选过供应商时行为不变；供应商偏好按原 `rememberModelProvider` 通道存储 |
| `web/src/pages/canvas/canvas-generation-orchestration.ts` | `resolveVideoEditNodeDraft` 的候选模型改用 `selectableModelsByCapability(..., "video")` 白名单过滤，兜底取目录内首个可用视频模型 | 候选仍在目录内时结果与原逻辑一致；仅剔除已下线/停用渠道的旧模型 |
| `web/src/pages/canvas/canvas-generation-retry-plan.ts` | 收紧 `resolveRetrySubmissionContext` 复用旧 `taskClientOperationId` 的条件，仅在 `submitting`/`unknown` 时复用，`rejected` 强制生成新 ID | 仅修复 `rejected` 状态重试 409 幂等冲突，不影响正常提交与查询 |
| `web/src/pages/canvas/canvas-generation-retry-plan.test.ts` | `resolveRetrySubmissionContext` 幂等键复用/刷新单测 | 仅测试文件，不影响运行时 |
| `web/src/lib/canvas/canvas-project-generation.ts` | `runCanvasGenerationTaskToConsumer` 在 HTTP `409` 幂等冲突时清理节点 metadata 上残留的 `taskClientOperationId` | 非 `409` 错误行为完全不变 |
| `web/src/pages/assets/assets-grid-cards.tsx` | 个人资产库图片卡片操作区挂载 `<SyncToCloudAssetButton />` | 仅在 `brand` 激活且 `asset.kind === "image"` 时渲染，无品牌契约返回 `null` |
| `web/src/pages/assets/assets-generation-history.tsx` | 生成历史库图片卡片悬停操作栏挂载 `<SyncToCloudAssetButton />` | 仅在 `brand` 激活且 `asset.kind === "image"` 时渲染，无品牌契约返回 `null` |
| `web/src/lib/canvas/canvas-image-history-tasks.ts` | 跳过已删除资产的历史任务并兜底解析异常，同时扩展 `canBackfillNodeHistoryFromTasks`/`historyItemsFromTask` 支持 `Video` 节点成功视频任务回填 | 纯防御性容错与视频历史聚合扩展，图片逻辑不变 |
| `web/test/canvas-image-history.test.tsx` | 已删除资产与异常解析兜底单测 | 仅测试文件，不影响运行时 |
| `web/src/components/canvas/canvas-context-menu.tsx` | 图片节点右键菜单挂载「存入云端素材库」与「提交方舟审核」 | 仅在 `brand` 激活且存在图片内容时渲染，无品牌契约完全不渲染 |
| `web/src/services/api/task-center.ts` | 为 `queryGenerationTask` 与 `listGenerationTasks` 显式设置 15s 超时，并将 `waitForGenerationTask` 连续失败容忍上限从 5 次放宽至 15 次 | 防止 4s 默认超时与瞬时抖动导致轮询提前中断、画布节点卡死在生成中 |
| `backend/internal/generation/managed_video_media.go` | `image_to_video` 解析出首帧/尾帧角色时无条件将 `aspect_ratio` 设为 `adaptive` | 防止历史快照未携带 `TaskTypeConstraints` 时透传 `16:9` 触发 `InvalidParameter.TaskTypeConstraint` |
| `backend/internal/generation/managed_video_capability_test.go` | 补充首尾帧模式下强制归一化 `aspect_ratio=adaptive` 的单测 | 仅测试文件，不影响运行时 |
| `web/src/components/video-settings-panel.tsx` | 切换到首帧或首尾帧模式时同步将 `config.size` 回写为 `adaptive` | 保证前端配置与受约束模式一致 |
| `web/src/pages/canvas/use-canvas-generation.ts` | 挂载 Layer 1 `useCanvasLoadingNodeReconciler` 自动对账恢复 `loading` 节点 | 仅存在 `loading` 节点时触发，无空闲开销 |
| `web/src/lib/canvas/canvas-generation-layout.ts` | `canGenerateMediaInPlace` 仅空占位节点或显式 `replace-node` 才原地替换，已有图片节点再生成默认新建节点 | 避免再生成或批量生成原地覆盖旧图 |
| `web/test/canvas-generation-layout.test.ts` | 同步更新已有图片节点再生成默认新建节点的单测断言 | 仅测试文件，不影响运行时 |
| `web/src/pages/settings/model-default-grid.tsx` | 隐藏「默认音频模型」行 | 当前版本暂不支持独立音频模型，保留底层配置兼容 |
| `web/src/pages/settings/channel-model-settings.tsx` | 移除渠道模型能力分段选择器中的「音频」选项，历史 `audio` 值回退显示为 `text` | 同上 |
| `web/src/components/model-protocol-picker.tsx` | 在 `CapabilityCardPicker` 中过滤「音频」能力卡片 | 同上 |
| `web/src/services/task-reference-progress.ts` | 新增 `dismissTaskReferenceProgress` 与 `reconcileActiveTaskReferenceProgress` 清理上传参考素材进度遮罩 | 防止任务结束离开活跃列表后遮罩永久残留 |
| `web/src/pages/canvas/use-canvas-active-tasks.ts` | 活跃任务列表刷新时同步调用 `reconcileActiveTaskReferenceProgress` | 从源头清理已不在活跃列表中的旧进度遮罩 |
| `web/src/lib/canvas/canvas-generation-config.ts` | `buildGenerationConfig` 清理目标模型不支持的布尔视频能力参数（`generateAudio`/`watermark`/`draft`/`returnLastFrame`） | 防止跨模型切换时旧布尔残留透传到不支持的模型触发 400 |
| `web/src/lib/canvas/canvas-generation-title.ts` | `buildImageGenerationNodeTitle` 优先继承源节点自定义标题，仅默认标题/空白时回退提示词前 32 字 | 避免再生成新建图片节点丢失源节点自定义命名 |
| `web/src/lib/model-capabilities-video.ts` | `isSeedance2Family` 对 `openai-videos` 协议同步开启 `generateAudio: { supported: true, default: true }` 与 `watermark: { supported: true, default: false }` | 恢复桌面端 Seedance 2.x 的「生成声音」（默认开）与「添加水印」开关 |
| `web/test/canvas-media-download.test.ts` | 普通节点标题断言改用类型默认标题「图片」 | 对齐自定义标题继承行为，仅测试文件 |
| `backend/internal/generation/managed_video_test.go` | 新增 `TestApplyManagedVideoTaskTypeConstraintsSeedance20Vs25` 断言 `2.0-mini` 保留自定义比例、`2.5` 强制 `adaptive` | 仅测试文件，验证首尾帧比例收窄逻辑 |
| `web/src/components/canvas/canvas-folder-card.tsx` | `saveTitle` 调用 `patchCanvasDocument` 立即持久化 `/projects` 行内重命名到后端 | 修复 `/projects` 画布卡片行内改名刷新/重启后丢失 |
| `web/src/components/layout/beeftv-connection-provider.tsx` | 首次挂载检测到已连接时触发一次 `getBeefTVConnection({ refresh: true })`；放宽 `applyBalanceCnyIfCurrent`（`resolveAppliedBalanceState`）兼容整数积分与空 `balanceCny`；监听 `yundashi:session-expired` 联动刷新退出；已连接但本地模型数为 0 时防抖触发目录自愈同步 | 仅放宽输入解析与 0 模型自愈同步，兼容传统 `"0.00"` 人民币格式 |
| `backend/internal/skills/market_discovery.go` | 修复 `MarketSearch` 合并内置与远程技能时的分页偏移切片逻辑 | 防止第 2 页跳过远程前 5 条技能 |
| `web/src/services/api/request.ts` | 新增 `POST /skills/market/install` 60s 请求超时白名单 | 避免下载安装远程技能包触发默认 4s 超时 |
| `web/src/lib/generation-error-classifiers.ts` | 优先将 `auth_expired`/`revoked`/`连接已失效` 归类为 `auth`，品牌态文案去 API Key 措辞 | 修复 401/连接失效误报「模型不接受当前参数」 |
| `web/src/components/generation/generation-failure-notice.tsx` | 挂载 `<YundashiReloginAction />` | 报错卡在品牌态 `auth` 错误下提供一键「重新登录」 |
| `web/test/settings-assistant-model-row.test.tsx` | 更新默认模型行断言，确认「默认音频模型」行不再渲染 | 仅测试文件，不影响运行时 |
| `plugin-packages/beeftv-plugin-market/client/index.js` | 市场卡片/详情/安装确认的作者、描述、仓库链接与标签做品牌与上游兜底（读取 `__YUNCANVAS_BRAND__`，过滤 `beeftv-plugin` 标签与上游仓库地址） | 无品牌契约时回退「当前应用」「未提供」，正常数据行为不变 |
| `web/src/pages/plugins/plugin-documentation-modals.tsx` | 上传提示移除可见 `.beeftv-plugin` 字样（保留 `accept`），风险提示读品牌名；插件详情作者/描述补兜底并清洗上游品牌 | 无品牌契约时回退「当前应用」「未提供」「暂无简介」 |
| `web/src/pages/plugins/plugin-install-confirm-modal.tsx` | 包名占位符改为中性示例 `my-plugin-package` | 仅占位符文案 |
| `web/src/pages/settings/reference-storage-pane.tsx` | 存储桶占位符改为中性示例 `my-media-bucket` | 仅占位符文案 |
| `web/src/services/api/network-proxy.ts` | 代理提示域名示例改为当前服务域名/模型地址（保留品牌名由 overlay 改写） | 仅提示文案 |
| `web/src/pages/agents/index.tsx` | MCP 标题与安装不完整提示的品牌兜底由 `"BeefTV"` 改为「当前应用」 | 仅无品牌契约时的兜底文案 |
| `web/src/components/layout/workspace-sidebar-nav.tsx` | 侧栏「MCP」入口品牌兜底改为「当前应用」 | 仅无品牌契约时的兜底文案 |
| `web/src/pages/canvas/canvas-assistant-sidebar.tsx` | 助手标题品牌兜底改为「当前应用」 | 仅无品牌契约时的兜底文案 |
| `web/src/stores/use-appearance-store.ts` | `brandStudioLabel` 移除硬编码 `"BEEF CREATIVE STUDIO"`，统一由 `brandSlug` 大写生成 | 默认外观标签变为 slug 大写（`BEEFTV`），无品牌泄漏 |
| `web/src/stores/use-user-store.ts` | `DesktopBrand` 类型补充可选 `slug?: string` | 仅类型字段，运行时无行为变化 |
| `web/src/services/desktop-media-save.ts` | 新增 `fallbackDiagnosticFileName()`，诊断包默认文件名按 `__YUNCANVAS_BRAND__.slug` 生成，无契约回退 `diagnostics.zip` | 不再硬编码 `beeftv-diagnostics.zip` |
| `web/src/services/diagnostics/diagnostics-api.ts` | 响应缺少 `content-disposition` 时使用 `fallbackDiagnosticFileName()` | 同上 |
| `web/src/lib/generation-error.ts` | 排查信息与执行证据输出 `model` 时剥离 `^beeftv::` 托管前缀 | 仅影响展示字段，不改原始证据 |
| `backend/internal/generation/diagnostics.go` | 新增 `StripManagedModelPrefix`，`SanitizeTaskDiagnostics` 的 `model` 剥离 `^beeftv::` | 同上 |
| `backend/internal/diagnostics/ports.go` | 默认品牌改读 `yundashi.ProductName()`/`AppSlug()`，新增 `resolveBrand` 对上游默认值兜底覆盖 | 无契约时保持 `BeefTV/beeftv`，有契约时使用品牌值 |
| `backend/internal/diagnostics/service.go` | 默认 brand 改用 `staticBrand{}`，导出时经 `resolveBrand` 解析 | 同上 |
| `backend/internal/diagnostics/startup_bundle.go` | 启动诊断包默认 brand 改用 `staticBrand{}`，导出时经 `resolveBrand` 解析 | 同上 |
| `backend/internal/diagnostics/redaction.go` | `sanitizeTask`/`sanitizeAPICall` 输出的模型字段剥离 `^beeftv::` | 仅展示字段脱敏 |
| `backend/cmd/desktop/startup_diagnostics.go` | 新增 `diagnosticStem()` 按 `yundashi.AppSlug()` 生成诊断包前缀，无契约回退 `beeftv` | 不再硬编码 `beeftv-diagnostics` |
| `backend/cmd/desktop/boot_state.go` | 启动诊断目录/文件名改用 `diagnosticStem()` | 同上 |
| `web/src/pages/canvas/canvas-project-top-bar.tsx` | 顶栏右侧工具簇挂载 Layer 1 `<YundashiPointsBadge />`（收敛积分超市、开通会员/等级与总积分悬停面板） | 无品牌契约或未登录时 `<YundashiPointsBadge />` 返回 `null`，不影响原版顶栏 |
| `web/src/pages/canvas/use-canvas-node-operations.ts` | 分镜组创建放宽为允许空 `Image` 节点参与，不足 2 个图片节点时明确提示 | 对齐 LibTV 空镜头分镜组体验 |
| `web/src/lib/canvas/canvas-node-metadata-contract.ts` | 从 `UPLOAD_REPLACEMENT_RESET_KEYS` 移除 `prompt`/`model`/`references`/模型参数键，手动替换图片时原地保留提示词、参数与引用 | 修复手动上传替换图片丢失提示词与引用 |
| `web/src/lib/canvas/canvas-file-upload.ts` | 替换占位阶段不再显式清空 `metadata.size`，并通过 Layer 1 `resolveReplacedMediaMetadata` 在替换生成/带参考节点时保留 `nodeRole: "generator"`，避免 `resultOrigin: "upload"` 导致提示词栏、参考图与输入端口被隐藏 | 保留原节点生图分辨率与提示词/参考图可见性；纯上传静态素材节点仍保持 `nodeRole: "result"` |
| `web/test/canvas-image-upload.test.tsx` | 同步更新替换元数据单测断言，对齐保留提示词/模型参数/引用的新语义 | 与新契约保持一致 |
| `web/src/components/canvas/canvas-node.tsx` | 紧邻 `CanvasImageCropEditor` 挂载 Layer 1 `<YundashiGridSplitOverlay />` | 未激活时返回 `null`，0 副作用 |
| `web/src/pages/canvas/canvas-project-overlays.tsx` | 宫格切分选择器改入交互式可调宫格编辑态，并与裁切态互斥 | 保留原有选行列交互，升级为所见即所得裁切 |
| `web/src/pages/canvas/use-canvas-image-tools.ts` | `splitImageNode` 支持自定义百分比分割线、选区掩码及「发送到画布 / 创建分镜组 / 高清放大」三动作 | 未传自定义分割线时完全兼容原均分切分 |
| `backend/internal/asset/library_canvas_guard.go` | `CanvasMediaReferences` 放宽至同时保护 `video` 节点 `imageHistory` 及其 `poster` 封面资源防 GC 误删 | 向下兼容已有 `image` 历史防删逻辑 |
| `backend/internal/asset/image_history_gc_test.go` | 补充视频历史与封面防 GC 回归单测 `TestCanvasVideoHistoryAndPosterRetainedByGC`、无主清理保留 `poster-only` 封面单测 `TestDetachedCleanupRetainsPosterOnlyHistoryResource` 及 `maskStorageKey` 防误删单测 `TestDetachedCleanupRetainsMaskStorageKeyResource` | 纯单测补充 |
| `backend/internal/canvas/image_history.go` | 允许 `video` 节点归档进 `imageHistory` 并透传 `poster`/`duration`/`durationMs`/`mediaType` | 图片节点历史逻辑完全不变 |
| `backend/internal/canvas/task_bind.go` | `applyGenerationBindMetadata` 将视频节点纳入 `imageHistory` 归档范围 | 图片节点逻辑不变 |
| `web/src/types/canvas.ts` | `CanvasImageHistoryItem` 补充可选字段 `poster`/`duration`/`mediaType` | 纯可选类型扩展 |
| `web/src/components/canvas/canvas-node-action-context.ts` | 补充可选 `appendNode` / `attachReferenceFiles` / `attachReferenceAssets` 回调 | 无 Provider 时降级 no-op |
| `web/src/pages/canvas/use-canvas-project-media-and-selection.ts` | 注入 `appendNode` 与 Composer 参考图本地上传/资产库零上传建节点连线回调 | 只读态为 `undefined` |
| `web/src/components/canvas/canvas-node-prompt-sections.tsx` | 在 `CanvasNodePromptComposerHeader` 仅展开态（`expanded`）挂载 `<YundashiComposerUploadMenu />`（避免与内联态重复） | 音频/文本节点与只读态不渲染 |
| `web/src/lib/canvas/canvas-generation-layout.ts` | `canGenerateMediaInPlace` 统一图片与视频节点默认原地重生成（不再裂变新节点，旧图/旧视频自动进右上角历史） | 显式声明 `generationResultPlacement: "new-version"` 时仍新建节点 |
| `web/src/pages/canvas/canvas-media-generation-executors.ts` | 视频节点原地重生成前通过 `resolveNodeMediaHistory` 归档旧视频至 `imageHistory` | 与图片节点历史归档行为一致 |
| `web/src/components/canvas/canvas-connections.tsx` | 重构激活态/生成态连线为 `pathLength="100"` 归一化三层彗星流光（总周期 `140`，`glow 32 108` / `beam 22 118` / `core 10 130`，每条线同一时刻最多 1 道流光），适配暗/浅双主题冰银极光雾蓝配色、端口微光点与 FNV-1a 相位错拍 | 未激活边保持低对比度静态细线；0 `feGaussianBlur` / 0 `drop-shadow` |
| `web/src/styles/globals/canvas/canvas-node-inspector.css` | 移除 `data-canvas-editor-panel-open` 对连线脉冲动画的误杀；新增总周期 `140` 头部对齐三层彗星流光动画（常态 `1.1s` / 生成态 `0.65s`），保留平移缩放期自动暂停隐藏与 `prefers-reduced-motion` / `.no-motion` 保护 | 严格保留 60fps 交互期防线 |
| `web/test/canvas-image-history.test.tsx` | 更新手动上传替换单测断言，对齐「上传替换自动归档旧图与新图进 `imageHistory`、不再写入 `imageHistoryResetAt`」契约 | 纯单测对齐 |
| `web/src/components/model-picker.tsx` | 模型选项右侧同行挂载 Layer 1 `<YundashiModelRateBadge />`（与勾选图标同行右对齐，左侧模型名截断不换行）展示 `1x` 及优惠倍率 | 无品牌契约、未登录或非 PLAVO 自定义渠道模型时返回 `null` |
| `web/src/components/canvas/canvas-node-prompt-panel-controls.tsx` | 提交按钮旁挂载 Layer 1 `<YundashiGenerationCostBadge />` 实时防抖展示预计积分与积分不足补分入口；模型切换回调改用 Layer 1 `composeComposerModelSwitchPatch` 统一 ID 规范化与尺寸/比例/分辨率安全迁移，避免来回切换后底栏尺寸设置消失 | 无品牌契约、未登录或暂未定价时返回 `null`；`composeComposerModelSwitchPatch` 仅依赖现有模型目录能力，非云大师渠道同样生效 |
| `web/src/components/canvas/canvas-node-mask-edit-dialog.tsx` | 局部重绘弹窗模型切换改用 Layer 1 `composeComposerImageSwitchParams` 统一解析目标模型尺寸/质量默认值，目标模型 `parameter: "none"` 时写入 `auto` 而非 `1:1` 脏值 | 仅替换模型切换参数解析入口，不改弹窗交互与提交载荷结构 |
| `web/src/lib/generation-error-classifiers.ts` | 补充 v1.2.0 计费错误码映射（`insufficient_points`/`rule_pending`/`price_unavailable`/`model_forbidden`/`request_conflict`/`credential_removed`）、纯文本「可用积分不足」与裸 HTTP `402` 归类 `quota_user`，以及品牌态 `quota_user` 积分不足文案 | 无品牌契约时保持上游原版文案 |
| `web/src/hooks/use-external-mcp-activity-toast.ts` | 品牌态（全积分）下隐藏外部 MCP 通知中的 `约 ¥...` 人民币估算后缀 | 无品牌契约时原样展示 `约 ¥...` |
| `backend/internal/generation/provider_error.go` | 新增 `applyPointsFailureCopy`，对 `insufficient_points` / `可用积分不足` / `price_unavailable` / `rule_pending` 保留明确中文积分提示，避免被 `CategoryQuotaUnknown` 覆写为通用渠道账单文案 | 仅在命中积分错误码或「可用积分不足」文案时生效，原版 BeefTV 错误分类完全不变 |
| `backend/internal/generation/provider_error_extract.go` | 在 `managedCodeCategories` 补充 `insufficient_points` / `price_unavailable` / `rule_pending` 映射 | 纯增量错误码映射，不影响原有错误码 |
| `backend/internal/generation/provider_error_rules.go` | `classifyTextMessage` 与 `matchPersistedCategory` 识别 `insufficient_points` / `可用积分不足` 归类为 `CategoryQuotaUser` | 纯增量匹配，不影响原有余额/额度分类 |
| `backend/internal/generation/points_failure_test.go` | 补充 402/422 积分计费错误与纯文本「可用积分不足」文案透传回归单测 | 仅测试文件 |
| `backend/internal/repository/video_recovery.go` | 新增 `IsDefiniteRejectionErrorCode`；`FailedVideosForRecovery` 排除 `dispatch_state IN ('not_sent', 'rejected_no_job')` 及无上游任务 ID 的确定性 4xx 拒单（`permission`/`auth`/`quota_user`/`invalid_request` 等），防止 402/403 进入 20 秒后台僵尸轮询 | 仅过滤提交阶段确定拒单且未创建上游任务的记录，不影响 `accepted` / `submission_unknown` 正常恢复 |
| `backend/internal/repository/repository_tasks.go` | `UpdateTaskTerminalState` 对确定性 4xx 拒单（且无 `provider_request_id` 与 BeefTV 结算状态）直接写入 `recovery_outcome = 'no_result'` 并清空 `next_poll_at` | 已有上游任务 ID 或结算状态的任务保持原逻辑不变 |
| `backend/internal/mediaattempt/managed_resubmit.go` | `ResolveMissingManagedSubmission` 遇到上游 404 且 `dispatch_state` 为 `rejected_no_job`/`not_sent` 或无上游 ID 的确定性 4xx 拒单（兼容老包升级脏行）时立即返回 `RecoveryNoResult` 终态收敛，熔断后续轮询 | 不影响正常 `submission_unknown` / `accepted` 在途任务的等待与手动补交 |
| `backend/internal/mediaattempt/managed_media.go` | `ClassifyFailedVideoQueryOutcome` 对无上游 ID 的确定性 4xx 拒单遇到 `MediaTaskMissingError` 直接返回 `RecoveryNoResult` | 仅针对确定性拒单脏行兜底，不影响正常在途任务 |
| `backend/internal/task/video_recovery_and_catalog.go` | `RecoverFailedVideo` 与 `RecordMissingVideoReceiptOutcome` 对老包升级残留的确定性 4xx 拒单脏行在首次扫描即收敛为 `RecoveryNoResult` 并清空 `next_poll_at`，不发起上游查询 | 不影响有 `provider_request_id` 或待结算任务的正常恢复 |
| `backend/internal/mediaattempt/managed_resubmit_points_test.go` | 补充 402/403 拒单源头收敛、不进入视频恢复轮询、上游 404 熔断及老包升级脏行首次收敛回归单测 | 仅测试文件 |
| `backend/internal/assets/references.go` | `isResourceLocatorField` 纳入 `"poster"` 与 `"maskStorageKey"`，保护视频节点 `imageHistory[].poster` 封面与局部编辑蒙版资源不被后台无主 GC 清理误删 | 纯增量引用字段，不影响其他资源清理 |
| `backend/internal/handler/beeftv_connection.go` | `GET /api/beeftv/connection` 检测到本地 `yundashi.ActiveSessionExpired()` 时自动触发一次 `RefreshBalance` 同步退出，避免返回陈旧 `state: "connected"` | 无契约时 `ActiveSessionExpired()` 恒为 `false`，零影响 |
| `web/src/pages/canvas/use-canvas-upload.ts` | `createFileNode` 在 `replaceId` 替换已有节点时传 `selectInsertedNode(id, "preserve")`，避免强制关闭当前打开的提示词面板 | 新建上传节点（无 `replaceId`）仍保持 `"close"` |
| `web/src/pages/canvas/use-canvas-upload-dnd.ts` | `handleImportUrl` 替换已有节点时调用 Layer 1 `resolveReplacedMediaMetadata(..., "imported", ...)` 并保留打开的提示词面板 | 新建在线素材节点行为完全不变 |
| `web/src/lib/canvas/canvas-generation-task-sync.ts` | `buildGenerationTaskNodeResult` 视频成功结算分支调用 Layer 1 `archiveVideoOnGenerationSuccess` 将新旧视频归档进 `metadata.imageHistory` | 仅增量写入 `imageHistory`，不影响视频节点原有渲染与元数据 |
| `web/src/components/canvas/canvas-node-history-stack.tsx` | `CanvasHistoryRestoreAction` 放宽支持 `Video` 节点失败卡片展示「恢复上一版视频」按钮 | 图片节点行为与文案完全不变 |
| `web/src/pages/canvas/use-canvas-node-editor.ts` | `restorePreviousNodeHistoryImage` 对 `Video` 节点调用 Layer 1 `restorePreviousMediaHistoryNode` 一键退出失败态并恢复上一版视频 | 图片节点分支完全不变 |
| `web/src/components/canvas/canvas-image-toolbar-tools.tsx` | 图片节点设置菜单将「替换图片」细分为「替换本地图片」与「从素材库替换」（调用 Layer 1 `openYundashiAssetReplacePicker`） | 保持原本地替换逻辑不变 |
| `web/src/components/canvas/canvas-video-toolbar-tools.ts` | `resolveMediaNodeSettingsTools` 在图片模式下同时暴露 `replace` 与 `replaceFromLibrary` | 视频模式完全不变 |
| `web/src/components/canvas/canvas-context-menu.tsx` | 图片节点右键菜单补充「替换本地图片」与「从素材库替换」双入口 | 仅对单选图片节点展示 |
| `web/src/pages/canvas/canvas-project-overlays.tsx` | 挂载 Layer 1 `<YundashiAssetReplaceModal />` 处理素材库单选替换图片与历史/提示词保留 | 只读态自动禁用 |
| `web/src/lib/canvas/canvas-image-history.ts` | `resolveCanvasNodeImageHistory` 将任务回填项追加在已有顺序之后再按严格不同时间戳排序（避免同时间戳倒置）；`planPrimaryImageHistorySwitch` 清理 `taskCreatedAt` 并精确同步 `taskCompletedAt` | 保持既有历史去重与上限裁剪逻辑不变 |
| `web/src/pages/canvas/use-canvas-history.ts` | 撤销前先落盘 180ms 防抖内的待提交编辑；`applyingHistoryRef` 期间将 `lastHistoryRef` 对齐到 `stampCanvasNodeChanges` 后的节点快照防止撤销本身被误记为新编辑清空 `future`；补丁进出栈通过 Layer 1 `cloneCanvasNodeHistoryFields` 深拷贝历史数组 | 仅加固撤销/重做栈隔离与一致性，不改变外部 API |

## 构建期由 Layer 1 overlay 接管的文件（不占 Layer 2 配额）

以下文件在 `yuncanvas-shell/scripts/brand-overlay.mjs` 的 `applyWebOverlay` / `applyOverlay` 阶段被临时覆写，构建结束（或 `yuncanvas:restore`）后按 `manifest.json` 原样还原，仓库内源文件始终保持上游状态，因此**不登记为 Layer 2 改动、不计入 59 个文件的上限**。

| 文件 | 接管方式 | 原因 |
| :--- | :--- | :--- |
| `web/src/components/layout/app-changelog.zh.ts` | 用 `yuncanvas-shell/catalog/app-changelog.zh.ts` 整体替换 | 应用内「更新日志」只展示云大师画布 v1.0.0 的真实功能，去掉上游 v2.6.2 及历史条目 |
| `scripts/distribution-notices.mjs` | 用 `yuncanvas-shell/catalog/distribution-notices.mjs` 替换（品牌名/源码包前缀由占位符注入） | 「第三方许可与源码」页不再出现上游品牌名与上游仓库发行页链接；许可证清单与 FFmpeg 校验逻辑不变 |
| `web/src/**/*.{ts,tsx}` 中的上游算力文案 | 短语级替换（`WEB_COPY_PHRASES`，仅匹配含中文的整句，不命中标识符） | 清理「BeefTV 官方算力」等仍硬编码在 UI 文案里的上游品牌名 |
| `VERSION` | 写入 `runtime.appVersion`（唯一版本来源） | 让 `__APP_VERSION__`、`VITE_APP_VERSION` 与 `distributionNotices` 统一显示品牌版本（当前 1.0.3），而不是上游 2.6.2 |
| `backend/internal/agentconnect/{launch,manager,skill}.go`、`backend/internal/handler/agent_clients.go` | `applyMcpOverlay` 按 `profile.mcp` 精确覆写 MCP server 键名、CLI 文件名、技能名与 `DATA_DIR/CLIENT_ID/CLIENT_TOKEN(_FILE)` 环境变量的**写侧**；同时注入旧 server 键与旧技能目录的清理逻辑，避免老机器双 server / 双技能 | restore 后源文件 100% 回到上游；profile 未声明 `mcp` 段时整段跳过，行为与上游完全一致 |
| `backend/cmd/beeftv/{main,mcp_gateway,plugin_dev}.go` | `initialize.serverInfo.Name`、`<serverName>.discover` / `<serverName>.call`、工具 description、CLI usage/错误提示；新增 `envFirst()` 让所有 env **读侧**新前缀优先、旧 `BEEFTV_*` 兜底 | 同上；`beeftv.plugin/v2`、`.beeftv-plugin`、`.beeftv` 目录名、`beeftv.cn` 由豁免表保护，不改真实协议与域名 |
| `backend/internal/agentguide/**`（含 `skilldata/*` 目录改名） | 技能公开名与 embed 目录名统一切成 `<skillPrefix>-*`，正文品牌与示例命令同步改写 | 目录改名记录在 `backup/renames.json`，`restoreOverlay()` 逆序还原 |
| `plugins/beeftv-skills/**`（`skills/*` 目录改名 + `plugin.json` / `mcp*.json` / `README.md`） | 技能插件包 server 键、插件名、作者、描述与文档文案 | 同上；`https://beeftv.cn` 托管地址保持不变 |
| `plugins/deepseek-harness/{connection,runtime,host}.js` | 内置助手的 `serverName`、`mcp__<serverName>__` 工具前缀与正则、三个连接 env | 同上；`/beeftv/app/` 内部路由与 `BEEFTV_PROVISION_CANCELLED` 错误码豁免 |
| `web/src/pages/agents/agent-client-presentation.ts`、`scripts/smoke-packaged-cli.py` | 一键接入提示里的 server 名、发布 smoke 的 `initialize` 断言 | 同上 |
| `backend/internal/operations/{external_guardrail,generation_submit,ops}.go` | 错误文案里的可执行指令 `beeftv approve` → `<cliName> approve`（大写品牌名由 source sweep 统一替换） | 这些文案经 `/ops` 被 `<serverName>.discover` 原样返回；CLI 改名后旧指令会让 Agent 执行失败 |
| `backend/internal/operations/skill.go`、`backend/internal/skills/script_runner.go` | 技能脚本输出目录 env：写侧双写旧 `BEEFTV_OUTPUT_DIR` + `<envPrefix>_OUTPUT_DIR`，参数描述切新名 | 老脚本仍能读到旧名，MCP 参数 schema 不再泄露旧品牌 |

门禁：`run.mjs` 在 `wails build` 之后执行 `verifyDistBranding()`，`web/dist` 里若仍有上游算力文案会直接失败，避免上游改措辞后短语替换静默失效；紧接着执行 `mcp-brand-gate.mjs`，在 overlay 生效期间编译 `<cliName>`，用 stdio 实测 `mcp serve` 的 `serverInfo`（name + version）、`tools/list`、`resources/list`、`agent.guide`、`<serverName>.discover`（目录/分类/关键词三路，文案取自真实操作注册表）与 `canvas.digest`（真实 `creativebible.FormatDigest` 输出），以及 `<envPrefix>_*` / `BEEFTV_*` 双读（可用 `--skip-mcp-gate` 跳过）。

MCP 覆写的每条替换都带「必须命中」校验：上游改了措辞会让构建直接失败，而不是静默留下旧品牌。旧的 MCP identifier 全部集中在 `profile.mcp`，白牌分支（如 `uyaogui`）只改 profile，不再改源码、也不占 Layer 2 配额。
