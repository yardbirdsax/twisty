var map = L.map('map', { preferCanvas: true }).setView([window.TWISTY_CONFIG.lat, window.TWISTY_CONFIG.lon], 13);
L.tileLayer(window.TWISTY_CONFIG.tileUrl, {
    maxZoom: 19,
    referrerPolicy: 'strict-origin-when-cross-origin',
    attribution: window.TWISTY_CONFIG.tileAttribution
}).addTo(map);
map.createPane('routePane');
map.getPane('routePane').style.zIndex = 450;

var waypoints = [];
var markers = [];
var legPolylines = [];
var legs = [];
var gapLines = []; // dashed warning lines, each { leg: index into legs, layer }
var scorePollTimer = null;
// Shows the warning when tiles in the viewport returned no road data.
function showMissingData(emptyTiles) {
  document.getElementById('missing-data-warning').hidden = !(emptyTiles > 0);
}
var statusManager = createStatusManager(document.getElementById('fetch-status'));
// hostedMode is true when the page is served behind sign-in. Local
// `twisty build` has no session and behaves exactly as before.
var hostedMode = !!window.TWISTY_CONFIG.hosted;
// sessionEnded is set once the session is over. From then on nothing is saved
// to the stored draft and no route is shown.
var sessionEnded = false;
// accountId is the opaque id from /api/session. Hosted drafts are stored under
// it, so until it is known there is no draft key and nothing is read or written.
var accountId = null;
var LEGACY_DRAFT_KEY = 'twisty-build-state';

// draftKey is the localStorage key of the current draft, or null when a hosted
// page does not yet know whose draft it is.
function draftKey() {
  if (!hostedMode) return LEGACY_DRAFT_KEY;
  return accountId ? LEGACY_DRAFT_KEY + ':' + accountId : null;
}

function removeDraft() {
  var key = draftKey();
  if (key) localStorage.removeItem(key);
}

var labelCache = {};
var activeSlotIndex = -1;
var insertSlotIndex = -1;
var insertPlaceholderRow = null;
var waypointsPanelOpen = false;
var reverseGeocodeGeneration = 0;
var dragState = null; // { type: 'reorder'|'insert', fromIndex: number|null }

// A leg has a gap when the route starts or ends farther than this (meters)
// from the waypoint it was asked to connect.
var SNAP_WARN_M = 150;
var GAP_COLOR = '#f59e0b';

var CIRCLED_DIGITS = ['①','②','③','④','⑤','⑥','⑦','⑧','⑨','⑩'];
function waypointBadge(i) {
  return i < CIRCLED_DIGITS.length ? CIRCLED_DIGITS[i] : '#' + (i + 1);
}

function snapOf(leg, key) {
  var v = leg && leg[key];
  return typeof v === 'number' && v > 0 ? v : 0;
}

// Accepts either an API response (snap_*_m) or a stored leg (snap*M).
function legHasGap(leg) {
  if (!leg) return false;
  var from = leg.snap_from_m !== undefined ? leg.snap_from_m : leg.snapFromM;
  var to = leg.snap_to_m !== undefined ? leg.snap_to_m : leg.snapToM;
  return (typeof from === 'number' && from > SNAP_WARN_M) ||
         (typeof to === 'number' && to > SNAP_WARN_M);
}

function snapGapMessage(meters, waypointNumber, atStart) {
  var rounded = Math.round(meters / 10) * 10;
  return 'Route ' + (atStart ? 'starts ' : 'ends ') + rounded + ' m from waypoint ' + waypointNumber +
    ' — the router may not know this road.';
}

// Toast text for leg i (0-based) naming the waypoint with the larger gap, or ''.
function legGapWarning(leg, i) {
  if (!legHasGap(leg)) return '';
  var from = snapOf(leg, 'snapFromM');
  var to = snapOf(leg, 'snapToM');
  return to >= from ? snapGapMessage(to, i + 2) : snapGapMessage(from, i + 1, true);
}

function normalizeLeg(leg) {
  if (!leg) return leg;
  leg.snapFromM = snapOf(leg, 'snapFromM');
  leg.snapToM = snapOf(leg, 'snapToM');
  return leg;
}

// from/to are the [lat, lon] waypoint coordinates the leg was routed between;
// planLegs matches stored legs to waypoint pairs by them.
function legFromResponse(data, from, to) {
  return {
    from: from,
    to: to,
    points: data.points,
    duration: data.duration,
    distance: data.distance,
    snapFromM: snapOf(data, 'snap_from_m'),
    snapToM: snapOf(data, 'snap_to_m')
  };
}

// Larger snap distance (meters) of the legs adjoining waypoint j, or 0.
function waypointGapM(j) {
  var before = j > 0 ? snapOf(legs[j - 1], 'snapToM') : 0;
  var after = snapOf(legs[j], 'snapFromM');
  var worst = Math.max(before, after);
  return worst > SNAP_WARN_M ? worst : 0;
}

function clearGapLines() {
  gapLines.forEach(function(g) { map.removeLayer(g.layer); });
  gapLines = [];
}

function addGapLine(index, a, b) {
  var layer = L.polyline([a, b], {
    color: GAP_COLOR, weight: 3, opacity: 0.9, dashArray: '6 8', pane: 'routePane'
  }).addTo(map);
  gapLines.push({ leg: index, layer: layer });
}

// Draw dashed lines for leg i between its route ends and the waypoints it missed.
function drawGapLines(i) {
  var leg = legs[i];
  var pts = leg && leg.points;
  if (!pts || pts.length === 0 || !legHasGap(leg)) return;
  if (leg.snapFromM > SNAP_WARN_M) addGapLine(i, waypoints[i], pts[0]);
  if (leg.snapToM > SNAP_WARN_M) addGapLine(i, pts[pts.length - 1], waypoints[i + 1]);
}

// After leg i is routed: draw the gap and, once per routing, warn about it.
function noteLegRouted(i) {
  var msg = legGapWarning(legs[i], i);
  if (!msg) return;
  drawGapLines(i);
  renderWaypointList();
  showToast(msg);
}

function labelKey(wp) {
  return wp[0].toFixed(6) + ',' + wp[1].toFixed(6);
}

function latLonFallback(wp) {
  return wp[0].toFixed(4) + ', ' + wp[1].toFixed(4);
}

function showWpError(msg) {
  var el = document.getElementById('wp-error');
  el.textContent = msg;
  el.style.display = msg ? 'block' : 'none';
}

function toggleWaypointsPanel() {
  waypointsPanelOpen = !waypointsPanelOpen;
  var list = document.getElementById('waypoints-list');
  var toggle = document.getElementById('waypoints-toggle');
  list.className = waypointsPanelOpen ? 'open' : '';
  toggle.textContent = waypointsPanelOpen ? '▼' : '▶';
  if (waypointsPanelOpen) {
    reverseGeocodeUnlabeled();
  }
  savePrefs();
}

