"use strict";

// A download's card in the downloads view (popup.js): a line once finished,
// the full card while at work or opened, and one card for a group.

// makeLine is a finished download before it is ever opened: only its line.
// Its card (makeCard, about a hundred elements) is built when open is called:
// building one for each of thousands of finished downloads took seconds.
// doneActions are a finished download's menu items beyond Show in folder and
// Copy link: Open, Download again, Delete file… (which asks inline first, as
// popups can't show confirm dialogs) and that question. sync shows them as the
// engine's actions allow.
function doneActions(id) {
  const open = menuItem("Open", () => act("open", { id }));
  const again = menuItem("Download again", () => act("again", { id }, "Download started"));
  const del = menuItem("Delete file…", () => { setPartHidden(ask, false); ask.querySelector(".danger").focus(); });
  const ask = confirmRow("Delete this file? It goes to the Recycle Bin.",
    el("button", { class: "small danger", onclick: () => act("deleteFile", { id }, "Moved to the Recycle Bin") }, "Delete file"));
  const sync = (d, on) => {
    const can = d.actions || {};
    open.hidden = !on || !can.open;
    again.hidden = !on || !can.again;
    del.hidden = !on || !can.deleteFile;
    if (!on || !can.deleteFile) setPartHidden(ask, true);
  };
  return { open, again, del, ask, sync };
}

function makeLine(id) {
  const name = el("span", { class: "name" });
  const size = el("b", { class: "num" });
  const more = iconButton("details", "Details", () => showDetail(id));
  const show = iconButton("folder", "Show in folder", () => act("showInFolder", { id }));
  const drop = iconButton("close", "Remove from list (files stay)", () => removeWithUndo([id]));
  // The ⋯ menu is built when first used: thousands of lines stay cheap.
  let menu = null, fin = null, cur = null;
  const dots = menuButton(() => buildMenu());
  const host = el("span", { class: "more" }, dots);
  function buildMenu() {
    if (menu) return menu;
    fin = doneActions(id);
    const { folder, copy } = fileItems(id, () => cur && cur.url);
    menu = el("div", { class: "menu", role: "menu", hidden: true }, fin.open, folder, copy, fin.again, fin.del);
    menu.sync = (d) => { fin.sync(d, true); folder.hidden = !(d.actions || {}).showInFolder; copy.hidden = !d.url; };
    host.append(menu);
    root.append(fin.ask);
    if (cur) menu.sync(cur);
    return menu;
  }
  const root = el("div", { class: "card line one", tabindex: "-1", "data-id": id },
    el("span", { class: "n st-tile done", role: "img", "aria-label": "Finished", title: "Finished" }, icon("check")), name,
    el("div", { class: "nums" }, size), el("span", { class: "end" }, show, drop, more, host));
  root.buildMenu = buildMenu; // a right-click builds it too (menu.js)
  let sig = "";
  function update(d) {
    cur = d;
    root.classList.toggle("sel", uiState.isSelected(id));
    // What the line shows, cheaply: a finished download hardly ever changes, and its summary costs more than this.
    const can = d.actions || {};
    const links = d.links || {};
    const s = [d.filename, d.url, d.size, d.active, can.showInFolder, can.open, can.again, can.deleteFile,
      ...Object.keys(links).map((i) => i + links[i].bytes + ifaceName(i, uiState.view, uiState.view.settings))].join("\n");
    if (s === sig) return;
    sig = s;
    const summary = finishedSummary(d, (i) => ifaceName(i, uiState.view, uiState.view.settings));
    name.textContent = name.title = d.filename || d.url;
    size.textContent = d.size > 0 ? fmtBytes(d.size) : "";
    size.title = summary;
    show.hidden = !(d.actions || {}).showInFolder;
    if (menu) menu.sync(d);
  }
  return { root, update };
}

// folderChooser is Change…: Choose folder… first, for Windows' picker, which
// the engine shows and applies itself (the toolbar popup closes as soon as it
// opens), then the recent folders, chosen here. current is the folder not to
// offer; chosen gets the folder picked from the list. other is what Choose
// folder… does (the engine's picker for the download getId() by default);
// null: it is not offered.
function folderChooser(getId, current, chosen, other) {
  const box = el("div", { class: "choices", hidden: true });
  const toggle = () => {
    if (!box.hidden) { setPartHidden(box, true); return; }
    box.replaceChildren(
      ...(other === null ? [] : [el("button", { class: "choice other", type: "button", onclick: () => { setPartHidden(box, true); (other || (() => act("pickFolder", { id: getId() })))(); } }, "Choose folder…")]),
      ...folderChoices(uiState.view.settings, current()).map((dir) =>
        el("button", { class: "choice", type: "button", title: dir, onclick: () => { setPartHidden(box, true); chosen(dir); } }, dir)));
    setPartHidden(box, false);
  };
  return { box, button: el("button", { class: "small", type: "button", onclick: toggle }, "Change…") };
}

// folderControl is the save folder as the Add box and a torrent's add step
// ask for it: the folder (the download folder until another is chosen: get()
// is "" then, meaning no override) and Change…. Choose folder… needs the
// answer back in the page. The Downloads window outlives the picker; the
// toolbar popup closes behind it, so there it is offered only with keep: what
// to hand the background (Host.pickFolderKeeping), which holds it and the
// folder picked for the popup's next opening. Without keep the popup offers
// the recent folders alone.
function folderControl(start, keep) {
  const saveDir = () => (uiState.view.settings && uiState.view.settings.saveDir) || "";
  let dir = sameFolder(start, saveDir()) ? "" : start || "";
  const path = el("b", { class: "path" });
  const paint = () => { path.textContent = dir || saveDir(); };
  const pick = (d) => { dir = sameFolder(d, saveDir()) ? "" : d; paint(); };
  const windowed = document.body.classList.contains("windowed");
  const kept = !windowed && keep && Host.pickFolderKeeping;
  const change = folderChooser(null, () => dir || saveDir(), pick, windowed || kept ? async () => {
    try {
      const r = kept ? await Host.pickFolderKeeping(dir || saveDir(), keep()) : await call("browseFolder", { start: dir || saveDir() });
      if (kept) Host.takeDraft(); // the popup stayed open: the answer is here, not for the next opening
      if (r && r.dir) pick(r.dir);
    } catch (e) { toast(e.message, true); }
  } : null);
  paint();
  const root = el("div", {}, el("div", { class: "row" }, el("span", { class: "muted" }, "Save to"), path, change.button), change.box);
  return { root, get: () => dir, set: pick, reset() { dir = ""; paint(); }, paint };
}

