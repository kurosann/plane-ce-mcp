#!/usr/bin/env python3
"""Read-only residue probe for one Plane CE project.

Counts the objects the integration tests can create and flags anything whose
name still carries a test prefix. It never writes: every request is a GET.

    PLANE_BASE_URL=... PLANE_API_KEY=... PLANE_WORKSPACE_SLUG=... PLANE_PROJECT_ID=... \
        python3 scripts/residue.py

Pages live behind the app API and need a session. Set PLANE_SESSION_EMAIL and
PLANE_SESSION_PASSWORD to include them; without those the page line is skipped
and reported as such.
"""
import http.cookiejar
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

MARKERS = ("it-", "itproj", "itdefault", "probe-", "mcp-test-", "live-")


def env(name):
    value = os.environ.get(name, "").strip()
    if not value:
        sys.exit("missing required environment variable: " + name)
    return value


BASE = env("PLANE_BASE_URL").rstrip("/")
KEY = env("PLANE_API_KEY")
WS = env("PLANE_WORKSPACE_SLUG")
PID = env("PLANE_PROJECT_ID")


def v1(path):
    """GET one v1 path, retrying the 200-with-error_code throttle envelope."""
    last = None
    for attempt in range(6):
        try:
            req = urllib.request.Request(BASE + path, headers={"X-API-Key": KEY})
            with urllib.request.urlopen(req, timeout=30) as resp:
                data = json.loads(resp.read() or b"{}")
            if isinstance(data, dict) and data.get("error_code") == 5900:
                raise urllib.error.HTTPError(path, 429, "rate limited", None, None)
            return data
        except urllib.error.HTTPError as exc:
            last = exc
            if exc.code not in (429, 500, 502, 503):
                raise
        time.sleep(2 * (attempt + 1))
    raise last


def collect(path):
    items, cursor = [], None
    for _ in range(40):
        data = v1(path + ("?cursor=" + cursor if cursor else ""))
        items.extend(data.get("results") or [])
        cursor = data.get("next_cursor")
        if not cursor or not data.get("next_page_results"):
            break
    return items


def session():
    """Sign in for the app API, which pages are served from."""
    jar = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *args, **kwargs):
            return None

    opener.add_handler(NoRedirect())
    with opener.open(BASE + "/auth/get-csrf-token/", timeout=30) as resp:
        csrf = json.loads(resp.read())["csrf_token"]
    token = next((c.value for c in jar if c.name == "csrftoken"), csrf)
    body = urllib.parse.urlencode({
        "email": os.environ.get("PLANE_SESSION_EMAIL", ""),
        "password": os.environ.get("PLANE_SESSION_PASSWORD", ""),
    }).encode()
    req = urllib.request.Request(BASE + "/auth/sign-in/", data=body, method="POST", headers={
        "Content-Type": "application/x-www-form-urlencoded",
        "X-CSRFToken": token, "Referer": BASE + "/", "Origin": BASE,
    })
    try:
        opener.open(req, timeout=30)
    except urllib.error.HTTPError:
        pass
    return opener


def report(label, names, leftovers):
    hits = [n for n in names if n.startswith(MARKERS)]
    suffix = "  LEFTOVER: %s" % hits if hits else ""
    print("%-11s %d%s" % (label, len(names), suffix))
    leftovers.extend(hits)


def main():
    leftovers = []
    collections = {
        "states": "states/",
        "labels": "labels/",
        "cycles": "cycles/",
        "modules": "modules/",
        "work items": "issues/",
    }
    for label, rel in collections.items():
        path = "/api/v1/workspaces/%s/projects/%s/%s" % (WS, PID, rel)
        report(label, [str(i.get("name", "")) for i in collect(path)], leftovers)
        time.sleep(1.5)

    if os.environ.get("PLANE_SESSION_EMAIL") and os.environ.get("PLANE_SESSION_PASSWORD"):
        url = BASE + "/api/workspaces/%s/projects/%s/pages/" % (WS, PID)
        with session().open(url, timeout=30) as resp:
            data = json.loads(resp.read() or b"{}")
        pages = data.get("results") if isinstance(data, dict) else data
        report("pages", [str(p.get("name", "")) for p in (pages or [])], leftovers)
    else:
        print("%-11s skipped (set PLANE_SESSION_EMAIL and PLANE_SESSION_PASSWORD)" % "pages")

    print("residue:", "FOUND %s" % leftovers if leftovers else "none")


if __name__ == "__main__":
    main()