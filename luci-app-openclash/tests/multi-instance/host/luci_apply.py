#!/usr/bin/env python3
"""luci_apply.py <base url> <ssh-cmd> <config> <cidr...>: Save & Apply as LuCI does it, test VM only.
Logs in, stages instance_src_cidr in that LuCI session with rpcd's uci set (what a form save
stages), then commits with LuCI's apply_unchecked (the browser's XHR). The session id is
passed to the VM on stdin and never printed."""
import json, re, subprocess, sys, urllib.error, urllib.parse, urllib.request

base, ssh, cfg, cidrs = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4:]
class NR(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k): return None
try:
    r = urllib.request.build_opener(NR).open(base + "/cgi-bin/luci/", urllib.parse.urlencode({"luci_username": "root", "luci_password": ""}).encode()); h = r.headers
except urllib.error.HTTPError as e:
    h = e.headers
sid = next(c.split(";")[0].split("=", 1)[1] for c in h.get_all("Set-Cookie") if c.startswith("sysauth"))
op = urllib.request.build_opener(); op.addheaders = [("Cookie", "sysauth_http=%s; sysauth=%s" % (sid, sid))]
page = op.open(base + "/cgi-bin/luci/admin/services/openclash/settings").read().decode("utf-8", "replace")
tok = re.search(r'"token":\s*"([0-9a-f]+)"', page) or re.search(r'name="token" value="([0-9a-f]+)"', page)
req = {"ubus_rpc_session": sid, "config": cfg, "section": "config", "values": {"instance_src_cidr": cidrs}}
p = subprocess.run(ssh.split() + ['read -r j; ubus call uci set "$j" >/dev/null 2>&1 && echo staged || echo stage-failed'],
                   input=json.dumps(req) + "\n", capture_output=True, text=True)
print("stage:", " ".join(p.stdout.split()))
try:
    r2 = op.open(base + "/cgi-bin/luci/admin/uci/apply_unchecked", urllib.parse.urlencode({"token": tok.group(1)}).encode())
    print("apply:", r2.status)
except urllib.error.HTTPError as e:
    print("apply:", e.code, e.read()[:200])
