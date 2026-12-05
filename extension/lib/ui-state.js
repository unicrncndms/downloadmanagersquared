"use strict";

// The pages' view of engine updates and the changes they show ahead of the engine.
// No DOM or Host access: the pages load this as a script and Node tests require it.

function createUIState({ timers = globalThis } = {}) {
  const predictState = typeof module !== "undefined" ? require("./list.js").predict : predict;

  // A click shows at once: the requests still on their way are laid over the
  // engine's state as what they will do (predict), until a state that came
  // after the engine's answer has it. One the engine refuses is taken back.
  const pending = []; // { method, params, answered }
  let engine = null; // what the engine last said, with nothing laid over it
  let displayed;
  let view = { hasState: false };

  function publish() {
    const { connected, error, notInstalled, quit, engineVersion, settings, recipes, autostart, state } = engine;
    displayed = connected && state
      ? pending.reduce((s, e) => predictState(s, e.method, e.params), state) : state;
    const { downloads, groups, interfaces, active, speed, eta, vpnDown, update, asks, addExtension,
      pia, ipv6Only, dropsWifi } = displayed || {};
    view = { connected, error, notInstalled, quit, engineVersion, settings, recipes, autostart,
      hasState: !!state, downloads, groups, interfaces, active, speed, eta, vpnDown, update, asks,
      addExtension, pia, ipv6Only, dropsWifi };
    return view;
  }

  return {
    get view() { return view; },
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
  };
}

if (typeof module !== "undefined") module.exports = { createUIState };
