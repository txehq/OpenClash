# the power failed while plain opkg replaced v0.48.002_p1, two instances, and the boot has run and deleted an
# empty setup script, as opkg does not sync its files: everything seems installed, but only half of the
# settings are back. One run of the helper brings back all of them, from openclash.legacy. And its opkg is
# killed between two packages while it writes its list: the later ones must not be missing (TXE-13744)
. "$OFF/router/helpers.sh"
proves installed same-list same same-rules
allow_package_files; rules_moved
known_plain two 1 30
known_old_postrm 60
prepare() { half_setup; }
op() {
   rules_keep
   half_now
   # an opkg whose list then ends after our package's entry, as after a kill at that moment
   on_router 20 'mkdir -p /tmp/bin; grep "^Package: " /usr/lib/opkg/status | sort > /tmp/list-was; cat > /tmp/bin/opkg <<"E"
#!/bin/sh
s=/usr/lib/opkg/status
/bin/opkg "$@"; rc=$?
case "$* " in *--noaction*) exit $rc ;; "install "*) ;; *) exit $rc ;; esac
awk -v RS= -v ORS="\n\n" "\$2 != \"luci-app-openclash\"" $s > /tmp/others
{ head -n 400 /tmp/others | awk -v RS= -v ORS="\n\n" "{ if (NR > 1) print last; last = \$0 }"; awk -v RS= -v ORS="\n\n" "\$2 == \"luci-app-openclash\"" $s; } > /tmp/cut
cat /tmp/cut > $s; echo "$(grep -c "^Package: " $s) packages in the list" > /tmp/list-cut
exit 137
E
chmod +x /tmp/bin/opkg; [ -x /bin/opkg ]'
   install_with /work/next.ipk on_router 300 'PATH=/tmp/bin:$PATH sh /tmp/oc-next.sh /tmp/next.ipk'
   prove same-list on_router 20 'grep "^Package: " /usr/lib/opkg/status | sort > /tmp/list-now
      cmp /tmp/list-was /tmp/list-now >/dev/null || { echo "opkg knows $(wc -l < /tmp/list-now) packages, it was $(wc -l < /tmp/list-was)"; exit 1; }
      echo "after the kill $(cat /tmp/list-cut), and all $(wc -l < /tmp/list-now) at the end"'
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      ls -d /etc/openclash.legacy* /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null && { echo "left over"; exit 1; }
      echo "all $(wc -l < /tmp/was) settings, files and boot links are back" > /tmp/office-evidence; rm -r /root/legacy'
   prove same evidence
   core_ready 1; core_ready 2; rules_same
}
