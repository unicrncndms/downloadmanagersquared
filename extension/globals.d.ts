// Type checks without a build step: tsc reads the scripts as they are and
// checks those that start with // @ts-check (lib/ first; background/ and ui/
// as their errors are fixed). CI runs tsc --noEmit -p extension/jsconfig.json.
//
// What tsc can't see by itself: the scripts share globals by
// load order (manifest.json, the pages' <script> tags); a lib file that also
// exports for the Node tests is a CommonJS module to tsc, so the names it takes
// from the scripts loaded before it are declared here. Widen this, with real
// types, as background/ and ui/ get // @ts-check.

declare var browser: any;

// list.js
declare const group: any, matchesSearch: any, parseQuery: any, SECTIONS: any, SECTION_KEYS: any;
declare const predict: any, announcements: any, speedToUnit: any, finished: any;
// rows.js, selection.js
declare const listRows: any, clickRows: any, undoRemoval: any;