// folderSwitch is Download as folder on a card: the switch (row), once
// switched on by hand the step asking where to extract (ask), and for an
// encrypted archive the form asking its password (pass): it keeps
// downloading meanwhile. A split archive's group card has one for all its
// parts: the engine sets every part from any one of them.
function folderSwitch(getId, getPassId) {
  const set = (params, okText) => act("setFolder", { id: getId(), ...params }, okText);
  const on = el("input", { type: "checkbox", onchange: () => set({ on: on.checked }) });
  const tag = el("span", { class: "badge dim" }, "unavailable");
  const row = el("label", { class: "switch fold", hidden: true }, on, "Download as folder", tag);
  row.title = "Extract the archive while it downloads: you get the folder, not the archive";
  const into = el("b", { class: "path" });
  const change = folderChooser(getId, () => into.textContent, (dir) => set({ into: dir }, "Extracting into " + dir));
  const ask = el("div", { class: "extract fold", hidden: true },
    el("div", { class: "row" },
      el("span", { class: "grow" }, "Extract into ", into),
      change.button,
      el("button", { class: "small primary", onclick: () => set({ into: into.textContent }, "Extracting into " + into.textContent) }, "Start")),
    change.box);
  // Declining the folder or the password: in the ⋯ menu, where it doesn't crowd the answer.
  const asFile = () => set({ on: false }, "Downloading it as a file");
  const passWhy = el("span", { class: "grow" });
  const passIn = el("input", { type: "password", class: "grow", "aria-label": "Archive password", placeholder: "", autocomplete: "off" });
  const pass = el("form", { class: "extract fold pass", hidden: true, onsubmit: (e) => {
    e.preventDefault();
    const password = passIn.value;
    if (!password) return;
    passIn.value = "";
    act("setArchivePassword", { id: getPassId(), password }, "Trying the password");
  } },
    el("div", { class: "row" }, passWhy, passIn, el("button", { class: "small primary" }, "Unlock")));
  // v: a folderView or setFolderView, or null for neither.
  function update(v) {
    setPartHidden(pass, !(v && v.password));
    if (v && v.password) {
      passWhy.textContent = v.password.wrong ? "Wrong password. Try another:" : "Password:";
      passWhy.classList.toggle("bad", v.password.wrong);
    }
    // Not an archive at all (the engine's "Only a .zip, .7z or .rar …"): an option that can never apply is not worth showing.
    setPartHidden(row, !(v && v.toggle) || (!v.toggle.on && /^Only a \./.test(v.toggle.reason)));
    if (v && v.toggle) {
      on.checked = v.toggle.on;
      on.disabled = v.toggle.disabled;
      tag.hidden = !v.toggle.disabled;
      tag.title = v.toggle.reason;
    }
    setPartHidden(ask, !(v && v.ask));
    if (v && v.ask) into.textContent = v.ask.prefill;
  }
  return { row, pass, ask, update, asFile, declinable: (v) => !!(v && (v.password || v.ask)) };
}

// keepSelect is a Download as folder's archive keeping (lib/folder.js
// keepView): what it does with the archive, set for the download or its
// whole Set until any of it is freed, with a line on what it means.
function keepSelect(getId) {
  const sel = el("select", { "aria-label": "Archive", onchange: () => act("setFolder", { id: getId(), keep: sel.value }, "Saved") });
  const help = el("div", { class: "muted" });
  const root = el("div", { class: "extract fold keep", hidden: true },
    el("div", { class: "row" }, el("span", { class: "muted" }, "Archive"), sel), help);
  function update(k) {
    root.hidden = !k;
    if (!k) return;
    if (!sel.options.length) sel.replaceChildren(...k.options.map(([v, text]) => el("option", { value: v }, text)));
    if (document.activeElement !== sel) sel.value = k.value;
    sel.disabled = k.disabled;
    sel.title = k.reason;
    help.textContent = k.decided ? `${k.decided}. ${k.help}` : k.help;
  }
  return { root, update };
}

// squareRow is a share (0 to 100) as one row of the file's squares, where
// there is no map of a file to show: a group's sum, an extraction, a server
// that sends none. The square at the front fills as the share grows.
function squareRow(cls) {
  const root = el("div", { class: "chunks flat " + cls, role: "img" }, Array.from({ length: 32 }, () => el("i")));
  root.style.cssText = "--rows: 1; --cols: 32";
  let shown = "";
  return {
    root,
    set(pct) {
      const fill = rowFill(pct, 32);
      const sig = fill.map((p) => Math.round(p * 9)).join("");
      if (sig === shown) return;
      shown = sig;
      root.setAttribute("aria-label", `${Math.round(+pct || 0)}%`);
      fill.forEach((p, i) => {
        const cell = root.children[i];
        const c = p >= 1 ? "got" : p > 0 ? "part" : "";
        if (cell.className !== c) cell.className = c;
        cell.style.setProperty("--p", p);
      });
    },
  };
}

// extractBar is a Download as folder's extraction under the download's own
// squares: how far it is, and what it is doing or waiting for (extractView).
function extractBar() {
  const row = squareRow("xrow fold");
  const bar = row.root;
  bar.hidden = true;
  const line = el("div", { class: "sub muted num fold", hidden: true });
  return {
    bar, line,
    update(v) {
      setPartHidden(bar, !v);
      setPartHidden(line, !v);
      if (!v) return;
      row.set(v.percent);
      line.textContent = v.text;
    },
  };
}

// paintTile shows a status tile (lib/list.js tileOf): its tone and icon, or a
// queued download's place in the queue. label is what it says to a screen
// reader and on hover.
function paintTile(tile, t, place, label) {
  const cls = "n st-tile " + t.kind;
  const sig = [cls, t.icon, place, label].join("|");
  if (tile.dataset.sig === sig) return;
  tile.dataset.sig = sig;
  tile.className = cls;
  tile.title = label;
  tile.setAttribute("aria-label", label);
  tile.replaceChildren(t.icon ? icon(t.icon) : String(place || ""));
}

// chunkGrid is the file as squares, from the engine's map of it: "." missing,
// a letter on disk and written by connection mapBy[a=0, b=1…], a digit being
// fetched right now by mapBy[digit], each in that connection's colour; "#" on
// disk from before this run, in the accent. A square only partly written shows
// how much (d.mapPart, see partTiles in lib/uirules.js). The file shows the sum.
function chunkGrid(rows) {
  const root = el("div", { class: "chunks", role: "img", hidden: true });
  root.style.setProperty("--rows", rows);
  let shown = "";
  return {
    root,
    update(d, reserve = false) {
      const map = (d && d.map) || "";
      root.hidden = !map && !reserve;
      if (!map) {
        if (shown) root.replaceChildren();
        shown = "";
        if (reserve) {
          root.style.setProperty("--cols", 1);
          root.setAttribute("aria-label", "Piece progress unavailable");
        }
        return;
      }
      const by = (d.mapBy || []).map((ifc) => ifaceHue(ifc, uiState.view));
      const part = partTiles(d.mapPart, map.length);
      const sig = map + (d.mapFill || "") + (d.mapPart || "") + by.join();
      if (sig === shown) return;
      shown = sig;
      root.setAttribute("aria-label", `${Math.round(percent(d))}% downloaded`);
      root.style.setProperty("--cols", Math.ceil(map.length / rows));
      while (root.children.length < map.length) root.append(el("i"));
      while (root.children.length > map.length) root.lastChild.remove();
      let cell = root.firstElementChild, i = 0;
      for (const c of map) {
        const got = c >= "a" && c <= "j";
        const p = part[i];
        const cls = c === "#" ? "on" : c === "." ? (p ? "part" : "") : got ? "got" : "now";
        if (cell.className !== cls) cell.className = cls;
        const color = cls === "now" ? by[+c] || "" : got ? by[c.charCodeAt(0) - 97] || "" : cls === "part" ? (p.who >= 0 && by[p.who]) || "var(--accent)" : "";
        if (cell.dataset.color !== color) { cell.dataset.color = color; cell.style.color = color; }
        if (cls === "part") cell.style.setProperty("--p", p.n / 9);
        if (cls === "now") cell.style.setProperty("--f", frontFill((d.mapFill || "")[i], p, !!d.mapPart));
        cell = cell.nextElementSibling;
        i++;
      }
    },
  };
}

