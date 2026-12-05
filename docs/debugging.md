# Debugging DMS²

For a contributor with a clone. How the parts fit together is in [CONTRIBUTING.md](../CONTRIBUTING.md), the protocol in [rpc.md](rpc.md), the words in [CONTEXT.md](../CONTEXT.md). Everything here is for Windows, which is the only target.

What is checked: the commands that build and the pipe snippet were run; Delve, the browsers' developer tools and the clean VM were not run for this page, and the text says so where it matters.

## The logs

The data folder is `%APPDATA%\downloadmanagersquared\` (*Settings → DMS² → Help and privacy → Open data folder*). In it:

- **`engine.log`:** what the engine does, one line per event, with a microsecond time. At 5 MiB it becomes `engine.log.old` (replacing the last one) and a new file starts (`engine/cmd/dms-engine/logfile.go`). A line identical to one written less than a minute ago is written once; `(repeated N times)` follows with the next line after that minute.
- **`crash.log`:** the trace of a Go panic that ends the engine. The engine is a GUI exe with no console, so its stderr goes nowhere: `crash.log` takes it, with a `=== engine started <time>` line for each start. A panic inside a request is caught: it is in `engine.log` as `ipc: <method> panicked`, and the caller gets `internal error`.

A failed start shows a message box. If the data folder is available, its Go error goes to `engine.log` as `could not start: ...` (`fail` in `engine/cmd/dms-engine/main.go`).

The lines you will meet, by their start:

| Line | Means |
|---|---|
| `engine <version> starting`, `engine stopped` | One run of the engine. A `dev` version is a build without a release version |
| `interface <name> (<description>) <addresses>, socks port <n>` | A connection was found and got its proxy |
| `added <id>`, `added torrent <id>` | A download was added. The link is not logged |
| `download <id> probe via <line>: HTTP <code>, size <n>, ranges <bool>, page <bool>` | What the first request to the server found |
| `download <id> via <line>: <error>`, `download <id> failed: <error>` | A line's connection failed, or the whole download did. The raw Go error is here and not on the card |
| `resolve <id> via <line>`, `resolved ...`, `resolve failed ...` | A link was asked for through a line, and the answer |
| `resolver: <host> via <line>: ...` | The engine's Chromium replaying a recipe, step by step (`replay step 2 of 4`), or a captcha |
| `VPN disconnected: downloads under VPN only stopped`, `VPN connected again` | A tunnel dropped and came back |
| `ipc: <method> took <time>` | A call took over 10 s. The pages give up after 60 s |
| `socks <port>: refused process <pid>` | A program of another user, or one that is not allowed, tried a proxy |
| `window page: ...` | An error in the Downloads window's page. Its DevTools are off, so errors and what it drew come here (`extension/ui/host.js`) |
| `tick, slowest of the last 10 s: ...` | Only with `DMS_PROFILE=1`, see below |

**Log privacy.** By default the log leaves out links' paths, file and folder names in paths, and public IP addresses. Bare file names can still appear. For your own debugging, set *Settings → DMS² → Help and privacy → Log privacy* to *Off*: lines are then written as they are. *Increased* leaves out the sites too. A change affects the lines written after it, not the ones already there (`engine/internal/logprivacy`, [ADR 0014](adr/0014-log-privacy.md)). Switch it back when you are done, and do not paste an *Off* log into an issue without reading it.

**Profiling.** Start `dms-engine.exe` with the environment variable `DMS_PROFILE=1` and it writes `cpu.pprof`, `heap.pprof` and `mutex.pprof` to the data folder and logs the slowest phases of the one-second tick every 10 s. CONTRIBUTING has the rest.

## Running a test build

Build the exes into `dist\` (this also builds both extensions):

```
powershell -ExecutionPolicy Bypass -File build.ps1 -NoTests
```

Or only the engine, with its optimisations off so a debugger can step through it (`build.ps1` builds with `-s -w`, which strips the symbols a debugger wants):

```
cd engine
go build -gcflags "all=-N -l" -o dms-engine.exe ./cmd/dms-engine
go build -o dms-host.exe ./cmd/dms-host
```

A direct Go build without a version says `dev`. The build script defaults to the latest tag reachable from the checkout. It never checks for updates, and the version check between the extension and the engine is skipped for it (`relver.Clash`).

### Without touching your install: `dms-window-dev`

`go run ./cmd/dms-window-dev` in `engine/` runs an engine of its own, with its tray icon and the Downloads window, in a new temporary folder (or `-dir`). It is not on the pipe, so your installed engine and your browsers do not see it. The window reads its pages from `../extension` on disk, so a change to them shows after F5 (`-pages` changes the folder). It cannot serve a browser's extension. It is the quickest way to the engine and the window together.

### Replacing the installed engine

An engine run from a folder other than the install folder does not just run: it is the installer. With an install present it quits the running engine, copies itself and `dms-host.exe` over the install, and starts the installed copy (`installFrom` in `engine/cmd/dms-engine/install.go`; Windows asks for administrator rights when the folder is in Program Files). Without one, it shows the setup window. Use that for a test build you want installed.

To swap by hand, for a build you want to keep running from the install folder:

1. Find the folder: the *InstallLocation* value under `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\downloadmanagersquared` (it is Program Files unless you chose another).
2. Rename `dms-engine.exe` there to `dms-engine.old.exe` first. Windows allows renaming an exe that runs; the installer does the same (it moves the old exe aside, `engine/internal/install`).
3. Copy your `dms-engine.exe` (and `dms-host.exe`, if you changed the host) into the folder.
4. Stop the old engine with the tray's *Quit*. Then start the new `dms-engine.exe` from the install folder.

Rename before you stop it. If a browser is open, its extension reconnects within seconds (every 2 s at first, `extension/background/engine.js`) and `dms-host.exe` starts `dms-engine.exe` from its own folder: with the old exe still in place that is the old engine again. After *Quit* from the tray, current native hosts wait for the engine to start without starting it themselves (the `quit` event, [rpc.md](rpc.md)). Ending the process in Task Manager does not trigger that behaviour.

To go back, put the old exe back. To get the install as released, run the release's `dms-engine.exe`: it upgrades it.

### The extension

- **Firefox (and its relatives):** `about:debugging` → *This Firefox* → *Load Temporary Add-on*, and pick `dist\browser-extension-firefox.xpi`. It is removed when Firefox closes. Its id is the one the engine's native-messaging manifest allows (`downloadmanagersquared@dms` in `extension/manifest.json` and `install.ExtensionID`). The release Firefox only takes signed extensions permanently.
- **Chrome and Edge:** `chrome://extensions` or `edge://extensions` → *Developer mode* → *Load unpacked*, and pick `dist\chromium`. That folder keeps the manifest's `key`, so the extension has the id the engine allows (`install.ChromiumExtensionID`). Use `dist\chromium` for local loading. The keyless `dist\chromium-store` build is packaged for submission to the Chrome Web Store, where it is distributed under the registered extension ID.

