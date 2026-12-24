#!/usr/bin/env python3
"""dash_check.py <base url> <name>...: each bundled dashboard's index page, as LuCI opens it
(<base>/ui/<name>/), and every asset the page references (script src, link href, img src,
module preloads) must return 200 with a body. Prints one line per URL and "DASH PASS|FAIL <name>"."""
import re
import sys
import urllib.error
import urllib.parse
import urllib.request

base, names = sys.argv[1].rstrip("/"), sys.argv[2:]
rc = 0


def get(url):
    try:
        with urllib.request.urlopen(url, timeout=20) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, b""
    except OSError as e:
        return str(e), b""


for name in names:
    page = "%s/ui/%s/" % (base, name)
    st, body = get(page)
    bad = [] if st == 200 and b"<html" in body.lower() else ["%s %s" % (st, page)]
    print("  %s %s (%d bytes)" % (st, page, len(body)))
    html = body.decode("utf-8", "replace")
    refs = re.findall(r'<(?:script|link|img|source)\b[^>]*?\b(?:src|href)=["\']([^"\']+)["\']', html, re.I)
    assets = []
    for ref in refs:
        if ref.startswith(("data:", "#", "mailto:")):
            continue
        u = urllib.parse.urljoin(page, ref)
        if not u.startswith(base):  # an external address (a CDN font): the browser check covers it
            print("  external %s" % u)
            continue
        if u not in assets:
            assets.append(u)
    for u in assets:
        st, b = get(u)
        print("  %s %s (%d bytes)" % (st, u, len(b)))
        if st != 200 or not b:
            bad.append("%s %s" % (st, u))
    ok = not bad and len(assets) > 0
    print("DASH %s %s: index + %d assets%s" % ("PASS" if ok else "FAIL", name, len(assets),
                                               "; bad: " + ", ".join(bad) if bad else ""))
    rc |= 0 if ok else 1
sys.exit(rc)
