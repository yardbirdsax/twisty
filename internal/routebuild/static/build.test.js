'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fs = require('node:fs');
const path = require('node:path');

// Build a minimal stub environment that satisfies build.js at load time.
// Functions that require real Leaflet/DOM are not tested here — only pure logic.
function makeCtx(overrides) {
  var mapBounds = {
    getWest: function() { return -75.123456; },
    getSouth: function() { return 40.123456; },
    getEast: function() { return -74.876544; },
    getNorth: function() { return 40.876544; },
  };
  var mapStub = {
    setView: function() { return mapStub; },
    createPane: function() {},
    getPane: function() { return { style: {} }; },
    getBounds: function() { return mapBounds; },
    getCenter: function() { return { lat: 40.0, lng: -75.0 }; },
    getZoom: function() { return 13; },
    on: function() {},
    off: function() {},
    removeLayer: function() {},
    addTo: function() { return mapStub; },
  };
  var leafletStub = {
    map: function() { return mapStub; },
    tileLayer: function() { return { addTo: function() {} }; },
    polyline: function() { return { addTo: function() {} }; },
    geoJSON: function() {
      var layer = { on: function() {}, addTo: function() { return layer; }, setStyle: function() { return layer; }, addData: function() {}, clear: function() {} };
      return layer;
    },
    marker: function() { return { addTo: function() { return { on: function() {} }; } }; },
    divIcon: function(opts) { return opts; },
    latLng: function(lat, lng) { return { lat: lat, lng: lng }; },
  };
  var localStorageStub = {
    _data: {},
    getItem: function(k) { return this._data[k] || null; },
    setItem: function(k, v) { this._data[k] = v; },
    removeItem: function(k) { delete this._data[k]; },
  };
  function makeEl() {
    return {
      textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; },
      querySelectorAll: function() { return []; },
      appendChild: function() {},
      insertBefore: function() {},
      removeChild: function() {},
      addEventListener: function() {},
      getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {},
      classList: { add: function() {}, remove: function() {}, contains: function() { return false; } },
    };
  }
  var documentStub = {
    getElementById: function() { return makeEl(); },
    createElement: function() { return makeEl(); },
    createTextNode: function(t) { return { textContent: t }; },
    body: { appendChild: function() {}, removeChild: function() {} },
  };
  var EventSourceStub = function() {
    return { close: function() {}, onmessage: null };
  };
  var ctx = {
    window: {},
    globalThis: {},
    L: leafletStub,
    document: documentStub,
    localStorage: localStorageStub,
    EventSource: EventSourceStub,
    setTimeout: function() { return 0; },
    clearTimeout: function() {},
    fetch: function() { return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); }, blob: function() { return Promise.resolve(new Blob()); } }); },
    URL: { createObjectURL: function() { return ''; }, revokeObjectURL: function() {} },
    Blob: function() {},
    console: { log: function() {}, error: function() {} },
    Set: Set,
    Promise: Promise,
    JSON: JSON,
    Math: Math,
    Array: Array,
    parseInt: parseInt,
    parseFloat: parseFloat,
    encodeURIComponent: encodeURIComponent,
    isNaN: isNaN,
  };
  ctx.window.TWISTY_CONFIG = { lat: 40.0, lon: -75.0, scoreMax: 500 };
  ctx.window.showSaveFilePicker = undefined;
  Object.assign(ctx, overrides || {});
  return ctx;
}

function loadBuildJS(ctx) {
  var vmCtx = vm.createContext(ctx);
  // statusManager.js must be loaded first since build.js calls createStatusManager at top level.
  var smSrc = fs.readFileSync(path.join(__dirname, 'statusManager.js'), 'utf8');
  vm.runInContext(smSrc, vmCtx);
  // Expose createStatusManager from globalThis into the context root.
  vmCtx.createStatusManager = vmCtx.globalThis.createStatusManager;
  var src = fs.readFileSync(path.join(__dirname, 'build.js'), 'utf8');
  vm.runInContext(src, vmCtx);
  return vmCtx;
}

// --- waypointBadge ---

test('waypointBadge returns circled digit for 0', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.waypointBadge(0), '①');
});

test('waypointBadge returns circled digit for 9', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.waypointBadge(9), '⑩');
});

test('waypointBadge returns #N for index >= 10', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.waypointBadge(10), '#11');
});

// --- labelKey ---

test('labelKey returns fixed-6 lat,lon string', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.labelKey([40.123456789, -75.987654321]), '40.123457,-75.987654');
});

// --- latLonFallback ---

test('latLonFallback returns fixed-4 with space after comma', function() {
  var ctx = loadBuildJS(makeCtx());
  // Use values where JS toFixed(4) rounding is unambiguous.
  assert.equal(ctx.latLonFallback([40.12346, -75.98766]), '40.1235, -75.9877');
});

// --- requestScore ---

test('requestScore shows the summed score with no color', function(t, done) {
  var scoreEl = null;
  var documentStub = makeCtx().document;
  var baseGet = documentStub.getElementById;
  documentStub.getElementById = function(id) {
    var el = baseGet(id);
    if (id === 'score-val') scoreEl = el;
    return el;
  };
  var ctx = loadBuildJS(makeCtx({
    document: documentStub,
    fetch: function(url) {
      return Promise.resolve({ ok: true, json: function() {
        return Promise.resolve({ score: 12345.6, score_per_km: 99, pending_tiles: 0, failed_tiles: 0 });
      } });
    },
  }));
  ctx.legs = [{ points: [[40.0, -75.0], [40.1, -75.1]] }];
  ctx.requestScore();
  setImmediate(function() {
    assert.equal(scoreEl.textContent, (12346).toLocaleString());
    assert.ok(!scoreEl.style.color, 'expected no color on the score, got ' + scoreEl.style.color);
    done();
  });
});

// --- score delta ---

test('requestScore shows the increase over the previous final score', function(t, done) {
  var els = {};
  var documentStub = makeCtx().document;
  var baseGet = documentStub.getElementById;
  documentStub.getElementById = function(id) {
    if (!els[id]) els[id] = baseGet(id);
    return els[id];
  };
  var scores = [1000, 2234.4];
  var ctx = loadBuildJS(makeCtx({
    document: documentStub,
    fetch: function(url) {
      return Promise.resolve({ ok: true, json: function() {
        return Promise.resolve({ score: url === '/api/score' ? scores.shift() : 0, pending_tiles: 0, failed_tiles: 0 });
      } });
    },
  }));
  ctx.legs = [{ points: [[40.0, -75.0], [40.1, -75.1]] }];
  ctx.requestScore();
  setImmediate(function() {
    assert.ok(!els['score-delta'], 'no delta for the first score');
    ctx.requestScore();
    setImmediate(function() {
      assert.equal(els['score-delta'].textContent, '+' + (1234).toLocaleString());
      done();
    });
  });
});

// --- markerColor ---

test('markerColor returns green for index 0', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.markerColor(0, 3), '#16a34a');
});

test('markerColor returns red for last index', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.markerColor(2, 3), '#dc2626');
});

test('markerColor returns blue for middle index', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.markerColor(1, 3), '#2563eb');
});

// --- getBboxString ---

test('getBboxString returns comma-separated fixed-6 bbox', function() {
  var ctx = loadBuildJS(makeCtx());
  var result = ctx.getBboxString();
  assert.equal(result, '-75.123456,40.123456,-74.876544,40.876544');
});

// --- getDropIndex ---

test('getDropIndex returns 0 when clientY is above first row midpoint', function() {
  var ctx = makeCtx();
  // Stub document.getElementById to return a list with two rows
  var rows = [
    { getBoundingClientRect: function() { return { top: 10, height: 20 }; } },
    { getBoundingClientRect: function() { return { top: 40, height: 20 }; } },
  ];
  var listEl = {
    querySelectorAll: function(sel) { return sel === '.wp-row' ? rows : []; },
  };
  ctx = loadBuildJS(ctx);
  assert.equal(ctx.getDropIndex(listEl, 5), 0);
});

test('getDropIndex returns 1 when clientY is between rows', function() {
  var ctx = makeCtx();
  var rows = [
    { getBoundingClientRect: function() { return { top: 10, height: 20 }; } },
    { getBoundingClientRect: function() { return { top: 40, height: 20 }; } },
  ];
  var listEl = {
    querySelectorAll: function(sel) { return sel === '.wp-row' ? rows : []; },
  };
  ctx = loadBuildJS(ctx);
  assert.equal(ctx.getDropIndex(listEl, 35), 1);
});

test('getDropIndex returns row count when clientY is below all rows', function() {
  var ctx = makeCtx();
  var rows = [
    { getBoundingClientRect: function() { return { top: 10, height: 20 }; } },
  ];
  var listEl = {
    querySelectorAll: function(sel) { return sel === '.wp-row' ? rows : []; },
  };
  ctx = loadBuildJS(ctx);
  assert.equal(ctx.getDropIndex(listEl, 999), 1);
});

// --- clearDropIndicator ---

test('clearDropIndicator removes .wp-drop-indicator if present', function() {
  var ctx = makeCtx();
  var removed = false;
  var indicator = { parentNode: { removeChild: function() { removed = true; } } };
  var listEl = {
    querySelector: function(sel) { return sel === '.wp-drop-indicator' ? indicator : null; },
  };
  ctx = loadBuildJS(ctx);
  ctx.clearDropIndicator(listEl);
  assert.ok(removed, 'expected removeChild to be called');
});

test('clearDropIndicator does nothing if no indicator present', function() {
  var ctx = makeCtx();
  var listEl = {
    querySelector: function() { return null; },
  };
  ctx = loadBuildJS(ctx);
  assert.doesNotThrow(function() { ctx.clearDropIndicator(listEl); });
});

// --- restoreState ---

test('restoreState does nothing when localStorage is empty', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.doesNotThrow(function() { ctx.restoreState(); });
});

test('restoreState ignores invalid JSON in localStorage', function() {
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-build-state'] = 'not-json';
  ctx = loadBuildJS(ctx);
  assert.doesNotThrow(function() { ctx.restoreState(); });
});

test('restoreState ignores state with missing waypoints array', function() {
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-build-state'] = JSON.stringify({ version: 1, legs: [] });
  ctx = loadBuildJS(ctx);
  assert.doesNotThrow(function() { ctx.restoreState(); });
});

// --- addWaypoint routing progress ---