function initWaypointDnD() {
  var list = document.getElementById('waypoints-list');

  // Wire add-row handle so dragging it sets insert mode.
  var addHandle = document.getElementById('waypoints-add-handle');
  if (addHandle) {
    var addRow = document.getElementById('waypoints-add');
    addHandle.addEventListener('mousedown', function(e) {
      e.stopPropagation();
      addRow.draggable = true;
      dragState = { type: 'insert', fromIndex: null };
    });
    addHandle.addEventListener('mouseup', function() {
      addRow.draggable = false;
      dragState = null;
    });
  }

  list.addEventListener('dragstart', function(e) {
    var row = e.target.closest('.wp-row');
    if (!row) return;
    var idx = parseInt(row.dataset.index, 10);
    dragState = { type: 'reorder', fromIndex: idx };
    row.classList.add('dragging');
    e.dataTransfer.effectAllowed = 'move';
  });

  list.addEventListener('dragend', function(e) {
    var row = e.target.closest('.wp-row');
    if (row) { row.classList.remove('dragging'); row.draggable = false; }
    var addRow = document.getElementById('waypoints-add');
    if (addRow) addRow.draggable = false;
    clearDropIndicator(list);
    dragState = null;
  });

  list.addEventListener('dragover', function(e) {
    if (!dragState) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    clearDropIndicator(list);
    var toIndex = getDropIndex(list, e.clientY);
    var addRow = document.getElementById('waypoints-add');
    var rows = list.querySelectorAll('.wp-row');
    var indicator = document.createElement('div');
    indicator.className = 'wp-drop-indicator';
    if (toIndex < rows.length) {
      list.insertBefore(indicator, rows[toIndex]);
    } else {
      list.insertBefore(indicator, addRow);
    }
  });

  list.addEventListener('drop', function(e) {
    e.preventDefault();
    if (!dragState) return;
    var type = dragState.type;
    var fromIndex = dragState.fromIndex;
    var toIndex = getDropIndex(list, e.clientY);
    clearDropIndicator(list);
    dragState = null;

    var addRow = document.getElementById('waypoints-add');
    if (addRow) addRow.draggable = false;

    if (type === 'reorder') {
      if (toIndex === fromIndex || toIndex === fromIndex + 1) return;
      var wp = waypoints.splice(fromIndex, 1)[0];
      var insertAt = toIndex > fromIndex ? toIndex - 1 : toIndex;
      waypoints.splice(insertAt, 0, wp);
      refreshMarkers();
      renderWaypointList();
      reroute();
    } else if (type === 'insert') {
      startInsertWaypoint(toIndex);
    }
  });
}

initWaypointDnD();

function renderWaypointList() {
  document.getElementById('waypoints-count').textContent = waypoints.length;
  var list = document.getElementById('waypoints-list');

  var existing = list.querySelectorAll('.wp-row');
  existing.forEach(function(el) { el.parentNode.removeChild(el); });

  var addRow = document.getElementById('waypoints-add');

  waypoints.forEach(function(wp, i) {
    var key = labelKey(wp);
    var label = labelCache[key] || null;
    var row = document.createElement('div');
    row.className = 'wp-row' + (i === activeSlotIndex ? ' active-slot' : '');
    row.dataset.index = i;

    var handle = document.createElement('span');
    handle.className = 'wp-handle';
    handle.textContent = '⠿';
    handle.title = 'Drag to reorder';
    (function(idx) {
      handle.addEventListener('mousedown', function() { row.draggable = true; });
      handle.addEventListener('mouseup', function() { row.draggable = false; });
    })(i);

    var badge = document.createElement('span');
    badge.className = 'wp-badge';
    badge.textContent = waypointBadge(i);
    badge.title = 'Click to set as active slot';
    badge.onclick = function(e) {
      e.stopPropagation();
      setActiveSlot(i);
    };

    var labelEl = document.createElement('span');
    labelEl.className = 'wp-label' + (label ? '' : ' fallback');
    labelEl.textContent = label || latLonFallback(wp);

    labelEl.onclick = function(e) {
      e.stopPropagation();
      startEditWaypoint(row, i, labelEl);
    };

    var deleteBtn = document.createElement('span');
    deleteBtn.className = 'wp-delete';
    deleteBtn.textContent = '×';
    deleteBtn.title = 'Remove waypoint';
    (function(idx) {
      deleteBtn.onclick = function(e) {
        e.stopPropagation();
        removeWaypoint(idx);
      };
    })(i);

    row.appendChild(handle);
    row.appendChild(badge);
    var gapM = waypointGapM(i);
    if (gapM > 0) {
      var warn = document.createElement('span');
      warn.className = 'wp-gap-badge';
      warn.textContent = '⚠';
      warn.title = 'Route misses this waypoint by about ' + (Math.round(gapM / 10) * 10) + ' m';
      row.appendChild(warn);
    }
    row.appendChild(labelEl);
    row.appendChild(deleteBtn);
    list.insertBefore(row, addRow);
  });
}

function removeWaypoint(i) {
  waypoints.splice(i, 1);
  activeSlotIndex = -1;
  refreshMarkers();
  renderWaypointList();
  reroute();
  if (waypoints.length === 0) {
    removeDraft();
  }
}

function getDropIndex(list, clientY) {
  var rows = list.querySelectorAll('.wp-row');
  for (var i = 0; i < rows.length; i++) {
    var rect = rows[i].getBoundingClientRect();
    if (clientY < rect.top + rect.height / 2) return i;
  }
  return rows.length;
}

function clearDropIndicator(list) {
  var existing = list.querySelector('.wp-drop-indicator');
  if (existing) existing.parentNode.removeChild(existing);
}

function setActiveSlot(i) {
  activeSlotIndex = (activeSlotIndex === i) ? -1 : i;
  renderWaypointList();
}

function startEditWaypoint(row, index, labelEl) {
  if (row.querySelector('.wp-input')) return;
  labelEl.style.display = 'none';

  var input = document.createElement('input');
  input.className = 'wp-input';
  input.type = 'text';
  input.placeholder = 'Enter address...';
  row.appendChild(input);
  input.focus();

  input.onkeydown = function(e) {
    if (e.key === 'Enter') {
      var q = input.value.trim();
      if (!q) return;
      commitWaypointEdit(index, q, row, input, labelEl);
    } else if (e.key === 'Escape') {
      row.removeChild(input);
      labelEl.style.display = '';
      showWpError('');
    }
  };
}

function commitWaypointEdit(index, query, row, input, labelEl) {
  input.disabled = true;
  showWpError('');
  authFetch('/api/geocode?q=' + encodeURIComponent(query))
    .then(function(r) {
      if (r.status === 404) throw new Error('Address not found');
      if (!r.ok) throw new Error('Geocoding error');
      return r.json();
    })
    .then(function(data) {
      centerOnAddress(data.lat, data.lon);
      delete labelCache[labelKey(waypoints[index])];
      waypoints[index] = [data.lat, data.lon];
      labelCache[labelKey(waypoints[index])] = data.display_name;
      row.removeChild(input);
      labelEl.style.display = '';
      saveState();
      refreshMarkers();
      renderWaypointList();
      reroute();
    })
    .catch(function(err) {
      input.disabled = false;
      input.classList.add('shake');
      setTimeout(function() { input.classList.remove('shake'); }, 300);
      input.focus();
      showWpError(err.message || 'Address not found');
    });
}

function startAddWaypoint() {
  var addRow = document.getElementById('waypoints-add');
  if (addRow.querySelector('.wp-input')) return;

  var handle = document.getElementById('waypoints-add-handle');
  var input = document.createElement('input');
  input.className = 'wp-input';
  input.type = 'text';
  input.placeholder = 'Enter address...';
  input.style.flex = '1';
  addRow.textContent = '';
  if (handle) addRow.appendChild(handle);
  addRow.appendChild(input);
  input.focus();

  input.onkeydown = function(e) {
    if (e.key === 'Enter') {
      var q = input.value.trim();
      if (!q) return;
      commitAddWaypoint(q, addRow, input);
    } else if (e.key === 'Escape') {
      addRow.textContent = '';
      if (handle) addRow.appendChild(handle);
      addRow.appendChild(document.createTextNode('+ Add waypoint'));
      addRow.onclick = startAddWaypoint;
      showWpError('');
    }
  };
}

var ADDRESS_MIN_ZOOM = 14;

// centerOnAddress recenters the map on a typed address, zooming in to street
// level if needed but never zooming out.
function centerOnAddress(lat, lon) {
  map.setView([lat, lon], Math.max(map.getZoom(), ADDRESS_MIN_ZOOM));
}

