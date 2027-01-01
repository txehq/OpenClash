# plain opkg over the released v0.48.002_p1, two instances: its old scripts run first, and the
# settings, the boot links and the files of both instances are still the same after it (TXE-13744)
. "$OFF/router/helpers.sh"
proves installed same same-rules
allow_package_files; rules_moved
known_plain two 1 15
known_old_postrm 30
# 3.05 and 3.20 s, from +32.3 and +32.7 s, in 2 of 4 runs, when known_after_start's moment without new
# connections was there too. Its cause was not looked for: the rollout plan forbids this way
# In that moment Clash's rules are away once more: who asks by address leaves directly
for l in "gap udp through Clash: <2.5-4> s without an answer, from <25-40> s" \
   "past new connections by address through Clash: exit=203.0.113.193, from <25-40> s to <27-45> s" \
   "past new udp by address through Clash: exit=203.0.113.193, from <25-40> s to <27-45> s"; do
   sometimes "$l" "TXE-13765 Clash's rules are away once more after plain opkg"
done
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   put_package /work/next.ipk /tmp/next.ipk; rules_keep
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/was'
   install_with /work/next.ipk on_router 300 "opkg install /tmp/next.ipk"
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      ls -d /etc/openclash.keep* /etc/openclash.legacy* 2>/dev/null && { echo "left over"; exit 1; }
      echo "the same $(wc -l < /tmp/was) settings, files and boot links" > /tmp/office-evidence'
   prove same evidence
   core_ready 1; core_ready 2; rules_same
}
