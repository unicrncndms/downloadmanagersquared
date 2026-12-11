// @ts-check
"use strict";

// The pages' view of engine updates and the changes they show ahead of the engine.
// No DOM or Host access: the pages load this as a script and Node tests require it.

// What the Add box holds, kept while Windows' folder picker closes the popup. No passwords.
function addDraftValues({ url, page, vpn, name, sum, folder, dir }) {
  return { url: url || "", page: page || "", vpn: vpn || "", name: name || "",
    sum: sum || "", folder: !!folder, dir };
}

/** @param {{ remove?: Function, timers?: any }} [opts] */
function createUIState({ remove, timers = globalThis } = {}) {
  const node = typeof module !== "undefined";
  const { predict: predictState, announcements: announce } = node
    ? require("./list.js") : { predict, announcements };
  const list = remove && (node ? require("./rows.js").listRows : listRows);
  const selection = remove && (node ? require("./selection.js") : { clickRows, undoRemoval });
  const removal = selection && selection.undoRemoval(remove, timers);

  // A click shows at once: the requests still on their way are laid over the
  // engine's state as what they will do (predict), until a state that came
  // after the engine's answer has it. One the engine refuses is taken back.
  const pending = []; // { method, params, answered }
  let engine = null; // what the engine last said, with nothing laid over it
  let displayed;
  let view = { hasState: false };
  let settingsView = {};

  // The downloads selected, by id: a click selects a row, Ctrl and Shift add to
  // it, and with several the bar over the tools acts on all of them.
  const selected = new Set();
  let anchor = ""; // where a Shift click's range starts
  let shown = []; // the ids of each row in the list, in order
  let confirmingRemoval = false; // the bar asks whether unfinished files go too
  let queue = { at: new Map(), len: 0 }; // each queued download's place in the whole queue, and its length (lib/rows.js)
  let announced = null; // id -> status last seen, for the screen reader's news

  // The list's sections (lib/rows.js): a heading with how many it
  // holds, which folds its rows away. Folded ones are kept in the engine's settings (foldedSections), shared by the popup and the window.
  let folded = new Set();
  let foldWrites = 0; // while one is on its way the engine's older list isn't taken back
  let draftTaken = false;
  const closedNotes = new Set(); // closed, though the engine hasn't said so yet
  let recordedSeen = "";
  const forgetting = new Set();

  function publish() {
    const { connected, error, notInstalled, quit, engineVersion, settings, recipes, autostart, state } = engine;
    displayed = connected && state
      ? pending.reduce((s, e) => predictState(s, e.method, e.params), state) : state;
    const { downloads, groups, interfaces, active, speed, eta, vpnDown, update, asks, addExtension,
      pia, ipv6Only, dropsWifi } = displayed || {};
    const hasSettingsView = !remove && !!state && !!settings;
    const settingsChanged = hasSettingsView && JSON.stringify(settings) !== JSON.stringify(settingsView.settings);
    view = { connected, error, notInstalled, quit, engineVersion, settings, recipes, autostart,
      hasState: !!state, downloads, groups, interfaces, active, speed, eta, vpnDown, update, asks,
      addExtension, pia, ipv6Only, dropsWifi, settingsChanged };
    if (hasSettingsView) settingsView = view;
    if (remove && !foldWrites && settings) folded = new Set(settings.foldedSections || []);
    return view;
  }

  return {
    get view() { return view; },
    get settingsView() { return settingsView; },
    receive(message) {
      if (!engine || message.state !== engine.state) {
        for (let i = pending.length - 1; i >= 0; i--) if (pending[i].answered) pending.splice(i, 1);
      }
      engine = message;
      return publish();
    },
    trackCall(method, params, answer, redraw) {
      if (!view.connected || !displayed || predictState(displayed, method, params) === displayed) return;
      const e = { method, params, answered: false };
      pending.push(e);
      answer.then(() => { e.answered = true; }, () => {
        const index = pending.indexOf(e);
        if (index >= 0) pending.splice(index, 1);
        redraw(publish());
      });
      timers.setTimeout(() => { e.answered = true; }, 10000); // an answer that never comes isn't believed for ever
      redraw(publish());
    },
    rows(query, opened) {
      const downloads = view.downloads || [];
      const visible = removal.hiding.size ? downloads.filter((d) => !removal.hiding.has(d.id)) : downloads;
      const news = announce(announced, visible);
      announced = news.seen;
      const result = list({ downloads: visible, groups: view.groups }, { query, folded, selected, opened });
      for (const id of selected) if (!result.selected.has(id)) selected.delete(id);
      shown = result.shown;
      queue = result.queue;
      return { downloads: visible, sections: result.sections, matched: result.matched,
        openedGone: result.openedGone, announcements: news.texts };
    },
    get queue() { return queue; },
    isSelected(id) { return selected.has(id); },
    get selectionSize() { return selected.size; },
    get soleSelectedId() { return selected.size === 1 ? selected.values().next().value : undefined; },
    selectedDownloads() { return (view.downloads || []).filter((d) => selected.has(d.id)); },
    select(ids, modifiers) {
      anchor = selection.clickRows(selected, anchor, ids, modifiers, shown);
      confirmingRemoval = false;
    },
    selectShown() {
      for (const id of shown.flat()) selected.add(id);
      confirmingRemoval = false;
    },
    clearSelection() {
      selected.clear();
      confirmingRemoval = false;
    },
    get confirmingRemoval() { return confirmingRemoval; },
    confirmRemoval(on) { confirmingRemoval = on; },
    isRemoving(id) { return removal.hiding.has(id); },
    startRemoval(ids, ms, onEnd) { removal.start(ids, ms, onEnd); },
    undoRemoval() { removal.undo(); },
    flushRemoval() { return removal.flush(); },
    toggleFold(name, save) {
      folded.has(name) ? folded.delete(name) : folded.add(name);
      foldWrites++;
      return save({ foldedSections: [...folded] }).catch(() => {}).finally(() => foldWrites--);
    },
    captureAddDraft: addDraftValues,
    // Back from that picker: the Add box as it was, in the folder picked. Once,
    // when the engine's settings are in (the box reads them).
    takeAddDraft(take, restore) {
      if (!take || draftTaken || !view.connected || !view.settings) return;
      draftTaken = true;
      return take().then((draft) => { if (draft) restore(addDraftValues(draft)); }, () => {});
    },
    isNoteClosed(key) { return closedNotes.has(key); },
    closeNote(key) { closedNotes.add(key); },
    markVersionRecorded(version) {
      if (recordedSeen === version) return false;
      recordedSeen = version;
      return true;
    },
    visibleRecipes() {
      return Object.fromEntries(Object.entries(settingsView.recipes || {}).filter(([host]) => !forgetting.has(host)));
    },
    forgetRecipe(host, forget, redraw, onError) {
      const recipe = settingsView.recipes?.[host];
      forgetting.add(host);
      redraw();
      forget(host).catch(onError).finally(() => {
        forgetting.delete(host);
        redraw();
      });
      return recipe;
    },
  };
}

if (typeof module !== "undefined") module.exports = { createUIState };
