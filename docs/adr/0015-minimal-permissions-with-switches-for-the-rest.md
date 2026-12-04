# Minimal permissions at install, switches for the permission-heavy features

Date: 2026-11-27
Status: accepted

## Context

The extension asked for 14 API permissions, `<all_urls>`, a content script on every page and three required data categories at install. The browsers show the worst of it ("Access your data for all websites", "Access browser tabs", "Control browser proxy settings"), and store reviewers flag `<all_urls>` with `webRequestBlocking`. Most of it serves only two features: logged-in downloads (cookies, headers) and per-IP links (the resolver).

## Decision

Install with `nativeMessaging`, `downloads`, `storage`, `contextMenus`/`menus`, `notifications`, `theme` and, in Firefox, `contextualIdentities`. Everything else is optional and requested at runtime by switches in *Settings → Browser downloads → Page access*, each request made from the click on the switch (a user gesture is required). One table maps switch to permissions (`extension/lib/permissions.js`), used to request, to remove and to read the state.

- **Sites you're logged in to:** `<all_urls>`, `cookies`, `webRequest`, data category `websiteActivity`.
- **Take over downloads before the browser starts them** (Firefox only): `<all_urls>`, `webRequest`, `webRequestBlocking`. Capture at response headers avoids creating a browser download for eligible responses. The initial request still uses the browser's connection.
- **One link per connection:** `tabs`, `webNavigation` and everything sign-in access asks for. Firefox also needs `proxy`, data category `websiteContent` and early takeover's blocking permission to fence its containers. Turning either prerequisite off turns this switch off.
- **Catch magnet and ftp links in pages** (Chromium build only): `scripting` and `<all_urls>`, and a content script registered at runtime. Chromium extensions have no `protocol_handlers` key. Firefox has none of this switch: `protocol_handlers` for `magnet` and `ftp` opens the extension page `ui/handler.html`, which passes the link to the engine and closes.

A switch shows what `permissions.getAll()` reports, never a stored flag, so it follows a revoke in the browser's add-on page. The background keeps a cached copy (`Perms` in `background/util.js`) and starts and stops each feature on `permissions.onAdded`/`onRemoved`. The first grant is guessed from which gated APIs exist so listeners and the resolver's fence can register at once. Early takeover waits for the confirmed grant because `webRequest` can exist without `webRequestBlocking`.

With everything off, downloads are taken over from `downloads.onCreated` (the browser starts them, DMS² cancels its copy and hands them over, as Chromium already did), no cookies are sent, the page history is only `DownloadItem.referrer`, and the engine is told in `hello` that this browser has no resolver, so per-IP links go through the engine-driven browser of ADR 0011 (logged out unless Logged-in downloads is on). `hello` is sent again when the grant changes.

`data_collection_permissions.required` is `["browsingActivity"]` (the pages that led to a download go to the local engine); the other two categories are `optional` and requested with the switches.

An update from a version that asked for everything at install: Firefox and Chrome don't document whether a permission moved from `permissions` to `optional_permissions` stays granted. Both cases are handled: the switches show the real state, and if the first update leaves Logged-in downloads off, the popup says so once (`accessNotice` in `storage.local`).

## Differences from the triage that proposed this

- `contextualIdentities` stays required. Firefox lists it as a no-prompt permission that cannot be optional (its schema extends `PermissionNoPrompt`; MDN's optional list lacks it). It has no install warning, so nothing is lost.
- `theme` and `menus` also stay required (not on Firefox's optional list; no warning).

## Consequences

- A user who never turns a switch on has a working basic DMS² with a short install prompt. Firefox downloads then start in the browser and are cancelled a moment later.
- Page access is changed in the browser's own Settings page. The engine's Downloads window can't ask the browser and says so.
- The Firefox protocol handler takes a link from any page that navigates to a `magnet:` or `ftp:` URL, not only from the user's own click as the old content script did. A torrent still waits for the user to choose its files, and an `ftp:` link waits on the handler page for the user's confirm ("Download with DMS²" / "Cancel") before anything reaches the engine. Whether Firefox itself asks before opening a handler for a script-triggered navigation is unchecked.
- A new permission-heavy feature goes into the table in `lib/permissions.js`, with its own tests, instead of the manifest's required list.
