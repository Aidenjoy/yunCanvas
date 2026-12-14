# go-webview2 v1.0.22 Local Patch

- **Upstream**: `github.com/wailsapp/go-webview2@v1.0.22`
- **Reason**: On Windows, returning focus from native OS dialogs (e.g. file open dialog during "导入画布") can trigger `(*Frontend).onFocus` -> `(*Chromium).Focus()` -> `MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC)` returning a transient `E_INVALIDARG: The parameter is incorrect.` error, which previously called `e.errorCallback(err)` and terminated the desktop process via `os.Exit(1)`.
- **Patch (`pkg/edge/chromium.go`)**: Guard `e.controller == nil || e.shuttingDown` in `(*Chromium).Focus()` and log `MoveFocus` errors via `log.Printf` instead of calling `e.errorCallback(err)`.
