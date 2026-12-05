"use strict";

// Page access: the Settings switches for the permission-heavy features (lib/permissions.js, Host.pageAccess), and the
// one line the downloads list shows where a feature that is off would have mattered. Only the extension has them:
// the Downloads window can't ask the browser for a permission, so it points to the Settings page in the browser.

const ACCESS_SWITCHES = { takeover: "pTakeover", logins: "pLogins", perip: "pPerip", magnet: "pMagnet" };
const FIREFOX_MAGNET_HINT = "Choose DMS² (Firefox extension) if Firefox asks. To change the handler for magnet links, find Applications in Firefox Settings (under Downloads in newer versions). You can also paste a magnet link into Add.";

// What each switch gives, said first, and what it asks the browser for (lib/permissions.js has the permissions themselves).
// The Settings page and the welcome page both say it this way.
const ACCESS_TEXT = {
  takeover: { title: "Take over downloads before the browser starts them", gain: "Keeps eligible downloads out of Firefox’s Downloads panel. Firefox still makes the first request.", asks: "Asks for: all websites, control of download requests" },
  logins: { title: "Sites you're logged in to", gain: "Downloads behind a sign-in work.", asks: "Asks for: all websites, cookies" },
  perip: { title: "One link per connection", gain: "For sites that give each address its own link. Also enables sign-in access and early takeover where available.", asks: "Asks for: all websites, tabs, navigation, proxy" },
  magnet: { title: "Magnet and ftp links in pages", gain: "A click on one goes to DMS².", asks: "Asks for: all websites" },
};

// A switch's label: what it gives, then what it asks for.
function accessLabel(name) {
  const t = ACCESS_TEXT[name];
  return [el("span", { class: "t" }, t.title), el("span", { class: "d" }, t.gain), el("span", { class: "asks" }, t.asks)];
}

// Each switch's click: turning on asks the browser, which must start inside the click, so nothing is awaited before it.
function wireAccess(access, draw, refresh) {
  for (const [name, id] of Object.entries(ACCESS_SWITCHES)) {
    if (!$(id)) continue;
    $(id).addEventListener("change", () => {
      access.set(name, $(id).checked).then(draw, (e) => { toast(e.message, true); refresh(); });
    });
  }
}

// The welcome page: the same switches, shown before the user ever opens Settings.
function initWelcomeAccess(box, drawWarning) {
  const access = Host.pageAccess;
  if (!access) return;
  const draw = (s) => {
    drawWarning(s);
    box.hidden = !s.names.length;
    for (const [name, id] of Object.entries(ACCESS_SWITCHES)) {
      if (!$(id)) continue;
      $(id).closest(".item").hidden = !s.names.includes(name);
      $(id).checked = s.on.includes(name);
    }
    if ($("magnetDescription") && !s.names.includes("magnet")) {
      $("magnetDescription").textContent = FIREFOX_MAGNET_HINT;
    }
    // Offered as a switch, magnet links are not something that works without it.
    if ($("magnetNow")) $("magnetNow").hidden = s.names.includes("magnet") && !s.on.includes("magnet");
  };
  const refresh = () => access.state().then(draw, () => {});
  box.querySelector(".choices").replaceChildren(...Object.keys(ACCESS_SWITCHES).map((name) =>
    el("label", { class: "item", hidden: true }, ...accessLabel(name),
      el("span", { class: "ctl" }, el("span", { class: "state", "aria-hidden": "true" }), el("input", { type: "checkbox", class: "sw", role: "switch", id: ACCESS_SWITCHES[name] })))));
  refresh();
  access.watch(refresh);
  wireAccess(access, draw, refresh);
}

// The Settings page. Each switch shows what the browser has granted; a click asks, or gives it back.
function initAccess(drawWarning) {
  for (const [name, id] of Object.entries(ACCESS_SWITCHES)) document.querySelector(`label[for=${id}]`).replaceChildren(...accessLabel(name));
  const access = Host.pageAccess;
  for (const n of document.querySelectorAll(".access-window")) n.hidden = !!access;
  for (const n of document.querySelectorAll(".access-switches, .access-note")) n.hidden = !access;
  if (!access) return;
  const draw = (s) => {
    drawWarning(s);
    for (const [name, id] of Object.entries(ACCESS_SWITCHES)) {
      $(id).closest(".setting").hidden = !s.names.includes(name);
      $(id).checked = s.on.includes(name);
    }
    const magnetHint = $("magnetDescription");
    magnetHint.hidden = s.names.includes("magnet");
    magnetHint.textContent = FIREFOX_MAGNET_HINT;
    // The learned sites only act while the per-connection switch is on.
    const off = s.names.includes("perip") && !s.on.includes("perip");
    $("recipesOff").hidden = !off;
    $("recipes").classList.toggle("dimmed", off);
    // A group with nothing to offer in this browser goes.
    for (const g of document.querySelectorAll(".access-group")) g.hidden = !g.querySelector(".access-switches .setting:not([hidden])") && !!access;
  };
  const refresh = () => access.state().then(draw, () => {});
  refresh();
  access.watch(refresh);
  wireAccess(access, draw, refresh);
}

// Both pages update this line when either the VPN mode or the browser grant changes.
function takeoverWarning() {
  const note = $("vpnOnlyWarn");
  let settings, access;
  const draw = () => { note.hidden = !PermissionSwitches.warnBeforeTakeover(settings, access); };
  note.textContent = "With VPN only, the browser makes the first request outside the DMS² tunnel. To start through the tunnel, right-click the link and choose “Download with DMS²”.";
  return {
    settings(s) { settings = s; draw(); },
    access(s) { access = s; draw(); },
  };
}

// The downloads list: said in plain text, with the way to the switch.
let accessState = null;
let accessNotice = "";
let accessDownloads = null;
function renderAccess(downloads) {
  const note = $("accessNote");
  if (!Host.pageAccess) return;
  accessDownloads = downloads;
  if (!accessState) {
    accessState = { names: [], on: [] }; // until read: nothing to say
    const read = () => Promise.all([Host.pageAccess.state(), Host.pageAccess.notice()]).then(([s, n]) => { accessState = s; accessNotice = n; renderAccess(accessDownloads); });
    read().catch(() => {});
    Host.pageAccess.watch(() => read().catch(() => {}));
  }
  const text = PermissionSwitches.accessHint(accessState, downloads, accessNotice);
  note.hidden = !text;
  if (!text || note.dataset.text === text) return;
  note.dataset.text = text;
  note.replaceChildren(el("span", {}, text + " "), el("button", { class: "small", onclick: () => Host.openSettings("#sites") }, "Open Settings"),
    accessNotice === "lost" ? iconButton("close", "Dismiss this note", () => { accessNotice = "done"; Host.pageAccess.dismissNotice(); note.hidden = true; }) : null);
}