function commitAddWaypoint(query, addRow, input) {
  input.disabled = true;
  showWpError('');
  authFetch('/api/geocode?q=' + encodeURIComponent(query))
    .then(function(r) {
      if (r.status === 404) throw new Error('Address not found');
      if (!r.ok) throw new Error('Geocoding error');
      return r.json();
    })
    .then(function(data) {
      var latlng = L.latLng(data.lat, data.lon);
      labelCache[labelKey([data.lat, data.lon])] = data.display_name;
      var handle = document.getElementById('waypoints-add-handle');
      addRow.textContent = '';
      if (handle) addRow.appendChild(handle);
      addRow.appendChild(document.createTextNode('+ Add waypoint'));
      addRow.onclick = startAddWaypoint;
      activeSlotIndex = -1;
      centerOnAddress(data.lat, data.lon);
      addWaypoint(latlng);
    })
    .catch(function(err) {
      input.disabled = false;
      input.classList.add('shake');
      setTimeout(function() { input.classList.remove('shake'); }, 300);
      input.focus();
      showWpError(err.message || 'Address not found');
    });
}

function startInsertWaypoint(insertIndex) {
  var list = document.getElementById('waypoints-list');
  var rows = list.querySelectorAll('.wp-row');
  var addRow = document.getElementById('waypoints-add');

  var placeholderRow = document.createElement('div');
  placeholderRow.className = 'wp-row';

  var input = document.createElement('input');
  input.className = 'wp-input';
  input.type = 'text';
  input.placeholder = 'Enter address...';
  input.style.flex = '1';
  placeholderRow.appendChild(input);

  if (insertIndex < rows.length) {
    list.insertBefore(placeholderRow, rows[insertIndex]);
  } else {
    list.insertBefore(placeholderRow, addRow);
  }
  insertSlotIndex = insertIndex;
  insertPlaceholderRow = placeholderRow;
  input.focus();

  input.onkeydown = function(e) {
    if (e.key === 'Enter') {
      var q = input.value.trim();
      if (!q) return;
      commitInsertWaypoint(insertIndex, q, placeholderRow, input);
    } else if (e.key === 'Escape') {
      list.removeChild(placeholderRow);
      insertSlotIndex = -1;
      insertPlaceholderRow = null;
      showWpError('');
    }
  };
}

function commitInsertWaypoint(insertIndex, query, placeholderRow, input) {
  input.disabled = true;
  showWpError('');
  authFetch('/api/geocode?q=' + encodeURIComponent(query))
    .then(function(r) {
      if (r.status === 404) throw new Error('Address not found');
      if (!r.ok) throw new Error('Geocoding error');
      return r.json();
    })
    .then(function(data) {
      centerOnAddress(data.lat, data.lon);
      insertSlotIndex = -1;
      insertPlaceholderRow = null;
      var list = document.getElementById('waypoints-list');
      list.removeChild(placeholderRow);
      waypoints.splice(insertIndex, 0, [data.lat, data.lon]);
      labelCache[labelKey([data.lat, data.lon])] = data.display_name;
      refreshMarkers();
      renderWaypointList();
      reroute();
    })
    .catch(function(err) {
      insertSlotIndex = -1;
      insertPlaceholderRow = null;
      input.disabled = false;
      input.classList.add('shake');
      setTimeout(function() { input.classList.remove('shake'); }, 300);
      input.focus();
      showWpError(err.message || 'Address not found');
    });
}

function reverseGeocodeUnlabeled() {
  var unlabeled = waypoints.filter(function(wp) {
    return !labelCache[labelKey(wp)];
  });
  if (unlabeled.length === 0) return;

  var gen = ++reverseGeocodeGeneration;

  function next(i) {
    if (i >= unlabeled.length) return;
    if (gen !== reverseGeocodeGeneration) return;
    var wp = unlabeled[i];
    var key = labelKey(wp);
    authFetch('/api/reverse-geocode?lat=' + wp[0] + '&lon=' + wp[1])
      .then(function(r) { return r.json(); })
      .then(function(data) {
        if (gen !== reverseGeocodeGeneration) return;
        if (data.display_name) {
          labelCache[key] = data.display_name;
          renderWaypointList();
        }
        next(i + 1);
      })
      .catch(function() { next(i + 1); });
  }
  next(0);
}

function samePoint(a, b) {
  return !!a && !!b && a[0] === b[0] && a[1] === b[1];
}

function samePair(from, to, other) {
  return !!other && samePoint(from, other.from) && samePoint(to, other.to);
}

// indexOfPair returns the index in `list` of the first entry (a Leg or a
// { from, to } pair) matching from/to exactly, or -1.
function indexOfPair(list, from, to) {
  for (var i = 0; i < list.length; i++) {
    if (samePair(from, to, list[i])) return i;
  }
  return -1;
}

function hasPair(list, from, to) {
  return indexOfPair(list, from, to) >= 0;
}

// missingLegIndex returns the index of the first absent Leg whose waypoint
// pair is from/to, or -1.
function missingLegIndex(from, to) {
  for (var i = 0; i + 1 < waypoints.length; i++) {
    if (!legs[i] && samePoint(waypoints[i], from) && samePoint(waypoints[i + 1], to)) return i;
  }
  return -1;
}

// planLegs decides, for each consecutive waypoint pair, what to do about its
// Leg. A Leg depends only on its two endpoints, so a stored Leg is reused when
// its recorded from/to equal the pair exactly (a reversed pair is different;
// Legs without endpoints and null placeholders never match).
//   legs:     stored Legs (entries may be null)
//   inFlight: [{ from, to }] pairs whose fetch has already been dispatched
// Returns one entry per pair: { action: 'reuse', leg } | { action: 'inflight' }
// | { action: 'fetch' }.
function planLegs(wps, storedLegs, inFlight) {
  var plan = [];
  for (var i = 0; i + 1 < wps.length; i++) {
    var from = wps[i], to = wps[i + 1];
    var j = indexOfPair(storedLegs, from, to);
    if (j >= 0) {
      plan.push({ action: 'reuse', leg: storedLegs[j] });
    } else if (hasPair(inFlight, from, to)) {
      plan.push({ action: 'inflight' });
    } else {
      plan.push({ action: 'fetch' });
    }
  }
  return plan;
}

var routeInFlight = [];      // [{ from, to }] pairs currently being fetched
var routeWorkerActive = false;
var routeAttempted = [];     // pairs already tried since the last edit
var routeDone = 0;           // fetches completed by the current worker run

function drawLegPolyline(leg) {
  var latLngs = leg.points.map(function(p) { return [p[0], p[1]]; });
  return L.polyline(latLngs, { color: '#2563eb', weight: 3, opacity: 0.5, pane: 'routePane' }).addTo(map);
}

// Redraw every present Leg (polylines and gap lines) from `legs`; null Legs
// stay as gaps.
function redrawLegs() {
  legPolylines.forEach(function(p) { if (p) map.removeLayer(p); });
  clearGapLines();
  legPolylines = legs.map(function(leg) { return leg ? drawLegPolyline(leg) : null; });
  legs.forEach(function(leg, i) { drawGapLines(i); });
}

// reroute is the one path for every waypoint edit (append, insert, replace,
// remove, reorder, address edit). Legs between unchanged consecutive waypoints
// are reused; the others become null placeholders and are fetched one at a
// time by the worker.
function reroute() {
  routeAttempted = [];
  var plan = planLegs(waypoints, legs, routeInFlight);
  legs = plan.map(function(p) { return p.action === 'reuse' ? p.leg : null; });
  redrawLegs();
  updateStats();
  requestScore();
  saveState();
  if (!routeWorkerActive) {
    routeDone = 0;
    routeStep();
  }
}