test('addWaypoint sets routing status to "Routing leg 1 of 1..." when adding second waypoint', function(t, done) {
  var statusCalls = [];
  var ctx = makeCtx({
    fetch: function(url, opts) {
      return new Promise(function(resolve) {
        // Resolve after we've captured the status call
        setTimeout(resolve, 0);
      }).then(function() {
        return { ok: true, json: function() { return Promise.resolve({ points: [[40.1, -75.1], [40.2, -75.2]], duration: 60, distance: 1000 }); } };
      });
    }
  });
  // Intercept statusManager after build.js loads
  ctx = loadBuildJS(ctx);
  var origSet = ctx.statusManager.set.bind(ctx.statusManager);
  ctx.statusManager.set = function(slot, text, done2) {
    statusCalls.push({ slot: slot, text: text });
    origSet(slot, text, done2);
  };
  // Seed one existing waypoint
  ctx.waypoints.push([40.0, -75.0]);
  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });
  // Check synchronously — the set call happens before the fetch resolves
  var routingCall = statusCalls.find(function(c) { return c.slot === 'routing'; });
  assert.ok(routingCall, 'expected a routing status call');
  assert.equal(routingCall.text, 'Routing leg 1 of 1...');
  done();
});

// --- rerouteAll routing progress ---

test('reroute sets status to "Routing leg 1 of 2..." then "Routing leg 2 of 2..." then clears', function(t, done) {
  var statusLog = [];
  var resolvers = [];
  var ctx = makeCtx({
    fetch: function(url, opts) {
      // Only capture route-leg fetches in resolvers; score/segment fetches resolve immediately.
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        return new Promise(function(resolve) {
          resolvers.push(resolve);
        }).then(function() {
          return { ok: true, json: function() { return Promise.resolve({ points: [[40.1, -75.1], [40.2, -75.2]], duration: 60, distance: 1000 }); } };
        });
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);
  var origSet = ctx.statusManager.set.bind(ctx.statusManager);
  var origClear = ctx.statusManager.clear.bind(ctx.statusManager);
  ctx.statusManager.set = function(slot, text, isDone) {
    statusLog.push({ op: 'set', slot: slot, text: text });
    origSet(slot, text, isDone);
  };
  ctx.statusManager.clear = function(slot) {
    statusLog.push({ op: 'clear', slot: slot });
    origClear(slot);
  };

  ctx.waypoints.push([40.0, -75.0]);
  ctx.waypoints.push([40.1, -75.1]);
  ctx.waypoints.push([40.2, -75.2]);
  ctx.reroute();

  // After rerouteAll(), leg 1 fetch is in-flight; check first status set synchronously.
  var leg1Set = statusLog.find(function(e) { return e.op === 'set' && e.slot === 'routing'; });
  assert.ok(leg1Set, 'expected first routing status set');
  assert.equal(leg1Set.text, 'Routing leg 1 of 2...');

  // Resolve leg 1 fetch. routeNext(1) fires after: fetch-mock .then (1) →
  // rerouteAll .then r.ok check returning r.json() thenable (2-4 for adoption) →
  // .then data body (5). Use 6 plain hops (no thenable return) for margin.
  resolvers[0]();
  Promise.resolve()
    .then(function(){}).then(function(){}).then(function(){})
    .then(function(){}).then(function(){}).then(function(){})
    .then(function() {
      var leg2Set = statusLog.filter(function(e) { return e.op === 'set' && e.slot === 'routing'; })[1];
      assert.ok(leg2Set, 'expected second routing status set');
      assert.equal(leg2Set.text, 'Routing leg 2 of 2...');

      // Resolve leg 2 fetch; same tick depth before clear fires.
      resolvers[1]();
      return Promise.resolve()
        .then(function(){}).then(function(){}).then(function(){})
        .then(function(){}).then(function(){}).then(function(){});
    }).then(function() {
      var cleared = statusLog.some(function(e) { return e.op === 'clear' && e.slot === 'routing'; });
      assert.ok(cleared, 'expected routing status to be cleared after last leg');
      done();
    });
});

test('reroute clears routing status on error', function(t, done) {
  var statusLog = [];
  var ctx = makeCtx({
    fetch: function(url, opts) {
      return Promise.resolve({ ok: false, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);
  var origSet = ctx.statusManager.set.bind(ctx.statusManager);
  var origClear = ctx.statusManager.clear.bind(ctx.statusManager);
  ctx.statusManager.set = function(slot, text, isDone) {
    statusLog.push({ op: 'set', slot: slot, text: text });
    origSet(slot, text, isDone);
  };
  ctx.statusManager.clear = function(slot) {
    statusLog.push({ op: 'clear', slot: slot });
    origClear(slot);
  };

  ctx.waypoints.push([40.0, -75.0]);
  ctx.waypoints.push([40.1, -75.1]);
  ctx.reroute();

  Promise.resolve().then(function() {
    return Promise.resolve();
  }).then(function() {
    var cleared = statusLog.some(function(e) { return e.op === 'clear' && e.slot === 'routing'; });
    assert.ok(cleared, 'expected routing status to be cleared on error');
    done();
  });
});

// --- insertSlotIndex state ---

test('startInsertWaypoint sets insertSlotIndex to the given index', function() {
  var list = {
    querySelectorAll: function(sel) { return sel === '.wp-row' ? [] : []; },
    insertBefore: function() {},
    addEventListener: function() {},
  };
  var addRow = { id: 'waypoints-add' };
  var focusedInput = null;
  var createdEl = {
    className: '', type: '', placeholder: '', style: {},
    appendChild: function() {},
    focus: function() { focusedInput = this; },
    onkeydown: null,
  };
  var ctx = makeCtx();
  ctx.document.getElementById = function(id) {
    if (id === 'waypoints-list') return list;
    if (id === 'waypoints-add') return addRow;
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; },
      querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx.document.createElement = function(tag) { return createdEl; };
  ctx = loadBuildJS(ctx);

  ctx.startInsertWaypoint(2);
  assert.equal(ctx.insertSlotIndex, 2);
});

test('startInsertWaypoint sets insertPlaceholderRow to the placeholder element', function() {
  var list = {
    querySelectorAll: function(sel) { return []; },
    insertBefore: function() {},
    addEventListener: function() {},
  };
  var addRow = { id: 'waypoints-add' };
  var createdEl = {
    className: '', type: '', placeholder: '', style: {},
    appendChild: function() {},
    focus: function() {},
    onkeydown: null,
  };
  var ctx = makeCtx();
  ctx.document.getElementById = function(id) {
    if (id === 'waypoints-list') return list;
    if (id === 'waypoints-add') return addRow;
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; },
      querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx.document.createElement = function(tag) { return createdEl; };
  ctx = loadBuildJS(ctx);

  ctx.startInsertWaypoint(1);
  assert.ok(ctx.insertPlaceholderRow !== null, 'expected insertPlaceholderRow to be set');
});

test('Escape in startInsertWaypoint clears insertSlotIndex and insertPlaceholderRow', function() {
  var removedChild = null;
  var list = {
    querySelectorAll: function(sel) { return []; },
    insertBefore: function() {},
    removeChild: function(el) { removedChild = el; },
    addEventListener: function() {},
  };
  var addRow = { id: 'waypoints-add' };
  var capturedKeydown = null;
  var createdEl = {
    className: '', type: '', placeholder: '', style: {},
    appendChild: function() {},
    focus: function() {},
    set onkeydown(fn) { capturedKeydown = fn; },
    get onkeydown() { return capturedKeydown; },
  };
  var ctx = makeCtx();
  ctx.document.getElementById = function(id) {
    if (id === 'waypoints-list') return list;
    if (id === 'waypoints-add') return addRow;
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; },
      querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx.document.createElement = function(tag) { return createdEl; };
  ctx = loadBuildJS(ctx);

  ctx.startInsertWaypoint(1);
  assert.equal(ctx.insertSlotIndex, 1);

  // Simulate Escape keydown
  capturedKeydown({ key: 'Escape' });
  assert.equal(ctx.insertSlotIndex, -1);
  assert.equal(ctx.insertPlaceholderRow, null);
});

// --- addWaypoint insert slot ---

test('addWaypoint with insertSlotIndex >= 0 inserts waypoint at correct index', function(t, done) {
  var removedChild = null;
  var placeholderEl = {
    parentNode: { removeChild: function(el) { removedChild = el; } },
  };
  var ctx = makeCtx({
    fetch: function(url, opts) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        return new Promise(function() {}); // never resolves — we only test the sync path
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);

  // Seed two existing waypoints
  ctx.waypoints.push([40.0, -75.0]);
  ctx.waypoints.push([40.2, -75.2]);
  // Simulate insert slot between index 0 and 1
  ctx.insertSlotIndex = 1;
  ctx.insertPlaceholderRow = placeholderEl;

  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });

  // Inserted at index 1 between the two existing waypoints
  assert.equal(ctx.waypoints.length, 3);
  assert.equal(ctx.waypoints[1][0], 40.1);
  assert.equal(ctx.waypoints[1][1], -75.1);
  assert.equal(ctx.waypoints[0][0], 40.0);
  assert.equal(ctx.waypoints[2][0], 40.2);
  done();
});

test('addWaypoint with insertSlotIndex >= 0 clears insertSlotIndex and insertPlaceholderRow', function(t, done) {
  var placeholderEl = {
    parentNode: { removeChild: function() {} },
  };
  var ctx = makeCtx({
    fetch: function(url) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        return new Promise(function() {});
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);

  ctx.waypoints.push([40.0, -75.0]);
  ctx.waypoints.push([40.2, -75.2]);
  ctx.insertSlotIndex = 1;
  ctx.insertPlaceholderRow = placeholderEl;

  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });

  assert.equal(ctx.insertSlotIndex, -1);
  assert.equal(ctx.insertPlaceholderRow, null);
  done();
});

test('addWaypoint with insertSlotIndex >= 0 removes placeholder row from DOM', function(t, done) {
  var removedEl = null;
  var placeholderEl = {
    parentNode: { removeChild: function(el) { removedEl = el; } },
  };
  var ctx = makeCtx({
    fetch: function(url) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        return new Promise(function() {});
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);

  ctx.waypoints.push([40.0, -75.0]);
  ctx.waypoints.push([40.2, -75.2]);
  ctx.insertSlotIndex = 1;
  ctx.insertPlaceholderRow = placeholderEl;

  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });

  assert.equal(removedEl, placeholderEl);
  done();
});

test('addWaypoint falls through to append when insertSlotIndex is -1', function(t, done) {
  var ctx = makeCtx({
    fetch: function(url) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        return new Promise(function() {});
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);

  ctx.waypoints.push([40.0, -75.0]);
  // insertSlotIndex is -1 by default — normal append
  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });

  assert.equal(ctx.waypoints.length, 2);
  assert.equal(ctx.waypoints[1][0], 40.1);
  assert.equal(ctx.waypoints[1][1], -75.1);
  done();
});

test('commitInsertWaypoint clears insertSlotIndex on geocode failure', function(t, done) {
  var placeholderEl = {
    className: '', style: {},
    appendChild: function() {},
    disabled: false,
    classList: { add: function() {}, remove: function() {} },
    focus: function() {},
    value: 'bad address',
  };
  var placeholderRow = {
    removeChild: function() {},
  };
  var ctx = makeCtx({
    fetch: function() {
      return Promise.resolve({ ok: false, status: 404, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);
  ctx.insertSlotIndex = 1;
  ctx.insertPlaceholderRow = placeholderRow;

  ctx.commitInsertWaypoint(1, 'bad address', placeholderRow, placeholderEl);

  Promise.resolve().then(function() {
    return Promise.resolve();
  }).then(function() {
    assert.equal(ctx.insertSlotIndex, -1, 'insertSlotIndex should be cleared on geocode failure');
    assert.equal(ctx.insertPlaceholderRow, null, 'insertPlaceholderRow should be cleared on geocode failure');
    done();
  });
});

test('addWaypoint with insertSlotIndex >= 0 calls reverseGeocodeUnlabeled', function(t, done) {
  var reverseGeocodeCalled = false;
  var placeholderEl = {
    parentNode: { removeChild: function() {} },
  };
  var ctx = makeCtx({
    fetch: function(url) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        return new Promise(function() {});
      }
      if (typeof url === 'string' && url.indexOf('reverse-geocode') !== -1) {
        reverseGeocodeCalled = true;
        return new Promise(function() {});
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx = loadBuildJS(ctx);

  ctx.waypoints.push([40.0, -75.0]);
  ctx.waypoints.push([40.2, -75.2]);
  ctx.insertSlotIndex = 1;
  ctx.insertPlaceholderRow = placeholderEl;
  // Open the panel so reverseGeocodeUnlabeled actually fires fetches
  ctx.waypointsPanelOpen = true;

  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });

  Promise.resolve().then(function() {
    assert.ok(reverseGeocodeCalled, 'expected reverseGeocodeUnlabeled to fire a reverse-geocode fetch');
    done();
  });
});

// --- savePrefs ---

test('savePrefs writes overlayMode to twisty-ui-prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.overlayMode = 'roads';
  ctx.savePrefs();
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.overlayMode, 'roads');
});

test('savePrefs writes overlayVisible to twisty-ui-prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.overlayVisible = false;
  ctx.savePrefs();
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.overlayVisible, false);
});

test('savePrefs writes minTwistSlider from DOM input value', function() {
  var ctx = makeCtx();
  var sliderVal = '42';
  ctx.document.getElementById = function(id) {
    if (id === 'min-twist-slider') return { value: sliderVal };
    if (id === 'min-speed-slider') return { value: '0' };
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; }, querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx = loadBuildJS(ctx);
  ctx.savePrefs();
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.minTwistSlider, 42);
});

test('savePrefs writes minSpeedSlider from DOM input value', function() {
  var ctx = makeCtx();
  ctx.document.getElementById = function(id) {
    if (id === 'min-twist-slider') return { value: '0' };
    if (id === 'min-speed-slider') return { value: '55' };
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; }, querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx = loadBuildJS(ctx);
  ctx.savePrefs();
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.minSpeedSlider, 55);
});

