# the next version installed with plain opkg, two instances: it stops the cores, as always, but the
# settings, the boot links and the files of every instance are the same after it (TXE-13744)
. "$OFF/router/helpers.sh"
proves installed same same-rules
allow_package_files; rules_moved
known_plain two
prepare() { hot_install "$PACKAGE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package /work/next.ipk /tmp/next.ipk; rules_keep
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/was'
   install_with /work/next.ipk on_router 300 "opkg install /tmp/next.ipk"
   on_router 60 'i=0; while [ -e /etc/openclash.keep ] && [ "$i" -lt 20 ]; do sleep 1; i=$((i + 1)); done; sleep 2
      ls -d /etc/openclash.keep* /etc/openclash.legacy* /etc/uci-defaults/*openclash* 2>/dev/null && { echo "left over"; exit 1; }
      sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      echo "the same $(wc -l < /tmp/was) settings, files and boot links" > /tmp/office-evidence'
   prove same evidence
   core_ready 1; core_ready 2; rules_same
}
