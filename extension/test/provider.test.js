"use strict";

const test = require("node:test");
const assert = require("node:assert");
const { tunnelsShown } = require("../lib/provider.js");

test("the tunnels list shows for conf and PIA, or when a tunnel exists, not for no VPN", () => {
  assert.equal(tunnelsShown("conf", 0), true);
  assert.equal(tunnelsShown("pia", 0), true);
  assert.equal(tunnelsShown("", 2), true);
  assert.equal(tunnelsShown("", 0), false);
});