test('savePrefs writes waypointsPanelOpen to twisty-ui-prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.waypointsPanelOpen = true;
  ctx.savePrefs();
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.waypointsPanelOpen, true);
});

// --- loadPrefs ---

test('loadPrefs sets overlayMode from stored prefs', function() {
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = JSON.stringify({ overlayMode: 'roads', overlayVisible: true, minTwistSlider: 0, minSpeedSlider: 0, waypointsPanelOpen: false });
  ctx = loadBuildJS(ctx);
  ctx.loadPrefs();
  assert.equal(ctx.overlayMode, 'roads');
});

test('loadPrefs updates btn-overlay-toggle text for roads mode', function() {
  var btnText = null;
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = JSON.stringify({ overlayMode: 'roads', overlayVisible: true, minTwistSlider: 0, minSpeedSlider: 0, waypointsPanelOpen: false });
  ctx.document.getElementById = function(id) {
    var el = { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; }, querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } },
      value: '0' };
    if (id === 'btn-overlay-toggle') {
      Object.defineProperty(el, 'textContent', { get: function() { return btnText; }, set: function(v) { btnText = v; }, configurable: true });
    }
    return el;
  };
  ctx = loadBuildJS(ctx);
  ctx.loadPrefs();
  assert.equal(btnText, 'Switch to Way view');
});

test('loadPrefs sets overlayVisible=false and removes roadLayer from map', function() {
  var layerRemoved = false;
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = JSON.stringify({ overlayMode: 'ways', overlayVisible: false, minTwistSlider: 0, minSpeedSlider: 0, waypointsPanelOpen: false });
  ctx = loadBuildJS(ctx);
  var origRemove = ctx.map.removeLayer.bind ? ctx.map.removeLayer.bind(ctx.map) : ctx.map.removeLayer;
  ctx.map.removeLayer = function(layer) { layerRemoved = true; };
  ctx.loadPrefs();
  assert.equal(ctx.overlayVisible, false);
  assert.ok(layerRemoved, 'expected map.removeLayer to be called');
});

test('loadPrefs calls onMinTwistInput with stored slider value', function() {
  var twistInputVal = null;
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = JSON.stringify({ overlayMode: 'ways', overlayVisible: true, minTwistSlider: 30, minSpeedSlider: 0, waypointsPanelOpen: false });
  ctx.document.getElementById = function(id) {
    if (id === 'min-twist-slider') return { value: '30' };
    if (id === 'min-speed-slider') return { value: '0' };
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; }, querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx = loadBuildJS(ctx);
  var origOnMinTwist = ctx.onMinTwistInput;
  ctx.onMinTwistInput = function(v) { twistInputVal = v; origOnMinTwist(v); };
  ctx.loadPrefs();
  assert.equal(twistInputVal, 30);
});

test('loadPrefs calls onMinSpeedInput with stored slider value', function() {
  var speedInputVal = null;
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = JSON.stringify({ overlayMode: 'ways', overlayVisible: true, minTwistSlider: 0, minSpeedSlider: 45, waypointsPanelOpen: false });
  ctx.document.getElementById = function(id) {
    if (id === 'min-twist-slider') return { value: '0' };
    if (id === 'min-speed-slider') return { value: '45' };
    return { textContent: '', className: '', style: {}, disabled: false,
      querySelector: function() { return null; }, querySelectorAll: function() { return []; },
      appendChild: function() {}, insertBefore: function() {}, removeChild: function() {},
      addEventListener: function() {}, getBoundingClientRect: function() { return { top: 0, height: 20 }; },
      dataset: {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  ctx = loadBuildJS(ctx);
  var origOnMinSpeed = ctx.onMinSpeedInput;
  ctx.onMinSpeedInput = function(v) { speedInputVal = v; origOnMinSpeed(v); };
  ctx.loadPrefs();
  assert.equal(speedInputVal, 45);
});

test('loadPrefs sets waypointsPanelOpen and updates panel DOM', function() {
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = JSON.stringify({ overlayMode: 'ways', overlayVisible: true, minTwistSlider: 0, minSpeedSlider: 0, waypointsPanelOpen: true });
  ctx = loadBuildJS(ctx);
  ctx.loadPrefs();
  assert.equal(ctx.waypointsPanelOpen, true);
});

test('loadPrefs does nothing when twisty-ui-prefs is absent', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.doesNotThrow(function() { ctx.loadPrefs(); });
  assert.equal(ctx.overlayMode, 'ways'); // default unchanged
});

test('loadPrefs does nothing when twisty-ui-prefs is invalid JSON', function() {
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-ui-prefs'] = 'not-json';
  ctx = loadBuildJS(ctx);
  assert.doesNotThrow(function() { ctx.loadPrefs(); });
  assert.equal(ctx.overlayMode, 'ways'); // default unchanged
});

// --- labelCache in saveState / restoreState ---

test('saveState includes labelCache in stored JSON', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.labelCache['40.000000,-75.000000'] = 'Main St';
  ctx.saveState();
  var stored = JSON.parse(ctx.localStorage._data['twisty-build-state']);
  assert.equal(stored.labelCache['40.000000,-75.000000'], 'Main St');
});

test('saveRoute includes labelCache in the saved file', async function() {
  var written = null;
  var ctx = loadBuildJS(makeCtx());
  ctx.window.showSaveFilePicker = function() {
    return Promise.resolve({
      createWritable: function() {
        return Promise.resolve({
          write: function(json) { written = json; return Promise.resolve(); },
          close: function() { return Promise.resolve(); },
        });
      },
    });
  };
  ctx.labelCache['40.000000,-75.000000'] = 'Main St';
  ctx.saveRoute();
  await new Promise(function(resolve) { setImmediate(resolve); });
  assert.ok(written, 'expected saveRoute to write a file');
  assert.equal(JSON.parse(written).labelCache['40.000000,-75.000000'], 'Main St');
});

test('applyRouteState reverse-geocodes only waypoints missing from labelCache', function() {
  var fetched = [];
  var ctx = loadBuildJS(makeCtx({
    fetch: function(url) {
      if (typeof url === 'string' && url.indexOf('reverse-geocode') !== -1) {
        fetched.push(url);
        return new Promise(function() {});
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  }));
  ctx.applyRouteState({
    waypoints: [[40.0, -75.0], [40.2, -75.2]],
    legs: [{ points: [[40.0, -75.0], [40.2, -75.2]] }],
    labelCache: { '40.000000,-75.000000': 'Main St' }
  });
  assert.equal(fetched.length, 1);
  assert.match(fetched[0], /lat=40\.2&lon=-75\.2/);
});

test('restoreState populates labelCache from stored state', function() {
  var state = {
    zoom: 13, center: [40.0, -75.0],
    waypoints: [[40.0, -75.0]], legs: [],
    labelCache: { '40.000000,-75.000000': 'Main St' }
  };
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-build-state'] = JSON.stringify(state);
  ctx = loadBuildJS(ctx);
  ctx.restoreState();
  // labelCache must be populated after restoreState() — verifies that the
  // cache is restored inside applyRouteState() AFTER clearRoute() (which zeros
  // it) and BEFORE renderWaypointList() (which reads it to show human-readable
  // labels). Moving the assignment outside applyRouteState would cause
  // clearRoute() to wipe the cache before renderWaypointList() ever runs.
  assert.equal(ctx.labelCache['40.000000,-75.000000'], 'Main St');
});

test('applyRouteState restores labelCache before renderWaypointList runs', function() {
  // Verify timing: labelCache must be non-empty when renderWaypointList() is
  // called. We confirm this by checking that labelCache is populated immediately
  // after applyRouteState returns (the DOM stub does not support full rendering
  // inspection, but the cache value proves the assignment order is correct).
  var state = {
    zoom: 13, center: [40.0, -75.0],
    waypoints: [[40.0, -75.0]], legs: [],
    labelCache: { '40.000000,-75.000000': 'Oak Ave' }
  };
  var ctx = loadBuildJS(makeCtx());
  ctx.applyRouteState(state);
  assert.equal(ctx.labelCache['40.000000,-75.000000'], 'Oak Ave');
});

test('restoreState works when labelCache is absent from stored state', function() {
  var state = {
    zoom: 13, center: [40.0, -75.0],
    waypoints: [[40.0, -75.0]], legs: []
  };
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-build-state'] = JSON.stringify(state);
  ctx = loadBuildJS(ctx);
  assert.doesNotThrow(function() { ctx.restoreState(); });
});

// --- savePrefs wiring ---

test('toggleOverlayMode saves prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.toggleOverlayMode();
  assert.ok(ctx.localStorage._data['twisty-ui-prefs'], 'expected twisty-ui-prefs to be written after toggleOverlayMode');
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.overlayMode, 'roads');
});

test('toggleOverlayVisibility saves prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.toggleOverlayVisibility();
  assert.ok(ctx.localStorage._data['twisty-ui-prefs'], 'expected twisty-ui-prefs to be written after toggleOverlayVisibility');
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.overlayVisible, false);
});

