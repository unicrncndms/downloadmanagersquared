"use strict";

// States the fake background feeds the UI pages, chosen with ?fixture=<name>.
// window.feed(FIXTURES.x) switches state on an open page.

const IFACES = [
  { id: "eth", color: 0, name: "Ethernet", description: "Intel I225-V", ip: "192.168.1.20", present: true, enabled: true, isDefault: true, isMain: true,
    connections: 4, socksPort: 50001, speed: 7.1e6, avgSpeed: 8.4e6, upload: true, uploadLimit: 0, downloadLimit: 0, incoming: "reachable" },
  { id: "wifi", color: 1, name: "Wi-Fi", description: "Intel AX211", ip: "192.168.2.33", present: true, enabled: true,
    connections: 4, socksPort: 50002, speed: 4.4e6, upload: true, uploadLimit: 0, downloadLimit: 0, incoming: "outgoing" },
  { id: "corp", color: 2, name: "Corporate VPN", description: "WireGuard Tunnel", ip: "10.8.0.2", present: true, enabled: false, vpn: true,
    connections: 4, socksPort: 50003, speed: 0, upload: true, uploadLimit: 0, downloadLimit: 0 },
  { id: "eth~vpn", color: 3, name: "VPN via Ethernet", ip: "10.2.0.2/32", present: true, enabled: true, tunnel: true, of: "eth", provider: "conf",
    tunnelState: "up", connections: 4, socksPort: 50004, speed: 2.1e6, upload: true, uploadLimit: 0, downloadLimit: 0,
    incoming: "forwarded", forwardedPort: 41000 },
];

const SETTINGS = {
  interfaces: { eth: { name: "Ethernet" }, wifi: { name: "Wi-Fi" }, corp: { name: "Corporate VPN" } },
  mainInterface: "", thresholdBytes: 100e6, saveDir: "C:\\Users\\you\\Downloads", maxParallel: 1,
  etaWindowSec: 60, defaultConnections: 4, seedRatio: 1, peersPerLine: 100, slotlessTorrents: 50, torrentPort: 41234, vpnHttp: "off", vpnTorrent: "off", piaRegion: "", vpnProvider: "",
  folderRules: [{ match: ".iso", dir: "D:\\ISOs" }, { match: "files.example", dir: "E:\\Files" }], alwaysCapture: ["files.example"],
};

// A file's map as the engine sends it: runs of [on disk, being fetched by, missing].
// who: the letter of the connection that wrote the run on disk ("#": not known).
const chunkMap = (...runs) => runs.map(([on, by, off, who = "#"]) => who.repeat(on) + by + ".".repeat(off)).join("");

const DOWNLOADS = [
  { map: chunkMap([9, 0, 6, "a"], [7, 0, 8, "a"], [8, 1, 7, "b"], [5, 0, 10, "a"], [6, 1, 9, "b"], [2, 0, 13, "a"]), mapBy: ["eth", "wifi"], kind: "http", id: "a", url: "https://files.example.com/dl/abc", pageUrl: "https://example.com/file/abc", filename: "ubuntu-24.04.iso",
    dir: "C:\\Users\\you\\Downloads", size: 6.1e9, done: 2.4e9, status: "running", speed: 11.5e6, eta: 322, probed: true, rangeOk: true,
    label: "Downloading", actions: { pause: true, showInFolder: true, remove: true, rename: true }, partialFile: true,
    links: { eth: { status: "ready", conns: 4, speed: 7.1e6, resolved: false, label: "Downloading", tone: "ok" },
      wifi: { status: "ready", conns: 2, speed: 4.4e6, resolved: true, label: "Server busy · 2 of 4 connections", tone: "warn" } },
    added: "2026-11-03T20:00:00Z" },
  // One interface, a site with no recipe yet: the Record recipe button.
  { map: chunkMap([4, "", 0, "#"], [7, "0000", 81, "a"]), mapBy: ["eth"], kind: "http", id: "r", url: "https://dl.filehost.example/k/77", pageUrl: "https://filehost.example/f/77", filename: "dataset-2026.tar",
    dir: "C:\\Users\\you\\Downloads", size: 1.8e10, done: 2.1e9, status: "running", slowWhy: "Slower than usual: the server or this connection is slow", speed: 5.3e6, eta: 3000, probed: true, rangeOk: true,
    label: "Downloading", actions: { pause: true, showInFolder: true, remove: true, recordRecipe: true, rename: true }, partialFile: true,
    links: { eth: { status: "ready", conns: 4, speed: 5.3e6, resolved: false, label: "Downloading", tone: "ok" } },
    added: "2026-11-03T20:30:00Z" },
  { kind: "http", id: "b", url: "https://cdn.example.org/big.zip", filename: "big.zip", dir: "C:\\Users\\you\\Downloads",
    size: 3e9, done: 3e9, status: "completed", section: "done", speed: 0, eta: -1, probed: true, rangeOk: true,
    links: { eth: { bytes: 1.86e9, status: "ready", conns: 0 }, wifi: { bytes: 1.14e9, status: "ready", conns: 0 } },
    label: "Completed", tone: "ok", actions: { open: true, showInFolder: true, deleteFile: true, again: true, remove: true }, partialFile: false,
    added: "2026-11-03T19:00:00Z", finished: "2026-11-03T19:04:10Z", active: 250 },
  // One interface only: no shares in its summary line.
  { kind: "http", id: "b2", url: "https://cdn.example.org/notes.pdf", filename: "notes.pdf", dir: "C:\Users\you\Downloads",
    size: 4.2e7, done: 4.2e7, status: "completed", section: "done", speed: 0, eta: -1, probed: true, rangeOk: true,
    links: { eth: { bytes: 4.2e7, status: "ready", conns: 0 } }, label: "Completed", tone: "ok",
    actions: { open: true, showInFolder: true, deleteFile: true, again: true, remove: true }, partialFile: false,
    added: "2026-11-03T18:30:00Z", finished: "2026-11-03T18:30:09Z" },
  { kind: "torrent", id: "c", url: "magnet:?xt=urn:btih:2da0", filename: "debian-13.iso", dir: "C:\\Users\\you\\Downloads", size: 7.9e8, done: 7.9e8,
    status: "seeding", speed: 0, upSpeed: 3e5, eta: -1, uploaded: 1.2e8, ratio: 0.15, peers: 6, seeds: 0, swarm: 40, finished: "2026-11-03T18:00:00Z",
    inSwarm: true, label: "Seeding", tone: "ok", note: "complete", actions: { pause: true, showInFolder: true, remove: true }, partialFile: false,
    links: { eth: { status: "ready", conns: 3, label: "Seeding", tone: "ok" }, wifi: { status: "ready", conns: 2, label: "Seeding", tone: "ok" } }, added: "2026-11-03T18:00:00Z" },
];
// How far each square being fetched is (the engine's mapFill), spread so the pulse shows its range.
for (const d of DOWNLOADS) if (d.map) d.mapFill = [...d.map].map((c, i) => (c >= "0" && c <= "9" ? String((i * 7) % 10) : "0")).join("");