function routeStep() {
  var plan = planLegs(waypoints, legs, routeInFlight);
  var next = -1, pending = 0;
  plan.forEach(function(p, i) {
    if (p.action !== 'fetch') return;
    if (hasPair(routeAttempted, waypoints[i], waypoints[i + 1])) return;
    pending++;
    if (next < 0) next = i;
  });
  if (next < 0) {
    routeWorkerActive = false;
    statusManager.clear('routing');
    return;
  }
  routeWorkerActive = true;
  var from = waypoints[next];
  var to = waypoints[next + 1];
  var pair = { from: from, to: to };
  routeAttempted.push(pair);
  routeInFlight.push(pair);
  // Approximate: the total can grow mid-run when overlapping edits add legs.
  statusManager.set('routing', 'Routing leg ' + (routeDone + 1) + ' of ' + (routeDone + pending) + '...', false);

  var finished = false;
  function finish() {
    if (finished) return;
    finished = true;
    routeInFlight = routeInFlight.filter(function(p) { return p !== pair; });
    routeDone++;
  }

  authFetch('/api/route-leg', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Twisty-CSRF': '1' },
    body: JSON.stringify({ from: { lat: from[0], lon: from[1] }, to: { lat: to[0], lon: to[1] } })
  })
  .then(function(r) {
    if (!r.ok) throw new Error('Routing failed');
    return r.json();
  })
  .then(function(data) {
    finish();
    // Apply the response wherever its pair still matches the current
    // waypoints; if nothing matches any more it is simply discarded.
    var filled = false;
    for (var i = 0; i + 1 < waypoints.length; i++) {
      if (legs[i] || !samePoint(waypoints[i], from) || !samePoint(waypoints[i + 1], to)) continue;
      legs[i] = legFromResponse(data, from, to);
      legPolylines[i] = drawLegPolyline(legs[i]);
      noteLegRouted(i);
      filled = true;
    }
    if (filled) {
      saveState();
      updateStats();
      requestScore();
    }
    routeStep();
  })
  .catch(function() {
    finish();
    var failed = missingLegIndex(from, to);
    if (failed >= 0) showToast('Could not route leg ' + (failed + 1));
    routeStep();
  });
}

// legStatus reports why waypoint pair i has no Leg: 'failed' when it was
// attempted and is no longer in flight, otherwise 'routing'.
function legStatus(i) {
  var from = waypoints[i], to = waypoints[i + 1];
  if (hasPair(routeAttempted, from, to) && !hasPair(routeInFlight, from, to)) return 'failed';
  return 'routing';
}

var OVERLAY_WAYS = 'ways';
var OVERLAY_ROADS = 'roads';
var overlayMode = OVERLAY_WAYS;
var minScoreFilter = 0;
var minSpeedFilter = 0;
var overlayVisible = true;
// Logarithmic slider mapping: position 0→score 0, position 80%→score max/8, position 100%→score max.
// SLIDER_B controls the curve shape and was derived from those anchors; SLIDER_A scales to SLIDER_MAX_SCORE.
// If DefaultMaxCurvature changes, the curve re-anchors automatically. Only SLIDER_B needs revisiting if
// the 80%→max/8 anchor point should change.
var SLIDER_MAX_SCORE = window.TWISTY_CONFIG.scoreMax;
var SLIDER_B = 38.2;
var SLIDER_A = SLIDER_MAX_SCORE / (SLIDER_B - 1);
var roadPollTimer = null;

var MIN_ZOOM = 12;
var TIER_COLORS = ['#475569', '#4ade80', '#facc15', '#fb923c', '#f87171'];

// segmentGeneration is incremented whenever roadLayer/renderedSegments are
// rebuilt (mode toggle, zoom-out clear). Fetch callbacks snapshot it at
// dispatch time and drop their results if the generation has moved on.
var segmentGeneration = 0;

function segmentStyle(feature) {
  if (overlayMode === OVERLAY_ROADS) {
    var score = feature && feature.properties ? (feature.properties.score || 0) : 0;
    if (score < minScoreFilter) {
      return { opacity: 0, weight: 0 };
    }
    if (minSpeedFilter > 0) {
      var spd = feature && feature.properties ? feature.properties.max_speed_mph : null;
      if (spd === null || spd === undefined || spd < minSpeedFilter) {
        return { opacity: 0, weight: 0 };
      }
    }
    var color = feature && feature.properties ? feature.properties.color : '#475569';
    return { color: color || '#475569', weight: 3, opacity: 0.8 };
  }
  var tier = feature ? feature.properties.tier : 0;
  return { color: TIER_COLORS[Math.max(0, Math.min(tier, 4))], weight: 3, opacity: 0.8 };
}

function onMinTwistInput(value) {
  var p = parseFloat(value) / 100;
  minScoreFilter = p <= 0 ? 0 : SLIDER_A * (Math.pow(SLIDER_B, p) - 1);
  document.getElementById('min-twist-label').textContent = Math.round(minScoreFilter);
  roadLayer.setStyle(segmentStyle);
  savePrefs();
}

function onMinSpeedInput(value) {
  minSpeedFilter = parseFloat(value);
  document.getElementById('min-speed-label').textContent = Math.round(minSpeedFilter) + ' mph';
  roadLayer.setStyle(segmentStyle);
  savePrefs();
}

var osmTooltipEl = document.getElementById('osm-tooltip');
function attachTooltipHandlers(layer) {
  layer.on('mouseover', function(e) {
    if (overlayMode !== OVERLAY_WAYS) return;
    var p = e.layer.feature && e.layer.feature.properties;
    var hw = (p && p.highway) || '—';
    var ms = (p && p.maxspeed) || '—';
    osmTooltipEl.textContent = '';
    var b = document.createElement('b');
    b.textContent = hw;
    osmTooltipEl.appendChild(b);
    osmTooltipEl.appendChild(document.createTextNode(' · ' + ms));
    osmTooltipEl.style.display = 'block';
  });
  layer.on('mouseout', function() {
    osmTooltipEl.style.display = 'none';
  });
}
var roadLayer = L.geoJSON(null, { style: segmentStyle }).addTo(map);
attachTooltipHandlers(roadLayer);
var renderedSegments = new Set();

function getBboxString() {
  var b = map.getBounds();
  return b.getWest().toFixed(6) + ',' + b.getSouth().toFixed(6) + ',' +
         b.getEast().toFixed(6) + ',' + b.getNorth().toFixed(6);
}

// rebuildSegmentLayer tears down the current overlay and returns a new
// segmentGeneration value. All in-flight fetch/SSE callbacks that captured
// the old generation will discard their results.
function rebuildSegmentLayer() {
  if (roadPollTimer) { clearTimeout(roadPollTimer); roadPollTimer = null; }
  segmentGeneration++;
  map.removeLayer(roadLayer);
  roadLayer = L.geoJSON(null, { style: segmentStyle });
  attachTooltipHandlers(roadLayer);
  if (overlayVisible) roadLayer.addTo(map);
  renderedSegments.clear();
  return segmentGeneration;
}

// mergeFeatures adds GeoJSON features to the layer, but only if the
// snapshot values (gen, mode, layer, seen) still match the current globals.
// This prevents stale in-flight callbacks from polluting the current layer.
function mergeFeatures(features, gen, mode, layer, seen) {
  if (!features) return;
  if (gen !== segmentGeneration) {
    console.log('[twisty] mergeFeatures: discarding stale response (gen=' + gen + ' current=' + segmentGeneration + ')');
    return;
  }
  features.forEach(function(f) {
    if (!f.geometry || !f.geometry.coordinates || f.geometry.coordinates.length < 1) return;
    // Re-check generation inside the loop: a concurrent rebuild between
    // forEach iterations should also abort.
    if (gen !== segmentGeneration) return;
    var key;
    if (mode === OVERLAY_ROADS) {
      // Use road_name + first coordinate as key so that distinct sub-collections
      // of the same named road (same DisplayName, different geometry) are not
      // collapsed. The coordinate tiebreaker also covers unnamed roads.
      var name = f.properties && f.properties.road_name;
      var firstPair = f.geometry.coordinates[0] && f.geometry.coordinates[0][0];
      key = 'road:' + (name != null ? name : 'unnamed') + ':' + firstPair;
    } else {
      var firstCoord = f.geometry.coordinates[0];
      key = f.properties.way_id + ':' + firstCoord[0] + ':' + firstCoord[1];
    }
    if (seen.has(key)) return;
    seen.add(key);
    layer.addData(f);
  });
}