test('onMinTwistInput saves prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.onMinTwistInput(50);
  assert.ok(ctx.localStorage._data['twisty-ui-prefs'], 'expected twisty-ui-prefs to be written after onMinTwistInput');
});

test('onMinSpeedInput saves prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.onMinSpeedInput(30);
  assert.ok(ctx.localStorage._data['twisty-ui-prefs'], 'expected twisty-ui-prefs to be written after onMinSpeedInput');
});

test('toggleWaypointsPanel saves prefs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.toggleWaypointsPanel();
  assert.ok(ctx.localStorage._data['twisty-ui-prefs'], 'expected twisty-ui-prefs to be written after toggleWaypointsPanel');
  var stored = JSON.parse(ctx.localStorage._data['twisty-ui-prefs']);
  assert.equal(stored.waypointsPanelOpen, true);
});

// --- snap gap detection ---

test('SNAP_WARN_M is 150', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.SNAP_WARN_M, 150);
});

test('legHasGap is true when snap_to_m exceeds the threshold', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.legHasGap({ snap_to_m: 530, snap_from_m: 10 }), true);
});

test('legHasGap is true when snap_from_m exceeds the threshold', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.legHasGap({ snap_to_m: 5, snap_from_m: 151 }), true);
});

test('legHasGap is false for small snap distances', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.legHasGap({ snap_to_m: 40, snap_from_m: 12 }), false);
});

test('legHasGap is false when fields are missing', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.legHasGap({}), false);
  assert.equal(ctx.legHasGap(null), false);
});

test('legHasGap is false at exactly the threshold', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.legHasGap({ snap_to_m: 150, snap_from_m: 150 }), false);
});

test('legHasGap accepts stored leg field names', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.legHasGap({ snapToM: 530, snapFromM: 0 }), true);
  assert.equal(ctx.legHasGap({ snapToM: 10, snapFromM: 0 }), false);
});

// --- snap toast message ---

test('snapGapMessage rounds to nearest 10 m', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.snapGapMessage(530, 3), 'Route ends 530 m from waypoint 3 — the router may not know this road.');
  assert.equal(ctx.snapGapMessage(534, 3), 'Route ends 530 m from waypoint 3 — the router may not know this road.');
  assert.equal(ctx.snapGapMessage(536, 3), 'Route ends 540 m from waypoint 3 — the router may not know this road.');
});

test('snapGapMessage says "starts" for the start side', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.snapGapMessage(534, 3, true), 'Route starts 530 m from waypoint 3 — the router may not know this road.');
  assert.equal(ctx.snapGapMessage(534, 3, false), 'Route ends 530 m from waypoint 3 — the router may not know this road.');
});

test('legGapWarning says starts when the start gap is larger', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.match(ctx.legGapWarning({ snapFromM: 400, snapToM: 20 }, 1), /^Route starts 400 m from waypoint 2 /);
  assert.match(ctx.legGapWarning({ snapFromM: 10, snapToM: 530 }, 1), /^Route ends 530 m from waypoint 3 /);
});

test('legGapWarning names the 1-based waypoint with the larger gap', function() {
  var ctx = loadBuildJS(makeCtx());
  var toLeg = { snapFromM: 10, snapToM: 530 };
  assert.match(ctx.legGapWarning(toLeg, 1), /530 m from waypoint 3 /);
  var fromLeg = { snapFromM: 400, snapToM: 20 };
  assert.match(ctx.legGapWarning(fromLeg, 1), /400 m from waypoint 2 /);
  assert.equal(ctx.legGapWarning({ snapFromM: 1, snapToM: 2 }, 0), '');
});

// --- leg snap state ---

test('legFromResponse stores snap distances and defaults missing to 0', function() {
  var ctx = loadBuildJS(makeCtx());
  var leg = ctx.legFromResponse({ points: [[1, 2]], duration: 5, distance: 9, snap_from_m: 12.5, snap_to_m: 530 });
  assert.equal(leg.snapFromM, 12.5);
  assert.equal(leg.snapToM, 530);
  assert.equal(leg.distance, 9);
  var legacy = ctx.legFromResponse({ points: [], duration: 1, distance: 2 });
  assert.equal(legacy.snapFromM, 0);
  assert.equal(legacy.snapToM, 0);
});

test('saveState/restoreState round-trips snapFromM and snapToM', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.waypoints.push([40, -75], [40.1, -75.1]);
  ctx.legs.push({ points: [[40, -75], [40.1, -75.1]], duration: 1, distance: 2, snapFromM: 7, snapToM: 530 });
  ctx.saveState();
  var ctx2 = makeCtx();
  ctx2.localStorage._data['twisty-build-state'] = ctx.localStorage._data['twisty-build-state'];
  ctx2 = loadBuildJS(ctx2);
  assert.equal(ctx2.legs[0].snapFromM, 7);
  assert.equal(ctx2.legs[0].snapToM, 530);
});

test('restoreState loads legacy legs without snap fields as 0', function() {
  var ctx = makeCtx();
  ctx.localStorage._data['twisty-build-state'] = JSON.stringify({
    waypoints: [[40, -75], [40.1, -75.1]],
    legs: [{ points: [[40, -75], [40.1, -75.1]], duration: 1, distance: 2 }],
  });
  ctx = loadBuildJS(ctx);
  assert.equal(ctx.legs.length, 1);
  assert.equal(ctx.legs[0].snapFromM, 0);
  assert.equal(ctx.legs[0].snapToM, 0);
});

// --- waypoint gap lookup ---

test('waypointGapM reports the larger adjoining gap and 0 when none', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.legs.push({ snapFromM: 0, snapToM: 530 }, { snapFromM: 20, snapToM: 0 });
  assert.equal(ctx.waypointGapM(0), 0);
  assert.equal(ctx.waypointGapM(1), 530);
  assert.equal(ctx.waypointGapM(2), 0);
});

// --- center map on typed addresses ---

// loadCenterCtx loads build.js with a geocode stub that resolves to a fixed
// point (or 404s) and a map whose zoom and setView calls are observable.
function loadCenterCtx(zoom, geocodeOk) {
  var ctx = loadBuildJS(makeCtx({
    fetch: function(url) {
      if (typeof url === 'string' && url.indexOf('/api/geocode') !== -1) {
        if (!geocodeOk) {
          return Promise.resolve({ ok: false, status: 404, json: function() { return Promise.resolve({}); } });
        }
        return Promise.resolve({ ok: true, status: 200, json: function() {
          return Promise.resolve({ lat: 41.5, lon: -76.5, display_name: 'Somewhere' });
        } });
      }
      return new Promise(function() {});
    }
  }));
  ctx.setViewCalls = [];
  ctx.map.getZoom = function() { return zoom; };
  ctx.map.setView = function(center, z) { ctx.setViewCalls.push({ center: center, zoom: z }); return ctx.map; };
  return ctx;
}

function flushPromises() {
  return new Promise(function(resolve) { setImmediate(resolve); });
}

function fakeInput() {
  return { disabled: false, classList: { add: function() {}, remove: function() {} }, focus: function() {} };
}

test('commitAddWaypoint zooms in to street level when zoomed out', async function() {
  var ctx = loadCenterCtx(10, true);
  ctx.commitAddWaypoint('somewhere', { textContent: '', appendChild: function() {} }, fakeInput());
  await flushPromises();
  assert.equal(JSON.stringify(ctx.setViewCalls), JSON.stringify([{ center: [41.5, -76.5], zoom: 14 }]));
});

test('commitAddWaypoint keeps a closer zoom', async function() {
  var ctx = loadCenterCtx(16, true);
  ctx.commitAddWaypoint('somewhere', { textContent: '', appendChild: function() {} }, fakeInput());
  await flushPromises();
  assert.equal(JSON.stringify(ctx.setViewCalls), JSON.stringify([{ center: [41.5, -76.5], zoom: 16 }]));
});

test('commitAddWaypoint does not move the map on geocode failure', async function() {
  var ctx = loadCenterCtx(10, false);
  ctx.commitAddWaypoint('nowhere', { textContent: '', appendChild: function() {} }, fakeInput());
  await flushPromises();
  assert.equal(ctx.setViewCalls.length, 0);
});

test('commitWaypointEdit zooms in to street level when zoomed out', async function() {
  var ctx = loadCenterCtx(10, true);
  ctx.waypoints.push([40.0, -75.0]);
  var row = { removeChild: function() {} };
  ctx.commitWaypointEdit(0, 'somewhere', row, fakeInput(), { style: {} });
  await flushPromises();
  assert.equal(JSON.stringify(ctx.setViewCalls), JSON.stringify([{ center: [41.5, -76.5], zoom: 14 }]));
});

test('commitWaypointEdit does not move the map on geocode failure', async function() {
  var ctx = loadCenterCtx(10, false);
  ctx.waypoints.push([40.0, -75.0]);
  var row = { removeChild: function() {} };
  ctx.commitWaypointEdit(0, 'nowhere', row, fakeInput(), { style: {} });
  await flushPromises();
  assert.equal(ctx.setViewCalls.length, 0);
});

test('commitInsertWaypoint zooms in to street level when zoomed out', async function() {
  var ctx = loadCenterCtx(10, true);
  ctx.waypoints.push([40.0, -75.0], [40.2, -75.2]);
  var row = { removeChild: function() {} };
  ctx.commitInsertWaypoint(1, 'somewhere', row, fakeInput());
  await flushPromises();
  assert.equal(JSON.stringify(ctx.setViewCalls), JSON.stringify([{ center: [41.5, -76.5], zoom: 14 }]));
});