// A download's row: its name, its file as squares, its two numbers and its
// buttons at a fixed height, then a line saying what it does and through
// which connections. What asks for an answer (a password, a folder, a failed
// link) follows under it. Its Details show beside the list (popup.js detail).
function makeCard(id) {
  let d = null; // the download as last shown

  const num = el("span", { class: "n st-tile", role: "img" }); // what it does now, or its place in the queue
  const grip = el("span", { class: "grip", title: "Drag onto another queued download to move it", hidden: true }, icon("grip"));
  let queuePlace = 0;
  const name = el("span", { class: "name", title: "" });
  const status = el("span", { class: "badge st" });
  const vpn = el("span", { class: "badge dim" });
  const showDone = iconButton("folder", "Show in folder", () => act("showInFolder", { id }));
  const dropDone = iconButton("close", "Remove from list (files stay)", () => removeWithUndo([id]));

  const grid = chunkGrid(3);
  const row = squareRow(""); // where the engine sends no map of the file
  const bar = row.root;
  const prog = el("div", { class: "prog" }, grid.root, bar);
  const numsMain = el("b", { class: "num" });
  const numsSub = el("small", { class: "muted num" });
  const nums = el("div", { class: "nums" }, numsMain, numsSub);
  const left = el("span", { class: "num left" }); // an error, or what a torrent uploads or offers
  const pause = iconButton("pause", "Pause", () => act("pause", { id }));
  const resume = iconButton("play", "Resume", () => act("resume", { id }));
  // A queued download moves one place with these, or by dragging it onto another queued one.
  const moveUp = iconButton("up", "Move up", () => moveDownload(id, "up"));
  const moveDown = iconButton("down", "Move down", () => moveDownload(id, "down"));
  // The "⋯" menu: Show in folder, Copy link, Remove….
  const { folder: menuFolder, copy: menuCopy } = fileItems(id, () => d && d.url);
  const menuRemove = menuItem("Remove…", () => removeDownload(id, ask));
  // A queued download moves with these, or by dragging it onto another queued one.
  const menuNext = menuItem("Move to top", () => moveDownload(id, "first"));
  const menuLast = menuItem("Move to bottom", () => moveDownload(id, "last"));
  // Starts at once, whatever Downloads at once says.
  const menuNow = menuItem("Start now", () => act("startNow", { id }));
  // Record the site's clicks: the site has no recipe yet, so a link that
  // expires later would need someone at the browser. Recording now, while
  // someone is here, lets DMS² renew it alone. Only an offer: nothing records
  // without the click. In the menu, and explained in Details.
  const record = () => act("recordRecipe", { id }, "Click through the page in the window that opens");
  const menuRecord = menuItem("Record the site's clicks…", record);
  const menuAsFile = menuItem("Download as a file instead", () => fold.asFile());
  const fin = doneActions(id);
  const menu = el("div", { class: "menu", role: "menu", hidden: true }, menuNow, menuNext, menuLast, fin.open, menuFolder, menuCopy, fin.again, menuRecord, menuAsFile, menuRemove, fin.del);
  const more = menuButton(() => menu);
  const openDetails = iconButton("details", "Details", () => (detail.id === id ? closeDetail() : showDetail(id)));
  // Details and More end the row, so they stay put while the buttons before them change (Pause for Resume, the arrows).
  const tools = el("span", { class: "end" }, moveUp, moveDown, pause, resume, showDone, dropDone, openDetails, el("span", { class: "more" }, more, menu));
  const sub = el("span", { class: "muted num" });
  const via = el("span", { class: "via muted num" }); // which interfaces, how many connections each
  const mini = el("span", { class: "mini num" }); // the same in a narrow list: colours and counts by the name
  // A failed download's way on, in words where the reason is read; the play button would say Resume.
  const retry = el("button", { class: "small primary", hidden: true, onclick: () => act("resume", { id }) }, "Retry");
  const busy = el("span", { class: "busyin" }); // "Server busy on Wi-Fi": the busy ring's meaning, without hover
  const line = el("div", { class: "what" }, status, retry, vpn, left, busy, via, sub);
  const extract = extractBar();

  // Popups can't show confirm dialogs, so removing an unfinished download asks
  // inline; a Download as folder deletes or keeps its folder too.
  let wording = removeWording(null);
  const delButton = el("button", { class: "small danger", onclick: () => act("remove", { id, deleteFile: true }, wording.deleted) });
  const keepButton = el("button", { class: "small primary", "data-keep": "", onclick: () => act("remove", { id, deleteFile: false }, wording.kept) });
  const ask = confirmRow("Remove this download?", keepButton, delButton);

  // Interfaces that failed, on the card; all of them in Details.
  const cardConns = el("div", { class: "conns num" });
  const allConns = el("div", { class: "conns num" });
  const cardRows = new Map();
  const allRows = new Map();

  // Record recipe: the site has no recipe yet, so a link that expires later
  // would need someone at the browser. Recording now, while someone is here,
  // lets DMS² renew it alone. Only an offer: nothing records without the click.
  const recordSection = el("section", {}, el("h3", { class: "mk" }, "Site"),
    el("p", { class: "muted" }, "Record your clicks through the site once, and DMS² renews this link by itself when it expires."),
    el("button", { class: "small", onclick: record }, "Record the site's clicks"));

  // The add step: a torrent waits here until its files and folder are chosen.
  const picker = pickStep(id);

  // Download as folder: its switch, and where to extract once switched on by hand.
  const fold = folderSwitch(() => id, () => id);
  const chooser = (current, chosen, other) => folderChooser(() => id, current, chosen, other);

  // Details, in sections: Connections, Folder, File, Checks.
  const section = detailSection;
  // An HTTP download's own speed limit, on top of the connections' and the global one.
  const limitIn = el("input", { type: "number", min: 0, step: "any", placeholder: "none", id: "limit-" + id,
    onchange: () => act("setLimit", { id, limit: speedFromUnit(Number(limitIn.value) || 0) }, "Saved") });
  const limitLabel = el("label", { for: "limit-" + id, class: "muted" });
  const limitUnit = el("span", { class: "muted" }); // the unit in the field itself
  const limitRow = el("div", { class: "row" }, limitLabel, limitIn, limitUnit);
  // Each connection's share of the speed, as a bar of its colour.
  const share = el("div", { class: "share", "aria-hidden": "true" });
  const legend = el("span", { class: "info", tabindex: "0", "aria-label": "What the tiles show" });
  const connSection = section("Connections", share, allConns, limitRow);
  connSection.firstChild.append(" ", legend);

  const foldExtracting = el("div", {}, "Extracting as a folder");
  // Extract into, while unfinished: Change… moves what is extracted (the
  // engine does the move; the state shows how it went).
  const moveInto = el("span", { class: "path grow" });
  const moveWarn = el("div", { class: "muted" });
  const moveErr = el("div", { class: "bad" });
  const moveChange = chooser(() => (d && d.folder && d.folder.into) || "", (dir) => act("setFolder", { id, into: dir }, "Moving to " + dir));
  const foldMove = el("div", {},
    el("div", { class: "row" }, el("span", { class: "muted" }, "Extract into"), moveInto, moveChange.button),
    moveChange.box, moveWarn, moveErr);
  const foldKeep = keepSelect(() => id);
  const foldFacts = el("dl", { class: "facts" });
  // Once set up, the switch is here, not on the card (folderSettled).
  const foldOn = folderSwitch(() => id, () => id);
  const foldSection = section("Folder", foldOn.row, foldExtracting, foldMove, foldKeep.root, foldFacts);

  const fileFacts = el("dl", { class: "facts" });
  // Save folder of an unfinished HTTP download that is paused or queued: Change…
  // moves the partial file (the engine does the move). A running one asks to be
  // paused first, as it has the file open.
  const dirPath = el("span", { class: "path grow" });
  const dirChange = chooser(() => (d && d.dir) || "", (dir) => act("setDir", { id, dir }, "Moving to " + dir), () => act("pickDir", { id }));
  const dirMove = el("div", { hidden: true },
    el("div", { class: "row" }, el("span", { class: "muted" }, "Save folder"), dirPath, dirChange.button),
    dirChange.box);
  // File name of an unfinished HTTP download: Rename… changes it, the partial file following. The
  // engine says when it can't (a download as folder, a split archive's part): then only its note shows.
  const nameText = el("span", { class: "path grow" });
  const nameInput = el("input", { type: "text", class: "grow", spellcheck: "false", autocomplete: "off", "aria-label": "File name" });
  const nameSave = () => { nameBox.hidden = false; act("renameFile", { id, name: nameInput.value }, "Renamed").then(() => { nameBox.hidden = true; }); };
  nameInput.addEventListener("keydown", (e) => {
    if (e.key === "Enter") { e.preventDefault(); nameSave(); } else if (e.key === "Escape") { e.stopPropagation(); nameBox.hidden = true; nameBtn.focus(); }
  });
  const nameBtn = el("button", { type: "button", class: "small", onclick: () => {
    nameBox.hidden = !nameBox.hidden;
    if (nameBox.hidden) return;
    nameInput.value = (d && d.filename) || "";
    nameInput.focus();
    nameInput.setSelectionRange(0, nameInput.value.lastIndexOf(".") > 0 ? nameInput.value.lastIndexOf(".") : nameInput.value.length);
  } }, "Rename…");
  const nameBox = el("div", { class: "row", hidden: true }, nameInput, el("button", { type: "button", class: "small primary", onclick: nameSave }, "Save"));
  const nameNote = el("div", { class: "muted", hidden: true });
  const nameRow = el("div", { hidden: true }, el("div", { class: "row" }, el("span", { class: "muted" }, "File name"), nameText, nameBtn), nameBox, nameNote);
  const tfiles = torrentFilesPart(id, () => d);
  const summaryLine = el("p", { class: "muted num", style: "margin: 0 0 var(--s2)" });
  const fileSection = section("File", summaryLine, nameRow, dirMove, fileFacts);
  // A torrent's swarm: who it meets, what it has sent, through what.
  const swarmFacts = el("dl", { class: "facts" });
  const swarmSection = section("Swarm", swarmFacts);
  // Mirrors: each source of the file, who uses it, and why one was dropped.
  const mirrorList = el("div", { class: "conns mirrors num" });
  const mirrorSection = section("Mirrors", mirrorList);

  const srcSum = sourceSumPart(id, () => d);
  const activity = activityPart(id);

  // Details: shown in the pane beside the list, or the sheet over it, while
  // this download is the one opened (popup.js detail). A bigger map on top.
  const bigGrid = chunkGrid(3);
  const bigSpeed = el("b");
  const bigLeft = el("span", { class: "muted" });
  const bigNums = el("div", { class: "read num" }, bigSpeed, bigLeft);
  const details = el("details", { ontoggle: () => { activity.reset(); if (d) update(d); } },
    el("summary", {}, "Details"), bigGrid.root, bigNums, connSection, swarmSection, recordSection, mirrorSection, foldSection, tfiles.section, fileSection, srcSum.sourceSection, srcSum.checkSection, activity.section);
  function syncDetail() {
    const on = detail.id === id;
    if (on && details.parentNode !== detail.body) {
      detail.body.replaceChildren(details);
      details.open = true;
    }
    if (!on && details.open) {
      details.open = false;
      details.remove();
    }
    if (on) detail.title.textContent = d.filename || d.url;
    root.classList.toggle("detailed", on);
    openDetails.setAttribute("aria-expanded", String(on));
  }

  // A link that needs its landing page: a button on the row; Details opens only when it is clicked.
  const needsPageBtn = el("button", { class: "small", hidden: true, onclick: () => {
    showDetail(id);
    srcSum.editSource(true);
    srcSum.page.focus();
  } }, "Needs the page");
  // An SFTP server's key the engine hasn't met: nothing was sent to it; Trust keeps the key, Remove cancels.
  const trustText = el("span", { class: "grow" });
  const trust = el("div", { class: "extract fold", hidden: true }, el("div", { class: "row" }, trustText,
    el("button", { class: "small primary", onclick: () => act("trustHostKey", { id }, "Key trusted") }, "Trust")));
  const extras = [extract.bar, extract.line, cardConns, needsPageBtn, trust, picker.root, fold.row, fold.pass, fold.ask, ask];
  // The name and its connections share the first line: the connections never squeeze the squares.
  const root = el("div", { class: "card", tabindex: "-1", "data-id": id }, num, el("span", { class: "title" }, grip, name, mini), tools, prog, nums, line, ...extras, fin.ask);
  const queued = () => d && d.status === "queued";
  const takes = () => d && (d.status === "queued" || d.status === "running"); // a drop: its place, or its slot
  root.addEventListener("dragstart", (e) => {
    e.dataTransfer.setData(DRAG_TYPE, id);
    e.dataTransfer.effectAllowed = "move";
  });
  root.addEventListener("dragover", (e) => {
    if (!takes() || !e.dataTransfer.types.includes(DRAG_TYPE)) return;
    e.preventDefault();
    root.classList.add("drop");
  });
  root.addEventListener("dragleave", () => root.classList.remove("drop"));
  root.addEventListener("drop", (e) => {
    root.classList.remove("drop");
    const from = e.dataTransfer.getData(DRAG_TYPE);
    if (!from || !takes()) return;
    e.preventDefault();
    dropOn(from, id);
  });

  let lineSig = ""; // the finished line as last drawn
  function update(next) {
    d = next;
    const torrent = d.kind === "torrent";
    const done = finished(d) && d.label !== "Checksum mismatch";
    syncDetail();
    root.classList.toggle("sel", uiState.isSelected(id));
    // A finished line never changes: with thousands listed, redrawing each every second adds up.
    const sig = done ? JSON.stringify(d) + details.open : "";
    if (done && sig === lineSig) return;
    lineSig = sig;
    const s = statusLine(d);
    // One line: finished, or waiting in the queue with nothing fetched yet.
    const resting = !done && collapsed(d);
    const slim = done || resting || (d.status === "queued" && !d.done && !s.error);
    root.classList.toggle("line", done);
    root.classList.toggle("one", slim);
    name.textContent = name.title = d.filename || d.url;
    vpn.textContent = VPN_TEXT[d.vpn] || "";
    vpn.hidden = done || !VPN_TEXT[d.vpn];
    status.textContent = d.label;
    status.className = "badge st " + (d.tone || "");
    // Its section's heading says it, unless it says more (Checking, Extracting) or warns.
    status.hidden = resting ? !["Waiting for VPN", "Waiting for drive"].includes(d.label) : slim || !!d.plain;
    dropDone.hidden = !done;
    showDone.hidden = !done || !(d.actions || {}).showInFolder;
    paintTile(num, tileOf(d), queuePlace, d.label);
    const nm = rowNums(d);
    numsMain.textContent = resting ? (d.status === "paused" ? [nm.main, nm.sub].filter(Boolean).join(" \u00b7 ") : "") : nm.main;
    numsSub.textContent = resting ? "" : nm.sub;
    numsSub.hidden = !numsSub.textContent;

    const choosing = d.status === "choosing";
    const seeding = d.status === "seeding";
    const nFiles = d.fileCount || 0; // the list itself comes with the picker
    // A paused torrent restored from disk may have metadata but no piece map until it runs.
    const reserveGrid = torrent && d.size > 0 && !done && !seeding && !choosing;
    grid.update(seeding || slim ? null : d, reserveGrid && !slim);
    bar.hidden = seeding || slim || !grid.root.hidden;
    prog.hidden = grid.root.hidden && bar.hidden;
    root.classList.toggle("idle", d.status !== "running");
    row.set(percent(d));
    bigGrid.update(details.open && !done ? d : null, details.open && reserveGrid);
    bigSpeed.textContent = details.open ? nm.main : "";
    bigLeft.textContent = details.open ? [s.left, d.status === "running" ? `${fmtETA(d.eta)} left` : ""].filter(Boolean).join(" · ") : "";
    const up = seedLine(d, uiState.view.settings);
    const errIfc = s.error ? errorSource(d) : "";
    const leftText = resting && ["Waiting for VPN", "Waiting for drive"].includes(d.label) ? "" : s.error ? s.error : resting && d.note === "kept until its set is extracted" ? d.note : choosing && nFiles ? `${plural(nFiles, "file")} · ${fmtBytes(d.filesSize || 0)}` : seeding ? up : "";
    const leftSig = [leftText, errIfc && ifaceName(errIfc, uiState.view, uiState.view.settings), errIfc && ifaceHue(errIfc, uiState.view)].join("|");
    if (left.dataset.sig !== leftSig) {
      left.dataset.sig = leftSig;
      if (errIfc) { // the error leads with its connection's dot and name
        const dot = el("i", { class: "dot" });
        dot.style.color = ifaceHue(errIfc, uiState.view);
        left.replaceChildren(dot, ifaceName(errIfc, uiState.view, uiState.view.settings) + ": " + leftText);
      } else left.textContent = leftText;
    }
    left.classList.toggle("bad", !!s.error);
    left.hidden = !left.textContent;
    // Queued on one line: its number and its section say that it waits.
    sub.textContent = s.error || slim ? "" : [!seeding && torrent ? up : "", s.sub].filter(Boolean).join(" · ");
    sub.hidden = !sub.textContent;
    const used = s.error || resting ? [] : viaLinks(d, (uiState.view.interfaces || []).map((x) => x.id));
    via.hidden = mini.hidden = !used.length;
    const count = (ifc) => (torrent ? plural(d.links[ifc].conns, "peer") : plural(d.links[ifc].conns, "request"));
    const nameOf = (ifc) => ifaceName(ifc, uiState.view, uiState.view.settings);
    // A connection held back (the server busy, backing off) says "busy" in words; why on hover and in Details.
    const held = (ifc) => (d.links[ifc].tone === "warn" ? d.links[ifc].label : "");
    // Each held one with its own reason ("Wi-Fi: Server busy", "Ethernet: Retrying soon"), its first part only.
    const heldText = used.filter((ifc) => held(ifc)).map((ifc) => nameOf(ifc) + ": " + held(ifc).split(" · ")[0]).join(", ");
    busy.textContent = heldText;
    busy.hidden = !heldText;
    const viaSig = used.map((ifc) => [nameOf(ifc), count(ifc), held(ifc), ifaceHue(ifc, uiState.view)]);
    const says = (ifc) => [`${nameOf(ifc)}: ${count(ifc)}`, held(ifc)].filter(Boolean).join(" · ");
    const entry = (ifc, text) => {
      const dot = el("i", { class: "dot" });
      dot.style.color = ifaceHue(ifc, uiState.view);
      return el("span", { class: held(ifc) ? "held" : "", title: says(ifc) }, dot, text, held(ifc) ? el("b", {}, " · busy") : null);
    };
    fresh(via, viaSig, () => used.map((ifc) => entry(ifc, `${nameOf(ifc)} ${count(ifc)}`)));
    // By the name: each connection's tile with how many it has open; its name on hover and to a screen reader.
    fresh(mini, viaSig, () => used.map((ifc) => {
      const tile = el("span", { class: "ctile", role: "img", "aria-label": says(ifc), title: says(ifc) }, el("span", {}, String(d.links[ifc].conns)));
      tile.style.color = ifaceHue(ifc, uiState.view);
      if (held(ifc)) tile.classList.add("busy"); // a ring instead of a fill
      return el("span", {}, tile);
    }));
    line.hidden = done || (slim && left.hidden && vpn.hidden && status.hidden && !(resting && d.status === "failed" && (d.actions || {}).resume));
    extract.update(slim ? null : extractView([d]));

    const can = d.actions || {};
    pause.hidden = !can.pause;
    pause.title = pause.ariaLabel = seeding ? "Stop seeding" : "Pause";
    retry.hidden = !(can.resume && d.status === "failed");
    resume.hidden = !can.resume || !retry.hidden;
    menuFolder.hidden = !can.showInFolder;
    menuRemove.hidden = !can.remove; // a torrent being added has its own Cancel
    menuRemove.textContent = d.partialFile ? "Remove…" : "Remove"; // the dots only where a question follows
    grip.hidden = !queued();
    menuCopy.hidden = !d.url;
    menuRecord.hidden = recordSection.hidden = !can.recordRecipe;
    menuNow.hidden = menuNext.hidden = menuLast.hidden = !queued();
    // At an end of the queue an arrow keeps its place, unseen, so pause and ⋯ line up from row to row.
    moveUp.hidden = moveDown.hidden = !queued();
    const at = uiState.queue.at.get(id); // the page's count of the queue (ui-state.js), not a scan of every download
    moveUp.style.visibility = queued() && at === 0 ? "hidden" : "";
    moveDown.style.visibility = queued() && at === uiState.queue.len - 1 ? "hidden" : "";
    limitRow.hidden = torrent;
    legend.dataset.tip = `The number on a connection's tile is how many ${torrent ? "peers" : "requests"} it has open. A ring around it means the server is holding it back.`;
    limitLabel.textContent = `Speed limit (${speedUnitLabel()})`;
    limitUnit.textContent = speedUnitLabel();
    if (document.activeElement !== limitIn) limitIn.value = unitField(d.limit);
    root.draggable = queued();
    more.parentElement.hidden = choosing;
    fin.sync(d, done || d.label === "Checksum mismatch");
    openDetails.hidden = choosing;

    picker.update(d, choosing);

    // Download as folder: its switch and the step while it waits for a
    // folder on the card, the rest in its section in Details.
    const fv = folderView(d, uiState.view.settings);
    const settled = folderSettled(fv);
    fold.update(fv);
    if (settled || (resting && !(fv && fv.ask))) setPartHidden(fold.row, true);
    foldOn.update(settled || (resting && fv && !fv.ask) ? { toggle: fv.toggle } : null);
    menuAsFile.hidden = !fold.declinable(fv);
    if (fv && fv.ask) sub.hidden = true; // the engine's "choose a folder" says what the step shows
    if (fv && fv.password) sub.hidden = true; // the engine's "needs the archive's password" says what the form asks
    foldSection.hidden = !fv || !(settled || resting || fv.extracting || fv.move || fv.keep || fv.facts.length);
    foldKeep.update(fv && fv.keep);
    if (fv) {
      foldExtracting.hidden = !fv.extracting;
      foldMove.hidden = !fv.move;
      if (fv.move) {
        moveInto.textContent = fv.move.moving ? `${fv.move.into} → ${fv.move.moving}` : fv.move.into;
        moveWarn.textContent = fv.move.warning;
        moveWarn.hidden = !fv.move.warning;
        moveErr.textContent = fv.move.error;
        moveErr.hidden = !fv.move.error;
      }
      foldFacts.hidden = !fv.facts.length;
      fresh(foldFacts, fv.facts, () => fv.facts.flatMap(([k, v]) =>
        [el("dt", {}, k), el("dd", { class: k === "Renamed" ? "lines" : "" }, v)]));
    }
    wording = removeWording(d);
    ask.text.textContent = d.done > 0 ? `Remove this download? ${fmtBytes(d.done)} is downloaded.` : "Remove this download?";
    delButton.textContent = wording.del;
    keepButton.textContent = wording.keep;

    // The interfaces: those with a problem on the card, all in Details.
    const ids = Object.keys(d.links || {}).sort((a, b) =>
      ifaceName(a, uiState.view, uiState.view.settings).localeCompare(ifaceName(b, uiState.view, uiState.view.settings)));
    // Held back shows on the connection's colour; failed gets a row with why, and Retry.
    const problems = new Set(problemLinks(d));
    const shown = ids.filter((ifc) => problems.has(ifc) && d.links[ifc].tone !== "warn");
    setPartHidden(cardConns, done || resting || !shown.length);
    renderLinks(id, d, cardConns, cardRows, shown);
    connSection.hidden = done || !ids.length;

    if (done) for (const n of extras) setPartHidden(n, true);
    setPartHidden(trust, done || !d.hostKey);
    if (d.hostKey) trustText.textContent = `Trust ${d.hostKey.host}? Its key is ${d.hostKey.fingerprint}. Nothing, not even your login, has been sent to it.`;
    // A button on the row, never a sheet opening by itself: the user may be typing in the search.
    needsPageBtn.hidden = done || torrent || !ids.some((ifc) => d.links[ifc].status === "needs-page");
    if (!details.open) return; // the rest is only drawn while Details is open
    renderLinks(id, d, allConns, allRows, ids);
    const fast = ids.filter((ifc) => d.links[ifc].speed > 0);
    fresh(share, fast.map((ifc) => [ifc, Math.round(d.links[ifc].speed / 1e5), ifaceHue(ifc, uiState.view)]), () => fast.map((ifc) => {
      const part = el("i");
      part.style.flexGrow = d.links[ifc].speed;
      part.style.color = ifaceHue(ifc, uiState.view);
      return part;
    }));
    share.hidden = fast.length < 2; // one connection has all of it: nothing to compare

    const movable = canMoveFolder(d);
    dirMove.hidden = !movable;
    dirPath.textContent = d.dir || "";
    dirPath.title = d.dir || "";
    // A torrent: its swarm in a section of its own, then what identifies it under Torrent.
    connSection.firstChild.firstChild.textContent = torrent ? "Peers" : "Connections";
    fileSection.firstChild.textContent = torrent ? "Torrent" : "File";
    swarmSection.hidden = !torrent;
    if (torrent) {
      const r = d.ratio || 0;
      const swarm = [
        ["Peers", d.inSwarm ? `${plural(d.peers || 0, "peer")} · ${plural(d.seeds || 0, "seed")}${d.swarm > (d.peers || 0) ? ` · ${d.swarm} known` : ""}` : "Not in the swarm"],
        ["Sent", d.uploaded > 0 ? `${fmtBytes(d.uploaded)} · ratio ${r > 0 && r < 0.01 ? "< 0.01" : r.toFixed(2)}` : "Nothing yet"],
        ["VPN", VPN_TEXT[d.vpn] || "Off"],
      ];
      fresh(swarmFacts, swarm, () => swarm.flatMap(([k, v]) => [el("dt", {}, k), el("dd", {}, v)]));
    }
    const facts = torrent ? [
      ["Save folder", d.dir],
      ["Info hash", d.infoHash],
      ["Magnet link", d.url],
    ] : [
      ["Save folder", movable || d.folder && d.folder.on ? "" : d.dir], // a folder's place is under Folder; a movable one has Change…
      ["Transfer", d.plainHttp ? PLAIN_HTTP : ""],
    ];
    // A link stays on one line, cut short; all of it shows on hover. Links and the folder have a copy button, and an open one where they can be opened.
    fresh(fileFacts, [facts, !!can.showInFolder], () => facts.filter(([, v]) => v).flatMap(([k, v]) =>
      [el("dt", {}, k), k === "Save folder" ? linkCell(v, "folder", can.showInFolder && (() => act("showInFolder", { id })), false)
        : k.endsWith("link") ? linkCell(v, "link", null)
        : v === PLAIN_HTTP ? plainHTTPCell()
        : el("dd", { class: k === "Info hash" ? "mono" : "" }, v)]));
    const nameOfIfc = (ifc) => ifaceName(ifc, uiState.view, uiState.view.settings);
    summaryLine.textContent = done ? [finishedSummary(d, nameOfIfc), finishedVerdict(d, uiState.view.interfaces, nameOfIfc)].filter(Boolean).join(" · ") : "";
    summaryLine.hidden = !summaryLine.textContent;
    const canRename = !!(d.actions || {}).rename;
    nameRow.hidden = !canRename && !d.renameNote;
    nameBtn.hidden = !canRename;
    if (!canRename) nameBox.hidden = true;
    nameText.textContent = nameText.title = d.filename || "";
    nameNote.textContent = d.renameNote || "";
    nameNote.hidden = !d.renameNote;
    fileSection.hidden = !fileFacts.children.length && summaryLine.hidden && dirMove.hidden && nameRow.hidden;

    const mirrors = mirrorRows(d, (ifc) => ifaceName(ifc, uiState.view, uiState.view.settings));
    mirrorSection.hidden = !mirrors.length;
    fresh(mirrorList, mirrors, () => mirrors.flatMap((m) => [
      el("span", { class: "mono one-line", title: m.url }, m.host),
      m.dropped ? el("span", { class: "badge bad" }, "Dropped") : el("span", { class: "muted" }, m.users.join(", ") || "unused"),
      m.dropped ? el("div", { class: "why" }, m.dropped) : null,
    ].filter(Boolean)));

    if (torrent) {
      activity.section.hidden = true; // a torrent keeps no log
      if (details.open && !choosing) tfiles.load();
      else if (choosing) tfiles.section.hidden = true;
    } else activity.load();

    srcSum.update(d, torrent, done);
  }

  return { root, update, number(n) { if (n !== queuePlace) { queuePlace = n; if (d) paintTile(num, tileOf(d), queuePlace, d.label); } } };
}