function loadVisibleSegments() {
  if (roadPollTimer) { clearTimeout(roadPollTimer); roadPollTimer = null; }
  var zoom = map.getZoom();
  console.log('[twisty] loadVisibleSegments: zoom=' + zoom + ' gen=' + segmentGeneration);
  var toggleBtn = document.getElementById('btn-overlay-toggle');
  if (zoom < MIN_ZOOM) {
    // Close SSE before rebuilding so pushed data doesn't repopulate the
    // fresh empty layer while we're zoomed out.
    if (evtSource) { evtSource.close(); evtSource = null; }
    rebuildSegmentLayer();
    if (toggleBtn) toggleBtn.disabled = true;
    return;
  }
  if (toggleBtn) toggleBtn.disabled = false;

  // Snapshot all mutable state at dispatch time. The callback closures use
  // these snapshots rather than reading globals at resolution time, so a
  // mode toggle or zoom-out that runs while a fetch is in-flight will not
  // corrupt the new layer.
  var gen = segmentGeneration;
  var mode = overlayMode;
  var layer = roadLayer;
  var seen = renderedSegments;
  var bbox = getBboxString();

  if (mode === OVERLAY_ROADS) {
    statusManager.set('roads', '⏳ Loading roads...', false);
    authFetch('/api/road-segments?bbox=' + bbox)
      .then(function(r) { return r.json(); })
      .then(function(data) {
        console.log('[twisty] road-segments response: gen=' + gen + ' features=' + (data.features ? data.features.length : 0) + ' pending=' + data.pending_tiles + ' failed=' + data.failed_tiles);
        mergeFeatures(data.features, gen, mode, layer, seen);
        if (gen !== segmentGeneration) return;
        showMissingData(data.empty_tiles);
        if (data.pending_tiles > 0) {
          statusManager.set('roads', '⏳ Loading ' + data.pending_tiles + ' tile' + (data.pending_tiles > 1 ? 's' : '') + '...', false);
          roadPollTimer = setTimeout(loadVisibleSegments, 2000);
        } else if (data.failed_tiles > 0) {
          statusManager.set('roads', '⚠ ' + data.failed_tiles + ' tile(s) failed', false);
        } else {
          statusManager.clear('roads');
        }
      })
      .catch(function() {
        if (gen === segmentGeneration) { statusManager.clear('roads'); }
      });
  } else {
    statusManager.set('roads', '⏳ Loading roads...', false);
    authFetch('/api/segments?bbox=' + bbox)
      .then(function(r) { return r.json(); })
      .then(function(data) {
        console.log('[twisty] segments response: gen=' + gen + ' features=' + (data.features ? data.features.length : 0) + ' pending=' + data.pending_tiles + ' failed=' + data.failed_tiles);
        mergeFeatures(data.features, gen, mode, layer, seen);
        if (gen !== segmentGeneration) return;
        showMissingData(data.empty_tiles);
        if (data.pending_tiles > 0) {
          statusManager.set('roads', '⏳ Loading ' + data.pending_tiles + ' tile' + (data.pending_tiles > 1 ? 's' : '') + '...', false);
          roadPollTimer = setTimeout(loadVisibleSegments, 2000);
        } else if (data.failed_tiles > 0) {
          statusManager.set('roads', '⚠ ' + data.failed_tiles + ' tile(s) failed', false);
        } else {
          statusManager.clear('roads');
        }
      })
      .catch(function() {
        if (gen === segmentGeneration) { statusManager.clear('roads'); }
      });
  }
}

map.on('mousemove', function(e) {
  if (osmTooltipEl.style.display === 'none') return;
  var offset = 14;
  osmTooltipEl.style.left = (e.originalEvent.clientX + offset) + 'px';
  osmTooltipEl.style.top  = (e.originalEvent.clientY + offset) + 'px';
});

map.on('moveend zoomend', function() {
  if (!applyingRouteState) loadVisibleSegments();
});
loadVisibleSegments();

function saveState() {
  var key = draftKey();
  if (sessionEnded || !key) return;
  try {
    var center = map.getCenter();
    var state = {
      zoom: map.getZoom(),
      center: [center.lat, center.lng],
      waypoints: waypoints,
      legs: legs,
      labelCache: labelCache
    };
    localStorage.setItem(key, JSON.stringify(state));
  } catch(e) {}
}

map.on('moveend zoomend', function() {
  if (!applyingRouteState) saveState();
});

var evtSource = null;

function connectSSE() {
  if (evtSource) { evtSource.close(); }
  evtSource = new EventSource('/api/segments/stream');
  // Snapshot generation/mode/layer/seen at connect time. If a rebuild
  // happens the handler's captured gen will no longer match segmentGeneration
  // and mergeFeatures will discard the message.
  var gen = segmentGeneration;
  var mode = overlayMode;
  var layer = roadLayer;
  var seen = renderedSegments;
  evtSource.onmessage = function(e) {
    try {
      var d = JSON.parse(e.data);
      console.log('[twisty] SSE push: gen=' + gen + ' features=' + (d.features ? d.features.length : 0));
      mergeFeatures(d.features, gen, mode, layer, seen);
    } catch(err) {}
  };
  // A browser cannot see why an event stream closed. The server closes it when
  // the session ends, and then the browser reconnects and gets a 401 it cannot
  // read, so ask the server whether the session is still there.
  evtSource.onerror = function() {
    if (hostedMode) checkSession();
  };
}

connectSSE();

function toggleOverlayMode() {
  osmTooltipEl.style.display = 'none';
  overlayMode = overlayMode === OVERLAY_WAYS ? OVERLAY_ROADS : OVERLAY_WAYS;
  var btn = document.getElementById('btn-overlay-toggle');
  btn.textContent = overlayMode === OVERLAY_WAYS ? 'Switch to Road view' : 'Switch to Way view';
  var slider = document.getElementById('min-twist-slider');
  slider.disabled = overlayMode === OVERLAY_WAYS;
  document.getElementById('min-speed-slider').disabled = overlayMode === OVERLAY_WAYS;
  // rebuildSegmentLayer increments segmentGeneration, which invalidates all
  // in-flight fetch callbacks and the old SSE handler's captured gen.
  rebuildSegmentLayer();
  if (overlayMode === OVERLAY_ROADS) {
    if (evtSource) { evtSource.close(); evtSource = null; }
    roadLayer.setStyle(segmentStyle);
  } else {
    connectSSE();
  }
  loadVisibleSegments();
  savePrefs();
}

function toggleOverlayVisibility() {
  var btn = document.getElementById('btn-overlay-visibility');
  if (overlayVisible) {
    map.removeLayer(roadLayer);
    overlayVisible = false;
    btn.textContent = 'Show overlay';
    osmTooltipEl.style.display = 'none';
  } else {
    roadLayer.addTo(map);
    overlayVisible = true;
    btn.textContent = 'Hide overlay';
  }
  savePrefs();
}

function savePrefs() {
  try {
    var prefs = {
      overlayMode: overlayMode,
      overlayVisible: overlayVisible,
      minTwistSlider: parseInt(document.getElementById('min-twist-slider').value, 10),
      minSpeedSlider: parseInt(document.getElementById('min-speed-slider').value, 10),
      waypointsPanelOpen: waypointsPanelOpen
    };
    localStorage.setItem('twisty-ui-prefs', JSON.stringify(prefs));
  } catch(e) {}
}