// Download as folder: waiting for a folder, extracting (locked), and unavailable.
const zipDownload = (id, filename, folder, extra) => ({
  map: chunkMap([29, "0000", 63, "a"]), mapBy: ["eth"], kind: "http", id, url: `https://cdn.example.org/${filename}`, filename, dir: "C:\\Users\\you\\Downloads", size: 4.2e10, done: 1.3e10,
  status: "running", speed: 9.2e6, eta: 3150, probed: true, rangeOk: true, label: "Downloading",
  actions: { pause: true, showInFolder: true, remove: true }, partialFile: true,
  links: { eth: { status: "ready", conns: 4, speed: 9.2e6, label: "Downloading", tone: "ok" } }, added: "2026-11-06T10:00:00Z", folder, ...extra,
});
const FOLDER_DOWNLOADS = [
  zipDownload("f3", "photos.zip", { on: false, files: 0, of: 0, why: "A checksum is entered, and only a whole file can be checked against it: clear it first" },
    { sha256: "a".repeat(64) }),
  zipDownload("f2", "dataset.zip", { on: true, into: "E:\\Data", out: "E:\\Data\\dataset", locked: true, why: "Some files are already extracted and their space freed, so this can't change any more", keep: "auto", keeping: "free", keepFixed: true, files: 412, of: 1280,
    extracted: 9e9, phase: "Waiting for the download", extractEta: 3150,
    refetch: 3435973837, moveWarning: "Moving now re-downloads about 3.4 GB",
    renamed: ["CON.txt → _CON.txt", "notes:v2.md → notes_v2.md"], note: "The server's checksum wasn't checked: the archive was extracted as it downloaded, so there was no whole file to check" },
    { note: "412 of 1,280 files extracted" }),
  zipDownload("f1", "big.zip", { on: true, files: 0, of: 0 }, { note: "choose a folder to extract into" }),
];

// A Metalink of two files: one group card, each file on its own mirrors.
const metaFile = (id, filename, extra) => ({
  kind: "http", id, url: `https://mirror-a.example.org/${filename}`, filename, dir: "C:\\Users\\you\\Downloads", size: 4.7e9, done: 1.2e9,
  status: "running", speed: 8.4e6, eta: 420, probed: true, rangeOk: true, label: "Downloading", sha256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  actions: { pause: true, showInFolder: true, remove: true }, partialFile: true, group: "m", groupName: "fedora-43",
  mirrors: [{ url: `https://mirror-a.example.org/${filename}` }, { url: `https://ftp.uni.example/pub/${filename}` },
    { url: `https://bad.example.net/${filename}`, dropped: "different file size (4700000001 vs 4700000000 bytes)" }],
  links: { eth: { status: "ready", conns: 4, speed: 5.1e6, label: "Downloading", tone: "ok", mirror: "mirror-a.example.org" },
    wifi: { status: "ready", conns: 3, speed: 3.3e6, label: "Downloading", tone: "ok", mirror: "ftp.uni.example" } },
  added: "2026-11-07T09:00:00Z", ...extra,
});
const METALINK_DOWNLOADS = [
  metaFile("m1", "Fedora-43-x86_64.iso"),
  metaFile("m2", "Fedora-43-aarch64.iso", { status: "queued", done: 0, speed: 0, eta: -1, label: "Queued", tone: "dim", actions: { resume: false, pause: true, remove: true }, partialFile: false }),
  DOWNLOADS[0],
];

// A RAR split into parts: the engine groups them by name and folder.
const part = (n, extra) => metaFile("p" + n, `holiday-video.part${n}.rar`, { mirrors: undefined, sha256: "", size: 1e9,
  group: "parts:holiday-video.rar", groupName: "holiday-video.rar", folder: { on: false, files: 0, of: 0 }, ...extra });
const SPLIT_DOWNLOADS = [
  part(1, { status: "completed", done: 1e9, speed: 0, eta: -1, label: "Completed", tone: "ok", partialFile: false }),
  part(2, { done: 4e8 }),
  part(3, { status: "queued", size: -1, done: 0, speed: 0, eta: -1, label: "Queued", tone: "dim", partialFile: false }),
  DOWNLOADS[0],
];

const STATE = { downloads: DOWNLOADS, interfaces: IFACES, pia: { state: "off" }, speed: 11.5e6, eta: 322, active: 1 };

const RECIPES = {
  "example.com": { steps: [{ tag: "button", text: "Free download" }, { tag: "a", text: "Start download" }], learned: Date.parse("2026-10-20"), from: "Firefox" },
  "files.example.net": { steps: [{ tag: "a", text: "Download" }], learned: Date.parse("2026-11-18"), from: "Google Chrome" },
};

// A torrent waiting for its files to be chosen: the state has only their count.
const CHOOSING = { kind: "torrent", id: "t", url: "magnet:?xt=urn:btih:9f1c", filename: "datasets", dir: "C:\\Users\\you\\Downloads",
  size: 3e9, done: 0, status: "choosing", speed: 0, eta: -1, fileCount: 2, filesSize: 3e9, label: "Choose files",
  actions: { remove: true }, partialFile: false, links: {}, added: "2026-11-06T11:00:00Z" };