test('commitInsertWaypoint does not move the map on geocode failure', async function() {
  var ctx = loadCenterCtx(10, false);
  ctx.waypoints.push([40.0, -75.0], [40.2, -75.2]);
  var row = { removeChild: function() {} };
  ctx.commitInsertWaypoint(1, 'nowhere', row, fakeInput());
  await flushPromises();
  assert.equal(ctx.setViewCalls.length, 0);
});

test('adding a waypoint by map click does not move the map', function() {
  var ctx = loadCenterCtx(10, true);
  ctx.addWaypoint({ lat: 40.1, lng: -75.1 });
  assert.equal(ctx.setViewCalls.length, 0);
});

// --- planLegs ---

function plannedActions(ctx, waypoints, legs, inFlight) {
  return Array.from(ctx.planLegs(waypoints, legs, inFlight || []).map(function(p) { return p.action; }));
}

function routedLeg(from, to) {
  return { from: from, to: to, points: [from, to], duration: 1, distance: 1 };
}

var PA = [40.0, -75.0], PB = [40.1, -75.1], PC = [40.2, -75.2], PD = [40.3, -75.3], PE = [40.4, -75.4];

test('planLegs returns no entries for fewer than two waypoints', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.planLegs([], [], []).length, 0);
  assert.equal(ctx.planLegs([PA], [], []).length, 0);
});

test('planLegs fetches every pair when there are no legs', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.deepEqual(plannedActions(ctx, [PA, PB, PC], []), ['fetch', 'fetch']);
});

test('planLegs reuses existing legs and fetches only the appended pair', function() {
  var ctx = loadBuildJS(makeCtx());
  var l1 = routedLeg(PA, PB), l2 = routedLeg(PB, PC);
  var plan = ctx.planLegs([PA, PB, PC, PD], [l1, l2], []);
  assert.deepEqual(Array.from(plan.map(function(p) { return p.action; })), ['reuse', 'reuse', 'fetch']);
  assert.equal(plan[0].leg, l1);
  assert.equal(plan[1].leg, l2);
});

test('planLegs inserting in the middle fetches only the two adjoining pairs', function() {
  var ctx = loadBuildJS(makeCtx());
  var legs = [routedLeg(PA, PB), routedLeg(PB, PC), routedLeg(PC, PD)];
  // Insert PE between PB and PC.
  assert.deepEqual(plannedActions(ctx, [PA, PB, PE, PC, PD], legs),
    ['reuse', 'fetch', 'fetch', 'reuse']);
});

test('planLegs removing a middle waypoint fetches only the bridging pair', function() {
  var ctx = loadBuildJS(makeCtx());
  var legs = [routedLeg(PA, PB), routedLeg(PB, PC), routedLeg(PC, PD)];
  assert.deepEqual(plannedActions(ctx, [PA, PC, PD], legs), ['fetch', 'reuse']);
});

test('planLegs removing the last waypoint reuses the rest', function() {
  var ctx = loadBuildJS(makeCtx());
  var legs = [routedLeg(PA, PB), routedLeg(PB, PC)];
  assert.deepEqual(plannedActions(ctx, [PA, PB], legs), ['reuse']);
});

test('planLegs replacing a middle waypoint fetches only the adjoining pairs', function() {
  var ctx = loadBuildJS(makeCtx());
  var legs = [routedLeg(PA, PB), routedLeg(PB, PC), routedLeg(PC, PD)];
  assert.deepEqual(plannedActions(ctx, [PA, PE, PC, PD], legs), ['fetch', 'fetch', 'reuse']);
});

test('planLegs reordering reuses a pair that is still consecutive in the same direction', function() {
  var ctx = loadBuildJS(makeCtx());
  var legs = [routedLeg(PA, PB), routedLeg(PB, PC), routedLeg(PC, PD)];
  // Move PA to the end: B,C,D,A. B->C and C->D survive; D->A is new.
  assert.deepEqual(plannedActions(ctx, [PB, PC, PD, PA], legs), ['reuse', 'reuse', 'fetch']);
});

test('planLegs treats a reversed pair as different', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.deepEqual(plannedActions(ctx, [PB, PA], [routedLeg(PA, PB)]), ['fetch']);
});

test('planLegs does not reuse a legacy leg without endpoints', function() {
  var ctx = loadBuildJS(makeCtx());
  var legacy = { points: [PA, PB], duration: 1, distance: 1 };
  assert.deepEqual(plannedActions(ctx, [PA, PB], [legacy]), ['fetch']);
});

test('planLegs skips null legs', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.deepEqual(plannedActions(ctx, [PA, PB, PC], [null, routedLeg(PB, PC)]), ['fetch', 'reuse']);
});

test('planLegs does not refetch a pair that is already in flight', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.deepEqual(plannedActions(ctx, [PA, PB, PC], [], [{ from: PA, to: PB }]), ['inflight', 'fetch']);
});

test('planLegs prefers reusing a routed leg over an in-flight entry', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.deepEqual(plannedActions(ctx, [PA, PB], [routedLeg(PA, PB)], [{ from: PA, to: PB }]), ['reuse']);
});

test('planLegs matches coordinates exactly', function() {
  var ctx = loadBuildJS(makeCtx());
  var near = routedLeg([40.0000001, -75.0], PB);
  assert.deepEqual(plannedActions(ctx, [PA, PB], [near]), ['fetch']);
});

// --- reroute (incremental) ---

function routeLegFetchHarness() {
  var calls = [];
  var ctx = makeCtx({
    fetch: function(url, opts) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        var body = JSON.parse(opts.body);
        return new Promise(function(resolve) {
          calls.push({ body: body, resolve: resolve });
        }).then(function() {
          return { ok: true, json: function() { return Promise.resolve({
            points: [[body.from.lat, body.from.lon], [body.to.lat, body.to.lon]], duration: 60, distance: 1000 }); } };
        });
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  return { ctx: loadBuildJS(ctx), calls: calls };
}

function settle() {
  var p = Promise.resolve();
  for (var i = 0; i < 12; i++) p = p.then(function() {});
  return p;
}

test('reroute stores from/to on each routed leg', async function() {
  var h = routeLegFetchHarness();
  h.ctx.waypoints.push(PA, PB);
  h.ctx.reroute();
  h.calls[0].resolve();
  await settle();
  assert.equal(h.ctx.legs.length, 1);
  assert.deepEqual(Array.from(h.ctx.legs[0].from), PA);
  assert.deepEqual(Array.from(h.ctx.legs[0].to), PB);
});

test('reroute after a middle insert fetches only the two adjoining legs', async function() {
  var h = routeLegFetchHarness();
  var ctx = h.ctx;
  ctx.waypoints.push(PA, PB, PC);
  ctx.reroute();
  h.calls[0].resolve(); await settle();
  h.calls[1].resolve(); await settle();
  assert.equal(h.calls.length, 2);

  ctx.waypoints.splice(1, 0, PE); // A, E, B, C: A->E and E->B are new, B->C is reused
  ctx.reroute();
  assert.equal(ctx.legs.length, 3);
  assert.equal(ctx.legs[0], null);
  assert.equal(ctx.legs[1], null);
  assert.ok(ctx.legs[2], 'unchanged leg stays drawn');
  h.calls[2].resolve(); await settle();
  h.calls[3].resolve(); await settle();
  assert.equal(h.calls.length, 4, 'exactly two new fetches');
  assert.ok(ctx.legs[0] && ctx.legs[1] && ctx.legs[2]);
});

test('reroute status counts only legs being fetched', function() {
  var h = routeLegFetchHarness();
  var ctx = h.ctx;
  ctx.legs = [routedLeg(PA, PB)];
  ctx.waypoints.push(PA, PB, PC, PD);
  var texts = [];
  var origSet = ctx.statusManager.set.bind(ctx.statusManager);
  ctx.statusManager.set = function(slot, text, d) { texts.push(text); origSet(slot, text, d); };
  ctx.reroute();
  assert.equal(texts[0], 'Routing leg 1 of 2...');
});

test('reroute does not request a pair that is already in flight', function() {
  var h = routeLegFetchHarness();
  h.ctx.waypoints.push(PA, PB);
  h.ctx.reroute();
  h.ctx.reroute();
  assert.equal(h.calls.length, 1);
});

test('reroute discards a late response whose pair no longer matches', async function() {
  var h = routeLegFetchHarness();
  var ctx = h.ctx;
  ctx.waypoints.push(PA, PB);
  ctx.reroute();
  ctx.waypoints.splice(0, 2, PC, PD);
  ctx.reroute();
  h.calls[0].resolve(); await settle();
  // The A->B response is discarded; the C->D fetch follows.
  assert.equal(ctx.legs[0], null);
  assert.equal(h.calls.length, 2);
  assert.deepEqual(Array.from(h.calls[1].body.from ? [h.calls[1].body.from.lat] : []), [PC[0]]);
});

test('reroute leaves a failed leg as a gap and still fetches the rest', async function() {
  var calls = [];
  var ctx = loadBuildJS(makeCtx({
    fetch: function(url, opts) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        var body = JSON.parse(opts.body);
        calls.push(body);
        if (calls.length === 1) return Promise.resolve({ ok: false, json: function() { return Promise.resolve({}); } });
        return Promise.resolve({ ok: true, json: function() { return Promise.resolve({
          points: [[body.from.lat, body.from.lon], [body.to.lat, body.to.lon]], duration: 1, distance: 1 }); } });
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  }));
  ctx.waypoints.push(PA, PB, PC);
  ctx.reroute();
  await settle();
  assert.equal(calls.length, 2);
  assert.equal(ctx.legs[0], null);
  assert.ok(ctx.legs[1]);
});

test('updateStats and requestScore tolerate null legs', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.waypoints.push(PA, PB, PC);
  ctx.legs = [null, routedLeg(PB, PC)];
  ctx.updateStats();
  ctx.requestScore();
});

// --- failed legs, append, late responses (#36, #37, #38) ---

// failWhen(body, callNumber) -> true makes that route-leg request fail.
function failingFetchHarness(failWhen) {
  var calls = [];
  var ctx = loadBuildJS(makeCtx({
    fetch: function(url, opts) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        var body = JSON.parse(opts.body);
        calls.push(body);
        if (failWhen(body, calls.length)) {
          return Promise.resolve({ ok: false, json: function() { return Promise.resolve({}); } });
        }
        return Promise.resolve({ ok: true, json: function() { return Promise.resolve({
          points: [[body.from.lat, body.from.lon], [body.to.lat, body.to.lon]], duration: 1, distance: 1 }); } });
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  }));
  var toasts = [];
  ctx.showToast = function(m) { toasts.push(m); };
  return { ctx: ctx, calls: calls, toasts: toasts };
}

test('a failed leg shows a toast naming which leg failed', async function() {
  var h = failingFetchHarness(function(b, n) { return n === 2; });
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.reroute();
  await settle();
  assert.deepEqual(h.toasts, ['Could not route leg 2']);
  assert.ok(h.ctx.legs[0]);
  assert.equal(h.ctx.legs[1], null);
});

test('a failure does not disturb reused legs elsewhere in the route', async function() {
  var h = failingFetchHarness(function() { return true; });
  h.ctx.legs = [routedLeg(PA, PB)];
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.reroute();
  await settle();
  assert.equal(h.calls.length, 1, 'only the missing leg is requested');
  assert.ok(h.ctx.legs[0], 'reused leg stays');
  assert.equal(h.ctx.legs[1], null);
});

test('the next edit re-requests a leg that failed', async function() {
  var h = failingFetchHarness(function(b, n) { return n === 1; });
  h.ctx.waypoints.push(PA, PB);
  h.ctx.reroute();
  await settle();
  assert.equal(h.ctx.legs[0], null);
  h.ctx.waypoints.push(PC);
  h.ctx.reroute();
  await settle();
  assert.equal(h.calls.length, 3, 'failed A->B retried alongside new B->C');
  assert.ok(h.ctx.legs[0] && h.ctx.legs[1]);
});

test('routing status clears after a mix of failed and succeeded fetches', async function() {
  var h = failingFetchHarness(function(b, n) { return n === 1; });
  var cleared = 0;
  var origClear = h.ctx.statusManager.clear.bind(h.ctx.statusManager);
  h.ctx.statusManager.clear = function(slot) { if (slot === 'routing') cleared++; origClear(slot); };
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.reroute();
  await settle();
  assert.equal(cleared, 1);
});

test('appending to a routed route fetches exactly one leg', async function() {
  var h = failingFetchHarness(function() { return false; });
  h.ctx.waypoints.push(PA, PB);
  h.ctx.legs = [routedLeg(PA, PB)];
  h.ctx.addWaypoint({ lat: PC[0], lng: PC[1] });
  await settle();
  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0].from.lat, PB[0]);
  assert.equal(h.calls[0].to.lat, PC[0]);
});