// A Metalink's files, or a split archive's parts, as one card: their progress added up, pause, resume
// and remove for all of them, and the files' own cards inside.
function makeGroupCard(gid) {
  let g = null; // the group as last shown
  let open = false;
  const ids = () => (g ? g.items.map((i) => i.d.id) : []);
  const each = async (method, params, okText, pick) => {
    // All at once: a pause answers only once its connections have closed.
    const ds = g.items.map((i) => i.d).filter((d) => !pick || pick(d));
    if (method === "remove") await removeMany(ds.map((d) => d.id), params.deleteFile);
    else await Promise.all(ds.map((d) => call(method, { id: d.id, ...params }).catch((e) => toast(e.message, true))));
    if (okText) toast(okText);
  };

  const num = el("span", { class: "n st-tile", role: "img" });
  let queuePlace = 0;
  const title = el("span");
  const count = el("span", { class: "badge dim" });
  const name = el("span", { class: "name" }, title, " ", count);
  const status = el("span", { class: "badge st" });
  const row = squareRow("");
  const bar = row.root;
  const left = el("span", { class: "muted num left" });
  const numsMain = el("b", { class: "num" });
  const pause = iconButton("pause", "Pause all files", () => each("pause", {}, "", (d) => d.actions && d.actions.pause));
  const resume = iconButton("play", "Resume all files", () => each("resume", {}, "", (d) => d.actions && d.actions.resume));
  const ask = confirmRow("Remove all these files' downloads?",
    el("button", { class: "small primary", "data-keep": "", onclick: () => each("remove", { deleteFile: false }, "Removed from list (files kept)") }, "Remove, keep files"),
    el("button", { class: "small danger", onclick: () => each("remove", { deleteFile: true }, "Removed, unfinished files deleted") }, "Remove and delete unfinished files"));
  const menuRemove = menuItem("Remove all…", () => {
    if (groupView(g.summary).partialFile) { setPartHidden(ask, false); ask.querySelector("[data-keep]").focus(); }
    else each("remove", { deleteFile: false }, "Removed from list (files kept)");
  });
  const menuAsFile = menuItem("Download as a file instead", () => fold.asFile());
  // A split archive's extraction that seems stuck starts over, as after a restart.
  const menuRetry = menuItem("Retry extraction", () => act("retryExtraction", { id: g.items[0].d.id }, "Extraction started over"));
  const menu = el("div", { class: "menu", role: "menu", hidden: true }, menuRetry, menuAsFile, menuRemove);
  const more = menuButton(() => menu);
  // A split archive is one Download as folder: its switch is here, not on its parts' cards.
  let foldId = "", passId = "";
  const fold = folderSwitch(() => foldId, () => passId);
  const keep = keepSelect(() => foldId);
  const extract = extractBar();
  // Once set up (folderSettled), the switch and the keeping fold away behind
  // "Folder options", leaving the download's and the extraction's progress.
  const optsSummary = el("summary", { onclick: (e) => {
    e.preventDefault();
    withListMotion(() => setOptionsOpen(!opts.open));
  } }, "Folder options");
  const opts = el("details", { class: "fold-opts", open: true }, optsSummary, fold.row, keep.root);
  function setOptionsOpen(on) {
    if (!on && opts.open) {
      exitPart(fold.row);
      exitPart(keep.root);
    }
    if (on) {
      cancelExit(fold.row);
      cancelExit(keep.root);
    }
    opts.open = on;
  }
  let wasSettled = false;
  // Open, it draws its files a hundred at a time: a Metalink can list thousands.
  const STEP = 100;
  let limit = STEP;
  const toggle = iconButton("chevron", "Show its files", () => withListMotion(() => { open = !open; limit = STEP; update(g); }));
  const files = el("div", { class: "group-files" });
  const moreFiles = el("button", { class: "small", onclick: () => withListMotion(() => { limit += STEP; update(g); }) });
  const root = el("div", { class: "card group", tabindex: "-1", "data-group": gid },
    num, name, el("span", { class: "end" }, toggle, pause, resume, el("span", { class: "more" }, more, menu)),
    el("div", { class: "prog" }, bar), el("div", { class: "nums" }, numsMain), el("div", { class: "what" }, status, left),
    extract.bar, extract.line, opts, fold.pass, fold.ask, ask, files, moreFiles);

  function update(next) {
    g = next;
    const v = groupView(g.summary);
    const ds = g.items.map((i) => i.d);
    title.textContent = name.title = g.summary.name;
    toggle.setAttribute("aria-expanded", String(open));
    root.classList.toggle("sel", ds.every((d) => uiState.isSelected(d.id)));
    const parts = g.summary.parts;
    count.textContent = `${g.items.length} ${parts ? "parts" : "files"}`;
    root.classList.toggle("parts", parts);
    const fv = parts ? setFolderView(ds, uiState.view.settings) : null;
    foldId = fv ? fv.id : "";
    passId = fv && fv.password ? fv.password.id : "";
    const xv = parts ? extractView(ds, g.summary.extractEta) : null;
    extract.update(xv);
    fold.update(fv);
    keep.update(fv && fv.keep);
    const settled = folderSettled(fv);
    if (settled !== wasSettled) setOptionsOpen(!settled); // folds once, then stays as the user leaves it
    wasSettled = settled;
    optsSummary.hidden = !settled;
    setPartHidden(opts, fold.row.hidden && keep.root.hidden);
    menuAsFile.hidden = !fold.declinable(fv);
    menuRemove.textContent = v.partialFile ? "Remove all…" : "Remove all";
    menuRetry.hidden = !parts || g.summary.finished || !ds.some((d) => d.folder && d.folder.on);
    // The engine retries a failing extraction by itself: that is not yet a final failure.
    const retrying = xv && ds.some((d) => d.folder && d.folder.set && d.folder.set.failing) && v.tone === "bad";
    status.textContent = retrying ? "Retrying extraction" : v.label;
    status.className = "badge st " + (retrying ? "warn" : v.tone);
    paintTile(num, v.finished ? { kind: "done", icon: "check" } : v.speed > 0 ? { kind: "run", icon: "down" } : queuePlace ? { kind: "", icon: "" } : { kind: "", icon: "pause" }, queuePlace, v.label);
    bar.parentElement.hidden = !!v.finished; // done: nothing left to show the progress of
    row.set(v.percent);
    // Beside the extraction's bar, this one says it is the download's.
    left.textContent = (xv ? "Download · " : "") + v.left;
    numsMain.textContent = v.speed > 0 ? fmtSpeed(v.speed) : "";
    pause.hidden = !v.pause;
    resume.hidden = !v.resume;
    setPartHidden(files, !open);
    // Closed, its files draw nothing, so they update nothing: a Metalink can list a thousand.
    let i = 0;
    const hidden = open ? Math.max(0, g.items.length - limit) : 0;
    moreFiles.hidden = !hidden;
    moreFiles.textContent = `Show ${Math.min(STEP, hidden)} more (${hidden} not shown)`;
    for (const { d, form } of open ? g.items.slice(0, limit) : []) {
      const c = cardFor(d.id);
      c.update(d, form);
      place(files, c.root, i++);
    }
    while (files.children.length > i) files.lastChild.remove();
  }

  return { root, update, ids, number(n) { if (n !== queuePlace) { queuePlace = n; if (g) update(g); } } };
}