After a change to `extension/`, build again, and reload the extension on that page.

## The UI harness

The popup and settings pages run in an ordinary tab, with a fake engine, so you can work on them without a browser extension or the engine:

```
python extension/dev/serve.py 8765
```

Then `http://127.0.0.1:8765/ui/popup.html?fixture=downloads`, or `settings.html`. `serve.py` injects `dev/fake-browser.js` and `dev/fixtures.js` before the page's scripts. `?fixture=` picks the state the page is fed; the names are in `extension/dev/fixtures.js`. `downloads` is the default. Use `collapsedPopup` for compact cards in the toolbar popup or `collapsed` for the Downloads window. Add a fixture there for a state you need to reproduce; the three `big-` ones are for timing the list.

A second script, `python extension/dev/landing.py 8780`, is a landing page for testing the resolver: it gives each IP its own download link, with a countdown, popups and a login as options (see its first lines). Open it by the PC's LAN address, not `127.0.0.1`, because DMS² binds a socket to a connection and such a socket cannot reach loopback.

## Watching the pipe, and calling a method by hand

Nothing in the repo taps the pipe between `dms-host.exe` and the engine. `dms-host` changes only one thing on the way in (it adds `browser` to `hello`) and passes the rest through, so what the extension sends and gets is what the pipe carries.

**From the extension.** In the developer tools console of the extension's background (see Debuggers below), `Engine` is the connection:

```js
await Engine.call("getState")                    // call any method of rpc.md
Engine.port.onMessage.addListener(console.log)   // everything the engine sends, answers and events
```

**From a shell.** The pipe is `\\.\pipe\downloadmanagersquared-<your SID>`, and the engine answers a client of your own user. This PowerShell calls `version` on the installed engine (run here: it answered `{"id":1,"result":"1.0.0"}`):

```powershell
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$p = [System.IO.Pipes.NamedPipeClientStream]::new('.', "downloadmanagersquared-$sid", [System.IO.Pipes.PipeDirection]::InOut)
$p.Connect(2000)
$w = [System.IO.StreamWriter]::new($p); $w.AutoFlush = $true
$r = [System.IO.StreamReader]::new($p)
$w.WriteLine('{"id":1,"method":"version"}')
$r.ReadLine()
$p.Dispose()
```