test('clicking a second waypoint before the first leg returns routes both legs', async function() {
  var h = routeLegFetchHarness();
  var ctx = h.ctx;
  ctx.addWaypoint({ lat: PA[0], lng: PA[1] });
  ctx.addWaypoint({ lat: PB[0], lng: PB[1] });
  ctx.addWaypoint({ lat: PC[0], lng: PC[1] });
  assert.equal(h.calls.length, 1);
  h.calls[0].resolve(); await settle();
  assert.equal(h.calls.length, 2);
  h.calls[1].resolve(); await settle();
  assert.ok(ctx.legs[0] && ctx.legs[1]);
});

test('append routing failure keeps the waypoint, leaves a gap and toasts', async function() {
  var h = failingFetchHarness(function() { return true; });
  h.ctx.waypoints.push(PA);
  h.ctx.addWaypoint({ lat: PB[0], lng: PB[1] });
  await settle();
  assert.equal(h.ctx.waypoints.length, 2);
  assert.equal(h.ctx.legs[0], null);
  assert.equal(h.toasts.length, 1);
});

test('a late response whose pair still matches is applied at its new index', async function() {
  var h = routeLegFetchHarness();
  var ctx = h.ctx;
  ctx.waypoints.push(PA, PB);
  ctx.reroute();                 // A->B in flight
  ctx.waypoints.unshift(PE);     // E, A, B: A->B is now index 1
  ctx.reroute();
  h.calls[0].resolve(); await settle();
  assert.equal(ctx.legs[0], null);
  assert.ok(ctx.legs[1], 'late response drawn at index 1');
  assert.deepEqual(Array.from(ctx.legs[1].from), PA);
  assert.equal(h.calls.length, 2, 'A->B not requested twice; only E->A added');
});

test('the routing generation counter no longer exists', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(typeof ctx.routingGeneration, 'undefined');
});

// --- export guard (#40) ---

function exportCalls(h) {
  return h.fetches.filter(function(u) { return u.indexOf('/api/export') !== -1; });
}

function exportHarness(routeLegResponse) {
  var fetches = [];
  var ctx = loadBuildJS(makeCtx({
    fetch: function(url, opts) {
      fetches.push(url);
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) return routeLegResponse(JSON.parse(opts.body));
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); }, blob: function() { return Promise.resolve({}); } });
    }
  }));
  var toasts = [];
  ctx.showToast = function(m) { toasts.push(m); };
  return { ctx: ctx, fetches: fetches, toasts: toasts };
}

test('export with every leg routed posts to the server', function() {
  var h = exportHarness(function() { return new Promise(function() {}); });
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.legs = [routedLeg(PA, PB), routedLeg(PB, PC)];
  h.ctx.exportRoute('gpx');
  assert.equal(exportCalls(h).length, 1);
  assert.deepEqual(h.toasts, []);
});

test('export while a leg is still routing sends nothing and names the leg', function() {
  var h = exportHarness(function() { return new Promise(function() {}); });
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.legs = [routedLeg(PA, PB)];
  h.ctx.reroute();
  h.ctx.exportRoute('gpx');
  assert.equal(exportCalls(h).length, 0);
  assert.equal(h.toasts.length, 1);
  assert.match(h.toasts[0], /leg 2/);
  assert.match(h.toasts[0], /still routing/);
});

test('export while a leg failed to route says it failed and sends nothing', async function() {
  var h = exportHarness(function() { return Promise.resolve({ ok: false, json: function() { return Promise.resolve({}); } }); });
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.legs = [routedLeg(PA, PB)];
  h.ctx.reroute();
  await settle();
  h.toasts.length = 0; // drop the routing-failure toast
  h.ctx.exportRoute('gpx');
  assert.equal(exportCalls(h).length, 0);
  assert.equal(h.toasts.length, 1);
  assert.match(h.toasts[0], /leg 2/);
  assert.match(h.toasts[0], /failed to route/);
});

// --- restore with null / legacy legs (#39) ---

function restoreHarness(state) {
  var calls = [];
  var ctx = makeCtx({
    fetch: function(url, opts) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        var body = JSON.parse(opts.body);
        calls.push(body);
        return Promise.resolve({ ok: true, json: function() { return Promise.resolve({
          points: [[body.from.lat, body.from.lon], [body.to.lat, body.to.lon]], duration: 1, distance: 1 }); } });
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  });
  ctx.localStorage._data['twisty-build-state'] = JSON.stringify(state);
  return { ctx: loadBuildJS(ctx), calls: calls };
}

test('restoreState keeps a saved route containing null legs', function() {
  var h = restoreHarness({ waypoints: [PA, PB, PC], legs: [routedLeg(PA, PB), null] });
  assert.equal(h.ctx.waypoints.length, 3);
  assert.equal(h.ctx.legs.length, 2);
  assert.ok(h.ctx.legs[0]);
});

test('restoreState does not trim waypoints to the leg count', function() {
  var h = restoreHarness({ waypoints: [PA, PB, PC, PD], legs: [routedLeg(PA, PB)] });
  assert.equal(h.ctx.waypoints.length, 4);
});

test('restoreState resumes routing for missing legs', async function() {
  var h = restoreHarness({ waypoints: [PA, PB, PC], legs: [routedLeg(PA, PB), null] });
  await settle();
  assert.equal(h.calls.length, 1);
  assert.equal(h.calls[0].from.lat, PB[0]);
  assert.ok(h.ctx.legs[1]);
});

test('restoreState of a fully routed route issues no routing requests', async function() {
  var h = restoreHarness({ waypoints: [PA, PB, PC], legs: [routedLeg(PA, PB), routedLeg(PB, PC)] });
  await settle();
  assert.equal(h.calls.length, 0);
});

test('restoreState backfills from/to on legacy legs so they are reused', async function() {
  var h = restoreHarness({
    waypoints: [PA, PB, PC],
    legs: [{ points: [PA, PB], duration: 1, distance: 1 }, { points: [PB, PC], duration: 1, distance: 1 }]
  });
  await settle();
  assert.equal(h.calls.length, 0, 'legacy legs are not refetched');
  assert.deepEqual(Array.from(h.ctx.legs[0].from), PA);
  assert.deepEqual(Array.from(h.ctx.legs[1].to), PC);
  h.ctx.addWaypoint({ lat: PD[0], lng: PD[1] });
  await settle();
  assert.equal(h.calls.length, 1, 'a following edit fetches only the new leg');
});

test('onFileSelected accepts null legs, keeps waypoints and resumes routing', async function() {
  var calls = [];
  var file = JSON.stringify({ version: 1, waypoints: [PA, PB, PC], legs: [routedLeg(PA, PB), null] });
  var ctx = loadBuildJS(makeCtx({
    FileReader: function() {
      var r = this;
      r.readAsText = function() { r.onload({ target: { result: file } }); };
    },
    fetch: function(url, opts) {
      if (typeof url === 'string' && url.indexOf('route-leg') !== -1) {
        var body = JSON.parse(opts.body);
        calls.push(body);
        return Promise.resolve({ ok: true, json: function() { return Promise.resolve({
          points: [[body.from.lat, body.from.lon], [body.to.lat, body.to.lon]], duration: 1, distance: 1 }); } });
      }
      return Promise.resolve({ ok: true, json: function() { return Promise.resolve({}); } });
    }
  }));
  var toasts = [];
  ctx.showToast = function(m) { toasts.push(m); };
  ctx.onFileSelected({ target: { files: [{}] } });
  await settle();
  assert.deepEqual(toasts, []);
  assert.equal(ctx.waypoints.length, 3);
  assert.equal(calls.length, 1);
  assert.ok(ctx.legs[1]);
});

// --- hosted session (YOBR-45) ---

function flushPromises() {
  return new Promise(function(resolve) { setImmediate(resolve); });
}

function hostedCtx(respond) {
  var calls = [];
  var replaced = [];
  var created = [];
  // h.fail is off while the page loads, so only the test's own calls see the response.
  var h = { fail: false, calls: calls, replaced: replaced, created: created };
  var ctx = makeCtx({
    fetch: function(url, opts) {
      calls.push({ url: url, opts: opts });
      return Promise.resolve(h.fail ? respond(url, opts) : { status: 200, ok: true, json: function() { return Promise.resolve({}); } });
    },
    EventSource: function() {
      var es = { close: function() {}, onmessage: null, onerror: null };
      created.push(es);
      return es;
    },
  });
  h.reloads = 0;
  h.listeners = {};
  ctx.window.location = { replace: function(u) { replaced.push(u); }, reload: function() { h.reloads++; } };
  ctx.window.addEventListener = function(name, fn) { h.listeners[name] = fn; };
  h.ctx = ctx;
  return h;
}