// makeLight is a queued download nobody has touched (lib/rows.js isLight), drawn
// as its slim card looks but with about a fifth of the elements: its buttons are
// copies that do nothing. promote builds the real card when the pointer or the
// focus comes to the row, before a click can land on a dead button.
let lightEnd = null;
function makeLight(id, promote) {
  if (!lightEnd) {
    lightEnd = el("span", { class: "end" }, ...["up:Move up", "down:Move down", "pause:Pause", "play:Resume", "details:Details", "more:More"]
      .map((s) => iconButton(...s.split(":"))));
    for (const b of lightEnd.children) b.tabIndex = -1;
  }
  const end = lightEnd.cloneNode(true);
  const [up, down, pause, resume] = end.children;
  const num = el("span", { class: "n st-tile", role: "img" });
  const name = el("span", { class: "name", title: "" });
  const size = el("b", { class: "num" });
  const root = el("div", { class: "card one idle", tabindex: "-1", draggable: "true", "data-id": id }, num,
    el("span", { class: "title" }, el("span", { class: "grip", title: "Drag onto another queued download to move it" }, icon("grip")), name),
    end, el("div", { class: "nums" }, size));
  for (const ev of ["pointerenter", "focusin"]) root.addEventListener(ev, promote);
  let d = null, queuePlace = 0, sig = "";
  function paint() {
    const can = d.actions || {};
    const at = uiState.queue.at.get(id);
    const s = [d.filename, d.url, d.size, d.label, d.tone, queuePlace, can.pause, can.resume, at, uiState.queue.len].join("\n");
    if (s === sig) return;
    sig = s;
    paintTile(num, tileOf(d), queuePlace, d.label);
    name.textContent = name.title = d.filename || d.url;
    size.textContent = rowNums(d).main;
    pause.hidden = !can.pause;
    resume.hidden = !can.resume;
    up.style.visibility = at === 0 ? "hidden" : "";
    down.style.visibility = at === uiState.queue.len - 1 ? "hidden" : "";
  }
  return {
    root,
    update(next) { d = next; paint(); },
    number(n) { if (n !== queuePlace) { queuePlace = n; if (d) paint(); } },
  };
}