A client that has not said `unwatch` is sent every `state` event, so the line you read first may be one: read until the `id` is yours. Do not call a method you would not click: this is the real engine and its real downloads. A client of your own sees only its own answers and the events sent to all, not another client's traffic.

## The resolver

- **Firefox:** the extension resolves in a hidden window with a container per connection (`extension/background/resolver.js`). Look at the containers under `about:debugging` → the extension → *Inspect*, and at the lines `resolve <id> via <line>` in `engine.log`.
- **Chrome and Edge downloads:** the engine starts a Chrome or Edge of its own, with its own profile in `resolver-profile` in the data folder, and drives it over the DevTools protocol (`engine/internal/resolver`, [ADR 0011](adr/0011-chromium-resolves-in-an-engine-driven-browser.md)). There is no CDP port to attach to: the protocol runs over a pipe the engine hands the browser (`--remote-debugging-pipe`, `engine/internal/cdp/launch.go`), so nothing else can reach it. The `resolver:` lines in `engine.log` say what it does at each step; with *Log privacy* at *Off* they name the pages. Its windows are normal ones, and the profile is a normal folder you can open. To try the browser driver apart from the engine, run the tests that need a real browser: `DMS_CDP_EXE` set to a `chrome.exe` or `msedge.exe` makes the skipped tests in `engine/internal/cdp` and `engine/internal/resolver` run (`real_test.go`).

Record a recipe again from *Sites and logins* if a site changed; a recipe is in `recipes.json` in the data folder.

## Debuggers

**The engine, with Delve.** It is not in the repo: `go install github.com/go-delve/delve/cmd/dlv@latest`. Not run for this page.

- *Tests:* `cd engine && dlv test ./internal/engine -- -test.run TestName`. This is the shortest way to a breakpoint, and most behaviour has a test.
- *The engine and window together:* `cd engine && dlv debug ./cmd/dms-window-dev`, then `break downloadmanagersquared/engine/internal/engine.(*Engine).Call` and `continue`. Click in the window and the breakpoint hits at each request.
- *The installed engine:* find its pid (`Get-Process dms-engine`) and `dlv attach <pid>`. Use a build made with `-gcflags "all=-N -l"` (see above), or variables are optimised away. Stopped at a breakpoint, the engine does not tick or answer, and a browser that waits 60 s for an answer gives up on the call.

Because the engine is a GUI exe, run `dlv` from a normal terminal, not through the exe's own console.

**The extension.**

- Firefox: `about:debugging` → *This Firefox* → the extension → *Inspect* opens the background page's tools.
- Chrome and Edge: `chrome://extensions` or `edge://extensions` → the extension → *service worker* opens the worker's tools. The worker stops when idle; reopen it from the same link.
- The popup and the settings page: open the page's own tools from inside it (right-click, *Inspect*), or use the harness above, which is an ordinary tab.
- The Downloads window has no DevTools: its errors go to `engine.log` as `window page: ...`. Use `dms-window-dev` plus the harness for the page's code.

## Reproducing on a clean VM

For a bug that depends on what is installed, or on a first install, use a Windows 10 or 11 VM or Windows Sandbox with nothing of yours on it:

1. Install a browser (Firefox, Chrome or Edge) and open it once.
2. Copy `downloadmanagersquared-windows.zip` from `dist\` (or from a release) into the VM, extract it and run `dms-engine.exe`. It shows the setup window ([installer/README.txt](../installer/README.txt)). Choose the install folder and *Add to ...* for the browser.
3. Add the extension. A release is from the store; an unsigned or test build is loaded as described above (a store-signed Firefox does not take an unsigned `.xpi` permanently).
4. The Downloads window needs the WebView2 runtime. If it is missing the engine shows the pages in the browser instead (`OpenWindow` in `engine/internal/engine/windowhost.go`, [ADR 0004](adr/0004-downloads-window-is-the-extension-pages-in-webview2.md)), which is itself a case worth trying.
5. For anything about several connections you need a second line the VM can use: a second virtual adapter on another network, or a USB tether. DMS² uses each interface that reaches the internet by itself.

To build in the VM: Go (`winget install GoLang.Go`), Node.js for the extension's tests, Python for the harness and Git.

For a download problem, *Copy diagnostics* applies the current *Log privacy* level to the report, including recent matching `engine.log` lines. It excludes `crash.log`. Review `engine.log` before sharing it directly. A fresh `crash.log` may contain URLs, paths or other details from the crash until the next engine start applies the current privacy level. Review it before attaching it, especially before restarting or with *Log privacy* set to *Off*.