function loadPrefs() {
  var raw = localStorage.getItem('twisty-ui-prefs');
  if (!raw) return;
  var prefs;
  try {
    prefs = JSON.parse(raw);
  } catch(e) {
    return;
  }
  if (!prefs || typeof prefs !== 'object') return;

  if (prefs.overlayMode === 'roads' || prefs.overlayMode === 'ways') {
    overlayMode = prefs.overlayMode;
    var btn = document.getElementById('btn-overlay-toggle');
    if (btn) btn.textContent = overlayMode === 'ways' ? 'Switch to Road view' : 'Switch to Way view';
    var twistSlider = document.getElementById('min-twist-slider');
    var speedSlider = document.getElementById('min-speed-slider');
    if (twistSlider) twistSlider.disabled = overlayMode === 'ways';
    if (speedSlider) speedSlider.disabled = overlayMode === 'ways';
  }

  if (prefs.overlayVisible === false) {
    map.removeLayer(roadLayer);
    overlayVisible = false;
    var visBtn = document.getElementById('btn-overlay-visibility');
    if (visBtn) visBtn.textContent = 'Show overlay';
  }

  if (typeof prefs.minTwistSlider === 'number') {
    var ts = document.getElementById('min-twist-slider');
    if (ts) ts.value = prefs.minTwistSlider;
    onMinTwistInput(prefs.minTwistSlider);
  }

  if (typeof prefs.minSpeedSlider === 'number') {
    var ss = document.getElementById('min-speed-slider');
    if (ss) ss.value = prefs.minSpeedSlider;
    onMinSpeedInput(prefs.minSpeedSlider);
  }

  if (prefs.waypointsPanelOpen === true) {
    waypointsPanelOpen = true;
    var list = document.getElementById('waypoints-list');
    var toggle = document.getElementById('waypoints-toggle');
    if (list) list.className = 'open';
    if (toggle) toggle.textContent = '▼';
  }
}

function restoreState() {
  var key = draftKey();
  if (!key) return;
  var raw = localStorage.getItem(key);
  if (!raw) return;
  var state;
  try {
    state = JSON.parse(raw);
  } catch(e) {
    localStorage.removeItem(key);
    return;
  }
  if (!state || !Array.isArray(state.waypoints) || !Array.isArray(state.legs)) {
    localStorage.removeItem(key);
    return;
  }
  var valid = state.legs.every(function(leg) {
    return leg === null || (leg && Array.isArray(leg.points));
  });
  if (!valid) {
    localStorage.removeItem(key);
    return;
  }
  applyRouteState(state);
}

// applyingRouteState suppresses the moveend/zoomend handlers while
// applyRouteState runs, so that map.setView doesn't fire loadVisibleSegments
// before the route is drawn.
var applyingRouteState = false;

function applyRouteState(state) {
  clearRoute();
  // Restore labelCache after clearRoute() so that renderWaypointList() called
  // later in this function sees the human-readable labels instead of falling
  // back to lat/lon coordinates. Must come after clearRoute() (which zeros
  // labelCache) and before renderWaypointList() (which reads labelCache).
  if (state.labelCache && typeof state.labelCache === 'object') {
    labelCache = state.labelCache;
  }
  waypoints = state.waypoints;
  legs = state.legs.map(normalizeLeg);
  // Legs saved before endpoints were stored were always dense and
  // index-aligned with the waypoints, so fill from/to by index.
  legs.forEach(function(leg, i) {
    if (leg && !leg.from && !leg.to && waypoints[i] && waypoints[i + 1]) {
      leg.from = waypoints[i];
      leg.to = waypoints[i + 1];
    }
  });
  applyingRouteState = true;
  if (state.center != null && state.zoom != null) {
    map.setView(state.center, state.zoom);
  }
  applyingRouteState = false;
  refreshMarkers();
  renderWaypointList();
  // Older saved routes (or ones saved before addresses resolved) may lack
  // labels; fetch any that are missing.
  reverseGeocodeUnlabeled();
  // Now that the route is fully drawn, load segments for the restored view.
  loadVisibleSegments();
  // Updates stats and score, saves, and fetches any missing (null) legs; a
  // fully routed route issues no requests.
  reroute();
}

// checkSession asks the server whose session this is. The first answer sets the
// account and restores its draft. A later answer naming another account means
// this page is stale (another tab signed in as someone else), so it is dropped
// and reloaded.
function checkSession() {
  return authFetch('/api/session')
    .then(function(resp) { return resp.ok ? resp.json() : null; })
    .then(function(session) {
      if (sessionEnded || !session || !session.account_id) return;
      if (accountId && session.account_id !== accountId) {
        leaveEditor();
        window.location.reload();
        return;
      }
      if (accountId) return;
      accountId = session.account_id;
      // The unscoped draft may belong to anyone who used this browser, so it is
      // dropped, never loaded or moved into an account.
      localStorage.removeItem(LEGACY_DRAFT_KEY);
      restoreState();
      openSharedRoute();
    })
    .catch(function() {});
}

var SHARED_ROUTE_PATH = /^\/r\/([A-Za-z0-9_-]{22})$/;
var SHARED_ROUTE_ZOOM = 12;

// openSharedRoute loads the route behind /r/<id> as the current local route,
// asking first if one is already in progress. The page then moves to /app, so
// a reload does not ask again.
function openSharedRoute() {
  var match = SHARED_ROUTE_PATH.exec(window.location.pathname);
  if (!match) return Promise.resolve();
  return authFetch('/api/route/' + match[1])
    .then(function(resp) {
      if (!resp.ok) throw new Error('HTTP ' + resp.status);
      return resp.json();
    })
    .then(function(data) {
      if (sessionEnded) return;
      if (waypoints.length > 0 && !window.confirm('Replace your current route with the shared route?')) return;
      applyRouteState({
        waypoints: data.points,
        legs: data.points.slice(1).map(function() { return null; }),
        center: data.points[0],
        zoom: SHARED_ROUTE_ZOOM
      });
    })
    .catch(function(err) {
      if (sessionEnded) return;
      showToast('Could not open shared route: ' + err.message);
    })
    .then(function() {
      window.history.replaceState(null, '', '/app');
    });
}

loadPrefs();
if (hostedMode) {
  // The draft is only touched once the server has said whose it is.
  checkSession();
  // A page restored from the back/forward cache still holds the old route.
  window.addEventListener('pageshow', function(event) {
    if (event.persisted) window.location.reload();
  });
  // Coming back to a tab is when another tab's sign-in becomes visible.
  window.addEventListener('focus', checkSession);
} else {
  restoreState();
}
if (hostedMode) {
  document.getElementById('link-docs').hidden = false;
  document.getElementById('btn-signout').hidden = false;
  document.getElementById('btn-share').hidden = false;
  document.getElementById('btn-share-gpx').hidden = false;
}

function markerColor(index, total) {
  if (index === 0) return '#16a34a';
  if (index === total - 1) return '#dc2626';
  return '#2563eb';
}

function createMarkerIcon(index, total) {
  var color = markerColor(index, total);
  var isLast = (index === total - 1 && total > 1);
  var size = isLast ? 28 : 24;
  var border = isLast ? '3px solid #fca5a5' : '2px solid white';
  var shadow = isLast ? 'box-shadow:0 0 8px rgba(220,38,38,0.5);' : '';
  return L.divIcon({
    className: '',
    iconSize: [size, size],
    iconAnchor: [size/2, size/2],
    html: '<div style="width:'+size+'px;height:'+size+'px;background:'+color+
          ';border-radius:50%;border:'+border+';display:flex;align-items:center;'+
          'justify-content:center;color:white;font-size:11px;font-weight:bold;'+
          shadow+'">'+(index+1)+'</div>'
  });
}

function refreshMarkers() {
  markers.forEach(function(m) { map.removeLayer(m); });
  markers = [];
  for (var i = 0; i < waypoints.length; i++) {
    var m = L.marker(waypoints[i], { icon: createMarkerIcon(i, waypoints.length) }).addTo(map);
    (function(idx) {
      m.on('click', function() {
        if (idx === waypoints.length - 1 && waypoints.length > 0) {
          removeLastWaypoint();
        }
      });
    })(i);
    markers.push(m);
  }
}