// Hardening: long, emoji, CJK and RTL names, huge sizes, six connections with
// long names, a failed link, and 300 downloads in the queue.
const LONG = "Very.Long.Release.Name.With.Many.Dots.And.No.Spaces.2026.Remastered.Director's.Cut.Extended.Edition.4K.HDR.x265.mkv";
const STRESS_IFACES = [
  ...IFACES,
  { id: "phone", color: 3, name: "Pixel 9 Pro USB-Tethering (Remote NDIS based Internet Sharing Device #2)", description: "Remote NDIS", ip: "192.168.42.129",
    present: true, enabled: true, connections: 32, socksPort: 50005, speed: 1.23e9, upload: true, uploadLimit: 0, downloadLimit: 0, incoming: "outgoing" },
  { id: "lte", color: 4, name: "Mobilfunk-Breitbandverbindung", description: "Qualcomm X65", ip: "10.64.1.9",
    present: true, enabled: true, connections: 4, socksPort: 50006, speed: 0, upload: true, uploadLimit: 0, downloadLimit: 0 },
];
const STRESS = { connected: true, settings: { ...SETTINGS, saveDir: "D:\\" + "Sehr langer Ordnername\\".repeat(6) }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
  state: { ...STATE, interfaces: STRESS_IFACES, speed: 1.24e9, eta: 987654, active: 3, downloads: [
    { ...DOWNLOADS[0], id: "s1", filename: LONG, size: 9.87e12, done: 1.2e12, speed: 1.24e9, eta: 987654,
      links: { eth: DOWNLOADS[0].links.eth, wifi: DOWNLOADS[0].links.wifi,
        phone: { status: "ready", conns: 32, speed: 1.23e9, label: "Downloading", tone: "ok" },
        lte: { status: "failed", conns: 0, speed: 0, label: "Failed: the server answered 403 Forbidden for this connection's own link", tone: "bad" },
        "eth~vpn": { status: "ready", conns: 4, speed: 2.1e6, label: "Downloading", tone: "ok" } }, mapBy: ["eth", "wifi", "phone"] },
    { ...DOWNLOADS[0], id: "s2", filename: "🎬 映画コレクション 2026 — 完全版.zip", links: { eth: DOWNLOADS[0].links.eth } },
    { ...DOWNLOADS[0], id: "s3", filename: "نسخة احتياطية كاملة للمشروع.7z", links: { wifi: DOWNLOADS[0].links.wifi } },
    { ...DOWNLOADS[1], id: "s4", status: "failed", speed: 0, eta: -1, label: "Failed", tone: "bad",
      note: "The server refused every connection: 404 Not Found. The link may have expired; open the page again to get a new one.", actions: { remove: true, resume: true } },
    ...Array.from({ length: 300 }, (_, i) => ({ ...DOWNLOADS[0], id: "q" + i, filename: `episode-${String(i + 1).padStart(3, "0")}.mkv`,
      url: `https://example.com/e/${i}`, status: "queued", done: 0, map: "", note: "Waiting in the queue", speed: 0, eta: -1, label: "Queued", tone: "dim",
      links: {}, partialFile: false, actions: { remove: true, pause: true } })),
    { ...DOWNLOADS[2], id: "s5", filename: "x", size: 1 },
  ] } };

// Big lists to time renderDownloads and count elements: ?fixture=big-queue, big-finished, big-mixed.
const bigItem = (i, status) => status === "queued"
  ? { ...DOWNLOADS[0], id: "b" + i, filename: `episode-${String(i + 1).padStart(4, "0")}.mkv`, url: `https://example.com/e/${i}`, status, done: 0, map: "", note: "Waiting in the queue",
    speed: 0, eta: -1, label: "Queued", tone: "dim", links: {}, partialFile: false, actions: { remove: true, pause: true } }
  : status === "completed"
    ? { ...DOWNLOADS[0], id: "b" + i, filename: `archive-${String(i + 1).padStart(4, "0")}.zip`, url: `https://example.com/a/${i}`, status, size: 5e7 + i * 1e3, done: 5e7 + i * 1e3, map: "",
      speed: 0, eta: -1, label: "Completed", tone: "ok", links: {}, partialFile: false, actions: { showInFolder: true, remove: true }, added: "2026-11-03T20:00:00Z", finished: "2026-11-03T21:00:00Z" }
    : { ...DOWNLOADS[0], id: "b" + i, filename: `file-${String(i + 1).padStart(4, "0")}.bin`, url: `https://example.com/f/${i}`, status, size: 4e8, done: status === "paused" ? 1e8 : 0,
      map: "", speed: 0, eta: -1, label: status === "paused" ? "Paused" : "Queued", links: {}, partialFile: status === "paused", actions: status === "paused" ? { resume: true, remove: true } : { remove: true, pause: true } };
const bigFixture = (downloads) => ({ connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
  state: { ...STATE, downloads, active: downloads.filter((d) => d.status === "running").length, speed: 0 } });
const running5 = Array.from({ length: 5 }, (_, i) => ({ ...DOWNLOADS[0], id: "br" + i, filename: `running-${i + 1}.iso` }));

// Store screenshots (docs/img/store): three connections all busy, speeds 22 + 12 + 6 = 40 MB/s, one Download as folder extracting.
const SIF = (id, color, name, description, ip, speed, port) => ({ id, color, name, description, ip, present: true, enabled: true, isDefault: id === "eth", isMain: id === "eth",
  connections: 4, socksPort: port, speed, upload: true, uploadLimit: 0, downloadLimit: 0 });
const STORE_IFACES = [SIF("eth", 0, "Ethernet", "Intel I225-V", "192.168.1.20", 22e6, 50001), SIF("wifi", 1, "Wi-Fi", "Intel AX211", "192.168.1.34", 12e6, 50002),
  SIF("phone", 2, "Phone hotspot", "Remote NDIS based Internet Sharing Device", "192.168.42.129", 6e6, 50003)];
const sLinks = (e, w, p, conns = 4) => ({ eth: { status: "ready", conns, speed: e, label: "Downloading", tone: "ok" },
  wifi: { status: "ready", conns, speed: w, label: "Downloading", tone: "ok" }, phone: { status: "ready", conns: 2, speed: p, label: "Downloading", tone: "ok" } });
// 81 squares: on disk by connection letter (a Ethernet, b Wi-Fi, c Phone hotspot), three being fetched, the rest missing.
const sDl = (id, filename, size, done, speed, eta, map, links, extra) => ({ map, mapBy: ["eth", "wifi", "phone"], kind: "http", id, url: `https://downloads.example.com/${filename}`,
  pageUrl: "https://downloads.example.com/", filename, dir: "C:\\Users\\you\\Downloads", size, done, status: "running", speed, eta, probed: true, rangeOk: true, label: "Downloading",
  actions: { pause: true, showInFolder: true, remove: true }, partialFile: true, links, added: "2026-11-10T09:0" + (4 - id.slice(1)) + ":00Z", ...extra });
