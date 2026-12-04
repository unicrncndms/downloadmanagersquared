"use strict";

// The welcome page's live bits: the engine download button, the switch to "Connected" once the engine says hello,
// and the page-access choices (access.js), offered here before the user ever opens Settings.

// The extension never runs the file: the browser downloads it and the user opens it.
$("get").onclick = () => Host.openUrl(ENGINE_ZIP_URL);

// Containers and private windows are Firefox's; a browser without contextual identities has neither to explain.
if (typeof browser !== "undefined" && !browser.contextualIdentities) $("containers").hidden = $("private").hidden = true;

// The ticks of what works now.
for (const t of document.querySelectorAll("[data-icon]")) t.append(icon(t.dataset.icon));

// While this page is open the background retries the engine within seconds (Engine.fast in background/engine.js).
const vpnWarning = takeoverWarning();
Host.subscribe((m) => {
  $("engine").hidden = m.connected;
  $("ready").hidden = !m.connected;
  vpnWarning.settings(m.settings);
});

initWelcomeAccess($("more"), vpnWarning.access);