function cardFor(id) {
  let c = cards.get(id);
  if (!c) {
    let line = null, full = null, light = null, place = 0, last = null;
    // The card takes the light row's (or the line's) place, and the focus with it.
    const build = () => {
      full = makeCard(id);
      full.number(place);
      const old = light || line;
      if (old) {
        const focused = old.root.contains(document.activeElement);
        full.root.dataset.shown = "";
        full.root.tabIndex = old.root.tabIndex;
        old.root.replaceWith(full.root);
        if (focused) full.root.focus();
      }
      light = line = null;
    };
    c = {
      get root() { return (full || light || line).root; },
      number(n) { place = n; if (full) full.number(n); else if (light) light.number(n); },
      // form is the row's (lib/rows.js): "card", "light" (a card not yet
      // built), or a line ("line", or "part" for a group's fetched part). The
      // DOM follows it.
      update(d, form) {
        last = d;
        if (form === "light" && !full && !line) {
          if (!light) {
            light = makeLight(id, () => { if (!full) withListMotion(() => { build(); full.update(last); }); });
            light.number(place);
          }
          light.update(d);
          return;
        }
        if (form === "card" && !full) build();
        else if (!line && (form === "part" || (form === "line" && !full))) {
          // A download that finishes while its card is shown keeps the card
          // until the page opens again; a group's fetched part turns into a line.
          line = makeLine(id);
          const old = full || light;
          if (old) {
            line.root.dataset.shown = "";
            line.root.tabIndex = old.root.tabIndex;
            old.root.replaceWith(line.root);
          }
          full = light = null;
        }
        (full || line).update(d);
      },
    };
    cards.set(id, c);
  }
  return c;
}

