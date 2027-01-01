# every kind of file that the hot install keeps is written in place while it runs (a core does that with its
# geo files, for one), then the install is killed: what its guard puts back must be the content from before,
# so what is kept may not share the live file's content, as a hard link does (TXE-13744)
. "$OFF/router/helpers.sh"
proves same
prepare() { hot_install "$PACKAGE" && next_version "$PACKAGE" /work/next.ipk; }
op() {
   put_package /work/next.ipk /tmp/next.ipk; hot_helper /work/next.ipk /tmp/oc-hot.sh
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   on_router 180 'f=/usr/share/openclash/openclash_update.sh
      kinds="/etc/config/openclash /etc/openclash/custom/openclash_custom_rules.list /etc/openclash/GeoSite.dat /etc/openclash/Country.mmdb
         /etc/openclash/china_ip_route.ipset /etc/openclash/rule_provider/oc-cn-domain.mrs /etc/init.d/openclash /usr/share/openclash/openclash_watchdog.sh
         /usr/lib/lua/luci/controller/openclash.lua /usr/share/openclash/ui/zashboard/index.html"
      sh /tmp/office-sums.sh > /tmp/was; md5sum $kinds > /tmp/kinds.was; inode=$(ls -i $f)
      setsid sh /tmp/oc-hot.sh /tmp/next.ipk > /tmp/kept.out 2>&1 < /dev/null &
      while [ ! -f /etc/openclash.keep/complete ]; do :; done
      hot=$(pgrep -f "^sh /tmp/oc-hot.sh /tmp/next.ipk"); kill -STOP $hot; killall -STOP opkg 2>/dev/null
      [ "$(ls -i $f)" = "$inode" ] || { echo "too late: opkg had begun"; kill -CONT $hot; killall -CONT opkg; exit 1; }
      for k in $kinds; do i=$(ls -i $k); echo "# written in place" >> $k; [ "$(ls -i $k)" = "$i" ] || exit 1; done
      n=$(md5sum $kinds | grep -vcxFf /tmp/kinds.was); echo "written in place: $n of $(wc -l < /tmp/kinds.was)"; [ "$n" = "$(wc -l < /tmp/kinds.was)" ] || exit 1
      kill -CONT $hot; killall -CONT opkg 2>/dev/null
      while [ "$(ls -i $f 2>/dev/null)" = "$inode" ]; do :; done
      kill -9 $hot; killall -9 opkg
      i=0; while [ -n "$(pgrep -f "sh .* --guard")" ] && [ "$i" -lt 60 ]; do sleep 1; i=$((i + 1)); done; echo "put back after $i s"
      md5sum $kinds | grep -vxFf /tmp/kinds.was && { echo "not the content from before"; exit 1; }
      sh /tmp/office-sums.sh > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      echo "$n files written in place, the install killed, and after $i s all $(wc -l < /tmp/was) lines are as before" > /tmp/office-evidence'
   prove same evidence
}
