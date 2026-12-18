#!/usr/bin/env python3
"""luci_form.py <base url> <instance> [cidr...]: Save & Apply of the OpenClash settings form of an
instance, as the browser sends it, with its source CIDRs set to [cidr...] (none: emptied).
Test VM only (root with an empty password). The form is rebuilt from the page the way LuCI's
widgets submit it: Textfield, Combobox and Select their value, Checkbox its enabled value when
checked plus its hidden cbi.cbe marker, DynamicList one field per value, textareas and hidden
inputs as they are. Prints the form errors LuCI answers, then commits like the browser's XHR
(apply_unchecked) when there are none. The session id is never printed."""
import html as H
import json
import re
import sys
import urllib.error
import urllib.parse
import urllib.request

base, inst, cidrs = sys.argv[1], sys.argv[2], sys.argv[3:]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


try:
    r = urllib.request.build_opener(NoRedirect).open(
        base + "/cgi-bin/luci/", urllib.parse.urlencode({"luci_username": "root", "luci_password": ""}).encode())
    hdrs = r.headers
except urllib.error.HTTPError as e:
    hdrs = e.headers
auth = [c.split(";")[0] for c in hdrs.get_all("Set-Cookie") or [] if c.startswith("sysauth")]
if not auth:
    sys.exit("login failed")
op = urllib.request.build_opener()
op.addheaders = [("Cookie", "; ".join(auth + ["oc_instance=%s" % inst]))]
url = base + "/cgi-bin/luci/admin/services/openclash/settings"
page = op.open(url).read().decode("utf-8", "replace")

fields, key = [], None
for m in re.finditer(r'data-ui-widget="([^"]*)"', page):
    w = json.loads(H.unescape(m.group(1)))
    kind, val = w[0], w[1]
    opts = next((x for x in reversed(w) if isinstance(x, dict) and "name" in x), {})
    name = opts.get("name")
    if not name:
        continue
    if name.endswith(".instance_src_cidr"):
        key = name
        continue
    if kind == "Checkbox":
        if val is not None and str(val) == str(opts.get("value_enabled", "1")):
            fields.append((name, str(val)))
        if opts.get("hiddenname"):
            fields.append((opts["hiddenname"], "1"))
    elif kind == "DynamicList":
        for v in (val or []):
            fields.append((name, str(v)))
    elif kind == "Select" and val is None:
        sort = opts.get("sort") or list((w[2] or {}).keys())
        if sort:
            fields.append((name, str(sort[0])))
    elif val is not None:
        fields.append((name, str(val)))
for m in re.finditer(r'<input type="hidden"([^>]*)>', page):
    n = re.search(r'name="([^"]*)"', m.group(1))
    v = re.search(r'value="([^"]*)"', m.group(1))
    if n:
        fields.append((n.group(1), H.unescape(v.group(1)) if v else ""))
for m in re.finditer(r'<textarea([^>]*)>(.*?)</textarea>', page, re.S):
    n = re.search(r'name="([^"]*)"', m.group(1))
    if n:
        fields.append((n.group(1), H.unescape(m.group(2))))
if not key:
    sys.exit("no instance_src_cidr field on the page")
for c in cidrs:
    fields.append((key, c))
fields.append(("cbi.apply", "1"))

bnd = "----ocform7d1f"
body = b"".join(("--%s\r\nContent-Disposition: form-data; name=\"%s\"\r\n\r\n" % (bnd, n)).encode() + v.encode() + b"\r\n"
                for n, v in fields) + ("--%s--\r\n" % bnd).encode()
req = urllib.request.Request(url, body, {"Content-Type": "multipart/form-data; boundary=%s" % bnd})
try:
    out = op.open(req).read().decode("utf-8", "replace")
except urllib.error.HTTPError as e:
    sys.exit("POST %d" % e.code)
errs = []
for m in re.finditer(r'class="cbi-(?:value|section)-error"[^>]*>(.*?)</', out, re.S):
    t = " ".join(re.sub(r"<[^>]+>", " ", m.group(1)).split())
    if t:
        errs.append(t)
for m in re.finditer(r'data-errors="([^"]*)"', out):
    errs.append(H.unescape(m.group(1)))
print("form: %d fields, source CIDRs [%s]" % (len(fields), " ".join(cidrs)))
if errs or "cbi-value-error" in out or "cbi-section-error" in out:
    print("form refused:", "; ".join(errs)[:400] or "(error marked)")
    sys.exit(0)
tok = dict(fields).get("token", "")
try:
    r2 = op.open(base + "/cgi-bin/luci/admin/uci/apply_unchecked", urllib.parse.urlencode({"token": tok}).encode())
    print("form saved, apply:", r2.status)
except urllib.error.HTTPError as e:
    print("form saved, apply:", e.code)