function updateStats() {
  var totalDist = 0, totalTime = 0;
  legs.forEach(function(leg) {
    if (!leg) return;
    totalDist += leg.distance;
    totalTime += leg.duration;
  });

  document.getElementById('dist-val').textContent = totalDist > 0 ? (totalDist / 1000).toFixed(1) + ' km' : '—';
  document.getElementById('time-val').textContent = totalTime > 0 ? Math.round(totalTime / 60) + ' min' : '—';

  var hasRoute = waypoints.length >= 2;
  document.getElementById('btn-gpx').disabled = !hasRoute;
  document.getElementById('btn-kml').disabled = !hasRoute;
  document.getElementById('btn-gmaps').disabled = !hasRoute;
  document.getElementById('btn-share').disabled = !hasRoute;
  document.getElementById('btn-share-gpx').disabled = !hasRoute;
  document.getElementById('btn-clear').disabled = waypoints.length === 0;
  document.getElementById('btn-save').disabled = waypoints.length === 0;
}

// scoreGeneration is incremented by clearRoute so that in-flight score
// responses (including pending-tiles poll callbacks) discard their results
// rather than re-arming the timer or updating the UI for a cleared route.
var scoreGeneration = 0;

// finalScore is the last fully computed route score; the next final score is
// compared against it to show the increase from the latest waypoint.
var finalScore = 0;

function showScoreDelta(delta) {
  var el = document.getElementById('score-delta');
  el.textContent = delta > 0 ? '+' + Math.round(delta).toLocaleString() : '';
}

function requestScore() {
  if (scorePollTimer) { clearTimeout(scorePollTimer); scorePollTimer = null; }

  var allPoints = [];
  legs.forEach(function(leg) {
    if (!leg) return;
    leg.points.forEach(function(p, i) {
      if (i === 0 && allPoints.length > 0) {
        var last = allPoints[allPoints.length - 1];
        if (last[0] === p[0] && last[1] === p[1]) return;
      }
      allPoints.push(p);
    });
  });

  if (allPoints.length < 2) {
    document.getElementById('score-val').textContent = '—';
    document.getElementById('score-val').style.color = '';
    finalScore = 0;
    showScoreDelta(0);
    statusManager.clear('scoring');
    return;
  }

  var gen = scoreGeneration;

  authFetch('/api/score', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Twisty-CSRF': '1' },
    body: JSON.stringify({ points: allPoints })
  })
  .then(function(r) { return r.json(); })
  .then(function(data) {
    if (gen !== scoreGeneration) return;
    var score = data.score || 0;
    var scoreEl = document.getElementById('score-val');
    scoreEl.textContent = score > 0 ? Math.round(score).toLocaleString() : '—';

    if (data.pending_tiles > 0) {
      statusManager.set('scoring', '⏳ Scoring ' + data.pending_tiles + ' tile' + (data.pending_tiles > 1 ? 's' : '') + '...', false);
      scorePollTimer = setTimeout(requestScore, 2000);
    } else if (data.failed_tiles > 0) {
      statusManager.set('scoring', '⚠ ' + data.failed_tiles + ' tile(s) failed', false);
    } else {
      if (finalScore > 0) showScoreDelta(score - finalScore);
      finalScore = score;
      statusManager.set('scoring', '✅ Score complete', true);
    }
  })
  .catch(function(err) {
    if (gen !== scoreGeneration) return;
    statusManager.set('scoring', 'Score error', false);
  });
}

function pollViewportScore(payload) {
  authFetch('/api/score/viewport', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Twisty-CSRF': '1' },
    body: JSON.stringify(payload)
  })
  .then(function(r) { return r.json(); })
  .then(function(data) {
    document.getElementById('score-val').textContent = '—';
    document.getElementById('score-val').style.color = '';

    if (data.pending_tiles > 0) {
      statusManager.set('scoring', '⏳ Scoring ' + data.pending_tiles + ' tile' + (data.pending_tiles > 1 ? 's' : '') + '...', false);
      scorePollTimer = setTimeout(function() { pollViewportScore(payload); }, 2000);
    } else if (data.failed_tiles > 0) {
      statusManager.set('scoring', '⚠ ' + data.failed_tiles + ' tile(s) failed', false);
    } else {
      statusManager.set('scoring', '✅ Score complete', true);
    }
  })
  .catch(function(err) {
    statusManager.set('scoring', 'Score error', false);
  });
}

function requestViewportScore() {
  if (scorePollTimer) { clearTimeout(scorePollTimer); scorePollTimer = null; }

  var bounds = map.getBounds();
  var payload = {
    west:  bounds.getWest(),
    south: bounds.getSouth(),
    east:  bounds.getEast(),
    north: bounds.getNorth()
  };

  rebuildSegmentLayer();
  if (overlayMode !== OVERLAY_ROADS) { connectSSE(); }
  loadVisibleSegments();

  statusManager.set('scoring', '⏳ Scoring viewport...', false);
  pollViewportScore(payload);
}

// showToast shows msg for a few seconds; centered=true shows a green toast in the middle of the screen.
function showToast(msg, centered) {
  var el = document.getElementById('toast');
  el.textContent = msg;
  el.className = centered ? 'centered' : '';
  el.style.display = 'block';
  setTimeout(function() { el.style.display = 'none'; }, 4000);
}

function addWaypoint(latlng) {
  if (insertSlotIndex >= 0) {
    var idx = insertSlotIndex;
    var row = insertPlaceholderRow;
    insertSlotIndex = -1;
    insertPlaceholderRow = null;
    if (row && row.parentNode) row.parentNode.removeChild(row);
    waypoints.splice(idx, 0, [latlng.lat, latlng.lng]);
    refreshMarkers();
    renderWaypointList();
    reverseGeocodeUnlabeled();
    reroute();
    return;
  }

  if (activeSlotIndex >= 0 && activeSlotIndex < waypoints.length) {
    waypoints[activeSlotIndex] = [latlng.lat, latlng.lng];
    activeSlotIndex = -1;
    refreshMarkers();
    renderWaypointList();
    reverseGeocodeUnlabeled();
    reroute();
    return;
  }

  waypoints.push([latlng.lat, latlng.lng]);
  refreshMarkers();
  renderWaypointList();
  reverseGeocodeUnlabeled();

  if (waypoints.length === 1 && !waypointsPanelOpen) {
    toggleWaypointsPanel();
  }

  reroute();
}

function removeLastWaypoint() {
  if (waypoints.length === 0) return;
  removeWaypoint(waypoints.length - 1);
}

// resetRouteView drops the route from memory and the page. It leaves the
// stored draft alone; clearRoute() also deletes that.
function resetRouteView() {
  reverseGeocodeGeneration++;
  scoreGeneration++;
  legPolylines.forEach(function(p) { map.removeLayer(p); });
  legPolylines = [];
  clearGapLines();
  markers.forEach(function(m) { map.removeLayer(m); });
  markers = [];
  waypoints = [];
  legs = [];
  labelCache = {};
  updateStats();
  renderWaypointList();
}

function clearRoute() {
  resetRouteView();
  removeDraft();
  requestScore();
}

// authFetch is fetch for every API call. In hosted mode a 401 means the session
// has ended (expiry, logout elsewhere or revocation), so the editor ends it.
function authFetch(url, options) {
  return fetch(url, options).then(function(resp) {
    if (hostedMode && resp.status === 401) endSession();
    return resp;
  });
}

// leaveEditor drops the rendered route and stops the live stream. The stored
// draft stays, so it comes back at the next sign-in.
function leaveEditor() {
  if (sessionEnded) return;
  sessionEnded = true;
  resetRouteView();
  if (evtSource) { evtSource.close(); evtSource = null; }
}

function endSession() {
  if (sessionEnded) return;
  leaveEditor();
  window.location.replace('/login');
}

