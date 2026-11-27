"use strict";

// The resolver's messages from its tabs' content script: clicks, captchas, recorded steps.

const MAX_RECORDED = 50;
// A recorded step keeps the four text fields the replay reads, clipped: nothing else the page sent.
const cleanStep = (s) => Object.fromEntries(["tag", "id", "text", "selector"].map((k) => [k, typeof s[k] === "string" ? s[k].slice(0, 500) : ""]));

Object.assign(Resolver, {
  onContentMessage(msg, sender) {
    if (!sender.tab || !msg || !msg.resolver) return;
    const job = this.tabJobs.get(sender.tab.id);
    if (!job || job.done) return;
    const steps = this.steps(job);
    // An index is a step's place: a string or a number outside the recipe would reach steps[index].
    if ("index" in msg && !(Number.isInteger(msg.index) && msg.index >= 0 && msg.index < (msg.type === "notFound" ? steps.length : steps.length + 1))) return;
    switch (msg.type) {
      case "clicked": {
        if (job.mode !== "replay") return;
        const prev = job.clicked && job.clicked.index === msg.index ? job.clicked : null;
        job.clicked = { index: msg.index, at: Date.now(), clicks: prev ? prev.clicks + 1 : 1, effects: {}, mark: prev ? prev.mark : job.mark };
        job.lastClick = job.clicked.at;
        this.setTimer(job, "effect", EFFECT_WAIT, "judgeClick");
        break;
      }
      case "notReady": // found, not clickable yet: the step's time becomes READY_WAIT
        if (job.mode !== "replay" || job.captcha || msg.index !== job.step) return;
        this.setTimer(job, "budget", READY_WAIT, "budgetOut", msg.index, READY_WAIT, "The button didn't become clickable");
        break;
      case "effect":
        if (job.clicked && job.clicked.index === msg.index) this.clickEffect(job, msg.kind);
        break;
      case "notFound":
        if (job.mode !== "replay" || job.captcha) return; // behind a captcha: the step is sent again once it's solved
        // A remembered click may have been optional (e.g. a banner): try skipping it once.
        if (!job.skipped && msg.index + 1 < steps.length) {
          job.skipped = true;
          job.step = msg.index + 1;
          this.sendStep(job);
        } else {
          quiet(this.budgetOut(job, msg.index, budget(steps[msg.index].wait), "Couldn't find the button to click"));
        }
        break;
      case "captcha":
        this.captchaShown(job);
        break;
      case "captchaDone":
        if (job.captcha) this.captchaDone(job);
        break;
      case "skip": // the same as closing the window
        if (job.windowId !== null) browser.windows.remove(job.windowId).catch(() => {});
        break;
      case "recorded":
        if (job.mode !== "record") return;
        // The page of your first click is the real landing page: you may have had
        // to navigate there yourself if the page DMS² opened was the wrong one.
        if (job.recordFrom === 0 && job.recorded.length === 0) job.startUrl = sender.tab.url;
        if (!msg.step || typeof msg.step !== "object" || job.recorded.length >= MAX_RECORDED) return;
        job.recorded.push({ ...cleanStep(msg.step), wait: Date.now() - job.mark });
        job.mark = job.lastClick = Date.now();
        this.touch(job);
        break;
    }
    this.save();
  }
});
