#!/usr/bin/env bash
# Smoke test for a deployed hosted Twisty. Exits non-zero if any check fails.
#
#   deploy/helm/smoke-test.sh <public-url>
#
# Signed-out checks need only curl. Set NAMESPACE and RELEASE to also grep the
# pod logs. Set any of TEST_ADDRESS, TEST_COORD, TEST_EMAIL to values you typed
# into the app by hand; they must not appear in the logs.
set -uo pipefail

url="${1:?usage: smoke-test.sh <public-url>}"
url="${url%/}"
failures=0

check() { # check <name> <actual> <expected>
  if [ "$2" = "$3" ]; then
    echo "ok   $1"
  else
    echo "FAIL $1: got '$2', want '$3'"
    failures=$((failures + 1))
  fi
}

code() { # code <curl args...>: prints the HTTP status
  curl -s -o /dev/null -w '%{http_code}' "$@"
}

# Signed-out surface.
check "/ is the public landing page" "$(code "$url/")" 200
check "/docs is public" "$(code "$url/docs")" 200
check "/app redirects to /login" \
  "$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' -H 'Accept: text/html' "$url/app")" \
  "302 $url/login"
check "/login is public" "$(code "$url/login")" 200

# Every /api/* route must refuse a signed-out request, including the ones that
# are admin-only on the private listener.
api_paths="/api/session /api/segments /api/segments/stream /api/road-segments
/api/route-leg /api/score /api/score/viewport /api/geocode /api/reverse-geocode
/api/export /api/save /api/new /api/tiles /api/unruled /api/refresh-viewport
/api/health /api/debug/tiles /api/nonexistent"
for p in $api_paths; do
  check "GET $p is 401" "$(code "$url$p")" 401
  check "POST $p is 401" "$(code -X POST -d '{}' "$url$p")" 401
done

# Probe and admin routes live on other listeners and must not answer here.
for p in /healthz /readyz /debug/pprof/ /debug/pprof/cmdline; do
  status="$(code "$url$p")"
  case "$status" in
    2*) echo "FAIL $p answers on the public listener ($status)"; failures=$((failures + 1)) ;;
    *) echo "ok   $p not served publicly ($status)" ;;
  esac
done

# Logs. Send a marker as a signed-out query so there is something to look for.
marker="smoke-marker-$$-$RANDOM"
code "$url/api/geocode?q=$marker" >/dev/null
if [ -n "${NAMESPACE:-}" ] && [ -n "${RELEASE:-}" ]; then
  sleep 2
  if ! logs="$(kubectl -n "$NAMESPACE" logs "deploy/$RELEASE" --since=1h)"; then
    echo "FAIL kubectl logs failed for deploy/$RELEASE"
    failures=$((failures + 1))
    logs=""
  elif [ -z "$logs" ]; then
    echo "FAIL no logs read from deploy/$RELEASE"
    failures=$((failures + 1))
  fi
  needles=("$marker" "${TEST_ADDRESS:-}" "${TEST_COORD:-}" "${TEST_EMAIL:-}")
  for n in "${needles[@]}"; do
    [ -z "$n" ] && continue
    if grep -qF -- "$n" <<<"$logs"; then
      echo "FAIL logs contain '$n'"
      failures=$((failures + 1))
    else
      echo "ok   logs do not contain '$n'"
    fi
  done
  if grep -qE '[?&]code=' <<<"$logs"; then
    echo "FAIL logs contain an OAuth code= parameter"
    failures=$((failures + 1))
  else
    echo "ok   logs contain no code= parameter"
  fi
else
  echo "skip log checks (set NAMESPACE and RELEASE)"
fi

if [ "$failures" -ne 0 ]; then
  echo "$failures check(s) failed"
  exit 1
fi
echo "all checks passed"
