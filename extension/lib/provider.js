// @ts-check
"use strict";

// The Tunnels list is for the providers that need a tunnel per connection ("conf"),
// for PIA's tunnels' state, and for any tunnel there already is. "" is no VPN.
function tunnelsShown(provider, tunnelCount) {
  return provider === "conf" || provider === "pia" || tunnelCount > 0;
}

if (typeof module !== "undefined") module.exports = { tunnelsShown };
