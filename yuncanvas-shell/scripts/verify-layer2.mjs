#!/usr/bin/env node
import { execFileSync, spawnSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { resolve, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(__dirname, '../..')

// Layer 2 upstream file modification quota (max added + deleted lines per file).
// Keep every hook minimal and 100% fallback-safe when yuncanvas-runtime.json is absent.
// 删除上游的账户/钱包入口按钮（跳 token 域名的死链）会让 del 计数上升，相关文件与测试的 del 额度已按实际值上调。
const QUOTA = {
  'backend/internal/runtimeinfo/runtimeinfo.go': { add: 6, del: 2 },
  'backend/internal/runtimeinfo/path_windows.go': { add: 6, del: 2 },
  'backend/internal/channelurl/channelurl.go': { add: 25, del: 2 },
  'backend/internal/beeftv/origin.go': { add: 23, del: 4 },
  'backend/internal/beeftv/service.go': { add: 15, del: 0 },
  'backend/internal/modelcatalog/admission.go': { add: 8, del: 0 },
  'backend/internal/bootstrap/runtime.go': { add: 21, del: 0 },
  'backend/internal/platform/feature_availability.go': { add: 12, del: 3 },
  'backend/internal/handler/desktop_contract.go': { add: 25, del: 2 },
  'backend/internal/handler/workspace.go': { add: 6, del: 2 },
  'web/src/lib/channel-url.ts': { add: 15, del: 2 },
  'web/src/stores/use-user-store.ts': { add: 19, del: 4 },
  'web/src/lib/user-session.ts': { add: 10, del: 2 },
  'web/src/services/api/workspace.ts': { add: 10, del: 2 },
  'web/src/components/brand/brand-logo.tsx': { add: 6, del: 1 },
  'web/src/components/model-logo.tsx': { add: 6, del: 0 },
  'web/src/components/ui/aceternity/full-screen-loader.tsx': { add: 6, del: 2 },
  'web/src/pages/agents/index.tsx': { add: 4, del: 2 },
  'web/src/pages/skills/marketplace.tsx': { add: 3, del: 1 },
  'web/src/pages/settings/channel-settings-pane.tsx': { add: 22, del: 15 },
  'web/src/pages/settings/model-default-grid.tsx': { add: 6, del: 3 },
  'web/src/stores/use-config-store.ts': { add: 5, del: 3 },
  'web/src/pages/home/home-dashboard.tsx': { add: 13, del: 9 },
  'web/src/pages/canvas/canvas-assistant-sidebar.tsx': { add: 5, del: 3 },
  'web/src/pages/plugins/index.tsx': { add: 2, del: 1 },
  'web/vite.config.ts': { add: 19, del: 3 },
  'web/src/hooks/use-external-asset-sources.ts': { add: 8, del: 3 },
  'web/src/pages/settings/prompt-preferences-pane.tsx': { add: 9, del: 0 },
  'web/src/services/api/web-search.ts': { add: 2, del: 1 },
  'web/src/components/account-settings/account-builtin-plugins.tsx': { add: 4, del: 1 },
  'web/src/components/channel-headers-editor.tsx': { add: 2, del: 1 },
  'plugin-packages/beeftv-plugin-market/client/index.js': { add: 19, del: 6 },
  'web/src/components/layout/workspace-sidebar-social-links.tsx': { add: 10, del: 2 },
  'web/src/components/layout/workspace-sidebar-account.tsx': { add: 8, del: 4 },
  'web/src/components/beeftv-connection-actions.tsx': { add: 6, del: 6 },
  'web/src/components/account-settings/account-balance-pane.tsx': { add: 37, del: 5 },
  'web/src/components/account-settings/account-settings-modal.tsx': { add: 6, del: 2 },
  'web/src/components/onboarding/first-creation-guide.tsx': { add: 6, del: 2 },
  'web/src/pages/skills/publishing-panel.tsx': { add: 8, del: 2 },
  'backend/internal/handler/plugin.go': { add: 12, del: 0 },
  'backend/internal/handler/appearance.go': { add: 8, del: 0 },
  'backend/internal/beeftv/topup.go': { add: 67, del: 17 },
  'backend/internal/beeftv/topup_test.go': { add: 122, del: 0 },
  'backend/internal/beeftv/media.go': { add: 10, del: 4 },
  'backend/internal/beeftv/media_result.go': { add: 5, del: 2 },
  'web/src/services/api/beeftv-connection.ts': { add: 1, del: 0 },
  'web/src/lib/assistant-model.ts': { add: 2, del: 2 },
  'web/src/stores/use-appearance-store.ts': { add: 19, del: 9 },
  'web/src/components/layout/workspace-sidebar-nav.tsx': { add: 3, del: 3 },
  'web/src/pages/assets/index.tsx': { add: 19, del: 5 },
  'backend/cmd/desktop/app.go': { add: 8, del: 0 },
  'backend/internal/beeftv/origin_yundashi_test.go': { add: 37, del: 0 },
  'backend/internal/modelcatalog/admission_yundashi_test.go': { add: 53, del: 0 },
  'web/public/loading-logo.svg': { add: 15, del: 0 },
  'backend/internal/desktopstorage/location.go': { add: 7, del: 1 },
  'backend/cmd/desktop/auto_download.go': { add: 10, del: 2 },
  'backend/cmd/desktop/crash_resilience.go': { add: 4, del: 0 },
  'backend/cmd/desktop/main.go': { add: 7, del: 1 },
  'backend/go.mod': { add: 2, del: 0 },
  'backend/go.sum': { add: 0, del: 2 },
  'web/src/components/layout/workspace-sidebar-update.tsx': { add: 3, del: 0 },
  'web/src/components/model-provider-menu.tsx': { add: 18, del: 0 },
  'web/src/pages/canvas/canvas-generation-orchestration.ts': { add: 6, del: 2 },
  'web/test/account-sidebar.browser.test.ts': { add: 1, del: 2 },
  'web/test/channel-settings-pane.test.tsx': { add: 1, del: 1 },
  'web/src/pages/canvas/canvas-generation-retry-plan.ts': { add: 8, del: 2 },
  'web/src/pages/canvas/canvas-generation-retry-plan.test.ts': { add: 60, del: 0 },
  'web/src/lib/canvas/canvas-project-generation.ts': { add: 24, del: 4 },
  'web/src/pages/assets/assets-grid-cards.tsx': { add: 12, del: 0 },
  'web/src/pages/assets/assets-generation-history.tsx': { add: 10, del: 0 },
  'web/src/lib/canvas/canvas-image-history-tasks.ts': { add: 55, del: 6 },
  'web/test/canvas-image-history.test.tsx': { add: 25, del: 9 },
  'web/src/components/canvas/canvas-context-menu.tsx': { add: 15, del: 0 },
  'backend/internal/generation/managed_video_capability_test.go': { add: 34, del: 0 },
  'backend/internal/generation/managed_video_media.go': { add: 17, del: 3 },
  'backend/internal/generation/managed_video_test.go': { add: 16, del: 0 },
  'backend/internal/skills/market_discovery.go': { add: 32, del: 14 },
  'web/src/components/video-settings-panel.tsx': { add: 6, del: 1 },
  'web/src/services/api/task-center.ts': { add: 4, del: 3 },
  'web/src/lib/canvas/canvas-generation-layout.ts': { add: 3, del: 6 },
  'web/src/pages/canvas/use-canvas-generation.ts': { add: 8, del: 1 },
  'web/test/canvas-generation-layout.test.ts': { add: 3, del: 3 },
  'web/src/components/model-protocol-picker.tsx': { add: 2, del: 2 },
  'web/src/pages/settings/channel-model-settings.tsx': { add: 2, del: 2 },
  'web/src/pages/canvas/use-canvas-active-tasks.ts': { add: 5, del: 1 },
  'web/src/services/task-reference-progress.ts': { add: 48, del: 11 },
  'web/test/settings-assistant-model-row.test.tsx': { add: 2, del: 2 },
  'web/src/lib/canvas/canvas-generation-config.ts': { add: 6, del: 4 },
  'web/src/lib/canvas/canvas-generation-title.ts': { add: 4, del: 1 },
  'web/src/lib/model-capabilities-video.ts': { add: 2, del: 1 },
  'web/src/lib/generation-error-classifiers.ts': { add: 27, del: 4 },
  'web/src/components/model-picker.tsx': { add: 8, del: 4 },
  'web/src/components/canvas/canvas-node-prompt-panel-controls.tsx': { add: 8, del: 10 },
  'web/src/components/canvas/canvas-node-mask-edit-dialog.tsx': { add: 8, del: 6 },
  'web/src/components/generation/generation-failure-notice.tsx': { add: 2, del: 0 },
  'web/src/components/canvas/canvas-folder-card.tsx': { add: 11, del: 1 },
  'web/src/pages/canvas/use-canvas-node-operations.ts': { add: 2, del: 2 },
  'web/src/lib/canvas/canvas-node-metadata-contract.ts': { add: 0, del: 8 },
  'web/src/lib/canvas/canvas-file-upload.ts': { add: 10, del: 10 },
  'web/test/canvas-image-upload.test.tsx': { add: 6, del: 6 },
  'web/src/components/layout/beeftv-connection-provider.tsx': { add: 35, del: 6 },
  'web/src/components/canvas/canvas-node-prompt-panel.tsx': { add: 18, del: 11 },
  'web/src/components/canvas/canvas-short-drama-entry.tsx': { add: 9, del: 1 },
  'web/src/pages/canvas/canvas-project-top-bar.tsx': { add: 2, del: 0 },
  'web/test/canvas-media-download.test.ts': { add: 1, del: 1 },
  'web/src/services/api/request.ts': { add: 25, del: 1 },
  'web/src/lib/canvas/canvas-batch-download.ts': { add: 1, del: 1 },
  'backend/cmd/desktop/boot_state.go': { add: 2, del: 2 },
  'backend/cmd/desktop/startup_diagnostics.go': { add: 13, del: 3 },
  'backend/internal/diagnostics/ports.go': { add: 51, del: 7 },
  'backend/internal/diagnostics/redaction.go': { add: 2, del: 2 },
  'backend/internal/diagnostics/service.go': { add: 2, del: 8 },
  'backend/internal/diagnostics/startup_bundle.go': { add: 2, del: 8 },
  'backend/internal/generation/diagnostics.go': { add: 7, del: 1 },
  'web/src/lib/generation-error.ts': { add: 6, del: 2 },
  'web/src/pages/plugins/plugin-documentation-modals.tsx': { add: 15, del: 4 },
  'web/src/pages/plugins/plugin-install-confirm-modal.tsx': { add: 1, del: 1 },
  'web/src/pages/settings/reference-storage-pane.tsx': { add: 1, del: 1 },
  'web/src/services/api/network-proxy.ts': { add: 1, del: 1 },
  'web/src/services/desktop-media-save.ts': { add: 7, del: 1 },
  'web/src/services/diagnostics/diagnostics-api.ts': { add: 2, del: 2 },
  'web/src/components/canvas/canvas-node.tsx': { add: 17, del: 9 },
  'web/src/pages/canvas/canvas-project-overlays.tsx': { add: 14, del: 6 },
  'web/src/pages/canvas/use-canvas-image-tools.ts': { add: 42, del: 3 },
  'backend/internal/asset/library_canvas_guard.go': { add: 12, del: 8 },
  'backend/internal/asset/image_history_gc_test.go': { add: 172, del: 0 },
  'backend/internal/canvas/image_history.go': { add: 9, del: 3 },
  'backend/internal/canvas/task_bind.go': { add: 1, del: 1 },
  'web/src/types/canvas.ts': { add: 3, del: 0 },
  'web/src/components/canvas/canvas-node-action-context.ts': { add: 6, del: 0 },
  'web/src/pages/canvas/use-canvas-project-media-and-selection.ts': { add: 46, del: 2 },
  'web/src/components/canvas/canvas-node-prompt-sections.tsx': { add: 2, del: 0 },
  'web/src/pages/canvas/canvas-media-generation-executors.ts': { add: 3, del: 0 },
  'web/src/components/canvas/canvas-connections.tsx': { add: 94, del: 60 },
  'web/src/styles/globals/canvas/canvas-node-inspector.css': { add: 59, del: 8 },
  'web/src/components/canvas/canvas-image-toolbar-tools.tsx': { add: 13, del: 3 },
  'web/src/components/canvas/canvas-video-toolbar-tools.ts': { add: 4, del: 2 },
  'web/src/lib/canvas/canvas-image-history.ts': { add: 4, del: 2 },
  'web/src/pages/canvas/use-canvas-history.ts': { add: 34, del: 8 },
  'web/src/hooks/use-external-mcp-activity-toast.ts': { add: 2, del: 1 },
  'backend/internal/generation/provider_error.go': { add: 28, del: 0 },
  'backend/internal/generation/provider_error_extract.go': { add: 3, del: 0 },
  'backend/internal/generation/provider_error_rules.go': { add: 3, del: 1 },
  'backend/internal/generation/points_failure_test.go': { add: 70, del: 0 },
  'backend/internal/mediaattempt/managed_resubmit.go': { add: 16, del: 0 },
  'backend/internal/mediaattempt/managed_resubmit_points_test.go': { add: 324, del: 0 },
  'backend/internal/mediaattempt/managed_media.go': { add: 4, del: 0 },
  'backend/internal/repository/video_recovery.go': { add: 19, del: 1 },
  'backend/internal/repository/repository_tasks.go': { add: 10, del: 5 },
  'backend/internal/task/video_recovery_and_catalog.go': { add: 7, del: 1 },
  'backend/internal/assets/references.go': { add: 1, del: 1 },
  'backend/internal/handler/beeftv_connection.go': { add: 7, del: 1 },
  'web/src/pages/canvas/use-canvas-upload.ts': { add: 1, del: 1 },
  'web/src/pages/canvas/use-canvas-upload-dnd.ts': { add: 5, del: 3 },
  'web/src/lib/canvas/canvas-generation-task-sync.ts': { add: 14, del: 11 },
  'web/src/components/canvas/canvas-node-history-stack.tsx': { add: 4, del: 3 },
  'web/src/pages/canvas/use-canvas-node-editor.ts': { add: 10, del: 1 },
}

const LAYER1_PREFIXES = ['yuncanvas-shell/', 'backend/internal/yundashi/', 'web/src/components/yundashi/']
const LAYER1_FILES = new Set(['package.json'])

// 对象字面量里重复的键会被后者静默覆盖，看起来"登记了"其实生效的是另一条配额。
// 这里直接数源文件里的键出现次数，重复就报错，避免配额表悄悄漂移。
{
  const source = readFileSync(fileURLToPath(import.meta.url), 'utf8')
  const counts = new Map()
  for (const match of source.matchAll(/^ {2}'([^']+)': \{/gmu)) {
    counts.set(match[1], (counts.get(match[1]) ?? 0) + 1)
  }
  const duplicated = [...counts].filter(([, count]) => count > 1)
  if (duplicated.length > 0) {
    console.error('[verify-layer2] FAILED: duplicated QUOTA keys (later entry silently wins):')
    for (const [file, count] of duplicated) console.error(`  - ${file} ×${count}`)
    process.exit(1)
  }
}

function findMergeBase() {
  for (const ref of ['main', 'origin/main', 'upstream/main']) {
    try {
      return execFileSync('git', ['merge-base', 'HEAD', ref], { cwd: REPO_ROOT, encoding: 'utf8' }).trim()
    } catch {
      // try next ref
    }
  }
  throw new Error('Could not find merge-base against main, origin/main, or upstream/main')
}

const base = findMergeBase()
const diffOut = execFileSync('git', ['diff', '--numstat', base, '--'], { cwd: REPO_ROOT, encoding: 'utf8' })

const violations = []
let checkedCount = 0

for (const line of diffOut.split(/\r?\n/)) {
  if (!line.trim()) continue
  const [addStr, delStr, file] = line.split('\t')
  if (!file || LAYER1_FILES.has(file) || LAYER1_PREFIXES.some((p) => file.startsWith(p))) continue
  const add = addStr === '-' ? 0 : Number(addStr)
  const del = delStr === '-' ? 0 : Number(delStr)
  const limit = QUOTA[file]
  if (!limit) {
    violations.push(`Unlisted Layer 2 file modified: ${file} (+${add}/-${del})`)
    continue
  }
  checkedCount++
  if (add > limit.add || del > limit.del) {
    violations.push(`Quota exceeded for ${file}: got +${add}/-${del}, max +${limit.add}/-${limit.del}`)
  }
}

if (violations.length > 0) {
  console.error('[verify-layer2] FAILED:')
  for (const v of violations) console.error('  -', v)
  process.exit(1)
}

console.log(`[verify-layer2] Layer 2 QUOTA OK (${checkedCount} modified upstream file(s) within budget).`)

const budget = spawnSync('node', ['scripts/structure-budget.mjs'], {
  cwd: REPO_ROOT,
  stdio: 'inherit',
})
if (budget.status !== 0) {
  console.error('[verify-layer2] structure-budget.mjs FAILED')
  process.exit(budget.status ?? 1)
}
console.log('[verify-layer2] All checks passed.')
