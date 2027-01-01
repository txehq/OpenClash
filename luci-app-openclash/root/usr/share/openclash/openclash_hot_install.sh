#!/bin/sh
# Hot install (TXE-12019, docs/multi-instance.md "Hot install"): installs or upgrades
# luci-app-openclash from an .ipk without stopping a running OpenClash. Every running core
# keeps its process, and no nft rule of any instance is touched, so the connections they
# carry survive. LuCI (uhttpd) is restarted.
#
#   sh openclash_hot_install.sh <luci-app-openclash .ipk>
#
# A plain "opkg install" runs the maintainer scripts of the installed package first; those of
# upstream 0.48.002 (and of the earlier builds of this fork) stop OpenClash in prerm and
# delete /etc/openclash and /etc/config/openclash in postrm. This script replaces those two
# scripts of the installed package with ones that only take the backups the new package
# restores, then runs opkg with OC_HOT_INSTALL=1, which the new package's uci-defaults reads.
# With no core running it is a plain "opkg install --force-reinstall".
#
# The running cores keep the code and rules they were started with: the new firewall code
# applies at the next start, restart or firewall reload of each instance.
#
# Run it from a copy outside /usr/share/openclash (opkg replaces that directory), e.g.:
#   tar -xzOf pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh
#   sh /tmp/oc-hot.sh pkg.ipk

PKG="luci-app-openclash"
INFO="/usr/lib/opkg/info"
SAVE="/tmp/openclash_hot_install"
IPK="$1"

die() {
   echo "hot install: $*" >&2
   exit 1
}

[ -n "$IPK" ] && [ -f "$IPK" ] || die "usage: $0 <$PKG .ipk>"
command -v opkg >/dev/null 2>&1 || die "needs opkg (apk based releases are not supported)"
case "$0" in /usr/share/openclash/*) die "run a copy outside /usr/share/openclash, see the header of this script" ;; esac
name=$(tar -xzOf "$IPK" ./control.tar.gz 2>/dev/null | tar -xzO ./control 2>/dev/null | sed -n 's/^Package: //p')
[ "$name" = "$PKG" ] || die "$IPK is not a $PKG package"

# the cores that run now, per instance: comm "clash", started with -d <home of the instance>
core_pids() {
   local p args
   for p in $(pidof clash); do
      args=$(tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null)
      case "$args" in *" -d $1 -f "*) echo "$p" ;; esac
   done
}
# instance 1 and every instance with a UCI file, whatever their number (TXE-13739)
instances() {
   echo 1
   ls /etc/config 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$/\1/p' | sort -n
}
running=""
for n in $(instances); do
   [ "$n" = 1 ] && home=/etc/openclash || home="/etc/openclash_$n"
   pids=$(core_pids "$home")
   [ -n "$pids" ] && running="$running $n:$(echo $pids | tr ' ' ',')"
done

# the files the running cores hold open (cache.db, the fake-ip and selection store): the
# install must not rewrite them, so inode and mtime stay
stamps() {
   local n home
   for n in $(instances); do
      [ "$n" = 1 ] && home=/etc/openclash || home="/etc/openclash_$n"
      # busybox has no stat applet: inode from ls -i, mtime from date -r
      [ -f "$home/cache.db" ] && echo " $home/cache.db:$(ls -id "$home/cache.db" | awk '{ print $1 }')/$(date -r "$home/cache.db" +%s)"
   done | tr -d '\n'
}

if [ -z "$running" ]; then
   echo "hot install: no core running, plain install"
   exec opkg install --force-reinstall "$IPK"
fi
echo "hot install: running cores (instance:pid):$running"
stamps_before=$(stamps)
echo "hot install: open files (path:inode/mtime):$stamps_before"

rm -rf "$SAVE"
mkdir -p "$SAVE"
enabled1=0
[ -x /etc/init.d/openclash ] && /etc/init.d/openclash enabled && enabled1=1

if [ -f "$INFO/$PKG.control" ]; then
   for s in prerm postrm prerm-pkg postrm-pkg; do
      [ -f "$INFO/$PKG.$s" ] && cp -p "$INFO/$PKG.$s" "$SAVE/$s.orig"
   done
   # prerm: the backups of the upstream prerm, which uci-defaults of the new package
   # restores, and those of the extra instances; no stop
   cat > "$INFO/$PKG.prerm" <<-'EOF'
	#!/bin/sh
	# replaced by openclash_hot_install.sh: back up, do not stop
	if [ -f "/etc/config/openclash" ] && [ ! -f "/tmp/openclash.bak" ]; then
		cp -f "/etc/config/openclash" "/tmp/openclash.bak" >/dev/null 2>&1
		cp -rf "/etc/openclash" "/tmp/openclash" >/dev/null 2>&1
		cp -rf "/usr/share/openclash/ui" "/tmp/openclash_ui" >/dev/null 2>&1
		cp -rf "/www/luci-static/resources/openclash/pac" "/tmp/pac" >/dev/null 2>&1
	fi
	if [ ! -d "/tmp/openclash_instances.bak" ]; then
		for n in $(ls /etc/config 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$/\1/p'); do
			[ -f "/etc/config/openclash_$n" ] || continue
			mkdir -p "/tmp/openclash_instances.bak/$n"
			cp -f "/etc/config/openclash_$n" "/tmp/openclash_instances.bak/$n/uci"
			[ -d "/etc/openclash_$n" ] && cp -a "/etc/openclash_$n" "/tmp/openclash_instances.bak/$n/home"
			[ -e "/etc/init.d/openclash_$n" ] && "/etc/init.d/openclash_$n" enabled && touch "/tmp/openclash_instances.bak/$n/enabled"
		done
	fi
	exit 0
	EOF
   # postrm: nothing; the upstream one deletes /etc/openclash and /etc/config/openclash
   printf '#!/bin/sh\n# replaced by openclash_hot_install.sh\nexit 0\n' > "$INFO/$PKG.postrm"
   rm -f "$INFO/$PKG.prerm-pkg" "$INFO/$PKG.postrm-pkg"
   chmod 0755 "$INFO/$PKG.prerm" "$INFO/$PKG.postrm"
fi

OC_HOT_INSTALL=1 opkg install --force-reinstall "$IPK" > "$SAVE/opkg.log" 2>&1
rc=$?
cat "$SAVE/opkg.log"

# default_postinst enables the init script on a reinstall; keep the choice of the user
[ "$enabled1" = 0 ] && [ -x /etc/init.d/openclash ] && /etc/init.d/openclash disable >/dev/null 2>&1

after=""
for n in $(instances); do
   [ "$n" = 1 ] && home=/etc/openclash || home="/etc/openclash_$n"
   pids=$(core_pids "$home")
   [ -n "$pids" ] && after="$after $n:$(echo $pids | tr ' ' ',')"
done
echo "hot install: running cores after (instance:pid):$after"
stamps_after=$(stamps)
echo "hot install: open files after (path:inode/mtime):$stamps_after"
[ "$rc" -eq 0 ] || die "opkg failed ($rc), see $SAVE/opkg.log; the original maintainer scripts are in $SAVE"
[ "$running" = "$after" ] || die "the running cores changed:$running ->$after"
# a core writing its cache.db during the install also changes the mtime: check it again then
[ "$stamps_before" = "$stamps_after" ] || die "files the cores hold open changed:$stamps_before ->$stamps_after"
echo "hot install: done, every core kept its pid and its open files"
exit 0