// The list shows the last one first.
const STORE_DOWNLOADS = [
  sDl("s1", "ubuntu-24.04.2-desktop-amd64.iso", 6.1e9, 2.9e9, 24e6, 133,
    "aaaaaccaaaaaaaaaaacbbbbaaaaaaaaabbaaabb000.......................................", sLinks(13e6, 7e6, 4e6)),
  sDl("s2", "Blender-4.4-windows.zip", 1.4e9, 4.4e8, 10e6, 96, "aaaabbbbaaaaaabbaaaaaabbb000.....................................................", sLinks(6e6, 3e6, 1e6),
    { folder: { on: true, into: "E:\\Data", out: "E:\\Data\\Blender-4.4-windows", keep: "auto", keeping: "free", files: 412, of: 1280, extracted: 4.6e8, phase: "Extracting as it downloads" },
      note: "412 of 1,280 files extracted" }),
  sDl("s4", "Blender-4.3-windows.zip", 1.3e9, 1.3e9, 0, -1, "", {}, { status: "completed", section: "done", label: "Completed", tone: "ok", partialFile: false, speed: 0, probed: true,
    links: { eth: { bytes: 8.1e8, status: "ready", conns: 0 }, wifi: { bytes: 3.6e8, status: "ready", conns: 0 }, phone: { bytes: 1.3e8, status: "ready", conns: 0 } },
    actions: { open: true, showInFolder: true, deleteFile: true, again: true, remove: true }, finished: "2026-11-09T18:04:10Z", active: 40, mapBy: undefined, map: undefined,
    folder: { on: true, into: "E:\Data", out: "E:\Data\Blender-4.3-windows", files: 1210, of: 1210, extracted: 1.3e9 } }),
  sDl("s3", "dataset-2026.tar", 9.4e9, 5.6e8, 6e6, 1470, "baaaa000.........................................................................", sLinks(3e6, 2e6, 1e6)),
];
const STORE_STATE = { downloads: [...STORE_DOWNLOADS].reverse(), interfaces: STORE_IFACES, pia: { state: "off" }, speed: 40e6, eta: 1470, active: 3 };
const STORE_SETTINGS = { ...SETTINGS, theme: "dark", interfaces: { eth: { name: "Ethernet" }, wifi: { name: "Wi-Fi" }, phone: { name: "Phone hotspot" } }, maxParallel: 3 };

