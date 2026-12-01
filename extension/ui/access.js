"use strict";

// Page access: the Settings switches for the permission-heavy features (lib/permissions.js, Host.pageAccess), and the
// one line the downloads list shows where a feature that is off would have mattered. Only the extension has them:
// the Downloads window can't ask the browser for a permission, so it points to the Settings page in the browser.

const ACCESS_SWITCHES = { logins: "pLogins", perip: "pPerip", magnet: "pMagnet" };

// What each switch gives, said first, and what it asks the browser for (lib/permissions.js has the permissions themselves).
// The Settings page and the welcome page both say it this way.
const ACCESS_TEXT = {
  logins: {
    title: "Downloads from sites you're logged in to",
    gain: "DMS² sends the login and Referer your browser would, so a download behind a sign-in works, and takes it over before the browser starts it.",
    asks: "Asks your browser for access to all websites and their cookies.",
  },
  perip: {
    title: "One link per connection",
    gain: "For sites that give each IP address its own link: DMS² opens them in this browser, through the connection each link is for, and follows which page a download came from. Includes logged-in downloads.",
    asks: "Asks your browser for access to all websites, your tabs, page navigation and proxy settings.",
  },
  magnet: {
    title: "Magnet and ftp links in pages",
    gain: "A click on a magnet: or ftp: link goes to DMS², not to the program Windows has for it.",
    asks: "Asks your browser for access to all websites.",
  },
};

// A switch's label: what it gives, then what it asks for.
function accessLabel(name) {
  const t = ACCESS_TEXT[name];
  return [el("b", {}, t.title), el("span", { class: "gain" }, t.gain), el("span", { class: "asks muted" }, t.asks)];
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
function initWelcomeAccess(box) {
  const access = Host.pageAccess;
  if (!access) return;
  const draw = (s) => {
    box.hidden = !s.names.length;
    for (const [name, id] of Object.entries(ACCESS_SWITCHES)) {
      if (!$(id)) continue;
      $(id).closest(".choice-row").hidden = !s.names.includes(name);
      $(id).checked = s.on.includes(name);
    }
  };
  const refresh = () => access.state().then(draw, () => {});
  box.querySelector(".choices").replaceChildren(...Object.keys(ACCESS_SWITCHES).map((name) =>
    el("label", { class: "choice-row", hidden: true }, el("input", { type: "checkbox", id: ACCESS_SWITCHES[name] }), el("span", { class: "choice-text" }, ...accessLabel(name)))));
  refresh();
  access.watch(refresh);
  wireAccess(access, draw, refresh);
}

// The Settings page. Each switch shows what the browser has granted; a click asks, or gives it back.
function initAccess() {
  for (const [name, id] of Object.entries(ACCESS_SWITCHES)) document.querySelector(`label[for=${id}]`).replaceChildren(...accessLabel(name));
  const access = Host.pageAccess;
  $("accessWindow").hidden = !!access;
  $("accessSwitches").hidden = !access;
  if (!access) return;
  const draw = (s) => {
    for (const [name, id] of Object.entries(ACCESS_SWITCHES)) {
      $(id).closest(".setting").hidden = !s.names.includes(name);
      $(id).checked = s.on.includes(name);
    }
  };
  const refresh = () => access.state().then(draw, () => {});
  refresh();
  access.watch(refresh);
  wireAccess(access, draw, refresh);
}

// The downloads list: said in plain text, with the way to the switch.
let accessState = null;
let accessNotice = "";
let accessLast = null;
function renderAccess(m) {
  const note = $("accessNote");
  if (!Host.pageAccess) return;
  accessLast = m;
  if (!accessState) {
    accessState = { names: [], on: [] }; // until read: nothing to say
    const read = () => Promise.all([Host.pageAccess.state(), Host.pageAccess.notice()]).then(([s, n]) => { accessState = s; accessNotice = n; renderAccess(accessLast); });
    read().catch(() => {});
    Host.pageAccess.watch(() => read().catch(() => {}));
  }
  const text = PermissionSwitches.accessHint(accessState, m.state && m.state.downloads, accessNotice);
  note.hidden = !text;
  if (!text || note.dataset.text === text) return;
  note.dataset.text = text;
  note.replaceChildren(el("span", {}, text + " "), el("button", { class: "small", onclick: () => Host.openSettings("#browser") }, "Open Settings"),
    accessNotice === "lost" ? iconButton("close", "Dismiss this note", () => { accessNotice = "done"; Host.pageAccess.dismissNotice(); note.hidden = true; }) : null);
}