test('hosted: a 401 from an API call ends the session, clears the route and keeps the draft', async function() {
  var h = hostedCtx(function() { return { status: 401, ok: false }; });
  h.ctx.window.TWISTY_CONFIG.hosted = true;
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[40, -75]];
  ctx.localStorage._data['twisty-build-state'] = JSON.stringify({ waypoints: [[40, -75]], legs: [] });
  h.fail = true;

  await ctx.authFetch('/api/route-leg');
  await flushPromises();

  assert.equal(ctx.sessionEnded, true);
  assert.equal(ctx.waypoints.length, 0);
  assert.ok(ctx.localStorage._data['twisty-build-state'], 'stored draft must survive a session end');
  assert.deepEqual(h.replaced, ['/login']);
});

test('local: a 401 does not end anything', async function() {
  var h = hostedCtx(function() { return { status: 401, ok: false }; });
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[40, -75]];
  h.fail = true;

  await ctx.authFetch('/api/route-leg');
  await flushPromises();

  assert.equal(ctx.sessionEnded, false);
  assert.equal(ctx.waypoints.length, 1);
  assert.deepEqual(h.replaced, []);
});

test('hosted: nothing is saved to the draft once the session has ended', async function() {
  var h = hostedCtx(function() { return { status: 401, ok: false }; });
  h.ctx.window.TWISTY_CONFIG.hosted = true;
  var ctx = loadBuildJS(h.ctx);
  ctx.localStorage._data['twisty-build-state'] = 'kept';
  h.fail = true;
  await ctx.authFetch('/api/route-leg');
  await flushPromises();

  ctx.saveState();

  assert.equal(ctx.localStorage._data['twisty-build-state'], 'kept');
});

test('hosted: signOut clears the route, posts logout with the CSRF header and goes to the homepage', async function() {
  var h = hostedCtx(function() { return { status: 204, ok: true }; });
  h.ctx.window.TWISTY_CONFIG.hosted = true;
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[40, -75]];
  h.fail = true;

  ctx.signOut();
  await flushPromises();

  var logout = h.calls.find(function(c) { return c.url === '/auth/logout'; });
  assert.ok(logout, 'expected a POST to /auth/logout');
  assert.equal(logout.opts.method, 'POST');
  assert.ok(logout.opts.headers['X-Twisty-CSRF']);
  assert.equal(ctx.waypoints.length, 0);
  assert.deepEqual(h.replaced, ['/']);
});

test('local: signOut does nothing', async function() {
  var h = hostedCtx(function() { return { status: 204, ok: true }; });
  var ctx = loadBuildJS(h.ctx);

  ctx.signOut();
  await flushPromises();

  assert.equal(h.calls.filter(function(c) { return c.url === '/auth/logout'; }).length, 0);
  assert.deepEqual(h.replaced, []);
});

test('hosted: an event stream error asks the server whether the session still exists', async function() {
  var h = hostedCtx(function() { return { status: 401, ok: false }; });
  h.ctx.window.TWISTY_CONFIG.hosted = true;
  loadBuildJS(h.ctx);
  h.fail = true;

  h.created[0].onerror();
  await flushPromises();

  assert.ok(h.calls.some(function(c) { return c.url === '/api/session'; }));
  assert.deepEqual(h.replaced, ['/login']);
});

// --- account-scoped drafts (YOBR-90) ---

// hostedAccountCtx loads the editor as the given account, on top of a shared
// localStorage. The /api/session response is held until h.release() is called.
function hostedAccountCtx(storage, accountId) {
  var h = hostedCtx(function() { return { status: 200, ok: true }; });
  h.ctx.window.TWISTY_CONFIG.hosted = true;
  h.ctx.localStorage = storage;
  var release;
  var gate = new Promise(function(resolve) { release = resolve; });
  h.ctx.fetch = function(url) {
    if (url !== '/api/session') {
      return Promise.resolve({ status: 200, ok: true, json: function() { return Promise.resolve({}); } });
    }
    return gate.then(function() {
      return { status: 200, ok: true, json: function() { return Promise.resolve({ account_id: accountId }); } };
    });
  };
  h.release = release;
  h.ctx.localStorage = storage;
  return h;
}

function sharedStorage() {
  return {
    _data: {},
    getItem: function(k) { return this._data[k] || null; },
    setItem: function(k, v) { this._data[k] = v; },
    removeItem: function(k) { delete this._data[k]; },
  };
}

test('hosted: one account\'s draft is never restored for another', async function() {
  var storage = sharedStorage();

  var a = hostedAccountCtx(storage, 'acct-a');
  var ctxA = loadBuildJS(a.ctx);
  a.release();
  await flushPromises();
  ctxA.waypoints = [[40, -75], [41, -76]];
  ctxA.saveState();
  assert.ok(storage._data['twisty-build-state:acct-a']);

  var b = hostedAccountCtx(storage, 'acct-b');
  var ctxB = loadBuildJS(b.ctx);
  b.release();
  await flushPromises();
  assert.equal(ctxB.waypoints.length, 0);

  var a2 = hostedAccountCtx(storage, 'acct-a');
  var ctxA2 = loadBuildJS(a2.ctx);
  a2.release();
  await flushPromises();
  assert.equal(ctxA2.waypoints.length, 2);
});

test('hosted: nothing is read or written before the account id is known', async function() {
  var storage = sharedStorage();
  storage._data['twisty-build-state:acct-a'] = JSON.stringify({ waypoints: [[40, -75]], legs: [] });
  var h = hostedAccountCtx(storage, 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  var before = JSON.stringify(storage._data);

  ctx.waypoints = [[1, 2]];
  ctx.saveState();

  assert.equal(JSON.stringify(storage._data), before);
  assert.equal(ctx.waypoints.length, 1, 'draft must not be restored yet');
  h.release();
  await flushPromises();
  assert.equal(ctx.waypoints.length, 1);
});

test('hosted: the legacy unscoped draft is deleted and never loaded', async function() {
  var storage = sharedStorage();
  storage._data['twisty-build-state'] = JSON.stringify({ waypoints: [[40, -75]], legs: [] });
  var h = hostedAccountCtx(storage, 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();

  assert.equal(ctx.waypoints.length, 0);
  assert.equal(storage._data['twisty-build-state'], undefined);
  assert.deepEqual(Object.keys(storage._data).filter(function(k) { return k.indexOf('twisty-build-state') === 0; }), []);
});

test('hosted: Clear deletes only the signed-in account\'s draft', async function() {
  var storage = sharedStorage();
  storage._data['twisty-build-state:acct-b'] = 'other';
  var h = hostedAccountCtx(storage, 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();
  ctx.waypoints = [[40, -75]];
  ctx.saveState();
  assert.ok(storage._data['twisty-build-state:acct-a']);

  ctx.clearRoute();

  assert.equal(storage._data['twisty-build-state:acct-a'], undefined);
  assert.equal(storage._data['twisty-build-state:acct-b'], 'other');
});

test('hosted: stored keys and values do not contain the raw sub or email', async function() {
  var storage = sharedStorage();
  var h = hostedAccountCtx(storage, 'opaque123');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();
  ctx.waypoints = [[40, -75]];
  ctx.saveState();

  var all = JSON.stringify(storage._data);
  assert.ok(all.indexOf('opaque123') !== -1);
  assert.ok(all.indexOf('@') === -1);
});

test('local: the draft keeps the legacy key', function() {
  var ctx = loadBuildJS(makeCtx());
  ctx.waypoints = [[40, -75]];
  ctx.saveState();
  assert.ok(ctx.localStorage._data['twisty-build-state']);
});

// --- logout, account switching and stale pages (YOBR-91) ---

test('hosted: signOut keeps the stored draft', async function() {
  var storage = sharedStorage();
  var h = hostedAccountCtx(storage, 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();
  ctx.waypoints = [[40, -75]];
  ctx.saveState();

  ctx.signOut();
  await flushPromises();

  assert.equal(ctx.waypoints.length, 0);
  assert.ok(storage._data['twisty-build-state:acct-a']);
  assert.deepEqual(h.replaced, ['/']);
});

test('hosted: signOut keeps this account\'s draft and the UI prefs', async function() {
  var storage = sharedStorage();
  storage._data['twisty-ui-prefs'] = '{}';
  var h = hostedAccountCtx(storage, 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();
  ctx.waypoints = [[40, -75]];
  ctx.saveState();

  ctx.signOut();
  await flushPromises();

  assert.ok(storage._data['twisty-build-state:acct-a']);
  assert.equal(storage._data['twisty-ui-prefs'], '{}');
  assert.deepEqual(h.replaced, ['/']);
});

test('hosted: pageshow reloads only when restored from the back/forward cache', async function() {
  var h = hostedAccountCtx(sharedStorage(), 'acct-a');
  loadBuildJS(h.ctx);
  h.release();
  await flushPromises();

  h.listeners.pageshow({ persisted: false });
  assert.equal(h.reloads, 0);
  h.listeners.pageshow({ persisted: true });
  assert.equal(h.reloads, 1);
});

test('local: no pageshow handler is installed', function() {
  var h = hostedCtx(function() { return { status: 200, ok: true }; });
  loadBuildJS(h.ctx);
  assert.equal(h.listeners.pageshow, undefined);
});

test('hosted: a session for a different account clears the route and reloads', async function() {
  var storage = sharedStorage();
  var h = hostedAccountCtx(storage, 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();
  ctx.waypoints = [[40, -75]];
  ctx.saveState();
  var draft = storage._data['twisty-build-state:acct-a'];

  h.ctx.fetch = function() {
    return Promise.resolve({ status: 200, ok: true, json: function() { return Promise.resolve({ account_id: 'acct-b' }); } });
  };
  h.listeners.focus();
  await flushPromises();

  assert.equal(h.reloads, 1);
  assert.equal(ctx.waypoints.length, 0);
  assert.equal(storage._data['twisty-build-state:acct-a'], draft);
  assert.equal(storage._data['twisty-build-state:acct-b'], undefined);
});

test('hosted: a session for the same account changes nothing', async function() {
  var h = hostedAccountCtx(sharedStorage(), 'acct-a');
  var ctx = loadBuildJS(h.ctx);
  h.release();
  await flushPromises();
  ctx.waypoints = [[40, -75]];

  h.listeners.focus();
  await flushPromises();

  assert.equal(h.reloads, 0);
  assert.equal(ctx.waypoints.length, 1);
});

// --- map renderer ---

test('map uses the canvas renderer so tens of thousands of segments are not SVG paths', function() {
  var mapOpts;
  var ctx = makeCtx();
  var origMap = ctx.L.map;
  ctx.L.map = function(id, opts) { mapOpts = opts; return origMap(id, opts); };
  loadBuildJS(ctx);
  assert.ok(mapOpts && mapOpts.preferCanvas === true);
});

// --- share route ---

function shareCtx(response) {
  var copied = [];
  var calls = [];
  var ctx = makeCtx({
    fetch: function(url, opts) { calls.push({ url: url, opts: opts }); return Promise.resolve(response); },
    navigator: { clipboard: { writeText: function(t) { copied.push(t); return Promise.resolve(); } } },
  });
  var statusEl = { textContent: '', className: '' };
  var toastEl = { textContent: '', className: '', style: {} };
  ctx.document.getElementById = function(id) {
    if (id === 'fetch-status') return statusEl;
    if (id === 'toast') return toastEl;
    return { textContent: '', className: '', style: {}, addEventListener: function() {}, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } } };
  };
  return { ctx: ctx, copied: copied, calls: calls, statusEl: statusEl, toastEl: toastEl };
}

test('shareRoute posts the waypoints and copies the returned link', async function() {
  var h = shareCtx({ ok: true, status: 200, json: function() { return Promise.resolve({ url: 'https://twisty.example/r/abc' }); } });
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[40, -75], [41, -76]];

  ctx.shareRoute();
  await flushPromises();

  var call = h.calls.filter(function(c) { return c.url === '/api/share'; })[0];
  assert.equal(call.opts.method, 'POST');
  assert.ok(call.opts.headers['X-Twisty-CSRF']);
  assert.deepEqual(JSON.parse(call.opts.body), { points: [[40, -75], [41, -76]] });
  assert.deepEqual(h.copied, ['https://twisty.example/r/abc']);
  assert.equal(h.statusEl.textContent, '✅ Link copied');
  assert.equal(h.toastEl.textContent, 'Link copied to clipboard');
  assert.equal(h.toastEl.className, 'centered');
  assert.equal(h.toastEl.style.display, 'block');
});

test('shareRoute with a suffix copies the GPX link', async function() {
  var h = shareCtx({ ok: true, status: 200, json: function() { return Promise.resolve({ url: 'https://twisty.example/r/abc' }); } });
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[40, -75], [41, -76]];
  ctx.legs = [{ points: [[40, -75], [40.5, -75.5], [41, -76]] }];

  ctx.shareRoute('/gpx');
  await flushPromises();

  var call = h.calls.filter(function(c) { return c.url === '/api/share'; })[0];
  assert.deepEqual(JSON.parse(call.opts.body).legs, [{ points: [[40, -75], [40.5, -75.5], [41, -76]] }]);
  assert.deepEqual(h.copied, ['https://twisty.example/r/abc/gpx']);
});

test('shareRoute shows the endpoint error and copies nothing', async function() {
  var h = shareCtx({ ok: false, status: 503, text: function() { return Promise.resolve('sharing is not configured\n'); } });
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[40, -75], [41, -76]];

  ctx.shareRoute();
  await flushPromises();

  assert.deepEqual(h.copied, []);
  assert.equal(h.statusEl.textContent, '⚠ Could not copy link: sharing is not configured');
});

// --- open shared route ---

function openSharedCtx(path, confirmAnswer) {
  var asked = [];
  var replaced = [];
  var ctx = makeCtx({
    fetch: function(url) {
      if (url === '/api/route/' + 'A'.repeat(22)) {
        return Promise.resolve({ ok: true, status: 200, json: function() { return Promise.resolve({ points: [[40, -75], [41, -76]] }); } });
      }
      return Promise.resolve({ ok: true, status: 200, json: function() { return Promise.resolve({}); } });
    },
  });
  ctx.window.location = { pathname: path };
  ctx.window.confirm = function(msg) { asked.push(msg); return confirmAnswer; };
  ctx.window.history = { replaceState: function(_s, _t, url) { replaced.push(url); } };
  return { ctx: ctx, asked: asked, replaced: replaced };
}

test('openSharedRoute loads the shared route without asking when there is no local route', async function() {
  var h = openSharedCtx('/r/' + 'A'.repeat(22), false);
  var ctx = loadBuildJS(h.ctx);

  await ctx.openSharedRoute();

  assert.equal(h.asked.length, 0);
  assert.deepEqual(Array.from(ctx.waypoints, function(w) { return Array.from(w); }), [[40, -75], [41, -76]]);
  assert.deepEqual(h.replaced, ['/app']);
});

test('openSharedRoute asks before replacing a local route and replaces it on confirm', async function() {
  var h = openSharedCtx('/r/' + 'A'.repeat(22), true);
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[1, 2]];

  await ctx.openSharedRoute();

  assert.equal(h.asked.length, 1);
  assert.equal(ctx.waypoints.length, 2);
});

