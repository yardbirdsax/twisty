// Binds the page's controls to the handlers in build.js. Done here rather than
// with onclick attributes so the hosted CSP can forbid inline scripts.
function bindControl(id, eventName, handler) {
  document.getElementById(id).addEventListener(eventName, handler);
}
bindControl('btn-overlay-visibility', 'click', function() { toggleOverlayVisibility(); });
bindControl('btn-overlay-toggle', 'click', function() { toggleOverlayMode(); });
bindControl('min-twist-slider', 'input', function(e) { onMinTwistInput(e.target.value); });
bindControl('min-speed-slider', 'input', function(e) { onMinSpeedInput(e.target.value); });
bindControl('btn-save', 'click', function() { saveRoute(); });
bindControl('btn-load', 'click', function() { loadRoute(); });
bindControl('btn-refresh-score', 'click', function() { requestViewportScore(); });
bindControl('file-input', 'change', function(e) { onFileSelected(e); });
bindControl('waypoints-header', 'click', function() { toggleWaypointsPanel(); });
// build.js reassigns this row's onclick, so set the property rather than add a listener.
document.getElementById('waypoints-add').onclick = startAddWaypoint;
bindControl('btn-gpx', 'click', function() { exportRoute('gpx'); });
bindControl('btn-kml', 'click', function() { exportRoute('kml'); });
bindControl('btn-gmaps', 'click', function() { openInGoogleMaps(); });
bindControl('btn-share', 'click', function() { shareRoute(); });
bindControl('btn-share-gpx', 'click', function() { shareRoute('/gpx'); });
bindControl('btn-clear', 'click', function() { clearRoute(); });
bindControl('btn-signout', 'click', function() { signOut(); });