const FIXTURES = {
  store: { connected: true, state: STORE_STATE, settings: STORE_SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0", host: { version: "0.3.0", userAgent: null, openDownloads: true } },
  "big-queue": bigFixture([...running5, ...Array.from({ length: 300 }, (_, i) => bigItem(i, "queued"))]),
  "big-finished": bigFixture(Array.from({ length: 3000 }, (_, i) => bigItem(i, "completed"))),
  "big-mixed": bigFixture(Array.from({ length: 5000 }, (_, i) => bigItem(i, ["queued", "completed", "completed", "paused", "completed"][i % 5]))),
  choosing: { connected: true, state: { ...STATE, downloads: [CHOOSING], active: 0 }, settings: SETTINGS, autostart: true, recipes: RECIPES,
    engineVersion: "0.3.0", files: { t: [{ path: "datasets/a.csv", size: 1e9, selected: true }, { path: "datasets/b.csv", size: 2e9, selected: false }] } },
  // A torrent like a game release: files at its root beside two folders, one choosing and one downloading.
  choosingMixed: (() => {
    const files = [...["setup.exe", "setup-a.bin", "setup-b.bin", "readme.nfo"].map((p, i) => ({ path: p, size: [4e6, 4.2e9, 4.2e9, 2e3][i], selected: true, done: [4e6, 1e9, 0, 2e3][i] })),
      ...["data/core.pak", "data/maps.pak", "data/audio.pak"].map((p, i) => ({ path: p, size: 2e9 * (i + 1), selected: i !== 2, done: i === 0 ? 5e8 : 0 })),
      ...["pack/lang-de.pak", "pack/lang-fr.pak"].map((p) => ({ path: p, size: 3e8, selected: false, done: 0 }))];
    const running = { ...CHOOSING, id: "tr", filename: "Game.Release-GROUP", status: "running", map: chunkMap([12, 0, 20, "a"], [6, 1, 30, "b"], [4, "", 23, "#"]), mapBy: ["eth", "wifi"],
      links: { eth: { status: "ready", conns: 31, speed: 1.5e6 }, wifi: { status: "ready", conns: 19, speed: 8e5 } }, label: "Downloading", size: 1.4e10, done: 1.5e9, speed: 2.3e6, eta: 5400,
      fileCount: files.length, uploaded: 2e7, ratio: 0.013, upSpeed: 4e4, peers: 50, seeds: 14, swarm: 380, inSwarm: true, section: "active",
      actions: { remove: true, pause: true } };
    return { connected: true, state: { ...STATE, downloads: [{ ...CHOOSING, fileCount: files.length, filesSize: 1.73e10 }, running], active: 1 }, settings: SETTINGS, autostart: true, recipes: RECIPES,
      engineVersion: "0.3.0", files: { t: files, tr: files } };
  })(),
  // A torrent over two VPN lines, each its own peer: Details lists both with peers and speeds both ways.
  torrentLines: { connected: true, autostart: true, recipes: RECIPES, engineVersion: "0.3.0", settings: SETTINGS,
    state: { ...STATE, downloads: [{ ...DOWNLOADS[4], id: "tl", filename: "Big.Collection.2026", status: "running", label: "Downloading", tone: "ok",
      size: 2.4e11, done: 6e10, speed: 3.8e6, upSpeed: 3.1e6, eta: 47000, finished: undefined, section: "active", peers: 291, seeds: 40, swarm: 900,
      fileCount: 108, actions: { remove: true, pause: true },
      links: { "eth~vpn": { conns: 95, speed: 3.35e5, up: 9.15e5, label: "Downloading", tone: "ok", read: 2.1e10, wasted: 8.4e8, twice: 3.1e8 },
        wifi: { conns: 196, speed: 3.5e6, up: 2.2e6, label: "Downloading", tone: "ok", read: 3.9e10, wasted: 1.2e8 } } }], active: 1 } },
  // Downloads held back for a question (state.asks).
  asks: { connected: true, autostart: true, recipes: RECIPES, engineVersion: "0.3.0", settings: SETTINGS, state: { ...STATE, asks: [
    { id: "q1", text: "\"Debian-13.iso\" is already in D:\\ISOs.", choices: [{ key: "rename", label: "Keep both" }, { key: "replace", label: "Replace it" }, { key: "cancel", label: "Skip" }] },
    { id: "q2", text: "\"Debian-13.iso\" is already in the list (Completed).", existing: "a", choices: [{ key: "again", label: "Add anyway" }, { key: "show", label: "Open it" }, { key: "cancel", label: "Cancel" }] },
  ] } },
  downloads: { connected: true, state: STATE, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    logs: { a: [
      { time: "2026-11-03T20:00:01Z", text: "Queued" },
      { time: "2026-11-03T20:00:02Z", text: "Downloading" },
      { time: "2026-11-03T20:00:03Z", iface: "eth", text: "Downloading" },
      { time: "2026-11-03T20:00:04Z", iface: "wifi", text: "Getting its own link" },
      { time: "2026-11-03T20:00:20Z", iface: "wifi", text: "Server busy · 2 of 4 connections" },
    ] } },
  folder: { connected: true, state: { ...STATE, downloads: FOLDER_DOWNLOADS, active: 3 }, settings: { ...SETTINGS, folderDirs: ["E:\\Data", "D:\\Games\\Mods", "F:\\Archive"] },
    autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  // The VPN dropped under VPN only: the banner, and a card waiting for it.
  vpnDown: { connected: true, settings: { ...SETTINGS, vpnHttp: "vpn" }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    state: { ...STATE, active: 0, speed: 0, vpnDown: true, downloads: [{ ...DOWNLOADS[0], status: "paused", label: "Waiting for VPN", tone: "dim", speed: 0, eta: -1,
      error: "Waiting for the VPN: nothing is sent outside it. It resumes by itself once the VPN is connected.", waitVpn: true,
      actions: { resume: true, showInFolder: true, remove: true }, links: {} }] } },
  // Extraction failed: a whole archive that arrived, and a split archive whose parts all arrived.
  extractFailed: { connected: true, settings: { ...SETTINGS }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    state: { ...STATE, active: 0, speed: 0, downloads: [
      zipDownload("x1", "photos.zip", { on: true, into: "E:\Data", out: "E:\Data\photos", files: 212, of: 480, extractFailed: true },
        { status: "failed", section: "needs", label: "Extraction failed", tone: "bad", done: 4.2e10, speed: 0, eta: -1, map: undefined,
          error: "writing photos/2024/IMG_0412.jpg: There is not enough space on the disk.", note: "downloaded, not extracted",
          actions: { resume: true, showInFolder: true, remove: true }, links: { eth: { status: "ready", conns: 0, label: "Ready", tone: "ok" } } }),
      ...[1, 2].map((n) => metaFile("x" + (n + 1), `holiday-video.7z.00${n}`, { status: "completed", label: "Completed", tone: "ok", size: 2.3e9, done: 2.3e9, speed: 0, eta: -1,
        group: "parts:holiday-video.7z", groupName: "holiday-video.7z", partialFile: false, actions: { remove: true, showInFolder: true },
        note: "Extraction failed, trying again: writing clip-03.mp4: There is not enough space on the disk.",
        folder: { on: true, into: "E:\Data", files: 3, of: 12, set: { parts: 2, failing: true, note: "Extraction failed, trying again: writing clip-03.mp4: There is not enough space on the disk.", files: 3, of: 12, extracted: 6e8, total: 4.6e9 } } })),
    ] } },
  // Ethernet and Wi-Fi behind one router; Check lines finds them on one public IP.
  uplink: { connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    state: { ...STATE, interfaces: IFACES.map((i) => (i.id === "eth" ? { ...i, sameRouter: ["Wi-Fi"] } : i.id === "wifi" ? { ...i, sameRouter: ["Ethernet"] } : i)) },
    lines: [{ id: "eth", color: 0, name: "Ethernet", ip: "203.0.113.7" }, { id: "wifi", color: 1, name: "Wi-Fi", ip: "203.0.113.7" }] },
  // IPv6 on: Wi-Fi is dual-stack, a phone tether has only IPv6.
  ipv6: { connected: true, settings: { ...SETTINGS, ipv6: true }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    state: { ...STATE, downloads: [{ ...DOWNLOADS[0], links: { ...DOWNLOADS[0].links,
      wifi: { ...DOWNLOADS[0].links.wifi, family: "IPv6" },
      phone: { status: "ready", conns: 4, speed: 1.3e6, family: "IPv6", label: "Downloading", tone: "ok" } } }, ...DOWNLOADS.slice(1)], interfaces: [
      ...IFACES.map((i) => (i.id === "wifi" ? { ...i, ip6: "2a02:2c60:f110:a80:1e29:3239:c102:ce4a", families: ["IPv4", "IPv6"] } : i.tunnel ? i : { ...i, families: ["IPv4"] })),
      { id: "phone", color: 3, name: "Phone", description: "Remote NDIS", ip: "2a00:20:6000::42", ip6: "2a00:20:6000::42", families: ["IPv6"], present: true, enabled: true,
        connections: 4, socksPort: 50005, speed: 1.3e6, upload: true, uploadLimit: 0, downloadLimit: 0, incoming: "outgoing" }] } },
  // IPv6 off, with an adapter that has only IPv6: the hint.
  ipv6hint: { connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0", state: { ...STATE, ipv6Only: ["Phone"] } },
  // Windows set to minimize connections, with Wi-Fi next to a cable: Keep all connected.
  wifihint: { connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0", state: { ...STATE, dropsWifi: true } },
  // Three queued behind one downloading: the up and down arrows, and dragging.
  queue: { connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    state: { ...STATE, downloads: [DOWNLOADS[0], ...["one.iso", "two.iso", "three.iso"].map((n) => ({ ...DOWNLOADS[0], id: n, filename: n, url: "https://example.com/" + n,
      status: "queued", done: 0, map: "", note: "Waiting in the queue", speed: 0, eta: -1, label: "Queued", tone: "dim", links: {}, partialFile: false, actions: { remove: true, pause: true } }))] } },
  // An encrypted split archive, every part fetched: the group card asks for the password.
  splitPassword: { connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    state: { ...STATE, downloads: [1, 2].map((n) => part(n, { status: "completed", done: 1e9, speed: 0, eta: -1, label: "Completed", tone: "ok", partialFile: false,
      folder: { on: true, into: "E:\\Data", files: 0, of: 0, ask: n === 1 ? "password" : "", set: { parts: 2, note: "Needs the archive's password", files: 0, of: 0 } } })) } },
  split: { connected: true, state: { ...STATE, downloads: SPLIT_DOWNLOADS }, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  metalink: { connected: true,
 state: { ...STATE, downloads: METALINK_DOWNLOADS }, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  // A split 7z with Download as folder on by default: part 1 (fetched) asks where to extract, the others take its answer.
  splitAsk: { connected: true, state: { ...STATE, downloads: [1, 2, 3].map((n) => metaFile("a" + n, `holiday-video.7z.00${n}`, {
    mirrors: undefined, sha256: "", size: n === 3 ? 3e8 : 1e9, done: n === 1 ? 1e9 : n === 2 ? 4.2e8 : 0, status: ["completed", "running", "queued"][n - 1],
    speed: n === 2 ? 6.1e6 : 0, eta: n === 2 ? 95 : -1, section: ["needs", "active", "queued"][n - 1],
    label: ["Completed", "Downloading", "Queued"][n - 1], tone: n === 1 ? "ok" : "", partialFile: n !== 1,
    note: n === 1 ? "choose a folder to extract into" : "extracts into the folder chosen for part 1", group: "parts:holiday-video.7z", groupName: "holiday-video.7z",
    folder: { on: true, into: "", files: 0, of: 0, set: { parts: 3, files: 0, of: 0 } } })) },
    settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  // A split 7z extracting as one folder, part 2 not added.
  splitGap: { connected: true, state: { ...STATE, downloads: [1, 3].map((n) => metaFile("s" + n, `holiday-video.7z.00${n}`, {
    mirrors: undefined, sha256: "", size: n === 3 ? 3e8 : 1e9, done: n === 3 ? 3e8 : 1e9, status: "completed", speed: 0, eta: -1,
    label: "Completed", tone: "ok", partialFile: false, note: "Part 2 missing", group: "parts:holiday-video.7z", groupName: "holiday-video.7z",
    folder: { on: true, into: "E:\\Data", files: 0, of: 0, set: { parts: 3, missing: [2], note: "Part 2 missing", files: 12, of: 40, extracted: 9e8, total: 2.3e9 } } })) },
    settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  // The accent: a dark Firefox theme's color, a pale one, and a preset chosen over the theme's.
  themeDark: { connected: true, state: STATE, settings: { ...SETTINGS, themeAccent: "#0b3d2e" }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  themeLight: { connected: true, state: STATE, settings: { ...SETTINGS, themeAccent: "#ffd84d" }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  preset: { connected: true, state: STATE, settings: { ...SETTINGS, accent: "#db2777", themeAccent: "#0b3d2e" }, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  // An encrypted archive waiting for its password, and one whose password was wrong.
  password: { connected: true, state: { ...STATE, downloads: [
    zipDownload("p1", "backup.7z", { on: true, into: "E:\\Data", ask: "password", files: 0, of: 0 }, { note: "needs the archive's password" }),
    zipDownload("p2", "photos.rar", { on: true, into: "E:\\Data", ask: "wrong", files: 0, of: 0 }, { note: "needs the archive's password" }),
  ] }, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0" },
  empty: { connected: true, state: { ...STATE, downloads: [], active: 0, speed: 0 }, settings: SETTINGS, autostart: true, recipes: {}, engineVersion: "0.3.0" },
  offline: { connected: false, error: "engine disconnected", state: null, settings: null, recipes: RECIPES },
  quit: { connected: false, quit: true, error: "", state: null, settings: null, recipes: RECIPES },
  notInstalled: { connected: false, notInstalled: true, error: "No such native application downloadmanagersquared", state: null, settings: null, recipes: {} },
  otherVersion: { connected: true, state: STATE, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.4.1" },
  // The stores went before GitHub: extension one minor ahead, a soft note only.
  engineBehind: { connected: true, state: STATE, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.2.0" },
  stress: STRESS,
  // SFTP: a server key waiting for Trust, a changed key, the saved logins and trusted keys in Settings.
  sftp: { connected: true, settings: SETTINGS, autostart: true, recipes: RECIPES, engineVersion: "0.3.0",
    sftpLogins: [{ host: "files.example.com:22", user: "bob", key: false }, { host: "backup.example.org:2222", user: "alice", key: true }],
    sftpHostKeys: [{ host: "backup.example.org:2222", fingerprint: "SHA256:Zk3uQ0m1c2Yw0q8bq1m7Wk9o0JrJd2yq5G8Ew4T3t6A" }, { host: "files.example.com:22", fingerprint: "SHA256:Xv8dH2n5cR7LpQ1bT0aYw3sKfE9uJm4oZ6iN1gB2hCk" }],
    state: { ...STATE, downloads: [
      { ...DOWNLOADS[1], id: "k1", kind: "sftp", url: "sftp://files.example.com/data/dataset.tar", filename: "dataset.tar", status: "paused", speed: 0, eta: -1, done: 0, map: "",
        label: "Trust the server's key?", tone: "warn", actions: { remove: true }, partialFile: false, links: {},
        hostKey: { host: "files.example.com:22", fingerprint: "SHA256:Xv8dH2n5cR7LpQ1bT0aYw3sKfE9uJm4oZ6iN1gB2hCk" } },
      { ...DOWNLOADS[1], id: "k2", kind: "sftp", url: "sftp://backup.example.org:2222/backup.7z", filename: "backup.7z", status: "failed", speed: 0, eta: -1, label: "Failed", tone: "bad",
        actions: { remove: true, resume: true }, links: { eth: { status: "failed", conns: 0, speed: 0, tone: "bad",
          label: "Failed: WARNING: the host key of backup.example.org:2222 changed (trusted SHA256:Zk3uQ0m1c2Yw0q8bq1m7Wk9o0JrJd2yq5G8Ew4T3t6A, server now sends SHA256:Qq1wE2rT3yU4iO5pA6sD7fG8hJ9kL0zX1cV2bN3mM4o). Not logging in: someone may be intercepting the connection, or the server was reinstalled. Only if you are sure, forget the trusted key under Settings > Sites and logins > Trusted SFTP servers; the next link asks again." } } },
    ] } },
  // The Downloads window: no recipes or user agent here, and the versions always match.
  window: { connected: true, state: STATE, settings: { ...SETTINGS, vpnProvider: "pia" }, autostart: true, recipes: null, engineVersion: "0.3.0",
    host: { version: "0.3.0", userAgent: null, openDownloads: true } },
};

// The Downloads window with the SFTP states.
FIXTURES["store-popup"] = { ...FIXTURES.store, host: { version: "0.3.0", userAgent: null } };
// Every connection hidden: the main-connection picker says none is in use.
FIXTURES.allHidden = { ...FIXTURES.window, state: { ...STATE, interfaces: IFACES.filter((i) => !i.tunnel).map((i) => ({ ...i, hidden: true, enabled: false })) } };
// The Downloads window signed in to PIA: a tunnel per line, one of them waiting for a server of its region.
FIXTURES.windowPia = { ...FIXTURES.window,
  settings: { ...FIXTURES.window.settings, vpnProvider: "pia", piaRegion: "nl" },
  state: { ...STATE, pia: { configured: true, state: "ok", region: "Netherlands" },
    interfaces: [...IFACES.filter((i) => !i.tunnel).map((i) => i.id === "wifi" ? { ...i, piaRegion: "de" } : i.id === "eth" ? { ...i, piaRegion: "auto" } : i),
      { id: "vhv", color: 5, name: "vEthernet (Default Switch)", description: "Hyper-V Virtual Ethernet Adapter", ip: "172.20.0.1", present: true, enabled: false, hidden: true, connections: 4, socksPort: 0, speed: 0 },
      { id: "eth~vpn", color: 3, name: "VPN via Ethernet", ip: "10.9.0.2", present: true, enabled: true, tunnel: true, of: "eth", provider: "pia", region: "Netherlands",
        tunnelState: "up", connections: 4, socksPort: 50004, speed: 2.1e6, upload: true, uploadLimit: 0, downloadLimit: 0, incoming: "reachable" },
      { id: "wifi~vpn", color: 4, name: "VPN via Wi-Fi", ip: "", present: true, enabled: true, tunnel: true, of: "wifi", provider: "pia",
        tunnelState: "down", tunnelError: "PIA's only server in Germany carries another connection's tunnel, and a server carries one tunnel at a time. Pick another region for this connection",
        connections: 4, socksPort: 50005, speed: 0, upload: true, uploadLimit: 0, downloadLimit: 0 }] },
  piaRegions: [{ id: "nl", name: "Netherlands", country: "NL", ms: 21, portForward: true }, { id: "de", name: "DE Frankfurt", country: "DE", ms: 18, portForward: true },
    { id: "de_b", name: "DE Berlin", country: "DE", ms: 24, portForward: true }, { id: "us_east", name: "US East", country: "US", ms: 96, portForward: false }, { id: "jp", name: "Japan", country: "JP", portForward: true }] };
// Counts and speeds for checking that the connection strip stays on one line.
const STRIP_IFACES = [
  ...IFACES.map((i) => ({ ...i, enabled: true })),
  { ...IFACES[3], id: "wifi~vpn", color: 4, name: "VPN via Wi-Fi", of: "wifi" },
];
for (const count of [2, 3, 4, 5]) for (const [label, speed] of [["idle", 0], ["slow", .9e6], ["medium", 11.5e6], ["fast", 112.4e6]]) {
  FIXTURES[`strip${count}-${label}`] = { ...FIXTURES.downloads, state: { ...STATE,
    interfaces: STRIP_IFACES.slice(0, count).map((i) => ({ ...i, speed })) } };
}
FIXTURES.windowSftp = { ...FIXTURES.sftp, recipes: null, host: { version: "0.3.0", userAgent: null, openDownloads: true } };

// The Downloads window with no extension connected: the note offers it (?fixture=windowNoExtension).
FIXTURES.windowNoExtension = { ...FIXTURES.window, state: { ...STATE, addExtension: true },
  browsers: [{ name: "Firefox", exe: "C:\Firefox\firefox.exe", chromium: false }, { name: "Google Chrome", exe: "C:\Chrome\chrome.exe", chromium: true }] };

// Resting cards together for checking the popup and Downloads window.
FIXTURES.collapsed = { ...FIXTURES.window, state: { ...STATE, downloads: [
  zipDownload("cp", "paused.zip", null, { status: "paused", label: "Paused", speed: 0, actions: { resume: true, remove: true } }),
  zipDownload("cv", "vpn.zip", null, { status: "paused", label: "Waiting for VPN", waitVpn: true, speed: 0, actions: { resume: true, remove: true } }),
  zipDownload("cd", "drive.zip", null, { status: "paused", label: "Waiting for drive", speed: 0, actions: { resume: true, remove: true } }),
  zipDownload("cf", "failed.zip", null, { status: "failed", label: "Failed", error: "Connection failed", speed: 0, actions: { resume: true, remove: true } }),
  zipDownload("ce", "extract.zip", { on: true, into: "E:\\Data", extractFailed: true }, { status: "failed", label: "Extraction failed", error: "Archive is damaged", note: "downloaded, not extracted", speed: 0, actions: { resume: true, remove: true } }),
  zipDownload("cm", "mismatch.zip", null, { status: "completed", label: "Checksum mismatch", error: "SHA-256 does not match", speed: 0, actions: { again: true, deleteFile: true, remove: true } }),
  zipDownload("cl", "location.zip", { on: true, files: 0, of: 0 }, { done: 4.2e10, label: "Finished: waiting for extract location", speed: 0, note: "choose a folder to extract into" }),
  { ...DOWNLOADS[4], id: "cs" },
  zipDownload("ca", "archive.7z.002", { on: true, into: "E:\\Data", set: { finished: false } }, { status: "completed", label: "Completed", done: 4.2e10, speed: 0, note: "kept until its set is extracted", actions: { remove: true } }),
] } };
FIXTURES.collapsedPopup = { ...FIXTURES.collapsed, host: { version: "0.3.0", userAgent: null } };

// The fake engine can cycle one download through the forms and sections on demand.
document.addEventListener("DOMContentLoaded", () => {
  const name = new URLSearchParams(location.search).get("fixture");
  if (!["collapsed", "collapsedPopup"].includes(name) || !document.querySelector("#list")) return;
  const f = FIXTURES[name];
  const paused = f.state.downloads.find((d) => d.id === "cp");
  const running = zipDownload(paused.id, paused.filename, null);
  const done = { ...running, status: "completed", label: "Completed", done: running.size, speed: 0, partialFile: false,
    actions: { open: true, showInFolder: true, remove: true } };
  const forms = [paused, running, done].map((d) => ({ ...d, section: sectionOf(d), plain: plainOf(d) }));
  const button = document.createElement("button");
  button.textContent = "Cycle test status";
  let step = 0;
  button.onclick = () => {
    step = (step + 1) % forms.length;
    f.state = { ...f.state, downloads: f.state.downloads.map((d) => d.id === paused.id ? forms[step] : d) };
    window.feed(f);
  };
  document.querySelector(".tools").append(button);
});

// What the real engine adds to every download and to each group of them (Present
// and Groups in engine/internal/download): the section, whether the label is plain, and the group summaries.
// The fake state is written by hand, so this fills them in from its statuses.
const SECTION_OF = { running: "active", verifying: "active", metadata: "active", checking: "active", seeding: "seeding", queued: "queued", paused: "paused", completed: "done" };
const RANKS = ["needs", "active", "seeding", "queued", "paused", "done"];
function sectionOf(d) {
  const f = d.kind !== "torrent" && d.folder && d.folder.on ? d.folder : null;
  const set = d.folder && d.folder.set;
  const fetched = d.status === "completed" && !(set && !set.finished);
  const asking = f && !f.into && d.status !== "completed";
  const stuck = f && !fetched && (f.ask || (set && ((set.missing && set.missing.length) || set.failing)));
  if (d.status === "failed" || d.status === "choosing" || asking || stuck || Object.values(d.links || {}).some((l) => l.canRetry) || (d.status === "paused" && d.error && !d.waitVpn)) return "needs";
  return d.status === "completed" && !fetched ? "active" : SECTION_OF[d.status] || "active";
}
// A label that only says what the status does, as Present's Plain.
const PLAIN = { running: "Downloading", seeding: "Seeding", paused: "Paused", queued: "Queued" };
function plainOf(d) {
  return PLAIN[d.status] === d.label && d.tone !== "warn" && d.tone !== "bad";
}
function groupsOf(downloads) {
  const by = new Map();
  for (const d of downloads) if (d.group) by.set(d.group, [...(by.get(d.group) || []), d]);
  return [...by].filter(([, items]) => items.length > 1).map(([id, all]) => {
    const rank = (d) => (d.status === "completed" ? 5 : RANKS.indexOf(d.section));
    const items = [...all].sort((a, b) => rank(a) - rank(b) || String(a.filename).localeCompare(String(b.filename), undefined, { numeric: true }));
    const set = items.map((d) => d.folder && d.folder.set).find(Boolean);
    const done = items.filter((d) => d.status === "completed").length;
    const waiting = set && !set.finished;
    const finished = done === items.length && !waiting;
    const size = items.every((d) => d.size > 0) ? items.reduce((a, d) => a + d.size, 0) : set && set.total > 0 ? set.total : -1;
    const [label, tone] = finished ? ["Completed", "ok"] : done === items.length ? (set.failing ? ["Extraction failed", "bad"] : set.note ? ["Waiting", "warn"] : ["Extracting", ""]) : [items[0].label, items[0].tone || ""];
    const can = (k) => items.some((d) => d.actions && d.actions[k]);
    return { id, name: items[0].groupName || "Metalink", parts: id.startsWith("parts:"), count: set && set.parts ? set.parts : items.length, items: items.length, done, size,
      got: items.reduce((a, d) => a + (d.done || 0), 0), speed: items.reduce((a, d) => a + (d.status === "running" ? d.speed || 0 : 0), 0), finished, label, tone,
      pause: can("pause"), resume: can("resume"), partialFile: items.some((d) => d.partialFile), files: waiting ? set.files : 0, of: waiting ? set.of : 0, order: items.map((d) => d.id) };
  });
}
for (const f of Object.values(FIXTURES)) {
  if (!f.state || !f.state.downloads) continue;
  const downloads = f.state.downloads.map((d) => ({ ...d, section: sectionOf(d), plain: d.plain ?? plainOf(d) }));
  f.state = { ...f.state, downloads, groups: groupsOf(downloads) };
}

window.fixture = () => FIXTURES[new URLSearchParams(location.search).get("fixture") || "downloads"] || FIXTURES.downloads;
// Two lines with 16 PIA tunnels each, for checking the connection strip and the cards with many connections.
{
  const lines = IFACES.filter((i) => !i.tunnel).slice(0, 2);
  const tunnels = lines.flatMap((l, k) => Array.from({ length: 16 }, (_, n) => ({
    ...l, id: n ? `${l.id}~vpn${n + 1}` : `${l.id}~vpn`, color: (k * 16 + n) % 8, name: n ? `VPN ${n + 1} via ${l.name}` : `VPN via ${l.name}`, tunnel: true, of: l.id,
    tunnelSlot: n + 1, provider: "pia", tunnelState: "up", speed: 1.2e6 + n * 1e5, enabled: true, present: true })));
  const links = Object.fromEntries(tunnels.map((t) => [t.id, { status: "ready", conns: 4, speed: 1e6, label: "Downloading", tone: "ok" }]));
  const downloads = STATE.downloads.map((d) => d.status === "running" ? { ...d, links: { ...d.links, ...links }, mapBy: [...(d.mapBy || []), ...Object.keys(links).slice(0, 8)] } : d);
  FIXTURES.windowTunnels = { ...FIXTURES.window, state: { ...STATE, downloads, interfaces: [...lines, ...tunnels] } };
  FIXTURES.tunnels32 = { ...FIXTURES.downloads, state: { ...STATE, downloads, interfaces: [...lines, ...tunnels] } };
}
