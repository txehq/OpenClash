# the power failed while plain opkg replaced v0.48.002_p1, two instances, and the boot has run and deleted an
# empty setup script, as opkg does not sync its files: everything seems installed, but only half of the
# settings are back. One run of the helper brings back all of them, from openclash.legacy (TXE-13744)
. "$OFF/router/helpers.sh"
proves installed same same-rules
allow_package_files; rules_moved
known_plain two 1 30
known_old_postrm 60
prepare() {
   hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk &&
      put_package /work/next.ipk /tmp/next.ipk && hot_helper /work/next.ipk /tmp/oc-next.sh &&
      vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh" &&
      on_router 200 'sh /tmp/office-sums.sh settings > /tmp/was
         opkg install /tmp/next.ipk > /tmp/o 2>&1 &
         while [ ! -f /etc/openclash.legacy/complete ]; do kill -0 $! 2>/dev/null || { cat /tmp/o; exit 1; }; done
         cp -al /etc/openclash.legacy /root/legacy; wait $!; [ ! -e /etc/openclash.legacy ]' &&
      core_ready 1 && core_ready 2
}
op() {
   rules_keep
   on_router 60 'mkdir -p /etc/openclash.legacy; cp -a /root/legacy/. /etc/openclash.legacy; touch /etc/openclash.legacy/complete
      echo "half" > /etc/openclash/custom/openclash_custom_rules.list; rm /etc/openclash/config/office.yaml /etc/config/openclash_2
      sh /tmp/office-sums.sh settings | cmp -s - /tmp/was && { echo "nothing is missing"; exit 1; }; true'
   install_with /work/next.ipk on_router 300 'sh /tmp/oc-next.sh /tmp/next.ipk'
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      ls -d /etc/openclash.legacy* /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null && { echo "left over"; exit 1; }
      echo "all $(wc -l < /tmp/was) settings, files and boot links are back" > /tmp/office-evidence; rm -r /root/legacy'
   prove same evidence
   core_ready 1; core_ready 2; rules_same
}