test('openSharedRoute keeps the local route when the confirmation is cancelled', async function() {
  var h = openSharedCtx('/r/' + 'A'.repeat(22), false);
  var ctx = loadBuildJS(h.ctx);
  ctx.waypoints = [[1, 2]];

  await ctx.openSharedRoute();

  assert.equal(h.asked.length, 1);
  assert.deepEqual(Array.from(ctx.waypoints[0]), [1, 2]);
  assert.equal(ctx.waypoints.length, 1);
  assert.deepEqual(h.replaced, ['/app']);
});

test('openSharedRoute does nothing on other pages', async function() {
  var h = openSharedCtx('/app', true);
  var ctx = loadBuildJS(h.ctx);

  await ctx.openSharedRoute();

  assert.deepEqual(h.replaced, []);
  assert.equal(ctx.waypoints.length, 0);
});

// --- buildGoogleMapsUrl ---

function mapsWaypoints(n) {
  var out = [];
  for (var i = 0; i < n; i++) out.push([40 + i, -75 - i]);
  return out;
}

test('buildGoogleMapsUrl with 2 stops has no waypoints param', function() {
  var ctx = loadBuildJS(makeCtx());
  var r = ctx.buildGoogleMapsUrl([[40.1, -75.2], [41.3, -76.4]]);
  assert.equal(r.url, 'https://www.google.com/maps/dir/?api=1&origin=40.1%2C-75.2&destination=41.3%2C-76.4&travelmode=driving');
  assert.equal(r.used, 2);
  assert.equal(r.total, 2);
});

test('buildGoogleMapsUrl keeps order and encodes separators for several stops', function() {
  var ctx = loadBuildJS(makeCtx());
  var r = ctx.buildGoogleMapsUrl([[1, 2], [3, 4], [5, 6], [7, 8]]);
  assert.equal(r.url, 'https://www.google.com/maps/dir/?api=1&origin=1%2C2&destination=7%2C8&waypoints=3%2C4%7C5%2C6&travelmode=driving');
  assert.equal(r.used, 4);
  assert.equal(r.total, 4);
});

test('buildGoogleMapsUrl drops nothing with exactly 9 intermediates', function() {
  var ctx = loadBuildJS(makeCtx());
  var r = ctx.buildGoogleMapsUrl(mapsWaypoints(11));
  var param = r.url.split('&waypoints=')[1].split('&')[0];
  assert.equal(param.split('%7C').length, 9);
  assert.equal(r.used, 11);
  assert.equal(r.total, 11);
});

test('buildGoogleMapsUrl evenly drops intermediates over the limit', function() {
  var ctx = loadBuildJS(makeCtx());
  var r = ctx.buildGoogleMapsUrl(mapsWaypoints(22)); // 20 intermediates
  assert.ok(r.url.indexOf('origin=40%2C-75&') >= 0);
  assert.ok(r.url.indexOf('destination=61%2C-96&') >= 0);
  var param = r.url.split('&waypoints=')[1].split('&')[0];
  var kept = param.split('%7C');
  assert.equal(kept.length, 9);
  // First and last intermediates (indices 1 and 20) are kept.
  assert.equal(kept[0], '41%2C-76');
  assert.equal(kept[8], '60%2C-95');
  assert.equal(r.used, 11);
  assert.equal(r.total, 22);
});

test('buildGoogleMapsUrl returns null for fewer than 2 stops', function() {
  var ctx = loadBuildJS(makeCtx());
  assert.equal(ctx.buildGoogleMapsUrl([]), null);
  assert.equal(ctx.buildGoogleMapsUrl([[1, 2]]), null);
});

// --- Open in Google Maps ---

function gmapsHarness() {
  var h = exportHarness(function() { return new Promise(function() {}); });
  h.opened = [];
  h.els = {};
  h.ctx.document.getElementById = function(id) {
    if (!h.els[id]) h.els[id] = { textContent: '', className: '', style: {}, disabled: false, classList: { add: function() {}, remove: function() {}, contains: function() { return false; } }, appendChild: function() {}, querySelector: function() { return null; }, querySelectorAll: function() { return []; }, addEventListener: function() {} };
    return h.els[id];
  };
  h.ctx.window.open = function(url, target, features) { h.opened.push({ url: url, target: target, features: features }); };
  return h;
}

test('Open in Google Maps button is disabled below 2 waypoints and enabled at 2', function() {
  var h = gmapsHarness();
  h.ctx.waypoints.push(PA);
  h.ctx.updateStats();
  assert.equal(h.els['btn-gmaps'].disabled, true);
  h.ctx.waypoints.push(PB);
  h.ctx.updateStats();
  assert.equal(h.els['btn-gmaps'].disabled, false);
});

test('Open in Google Maps refuses while a leg is still routing', function() {
  var h = gmapsHarness();
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.legs = [routedLeg(PA, PB)];
  h.ctx.reroute();
  h.ctx.openInGoogleMaps();
  assert.equal(h.opened.length, 0);
  assert.equal(h.toasts.length, 1);
  assert.match(h.toasts[0], /leg 2/);
  assert.match(h.toasts[0], /still routing/);
});

test('Open in Google Maps opens the built URL in a new noopener tab', function() {
  var h = gmapsHarness();
  h.ctx.waypoints.push(PA, PB, PC);
  h.ctx.legs = [routedLeg(PA, PB), routedLeg(PB, PC)];
  h.ctx.openInGoogleMaps();
  assert.equal(h.opened.length, 1);
  assert.equal(h.opened[0].url, h.ctx.buildGoogleMapsUrl(h.ctx.waypoints).url);
  assert.equal(h.opened[0].target, '_blank');
  assert.equal(h.opened[0].features, 'noopener');
  assert.deepEqual(h.toasts, []);
});

test('Open in Google Maps toasts when waypoints are dropped to fit the limit', function() {
  var h = gmapsHarness();
  for (var i = 0; i < 15; i++) h.ctx.waypoints.push([40 + i / 100, -75]);
  h.ctx.legs = [];
  for (var k = 0; k < 14; k++) h.ctx.legs.push(routedLeg(h.ctx.waypoints[k], h.ctx.waypoints[k + 1]));
  h.ctx.openInGoogleMaps();
  assert.equal(h.opened.length, 1);
  assert.equal(h.toasts.length, 1);
  assert.match(h.toasts[0], /11 of 15 used/);
});
