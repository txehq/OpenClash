#!/bin/sh
# reinstall-killer.sh <moment>...: on the router, for ../ops/reinstall-cut-*.sh. For each moment: starts
# "opkg install --force-reinstall" of /tmp/this.ipk, kills opkg alone there, and looks whether all comes back by
# itself. What opkg had started goes on alone
INFO=/usr/lib/opkg/info/luci-app-openclash
KEEP=/etc/openclash.keep
KILL='killall -9 opkg; while pidof opkg >/dev/null; do :; done; echo reached > /tmp/rk.reached;'
# into <script> <line, as a pattern> <after|before>: the kill, at that line of the installed package's script
into() {
   n=$(grep -n -m 1 "$2" "$INFO.$1" | cut -d: -f1); [ -n "$n" ] || { echo "no such line in $1: $2"; exit 1; }
   if [ "$3" = after ]; then sed -i "${n}a $KILL $4" "$INFO.$1"; else sed -i "${n}i $KILL $4" "$INFO.$1"; fi
}
cores() { pidof clash | wc -w; }
bad=0 done=0
for m in "$@"; do
   for s in prerm-pkg postrm; do cp -p $INFO.$s /tmp/rk.$s; done
   sh /tmp/office-sums.sh > /tmp/rk.was; want=$(cores)
   rm -f /tmp/rk.reached; when=""
   case "$m" in
      prerm-noted) sed -i 's#--keep && exit 0#--keep \&\& { '"$KILL"' exit 0; }#' $INFO.prerm-pkg ;;
      prerm-noted-slow) sed -i 's#--keep && exit 0#--keep \&\& { '"$KILL"' sleep 4; exit 0; }#' $INFO.prerm-pkg ;;
      postrm-begins) into postrm 'as in the preinst' before ;;
      postrm-slow) into postrm 'as in the preinst' before 'sleep 4;' ;; # longer than the guard waits for opkg
      postrm-looked) into postrm 'TXE-13744: an upgrade' before ;;
      stopped) when='[ ! -e /etc/rc.d/S99openclash ]' ;;
      files-go) when='[ ! -e /etc/config/openclash ]' ;;
      files-gone) when="[ ! -e $INFO.list ]" ;;
      files-come) when='[ -e /etc/uci-defaults/luci-openclash ]' ;;
      set-up) when='[ -e /tmp/openclash_hot_install.restore ] || [ -f '$KEEP'/restored ]' ;;
      *) echo "no such moment: $m"; exit 1 ;;
   esac
   setsid opkg install --force-reinstall /tmp/this.ipk > /tmp/rk.out 2>&1 < /dev/null &
   if [ -n "$when" ]; then
      until eval "$when"; do [ -n "$(pidof opkg)" ] || break; done
      [ -z "$(pidof opkg)" ] || { killall -9 opkg; echo reached > /tmp/rk.reached; }
   fi
   wait $! 2>/dev/null
   # the script that killed it writes this after its death
   i=0; while [ ! -f /tmp/rk.reached ] && [ "$i" -lt 5 ]; do sleep 1; i=$((i + 1)); done
   [ -f /tmp/rk.reached ] || { echo "BAD  $m: opkg ended before it"; cat /tmp/rk.out; exit 1; }
   i=0; while { [ -e $KEEP ] || [ -n "$(pgrep -f 'sh .* --guard')" ]; } && [ "$i" -lt 90 ]; do sleep 1; i=$((i + 1)); done
   sleep 2
   # the changed scripts were kept, and are back with the rest
   for s in prerm-pkg postrm; do [ ! -f $INFO.$s ] || cp -p /tmp/rk.$s $INFO.$s; done
   sh /tmp/office-sums.sh > /tmp/rk.now
   c=0; while [ "$(cores)" != "$want" ] && [ "$c" -lt 60 ]; do sleep 1; c=$((c + 1)); done
   if cmp -s /tmp/rk.was /tmp/rk.now && [ "$c" -lt 60 ]; then
      echo "ok   $m: all $(wc -l < /tmp/rk.was) lines are as before after $i s, and $want cores run"; done=$((done + 1))
   else
      echo "BAD  $m: after $i s $(grep -vxFf /tmp/rk.now /tmp/rk.was | wc -l) of $(wc -l < /tmp/rk.was) lines are gone, $(cores) of $want cores run; $(ls -d $KEEP 2>&1)"
      grep -vxFf /tmp/rk.now /tmp/rk.was | head -n 5; cat /tmp/rk.out; exit 1
   fi
   sleep 5
done
echo "opkg killed at $done moments, $*: each time settings, files and boot links are as before, and the cores run" > /tmp/office-evidence