// Whether any VPN tunnel is set up, so a torrent can be sent through one.
function hasVpn() {
  return (uiState.view.interfaces || []).some((i) => i.tunnel);
}

const DRAG_TYPE = "application/x-dms-download";

// moveDownload moves queued download id onto target: another queued download's
// id, or "first" or "last".
function moveDownload(id, target) {
  const before = moveBefore(uiState.view.downloads || [], id, target);
  if (before !== null) act("move", { id, before });
}

function removeDownload(id, ask) {
  const d = (uiState.view.downloads || []).find((x) => x.id === id);
  if (!d) return;
  if (!d.partialFile) return removeWithUndo([id]);
  setPartHidden(ask, false);
  ask.querySelector("[data-keep]").focus(); // keeping is the default; deleting takes a deliberate click
}

async function copyLink(url, what = "link") {
  if (!url) return;
  try {
    await navigator.clipboard.writeText(url);
    toast(what === "link" ? "Link copied" : `Copied the ${what}`);
  } catch {
    toast(`Couldn't copy the ${what}`, true);
  }
}

// linkCell is a value in Details' facts that can be copied: its text (one line,
// all of it on hover), a copy button and, given open, one that opens it.
// PLAIN_HTTP: the engine saw an https link redirected to plain http. The hop is
// followed (a host may serve from an http CDN); the user is told, not stopped.
const PLAIN_HTTP = "Fetched over plain HTTP";

function plainHTTPCell() {
  return el("dd", {}, PLAIN_HTTP, " ", el("span", { class: "info", tabindex: "0", "data-tip": "The server redirected this download to an unencrypted address, so it could have been changed on the way. Add a checksum to verify it." }));
}

function linkCell(v, what, open, mono = true) {
  return el("dd", { class: "linkrow" },
    el("span", { class: (mono ? "mono " : "") + "one-line", title: v }, v),
    iconButton("copy", `Copy the ${what}`, () => copyLink(v, what)),
    open ? iconButton("open", `Open the ${what}`, open) : null);
}
