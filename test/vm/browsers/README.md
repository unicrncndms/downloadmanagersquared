# One flow in Firefox, Chrome and Edge (DMSTEST)

```
powershell -ExecutionPolicy Bypass -File test\vm\browsers\run.ps1 -Browser firefox|chrome|edge|all -PageUrl https://host/page.html -BigUrl <url> [-ResolveUrl <url> -RecipeJson recipe.json] [-FirefoxUuid <uuid>]
```

Needs node 22+ (built-in WebSocket, no packages), `C:\dmst\e2e\lib.ps1`, the engine installed, and a public copy of `page.html` (the VM's lines refuse local addresses) with its three hrefs edited. Prints pass/fail per step and browser, and appends to `results.csv`.

- `driver.mjs` drives one running browser, one command per call: Chrome and Edge over CDP, Firefox over WebDriver BiDi (`--remote-debugging-port`). It disconnects after every call, so a Chromium service worker can sleep.
- Steps: load the build, capture a link click (the browser's own download is gone), context menu, magnet, resolve (a recorded recipe replayed, one link per line), engine restart (offline, then back by itself), and on Chromium a sleeping worker then a capture.
- **Context menu** runs `Capture.handOff` in the extension's background, the handler the menu calls. Manual, one line: right-click a link with cookies from a logged-in site, choose *Download with DMS²*, and check the download carries them.
- Not done yet: running each step with the extension's Page access switches on and off. The switches have landed (extension-permissions/01); the run has no switch variant yet, so it runs with them as a fresh build has them, all off, and the steps that need one (cookies in step 3, per-IP links in step 5) cannot pass on Firefox.

Unverified, Robin must run. Known guesses: Firefox `webExtension.install` needs a recent Firefox; Firefox has no BiDi handle on an extension's background page, so `bg` opens `settings.html` in a tab and uses `getBackgroundPage().eval` (needs the extension UUID; may be blocked, then Firefox's background steps are manual); the Chromium load flag may need `--disable-features=DisableLoadExtensionCommandLineSwitch` or Chrome for Testing; the step 7 count assumes a repeated link adds a new download.
