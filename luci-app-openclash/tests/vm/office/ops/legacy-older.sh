# the same half state as in plain-half-setup, and then stock or v0.48.002_p1 is installed with the helper:
# neither can put the settings of two instances back from openclash.legacy. Refused, and the only copy of
# the settings stays (TXE-13744)
. "$OFF/router/helpers.sh"
proves refused refused untouched
prepare() { half_setup && half_now && on_router 20 '{ find /etc/openclash.legacy -type f | sort | tr "\n" "\0" | xargs -0 sha256sum; sha256sum /usr/lib/opkg/status; sh /tmp/office-sums.sh; } > /tmp/half-was'; }
op() {
   hot_refused "$STOCK" "0.48.002 cannot put back the settings" /work/next.ipk
   hot_refused "$RELEASE" "0.48.002_p1 cannot put back the settings" /work/next.ipk
   prove untouched on_router 20 '{ find /etc/openclash.legacy -type f | sort | tr "\n" "\0" | xargs -0 sha256sum; sha256sum /usr/lib/opkg/status; sh /tmp/office-sums.sh; } > /tmp/half-now
      cmp /tmp/half-was /tmp/half-now || exit 1; echo "the same $(wc -l < /tmp/half-now) lines of kept settings, settings and files"'
}
