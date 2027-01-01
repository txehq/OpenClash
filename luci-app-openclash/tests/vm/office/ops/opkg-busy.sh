# somebody starts plain opkg for another package just after the helper has looked whether one is at work: the
# helper's own opkg then fails on the lock, and nothing may be put back beside the other one (TXE-13744)
. "$OFF/router/helpers.sh"
proves waited
prepare() { hot_install "$PACKAGE" && next_version "$PACKAGE" /work/next.ipk && note_package 1 /work/note.ipk 'sleep 15'; }
op() {
   put_package /work/next.ipk /tmp/next.ipk; hot_helper /work/next.ipk /tmp/oc-hot.sh; put_package /work/note.ipk /tmp/note.ipk
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   on_router 120 'sh /tmp/office-sums.sh | grep -v "^[0-9]*$" > /tmp/was; mkdir -p /tmp/bin; cat > /tmp/bin/opkg <<"E"
#!/bin/sh
case "$* " in
   *--noaction*) ;;
   "install "*) # the other one comes first
      (/bin/opkg install /tmp/note.ipk > /tmp/other 2>&1; echo "$?" > /tmp/other.rc) </dev/null >/dev/null 2>&1 &
      while ! pgrep -f "opkg/info/office-note.postinst|office-note.postinst" >/dev/null; do :; done
      /bin/opkg "$@" 2>&1 | tee /tmp/ours; exit 255 ;;
esac
exec /bin/opkg "$@"
E
      chmod +x /tmp/bin/opkg
      rc=0; PATH=/tmp/bin:$PATH sh /tmp/oc-hot.sh /tmp/next.ipk > /tmp/o 2>&1 || rc=$?
      busy=""; [ -f /tmp/other.rc ] || busy=1
      cat /tmp/o; grep -qi "could not lock" /tmp/ours || { echo "our opkg did not fail on the lock"; exit 1; }
      [ "$rc" = 1 ] || { echo "rc=$rc"; exit 1; }
      [ -z "$busy" ] || { echo "it has put back the version from before while the other opkg was at work"; exit 1; }
      [ "$(cat /tmp/other.rc)" = 0 ] && opkg status office-note | grep -q "^Status: install user installed" || { cat /tmp/other; echo "the other package is not installed"; exit 1; }
      sh /tmp/office-sums.sh | grep -v "^[0-9]*$" > /tmp/now; cmp /tmp/was /tmp/now || exit 1
      echo "rc=1 after the other opkg had ended; its package is installed, and all $(wc -l < /tmp/now) lines of ours are as before" > /tmp/office-evidence
      opkg remove office-note >/dev/null; rm -f /etc/office_note*'
   prove waited evidence
}
