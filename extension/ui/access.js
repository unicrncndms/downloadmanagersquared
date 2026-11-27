"use strict";

// Page access: the Settings switches for the permission-heavy features (lib/permissions.js, Host.pageAccess), and the
// one line the downloads list shows where a feature that is off would have mattered. Only the extension has them:
// the Downloads window can't ask the browser for a permission, so it points to the Settings page in the browser.

const ACCESS_SWITCHES = { logins: "pLogins", perip: "pPerip", magnet: "pMagnet" };

// The Settings page. Each switch shows what the browser has granted; a click asks, or gives it back.
function initAccess() {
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
  for (const [name, id] of Object.entries(ACCESS_SWITCHES)) {
    // The request must start inside this click: nothing is awaited before it.
    $(id).addEventListener("change", () => {
      access.set(name, $(id).checked).then(draw, (e) => { toast(e.message, true); refresh(); });
    });
  }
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