// signOut ends the session on the server first, then goes to the homepage.
// The stored draft and UI prefs stay, so they come back at the next sign-in.
function signOut() {
  if (!hostedMode || sessionEnded) return;
  leaveEditor();
  fetch('/auth/logout', { method: 'POST', headers: { 'X-Twisty-CSRF': '1' } })
    .catch(function() {})
    .then(function() { window.location.replace('/'); });
}

// showShareStatus reports the outcome of a share in the status line and clears it after a few seconds.
function showShareStatus(text, done) {
  statusManager.set('share', text, done);
  setTimeout(function() { statusManager.clear('share'); }, 4000);
}

// shareRoute sends the waypoints to the share endpoint and copies the returned link,
// with urlSuffix appended ('/gpx' for the public GPX download link).
function shareRoute(urlSuffix) {
  var body = { points: waypoints };
  if (urlSuffix) {
    // A GPX link needs the routed legs, exactly as exportRoute sends them.
    if (!allLegsRouted('export')) return;
    body.legs = legs.map(function(leg) { return { points: leg.points }; });
  }
  authFetch('/api/share', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Twisty-CSRF': '1' },
    body: JSON.stringify(body)
  })
  .then(function(r) {
    if (!r.ok) {
      return r.text().then(function(msg) { throw new Error(msg.trim() || 'HTTP ' + r.status); });
    }
    return r.json();
  })
  .then(function(data) {
    return navigator.clipboard.writeText(data.url + (urlSuffix || ''));
  })
  .then(function() {
    showShareStatus('✅ Link copied', true);
    showToast('Link copied to clipboard', true);
  })
  .catch(function(err) {
    if (sessionEnded) return;
    showShareStatus('⚠ Could not copy link: ' + err.message, false);
  });
}

function saveRoute() {
  var center = map.getCenter();
  var state = {
    version: 1,
    center: [center.lat, center.lng],
    zoom: map.getZoom(),
    waypoints: waypoints,
    legs: legs,
    labelCache: labelCache
  };
  var json = JSON.stringify(state, null, 2);

  if (window.showSaveFilePicker) {
    window.showSaveFilePicker({
      suggestedName: 'route.twisty.json',
      types: [{
        description: 'Twisty route',
        accept: { 'application/json': ['.json'] }
      }]
    }).then(function(fileHandle) {
      return fileHandle.createWritable();
    }).then(function(writable) {
      return writable.write(json).then(
        function() { return writable.close(); },
        function(err) { return writable.close().then(function() { throw err; }); }
      );
    }).catch(function(e) {
      if (e && e.name === 'AbortError') return;
      showToast('Could not save route');
    });
    return;
  }

  try {
    var blob = new Blob([json], { type: 'application/json' });
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url;
    a.download = 'route.twisty.json';
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  } catch(e) {
    showToast('Could not save route');
  }
}

function loadRoute() {
  var input = document.getElementById('file-input');
  input.value = '';
  input.click();
}

function onFileSelected(event) {
  var file = event.target.files[0];
  if (!file) return;
  var reader = new FileReader();
  reader.onload = function(e) {
    var state;
    try {
      state = JSON.parse(e.target.result);
    } catch(err) {
      showToast('Invalid route file');
      return;
    }
    if (
      !state ||
      state.version !== 1 ||
      !Array.isArray(state.waypoints) ||
      !state.waypoints.every(function(wp) { return Array.isArray(wp) && wp.length >= 2; }) ||
      !Array.isArray(state.legs) ||
      !state.legs.every(function(leg) {
        return leg === null || (leg &&
          Array.isArray(leg.points) &&
          leg.points.every(function(p) { return Array.isArray(p) && p.length >= 2; }));
      })
    ) {
      showToast('Invalid route file');
      return;
    }
    applyRouteState(state);
  };
  reader.onerror = function() {
    showToast('Could not read route file');
  };
  reader.readAsText(file);
}

map.on('click', function(e) {
  addWaypoint(e.latlng);
});

// Google Maps directions URLs allow at most 9 intermediate waypoints.
var MAX_GOOGLE_MAPS_INTERMEDIATES = 9;

function googleMapsPoint(wp) {
  return encodeURIComponent(wp[0] + ',' + wp[1]);
}

// Returns { url, used, total } for a list of [lat, lon] waypoints, or null
// when there are fewer than 2. When there are more than 9 intermediates, an
// evenly spaced subset is kept (first and last intermediate included); used is
// the number of stops in the URL and total the number of input waypoints.
function buildGoogleMapsUrl(wps) {
  if (wps.length < 2) return null;
  var origin = wps[0];
  var destination = wps[wps.length - 1];
  var middle = wps.slice(1, wps.length - 1);

  var kept = middle;
  if (middle.length > MAX_GOOGLE_MAPS_INTERMEDIATES) {
    kept = [];
    for (var i = 0; i < MAX_GOOGLE_MAPS_INTERMEDIATES; i++) {
      var idx = Math.round(i * (middle.length - 1) / (MAX_GOOGLE_MAPS_INTERMEDIATES - 1));
      kept.push(middle[idx]);
    }
  }

  var url = 'https://www.google.com/maps/dir/?api=1' +
    '&origin=' + googleMapsPoint(origin) +
    '&destination=' + googleMapsPoint(destination);
  if (kept.length > 0) {
    url += '&waypoints=' + kept.map(googleMapsPoint).join('%7C');
  }
  url += '&travelmode=driving';
  return { url: url, used: kept.length + 2, total: wps.length };
}

// Returns true when every Leg is routed. Otherwise shows a toast naming the
// first missing Leg and why, and returns false. action is 'export' or 'open'.
function allLegsRouted(action) {
  var missing = -1;
  for (var k = 0; k + 1 < waypoints.length; k++) {
    if (!legs[k]) { missing = k; break; }
  }
  if (missing < 0) return true;
  var prefix = action === 'open' ? 'Cannot open in Google Maps: leg ' : 'Cannot export: leg ';
  showToast(legStatus(missing) === 'failed'
    ? prefix + (missing + 1) + ' failed to route'
    : prefix + (missing + 1) + ' is still routing');
  return false;
}

function openInGoogleMaps() {
  if (!allLegsRouted('open')) return;
  var result = buildGoogleMapsUrl(waypoints);
  if (!result) return;
  window.open(result.url, '_blank', 'noopener');
  if (result.used < result.total) {
    showToast('Google Maps supports ' + (MAX_GOOGLE_MAPS_INTERMEDIATES + 2) + ' stops; ' +
      result.used + ' of ' + result.total + ' used. Route may differ.');
  }
}

function exportRoute(format) {
  // Never export a truncated route: refuse while any Leg is missing and say
  // which one and why.
  if (!allLegsRouted('export')) return;
  var exportLegs = legs.map(function(leg) {
    return { points: leg.points };
  });
  var exportWaypoints = waypoints.map(function(wp) {
    return { lat: wp[0], lon: wp[1] };
  });

  authFetch('/api/export', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Twisty-CSRF': '1' },
    body: JSON.stringify({ format: format, waypoints: exportWaypoints, legs: exportLegs })
  })
  .then(function(r) {
    if (!r.ok) throw new Error('Export failed');
    return r.blob();
  })
  .then(function(blob) {
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url;
    a.download = 'twisty-route.' + format;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  })
  .catch(function(err) {
    showToast('Export failed: ' + err.message);
  });
}

// Routing health: if the server reports the router is unhealthy (e.g. broken
// tiles), show a persistent banner. A failed probe shows nothing.
function showRoutingBanner(message) {
  var el = document.getElementById('routing-banner');
  if (!el) return;
  el.textContent = message;
  el.style.display = 'block';
}

function checkRoutingHealth() {
  authFetch('/api/health')
    .then(function(r) { return r.json(); })
    .then(function(data) {
      if (data && data.routing && data.routing.ok === false) {
        showRoutingBanner(data.routing.message || 'Routing is unavailable.');
      }
    })
    .catch(function() {});
}

checkRoutingHealth();
