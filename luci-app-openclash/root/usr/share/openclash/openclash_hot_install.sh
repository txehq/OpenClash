#!/bin/sh
# Hot install (TXE-12019, TXE-13744; docs/multi-instance.md "Hot install"): installs, upgrades or
# rolls back luci-app-openclash from an .ipk on a router that people are using. Every running core
# keeps its process, and no nft rule of any instance is touched, so the connections they carry
# survive.
#
#   sh openclash_hot_install.sh <luci-app-openclash .ipk>
#   sh openclash_hot_install.sh --without-rollback <.ipk>   with less disk space, see "room"
#   sh openclash_hot_install.sh --check <.ipk>   only say whether it would be refused
#   openclash_hot_install.sh --keep | --restore  for the package's own scripts (plain opkg)
#   openclash_hot_install.sh --guard | --boot    for an install that was cut short, see "heal"
#
# A plain "opkg install" runs the maintainer scripts of the installed package first; those of
# upstream 0.48.002 (and of the earlier builds of this fork) stop OpenClash in prerm and
# delete /etc/openclash and /etc/config/openclash in postrm. This script:
#   1. checks the package, the disk, /tmp and the memory. Until here nothing has changed: it
#      refuses with exit code 1;
#   2. copies the settings and the installed version to $KEEP, on the disk;
#   3. replaces the two scripts of the installed package with ones that do nothing, runs opkg with
#      OC_HOT_INSTALL=1, and compares every installed file with the package: opkg itself ignores
#      write errors and reports success;
#   4. puts back the settings and the boot links as they were, each file by rename, and checks them.
# If anything fails after step 2 the installed version is put back, whole, and the exit code is 1. After
# a kill a guard process does that, and after a power cut the next boot.
#
# The running cores keep the code and rules they were started with: the new firewall code
# applies at the next start, restart or firewall reload of each instance.
#
# Run it from a copy outside /usr/share/openclash (opkg replaces that directory), e.g.:
#   tar -xzOf pkg.ipk ./data.tar.gz | tar -xzO ./usr/share/openclash/openclash_hot_install.sh > /tmp/oc-hot.sh
#   sh /tmp/oc-hot.sh pkg.ipk

PKG="luci-app-openclash"
INFO="/usr/lib/opkg/info"
STATUS="/usr/lib/opkg/status"
LOG="/tmp/openclash_hot_install.log"
CONF="/etc/config/openclash"
HOME_DIR="/etc/openclash"
UI="/usr/share/openclash/ui"
DEFAULTS="/etc/uci-defaults/luci-openclash"
# the checksums of the package's files that nothing changes after the install (Makefile)
SUMS="/usr/share/openclash/files.md5"
# the settings and the installed version, while an install runs. It exists under this name only when
# it is complete
KEEP="/etc/openclash.keep"
# the data files and dashboards with --without-rollback: they can be downloaded again
KEEP_TMP="/tmp/openclash_keep_data"
# run by the next boot, first of all uci-defaults, when the power fails during an install
HOOK="/etc/uci-defaults/00_openclash_keep"
# what the preinst keeps when plain opkg replaces stock or v0.48.002_p1, whose postrm deletes everything
LEGACY="/etc/openclash.legacy"
# kB that must stay free. Disk: what uci, opkg's own lists and the cores write meanwhile. /tmp:
# opkg unpacks the control files there, and procd dies, and the router with it, when /tmp is full
# (docs/multi-instance.md). Memory: opkg itself
DISK_SPARE=4096
TMP_SPARE=8192
MEM_SPARE=24576

say() { echo "hot install: $*"; }
die() {
   echo "hot install: $*" >&2
   exit 1
}

free_kb() { df -kP "$1" 2>/dev/null | awk 'END { print $(NF-2) + 0 }'; }
mem_kb() { awk '/^MemAvailable:/ { print $2 }' /proc/meminfo; }
# kb_of [1]: the disk space of the files named on stdin, in kB; files that do not exist count nothing.
# 1: only those without a second link, which deleting them frees
kb_of() { tr '\n' '\0' | xargs -0 ls -lnd 2>/dev/null | awk -v one="$1" '/^-/ && (one == "" || $2 == 1) { n += int(($5 + 4095) / 4096) * 4 } END { print n + 0 }'; }
# on_upper: the files named on stdin, as they are in the writable layer. What is only in the
# firmware's read-only layer frees nothing when it is deleted
on_upper() { if [ -d /overlay/upper ]; then sed 's#^#/overlay/upper#'; else cat; fi; }

sync_file() { fsync "$@" 2>/dev/null || sync; }

# put <from> <to>: never writes into the live file: a copy beside it, synced and compared, then a
# rename. Without space for a copy, a link to the kept file, which needs none
put() {
   cmp -s "$1" "$2" && return 0
   mkdir -p "${2%/*}"
   rm -f "$2.oc_new"
   if cp -p "$1" "$2.oc_new" 2>/dev/null && sync_file "$2.oc_new" && cmp -s "$1" "$2.oc_new"; then :
   else
      rm -f "$2.oc_new"
      ln "$1" "$2.oc_new" 2>/dev/null || return 1
   fi
   mv -f "$2.oc_new" "$2" && cmp -s "$1" "$2"
}
# copy <from> <to>: into $KEEP. Never a hard link: a core writes its geo files and rule providers in
# place, and that would change the kept file too
copy() { mkdir -p "${2%/*}" && cp -p "$1" "$2" 2>/dev/null && cmp -s "$1" "$2"; }
# put_data <from> <to>: put for a file that may be kept in /tmp, from where there are no links
put_data() {
   put "$1" "$2" && return 0
   rm -f "$2"
   cp -p "$1" "$2" 2>/dev/null && cmp -s "$1" "$2"
}

# the boot link, also when its target is gone for the moment
boots() { [ -n "$(find /etc/rc.d -name 'S[0-9]*openclash' 2>/dev/null)" ]; }
settings_ok() { [ -s "$1" ] && grep -q "^config openclash 'config'" "$1"; }

# How far an install got is not guessed from the files: these marks in $KEEP say it. Each is made when
# there is space, as mark.<name>, and set by a rename, which needs none
#   started        opkg may have changed something
#   restored       the user's settings are in place again
#   live           an install has failed and put them back: what is there since is the user's
#   rolling_back   the installed version is being put back: only that, to its end, is right then
MARKS="started restored live rolling_back"
mark() {
   mv -f "$KEEP/mark.$1" "$KEEP/$1" 2>/dev/null || [ -f "$KEEP/$1" ] || : > "$KEEP/$1" 2>/dev/null
   touch "$KEEP/$1" 2>/dev/null
   sync_file "$KEEP/$1"
   [ -f "$KEEP/$1" ]
}

# opkg writes its list of installed packages into the live file, as the last thing it does: a full
# disk or a kill at that moment leaves it cut off, and then opkg can install nothing any more. A whole
# one ends with an empty line, and knows every package of the kept one whose files are still there
status_ok() {
   local p
   [ -s "$STATUS" ] && [ -z "$(tail -n 1 "$STATUS")" ] || return 1
   [ -f "$KEEP/complete" ] && [ -s "$KEEP/opkg-status" ] || return 0
   for p in $(awk '/^Package: / { if (NR == FNR) have[$2] = 1; else if (!($2 in have)) print $2 }' "$STATUS" "$KEEP/opkg-status"); do
      [ -f "$INFO/$p.control" ] && return 1
   done
   return 0
}
repair_status() {
   status_ok || [ ! -f "$KEEP/complete" ] || [ ! -s "$KEEP/opkg-status" ] && return 0
   say "opkg's list of installed packages was cut off, the kept one is put back"
   put "$KEEP/opkg-status" "$STATUS"
}
# rebuild_status: the same without a kept copy, when plain opkg was killed, with any package. What is
# missing is made from the control file that opkg keeps of every installed package, or is the firmware's
# own entry for the same version. Lost are only notes: when it was installed, whether by the user or the
# firmware, and whether it was held back from upgrades
rebuild_status() {
   local p miss new="$STATUS.oc_new"
   miss=$(awk '/^Package: / { if (FILENAME == ARGV[1]) have[$2] = 1; else if (!($2 in have)) print $2 }' "$STATUS" "$INFO"/*.control 2>/dev/null)
   for p in $miss; do [ -f "$INFO/$p.list" ] || miss=$(echo "$miss" | grep -vxF "$p"); done
   [ -s "$STATUS" ] && [ -z "$(tail -n 1 "$STATUS")" ] && [ -z "$miss" ] && return 0
   # the last entry may be half of one
   awk -v RS= -v ORS='\n\n' -v cut="$(tail -n 1 "$STATUS" 2>/dev/null)" 'NR > 1 { print last } { last = $0 } END { if (NR && cut == "") print last }' "$STATUS" > "$new" 2>/dev/null
   miss=$(awk '/^Package: / { if (FILENAME == ARGV[1]) have[$2] = 1; else if (!($2 in have)) print $2 }' "$new" "$INFO"/*.control 2>/dev/null)
   for p in $miss; do
      [ -f "$INFO/$p.list" ] || continue
      [ -f "/rom$STATUS" ] && awk -v RS= -v ORS='\n\n' -v p="$p" -v v="$(sed -n 's/^Version: //p' "$INFO/$p.control")" '$2 == p && $4 == v { print; ok = 1 } END { exit !ok }' "/rom$STATUS" && continue
      grep -E '^(Package|Version|Depends|Provides|Conflicts|Essential|Architecture|ABIVersion):' "$INFO/$p.control"
      echo 'Status: install user installed'
      # its settings files: without them opkg would overwrite them in the next upgrade. Their original
      # checksums are lost; with one that fits nothing opkg takes them as changed, and keeps them
      [ ! -s "$INFO/$p.conffiles" ] || { echo 'Conffiles:'; sed -n "s|^ *\(/[^ ]*\).*| \1 $(printf '%064d' 0)|p" "$INFO/$p.conffiles"; }
      printf 'Installed-Time: %s\n\n' "$(date +%s)"
   done >> "$new"
   if [ -n "$(tail -n 1 "$new")" ] || ! sync_file "$new" || ! opkg_reads "$new" "$miss"; then rm -f "$new"; return 1; fi
   # not under the hands of an opkg that has just begun to write it
   [ -z "$(pidof opkg)" ] && mv -f "$new" "$STATUS" || { rm -f "$new"; return 1; }
   say "opkg's list of installed packages was cut off: $(echo "$miss" | wc -w) entries were made anew ($(echo $miss | cut -c1-200))"
}
# no_opkg: opkg writes its list in place, so half a list may also be one that opkg is writing just now, for
# any package
no_opkg() {
   local i=0
   while pidof opkg >/dev/null; do i=$((i + 1)); [ "$i" -le 60 ] || return 1; sleep 1; done
}
# others_done: somebody may have started opkg for another package just before ours, which then failed on
# opkg's lock. Nothing is judged or put back beside it: as the guard does, until it has ended
others_done() {
   pidof opkg >/dev/null || return 0
   say "another opkg is at work, waiting for its end"
   while pidof opkg >/dev/null; do sleep 1; done
}
# opkg_reads <list> <packages>: each of them is in it, with a version
opkg_reads() {
   local p
   for p in $2; do [ ! -f "$INFO/$p.list" ] || awk -v RS= -v p="$p" '$2 == p && /\nVersion: / && /\nStatus: / { ok = 1 } END { exit !ok }' "$1" || return 1; done
}
# put_status: our package's entry as it was. The rest of the list stays, if it is whole: other packages
# may have been installed since
put_status() {
   [ -s "$KEEP/opkg-status" ] || return 0
   if status_ok && {  awk -v RS= -v ORS='\n\n' -v p="$PKG" '$2 != p' "$STATUS"
                      awk -v RS= -v ORS='\n\n' -v p="$PKG" '$2 == p' "$KEEP/opkg-status"; } > "$KEEP/status.new" 2>/dev/null &&
      [ "$(grep -c '^Package: ' "$KEEP/status.new")" = "$({ grep '^Package: ' "$STATUS"; echo "Package: $PKG"; } | sort -u | wc -l)" ]; then
      put "$KEEP/status.new" "$STATUS"
   else put "$KEEP/opkg-status" "$STATUS"; fi
}

# edited <file> [mark]: changed by someone long after the install was cut short, which itself takes seconds
edited() { [ -s "$1" ] && [ -f "${2:-$KEEP/started}" ] && [ "$(date -r "$1" +%s)" -gt "$(($(date -r "${2:-$KEEP/started}" +%s) + 600))" ]; }
# legacy_stale: the user has changed something long after $LEGACY was made. Never while the settings are
# missing or the package's own, whatever their date: then $LEGACY is the only copy. The preinst (Makefile)
# and the uci-defaults decide it in the same way
legacy_stale() {
   local f
   settings_ok "$CONF" && ! cmp -s "$CONF" /usr/share/openclash/res/default.uci || return 1
   for f in $(find /etc/config/openclash* /etc/openclash/custom /etc/openclash/overwrite /etc/openclash/config /etc/openclash_[1-9]*/custom /etc/openclash_[1-9]*/overwrite /etc/openclash_[1-9]*/config -type f 2>/dev/null | tr ' ' '?'); do
      edited "$f" "$LEGACY/complete" && return 0
   done
   return 1
}
# takes_legacy: refuses a package that cannot put back what an unfinished upgrade has left in $LEGACY, the
# only copy then: stock and v0.48.002_p1 know nothing of it
takes_legacy() {
   [ -f "$LEGACY/complete" ] && [ ! -f "$KEEP/complete" ] && ! legacy_stale || return 0
   tar -xzOf "$IPK" ./data.tar.gz | tar -xzO "./${DEFAULTS#/}" 2>/dev/null | grep -qF "$LEGACY/complete" ||
      die "refused, nothing was changed: $VERSION cannot put back the settings that an unfinished upgrade has left in $LEGACY (instances: $(ls "$LEGACY" | grep '^[1-9][0-9]*$' | sort -n | tr '\n' ' ')). Finish that upgrade first, with this script and its package"
}
# users_own <setting>: what is there now is newer than the kept one; it may have been emptied
users_own() { { [ -f "$KEEP/live" ] && [ -f "$1" ]; } || edited "$1"; }
# changed_since <data file>: the same for a data file, which a failed install may not have put back:
# newer than the mark (opkg gives its files the package's older date)
changed_since() { [ -f "$KEEP/live" ] && [ -s "$1" ] && [ "$1" -nt "$KEEP/live" ]; }
# the router's own settings, which uci replaces with an empty or cut file on a full disk
ROUTER_CONFIGS="firewall dhcp uhttpd ucitrack"
# one that the scripts of stock or v0.48.002_p1 cut off can still be read: a full disk ends a file at a
# whole number of blocks, and then it is shorter than the kept one
config_ok() {
   local n kept="$KEEP/etc/$1"
   [ -s "/etc/config/$1" ] && uci -q show "$1" >/dev/null || return 1
   n=$(wc -c < "/etc/config/$1")
   [ "$((n % 1024))" != 0 ] || [ ! -f "$kept" ] || [ "$n" -ge "$(wc -c < "$kept")" ]
}
# repair_configs: a damaged one is replaced by the kept copy
repair_configs() {
   local f rc=0
   for f in $ROUTER_CONFIGS; do
      [ -f "$KEEP/etc/$f" ] && ! config_ok "$f" || continue
      say "/etc/config/$f was damaged, the kept one is put back"
      put "$KEEP/etc/$f" "/etc/config/$f" || rc=1
   done
   return $rc
}

# recover: $KEEP is replaced by two renames. A run killed between them left the old and the new one
recover() {
   [ -f "$KEEP/complete" ] || [ ! -f "$KEEP.old/complete" ] && return 0
   rm -rf "$KEEP"
   if [ -f "$KEEP.new/complete" ]; then mv "$KEEP.new" "$KEEP"; else mv "$KEEP.old" "$KEEP"; fi
}

# interrupted: an install was cut short. Its files are gone, or its uci-defaults did not finish
interrupted() {
   local f
   [ -f "$DEFAULTS" ] && return 0
   [ -f "$CONF" ] && [ -x /etc/init.d/openclash ] && [ -f "$INFO/$PKG.list" ] || return 0
   for f in $(grep -E '^/(etc/openclash/custom/|usr/share/openclash/[^/]*\.(sh|lua|rb)$)' "$INFO/$PKG.list"); do
      [ -f "$f" ] || return 0
   done
   return 1
}
installed_version() { opkg status "$PKG" 2>/dev/null | sed -n 's/^Version: //p'; }
# opkg writes the version into its list last of all
versions_agree() { [ -n "$(installed_version)" ] && [ "$(installed_version)" = "$(sed -n 's/^Version: //p' "$INFO/$PKG.control" 2>/dev/null)" ]; }
# whole: every file of the installed package is there, and has the package's content, if it has $SUMS. That
# list may be cut off itself: its last line is always the one of this script
whole() {
   local f
   for f in $(grep -v "^$HOME_DIR/\|^$UI/\|^$DEFAULTS\$" "$INFO/$PKG.list" 2>/dev/null); do [ -e "$f" ] || return 1; done
   [ ! -f "$SUMS" ] || { tail -n 1 "$SUMS" | grep -q '  \./usr/share/openclash/openclash_hot_install\.sh$' && (cd / && md5sum -c "$SUMS" >/dev/null 2>&1); }
}

# the package's own files below /etc/openclash, one path relative to it per line: those of the
# installed package and, when there is one, of the package to install
home_files() {
   {  cat "$INFO/$PKG.list" 2>/dev/null
      echo "$NEW_FILES" | awk 'NF { print $2 }'
      [ -d "$KEEP/home" ] && (cd "$KEEP/home" && find . -type f) | sed "s#^\.#$HOME_DIR#"
   } | sed -n "s#^$HOME_DIR/##p" | grep -v '/$' | sort -u
}
# code_files: the installed package's files that are neither below /etc/openclash, nor dashboards, nor
# the settings
code_files() { for f in $(grep -v "^$HOME_DIR/\|^$UI/\|^$CONF\$\|^$DEFAULTS\$" "$INFO/$PKG.list" 2>/dev/null); do [ -f "$f" ] && echo "$f"; done; }
is_setting() { case "$1" in custom/*|overwrite/*) return 0 ;; esac; return 1; }

# replaced: the installed package's scripts are already those of this script
replaced() { grep -q 'replaced by openclash_hot_install.sh' "$INFO/$PKG.prerm" 2>/dev/null; }
# the installed package's own scripts, if opkg did not get as far as removing it
undo_scripts() {
   local f
   [ -f "$INFO/$PKG.control" ] && replaced || return 0
   for f in prerm-pkg postrm-pkg postrm prerm; do
      [ ! -f "$KEEP/info/$PKG.$f" ] || put "$KEEP/info/$PKG.$f" "$INFO/$PKG.$f" || return 1
   done
}

# where the user's copy of a file is: live, in $KEEP (an install that could not be healed), or in /tmp,
# where a killed install of an earlier version left it
pick_source() {
   SOURCE=live
   interrupted || [ -f "$KEEP/complete" ] || return 0
   if [ -f "$KEEP/complete" ]; then
      SOURCE=keep
      # an install that failed has put the settings back: they may have been changed since
      [ -f "$KEEP/live" ] && settings_ok "$CONF" && SOURCE=restored
   elif settings_ok /tmp/openclash.bak && [ ! -L /tmp/openclash ] && ! { settings_ok "$CONF" && edited "$CONF" /tmp/openclash.bak; }; then
      SOURCE=tmp
   fi
}
# src <settings|home/path|ui>: prints the path of the user's copy, or nothing
src() {
   local live kept tmp
   case "$1" in
      settings) live=$CONF kept=$KEEP/settings tmp=/tmp/openclash.bak ;;
      ui) live=$UI kept=$KEEP/data/ui tmp=/tmp/openclash_ui ;;
      *) live=$HOME_DIR/${1#home/} kept=$KEEP/$1 tmp=/tmp/openclash/${1#home/}
         is_setting "${1#home/}" || kept=$KEEP/data/$1 ;;
   esac
   # a failed install has put back the settings, but perhaps not the data
   case "$SOURCE:$kept" in restored:"$KEEP"/data/*) changed_since "$live" || live=$kept ;; esac
   case "$SOURCE" in
      keep) set -- "$kept" ;;
      restored) set -- "$live" "$kept" ;;
      tmp) set -- "$tmp" "$live" ;;
      *) set -- "$live" ;;
   esac
   for live in "$@"; do [ -e "$live" ] && { echo "$live"; return 0; }; done
   return 1
}

# room: what the install needs at its worst moment: the new version beside a copy of the installed one.
# With --without-rollback it makes do without that copy: the data files and dashboards go to /tmp, and an
# install that is cut short has to be run again
room() {
   local f s new kept="" copies=0 data=0 code=0 freed disk_need tmp_need disk tmp mem hint=""
   new=$(echo "$NEW_FILES" | awk 'NF { n += int(($1 + 4095) / 4096) * 4 } END { print n + 0 }')
   if [ "$SOURCE" = keep ]; then
      copies=0; kept=$(home_files | sed "s#^#$HOME_DIR/#")
   else
      copies=$({ src settings; for f in $(home_files); do is_setting "$f" && src "home/$f"; done; ls "$STATUS" /etc/config/firewall /etc/config/dhcp /etc/config/uhttpd /etc/config/ucitrack 2>/dev/null; } | kb_of)
      kept=$({ for f in $(home_files); do is_setting "$f" || src "home/$f"; done; s=$(src ui) && find "$s" -type f; })
      data=$(echo "$kept" | kb_of)
      code=$(code_files | kb_of)
   fi
   # opkg deletes the installed files before it unpacks the new ones. A file with a second link frees nothing
   freed=$(on_upper < "$INFO/$PKG.list" 2>/dev/null | kb_of 1)
   disk=$(free_kb /etc) tmp=$(free_kb /tmp) mem=$(mem_kb)
   disk_need=$((new + copies + data + code - freed + DISK_SPARE)) tmp_need=$TMP_SPARE
   # before opkg deletes anything there is the copy and the installed version
   [ "$disk_need" -lt "$((copies + data + code + DISK_SPARE))" ] && disk_need=$((copies + data + code + DISK_SPARE))
   DATA_AT=disk
   if [ "$disk" -lt "$disk_need" ] && [ "$data" -gt 0 ]; then
      if [ -n "$LESS" ]; then
         DATA_AT=tmp
         disk_need=$((new + copies - freed + DISK_SPARE))
         [ "$disk_need" -lt "$((copies + DISK_SPARE))" ] && disk_need=$((copies + DISK_SPARE))
         tmp_need=$((tmp_need + data))
      else hint=". With --without-rollback it needs less, but an install that is cut short must then be run again"; fi
   fi
   say "space (kB): disk $disk free, $disk_need needed; /tmp $tmp free, $tmp_need needed; memory $mem available, $((MEM_SPARE + tmp_need - TMP_SPARE)) needed"
   [ "$disk" -ge "$disk_need" ] || die "refused, nothing was changed: not enough space on the disk ($disk kB free, $disk_need kB needed)$hint"
   [ "$tmp" -ge "$tmp_need" ] || die "refused, nothing was changed: not enough space in /tmp ($tmp kB free, $tmp_need kB needed)"
   [ "$mem" -ge "$((MEM_SPARE + tmp_need - TMP_SPARE))" ] || die "refused, nothing was changed: not enough memory ($mem kB available, $((MEM_SPARE + tmp_need - TMP_SPARE)) kB needed)"
}

# keep: the settings, the boot link and the installed version, to $KEEP
keep() {
   local f s data
   if [ "$SOURCE" = keep ]; then
      say "going on from an interrupted install, with the settings kept in $KEEP"
      for f in $MARKS; do : > "$KEEP/mark.$f" || return 1; done
      rm -f "$KEEP/restored" "$KEEP/live" "$KEEP/rolling_back"
      [ -L "$KEEP/data" ] && [ ! -d "$KEEP/data" ] &&
         say "WARNING: the router restarted, and the data files and dashboards that had to be kept in /tmp are gone: those of the package are installed, update them in OpenClash"
      # the router's own settings may have been changed since: only a damaged file is the kept one.
      # The package's scripts must not go on from a damaged one
      repair_configs || return 1
      for f in $ROUTER_CONFIGS; do
         config_ok "$f" && { put "/etc/config/$f" "$KEEP/etc/$f" || return 1; }
      done
      return 0
   fi
   [ "$SOURCE" = tmp ] && say "the settings that an earlier install or removal left in /tmp are used"
   rm -rf "$KEEP.new" && mkdir -m 700 "$KEEP.new" || return 1
   for f in $MARKS; do : > "$KEEP.new/mark.$f" || return 1; done
   if s=$(src settings); then cp -p "$s" "$KEEP.new/settings" && cmp -s "$s" "$KEEP.new/settings" || return 1; fi
   # uci replaces these with an empty file when it commits them on a full disk
   mkdir "$KEEP.new/etc" || return 1
   for f in $ROUTER_CONFIGS; do
      [ -s "/etc/config/$f" ] || continue
      cp -p "/etc/config/$f" "$KEEP.new/etc/$f" && cmp -s "/etc/config/$f" "$KEEP.new/etc/$f" || return 1
   done
   if status_ok; then
      cp -p "$STATUS" "$KEEP.new/opkg-status" && cmp -s "$STATUS" "$KEEP.new/opkg-status" || return 1
      # plain opkg --force-reinstall has noted the removal already
      sed -i "/^Package: $PKG\$/,/^\$/s/^Status: deinstall /Status: install /" "$KEEP.new/opkg-status" &&
         [ "$(wc -l < "$STATUS")" = "$(wc -l < "$KEEP.new/opkg-status")" ] || return 1
   fi
   data="$KEEP.new/data"
   rm -rf "$KEEP_TMP.new"
   [ "$DATA_AT" = tmp ] && data="$KEEP_TMP.new"
   mkdir -m 700 "$data" || return 1
   for f in $(home_files); do
      s=$(src "home/$f") || continue
      if is_setting "$f"; then copy "$s" "$KEEP.new/home/$f" || return 1
      else copy "$s" "$data/home/$f" || return 1; fi
   done
   if s=$(src ui) && { [ -d "$s/metacubexd" ] || [ -d "$s/zashboard" ] || [ -d "$s/yacd" ] || [ -d "$s/dashboard" ]; }; then
      mkdir -p "$data/ui" && cp -a "$s/." "$data/ui/" && [ "$(tree_sum "$s")" = "$(tree_sum "$data/ui")" ] || return 1
   fi
   # what opkg knows of the installed version
   mkdir "$KEEP.new/info" || return 1
   for s in "$INFO/$PKG".*; do
      f=${s##*/}
      replaced && case "$f" in *prerm*|*postrm*) continue ;; esac
      if [ -f "$s" ]; then cp -p "$s" "$KEEP.new/info/$f" || return 1; fi
   done
   if replaced; then
      for s in "$KEEP/info/$PKG".*rm*; do if [ -f "$s" ]; then cp -p "$s" "$KEEP.new/info/" || return 1; fi; done
   fi
   # and its files: with them roll_back can put the whole version back
   if [ "$DATA_AT" = disk ] && [ "$SOURCE" = live ] && [ -f "$INFO/$PKG.list" ] && ! replaced; then
      for f in $(code_files); do copy "$f" "$KEEP.new/files$f" || return 1; done
   fi
   # for the next boot
   cp -p "$0" "$KEEP.new/hot_install.sh" && cmp -s "$0" "$KEEP.new/hot_install.sh" || return 1
   # an install that was cut short may have taken the boot link away: then the switch in the
   # settings says what the user wants
   if boots || { [ "$SOURCE" = tmp ] && [ "$(uci -q -c "$KEEP.new" get settings.config.enable)" = 1 ]; } || { [ "$SOURCE" = restored ] && [ -f "$KEEP/boots" ]; }; then
      : > "$KEEP.new/boots" || return 1
   fi
   if [ "$DATA_AT" = tmp ]; then
      rm -rf "$KEEP_TMP"
      mv "$KEEP_TMP.new" "$KEEP_TMP" && ln -s "$KEEP_TMP" "$KEEP.new/data" || return 1
   fi
   echo "$PKG" > "$KEEP.new/complete" && [ -s "$KEEP.new/complete" ] || return 1
   sync
   rm -rf "$KEEP.old"
   if [ -e "$KEEP" ]; then mv "$KEEP" "$KEEP.old" || return 1; fi
   mv "$KEEP.new" "$KEEP" || return 1
   sync
   rm -f "$KEEP.old/complete"
   rm -rf "$KEEP.old"
}

tree_sum() { (cd "$1" 2>/dev/null && find . -type f | sort | tr '\n' '\0' | xargs -0 md5sum) | md5sum; }

# restore [failed|all]: everything in $KEEP back to where it was; what is already right is not written,
# and what the user has changed since stays. all: the data too, whatever the new package brought.
# failed: only the settings decide whether it succeeded
restore() {
   local f rc=0 drc=0
   [ -f "$KEEP/complete" ] || return 0
   # copies that a killed run was writing
   find "$HOME_DIR" /etc/config "$INFO" "$STATUS.oc_new" -name '*.oc_new' -type f -exec rm -f {} + 2>/dev/null
   if [ -f "$KEEP/settings" ] && ! { users_own "$CONF" && settings_ok "$CONF"; }; then put "$KEEP/settings" "$CONF" || rc=1; fi
   if [ -d "$KEEP/home" ]; then
      for f in $(cd "$KEEP/home" && find . -type f); do
         users_own "$HOME_DIR/${f#./}" || put "$KEEP/home/$f" "$HOME_DIR/${f#./}" || rc=1
      done
   fi
   # the data: what the user has downloaded stays, unless the package brings a newer one, or the
   # list has the format of the other firewall
   if [ -d "$KEEP/data/home" ]; then
      for f in $(cd "$KEEP/data/home" && find . -type f); do
         f=${f#./}
         changed_since "$HOME_DIR/$f" && continue
         [ "$1" = all ] || case "$f" in
            rule_provider/oc-cn-domain.mrs) [ -s "$HOME_DIR/$f" ] && continue ;;
            GeoSite.dat) [ -s "$HOME_DIR/$f" ] && [ "$HOME_DIR/$f" -nt "$KEEP/data/home/$f" ] && [ -z "$1" ] && continue ;;
            china_ip*_route.ipset)
               if command -v fw4 >/dev/null; then grep -q '^define china_ip' "$KEEP/data/home/$f" || continue
               else grep -q '^create china_ip' "$KEEP/data/home/$f" || continue; fi ;;
         esac
         put_data "$KEEP/data/home/$f" "$HOME_DIR/$f" || drc=1
      done
   fi
   if [ -d "$KEEP/data/ui" ] && [ "$(tree_sum "$KEEP/data/ui")" != "$(tree_sum "$UI")" ]; then
      rm -rf "$UI.oc_new" "$UI.oc_old"
      mkdir -p "$UI.oc_new"
      if cp -al "$KEEP/data/ui/." "$UI.oc_new/" 2>/dev/null; then
         [ -e "$UI" ] && mv "$UI" "$UI.oc_old"
         mv "$UI.oc_new" "$UI" || drc=1
      elif [ "$1" = all ] && [ ! -L "$KEEP/data" ]; then
         # no space even for directories: the kept ones themselves, $KEEP is not needed after this
         rm -rf "$UI.oc_new" "$UI"
         mv "$KEEP/data/ui" "$UI" || drc=1
      else
         rm -rf "$UI.oc_new" "$UI"
         mkdir -p "$UI" && cp -a "$KEEP/data/ui/." "$UI/" 2>/dev/null || drc=1
      fi
      rm -rf "$UI.oc_new" "$UI.oc_old"
   fi
   [ "$1" = failed ] || [ "$drc" = 0 ] || rc=1
   # a first install keeps the link that the package made
   if [ -x /etc/init.d/openclash ] && [ -f "$KEEP/settings" ]; then
      if [ -f "$KEEP/boots" ]; then boots && /etc/init.d/openclash enabled || /etc/init.d/openclash enable >/dev/null 2>&1
      elif boots; then /etc/init.d/openclash disable >/dev/null 2>&1; fi
      if [ -f "$KEEP/boots" ]; then /etc/init.d/openclash enabled || rc=1; fi
   fi
   sync
   [ "$rc" = 0 ] || return 1
   [ -z "$1" ] || mark live
   mark restored
}

# An install that is cut short puts the installed version back without anyone's help. A kill: the guard, a
# process of its own, waits for the end of the install. A power cut: the next boot runs $HOOK, before
# OpenClash starts. Both, and every new run, call "heal", under the lock: then whatever $KEEP holds is of
# an install that is over.

# heal: 0 when no install is pending any more, and $KEEP is gone
heal() {
   recover
   settled || { roll_back && forget; } || return 1
   # an install that was killed together with its guard has left them paused
   watchdogs CONT
}
# settled: nothing has to be rolled back
settled() {
   local now
   if [ ! -f "$KEEP/complete" ]; then forget
   elif [ -f "$KEEP/rolling_back" ]; then return 1
   elif [ ! -f "$KEEP/started" ]; then undo_scripts && repair_status && forget
   elif interrupted || ! status_ok || ! versions_agree || ! whole; then return 1
   # the new version is complete, or someone has repaired the router by hand
   elif [ -f "$KEEP/restored" ] || { settings_ok "$CONF" && edited "$CONF"; }; then repair_configs && undo_scripts && forget
   # plain opkg has installed a version that knows nothing of $KEEP, such as stock, and its uci-defaults ran
   # to the end: that is what the user wanted. Without $SUMS a file that the full disk cut off is not seen
   elif [ -f "$KEEP/plain" ] && [ ! -f "$SUMS" ] && [ "$(free_kb /etc)" -ge 1024 ]; then
      now=$(md5sum < "$CONF" 2>/dev/null)
      repair_configs && restore || return 1
      # --force-reinstall: until now the package's own settings were there, and with those it does not start
      [ "$now" = "$(md5sum < "$CONF")" ] || START=1
      forget
   else return 1; fi
}

# roll_back: the version that was installed, whole: its files, the settings, and what opkg knows of it.
# It goes on without free space, with links to the kept files, and can be cut off and run again
roll_back() {
   local f
   [ -f "$KEEP/complete" ] && [ -d "$KEEP/files" ] && [ -s "$KEEP/info/$PKG.list" ] || return 1
   say "the version that was installed is put back"
   START=1
   mark rolling_back || return 1
   { cat "$KEEP/new_files" "$INFO/$PKG.list" 2>/dev/null; } | grep -v "^$HOME_DIR/\|^$UI/\|^$CONF\$" | sort -u | while read -r f; do
      [ -f "$f" ] && ! grep -qxF "$f" "$KEEP/info/$PKG.list" && rm -f "$f"
   done
   (cd "$KEEP/files" && find . -type f) | while read -r f; do put_data "$KEEP/files/$f" "${f#.}" || exit 1; done || return 1
   rm -f "$DEFAULTS"
   repair_configs && restore all || return 1
   for f in "$KEEP/info/$PKG".*; do put "$f" "$INFO/${f##*/}" || return 1; done
   for f in "$INFO/$PKG".*; do [ -f "$KEEP/info/${f##*/}" ] || rm -f "$f"; done
   put_status || return 1
   sync
}

# a process is its pid and its start time: a pid is used again
started_at() { sed 's/^.*) //' "/proc/$1/stat" 2>/dev/null | awk '{ print $20 }'; }
# a prerm or postrm of ours that runs, also one whose opkg was killed: it goes on alone, stops OpenClash, takes
# the boot link away and looks at $KEEP
removing() { pgrep -f "$INFO/$PKG\.(prerm|postrm)" >/dev/null; }
guard() { # <pid> <its start time> [plain]
   local i=0
   while { [ -n "$2" ] && [ "$(started_at "$1")" = "$2" ]; } || pidof opkg >/dev/null; do sleep 1; done
   while removing && [ "$i" -lt 120 ]; do sleep 1; i=$((i + 1)); done
   # in plain mode it has the lock from --keep
   [ -n "$3" ] || until lock; do :; done
   until heal_or_settings; do flock -u 9; sleep 30; flock 9; done
   watchdogs CONT
   # plain opkg had stopped it
   [ -z "$3" ] || [ -z "$START" ] || { /etc/init.d/openclash enabled && /etc/init.d/openclash start 9>&-; }
}
# without the kept version (--without-rollback) the settings, and $KEEP stays for the next run. Where not
# even they can be put back, the package's default settings are in place: then the watchdogs stay paused,
# and the guard tries again until there is space
heal_or_settings() { heal || { [ ! -d "$KEEP/files" ] && restore failed; }; }
# watch_over: starts both, before "keep" writes anything. The braces: a hook that was cut off is a syntax
# error and does nothing. It stays for the next boot as long as it has not succeeded
watch_over() { # <pid> [plain]
   local hook own
   hook=$(umask 077; mktemp /tmp/openclash_hook.XXXXXX) || return 1
   cat > "$hook" <<EOF
# put there by openclash_hot_install.sh: see "heal" in it
{
r=0
for d in $KEEP $KEEP.new $KEEP.old; do
   if [ -f "\$d/complete" ] && [ -f "\$d/hot_install.sh" ]; then sh "\$d/hot_install.sh" --boot || r=1; break; fi
done
[ -n "\$(ls $KEEP/complete $KEEP.new/complete $KEEP.old/complete 2>/dev/null)" ] || rm -rf $KEEP $KEEP.new $KEEP.old
[ "\$r" = 0 ]
}
EOF
   put "$hook" "$HOOK" || { rm -f "$hook" "$HOOK"; return 1; }
   rm -f "$hook"
   sync
   # OpenWrt 22.03 and 23.05 have no setsid: there it only ignores the end of the ssh session
   own=$(command -v setsid)
   if [ -n "$2" ]; then (trap '' HUP; exec $own sh "$0" --guard "$1" "$(started_at "$1")" plain) </dev/null >/dev/null 2>&1 &
   else (trap '' HUP; exec $own sh "$0" --guard "$1" "$(started_at "$1")") </dev/null >/dev/null 2>&1 9>&- & fi
}
after_boot() {
   local links=1
   lock || return 1
   boots || links=0
   heal || { [ -d "$KEEP/files" ] || restore failed; return 1; }
   # the boot has read the list of links already
   [ "$links" = 1 ] || { boots && (sleep 20; /etc/init.d/openclash start) </dev/null >/dev/null 2>&1 9>&- & }
   return 0
}

# lock: one install at a time; the guard of a killed one needs a moment. Everything that changes $KEEP
# holds it, but for the new package's uci-defaults: that runs within an install that does
lock() {
   local i=0
   [ -z "$LOCKED" ] || return 0
   mkdir -p /var/lock
   exec 9>/var/lock/openclash_hot_install.lock
   until flock -n 9; do i=$((i + 1)); [ "$i" -le 60 ] || return 1; sleep 1; done
   LOCKED=1
}

# forget: the install is complete. The mark goes first, so that what is left is never half of it
forget() {
   [ -L /tmp/openclash ] && rm -rf /tmp/openclash /tmp/openclash.bak /tmp/openclash_instances.bak
   sync
   rm -f "$KEEP.old/complete" "$KEEP/complete"
   rm -rf "$KEEP" "$KEEP.old" "$KEEP.new" "$KEEP_TMP" "$KEEP_TMP.new"
   rm -f "$HOOK"
}

# wrong_files: the package's files that are not on the disk as the package has them. A file the user
# has a copy of may also be that copy, and uci-defaults rewrites the China lists
wrong_files() {
   local f rel
   [ -f "$DEFAULTS" ] && echo "$DEFAULTS"
   [ ! -f "$SUMS" ] || (cd / && md5sum -c "$SUMS" 2>/dev/null) | sed -n 's#^\./\(.*\): FAILED.*#/\1#p'
   echo "$NEW_FILES" | awk 'NF { print $2 }' | tr '\n' '\0' | xargs -0 ls -lnd 2>/dev/null | awk '{ print $5, $9 }' > "$LOG.have"
   echo "$NEW_FILES" | awk -v have="$LOG.have" 'BEGIN { while ((getline l < have) > 0) { split(l, x, " "); size[x[2]] = x[1] } }
      NF && size[$2] != $1 { print $2 }' | while read -r f; do
      rel=${f#"$HOME_DIR"/}
      case "$f" in
         "$DEFAULTS"|"$CONF") continue ;;
         "$UI"/*) [ -d "$KEEP/data/ui" ] && continue ;;
         "$HOME_DIR"/china_ip*) [ -s "$f" ] && continue ;;
         "$HOME_DIR"/*) cmp -s "$f" "$KEEP/home/$rel" || cmp -s "$f" "$KEEP/data/home/$rel" && continue ;;
      esac
      echo "$f"
   done
   rm -f "$LOG.have"
}

# the cores that run now, per instance: comm "clash", started with -d <home of the instance>
core_pids() {
   local p args
   for p in $(pidof clash); do
      args=$(tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null)
      case "$args" in *" -d $1 -f "*) echo "$p" ;; esac
   done
}
# instance 1 and every instance with a UCI file, whatever its number
instances() {
   echo 1
   ls /etc/config 2>/dev/null | sed -n 's/^openclash_\([1-9][0-9]*\)$/\1/p' | sort -n
}
home_of() { if [ "$1" = 1 ]; then echo /etc/openclash; else echo "/etc/openclash_$1"; fi; }
running() {
   local n pids
   for n in $(instances); do
      pids=$(core_pids "$(home_of "$n")")
      [ -n "$pids" ] && printf ' %s:%s' "$n" "$(echo $pids | tr ' ' ',')"
   done
}
# the files the running cores hold open (cache.db, the fake-ip and selection store): the install
# must not replace them. A core may write its own meanwhile, so the inode counts, not the time
stamps() {
   local n f
   for n in $(instances); do
      f="$(home_of "$n")/cache.db"
      [ -f "$f" ] && printf ' %s:%s' "$f" "$(ls -id "$f" | awk '{ print $1 }')"
   done
}

# Between opkg's new files and the user's copies the package's default settings are in place. An
# instance's watchdog that wakes up then (every 60 s) acts on them: it makes Clash the DNS server of
# the whole router. So it is paused; after a kill the guard wakes it, once the settings are back
watchdogs() { local p; p=$(pidof openclash_watchdog.sh); [ -z "$p" ] || kill "-$1" $p 2>/dev/null; return 0; }

read_package() {
   local control
   [ -n "$IPK" ] && [ -f "$IPK" ] || die "usage: $0 [--check|--without-rollback] <$PKG .ipk>"
   command -v opkg >/dev/null 2>&1 || die "needs opkg (apk based releases are not supported)"
   control=$(tar -xzOf "$IPK" ./control.tar.gz 2>/dev/null | tar -xzO ./control 2>/dev/null)
   [ "$(echo "$control" | sed -n 's/^Package: //p')" = "$PKG" ] || die "refused, nothing was changed: $IPK is not a $PKG package"
   VERSION=$(echo "$control" | sed -n 's/^Version: //p')
   # a package that was cut short has no readable end
   tar -xzOf "$IPK" ./data.tar.gz 2>/dev/null | gzip -t 2>/dev/null || die "refused, nothing was changed: $IPK is damaged"
   # "<size> <path>" of every file
   NEW_FILES=$(tar -xzOf "$IPK" ./data.tar.gz | tar -tvz | awk '/^-/ { f = $6; sub(/^\./, "", f); print $3, f }')
   echo "$NEW_FILES" | grep -q ' /etc/init.d/openclash$' || die "refused, nothing was changed: $IPK is damaged"
}

noaction() {
   local out
   out=$(opkg install --noaction --force-downgrade --force-reinstall "$IPK" 2>&1) || die "refused, nothing was changed: opkg cannot install it: $(echo "$out" | tail -n 5 | tr '\n' ' ')"
}
check() {
   local n
   read_package
   lock || die "refused, nothing was changed: another install is running"
   takes_legacy
   case "$NEW_FILES" in *" /usr/share/openclash/openclash_instance.sh"*) ;; *)
      n=$(instances | sed 1d | tr '\n' ' ')
      [ -z "$n" ] || die "refused, nothing was changed: $VERSION knows only one instance, remove the others first (openclash_instance.sh remove <n>): $n" ;;
   esac
   # v0.48.002_p1 takes the instances from 10 up for instance 1
   n=$(instances | awk '$1 > 9' | tr '\n' ' ')
   [ -z "$n" ] || tar -xzOf "$IPK" ./data.tar.gz | tar -xzO ./usr/share/openclash/instance.sh 2>/dev/null | grep -q '^oc_instance_valid()' ||
      die "refused, nothing was changed: $VERSION knows only the instances 1 to 9, remove the others first (openclash_instance.sh remove <n>): $n"
   no_opkg || die "refused, nothing was changed: opkg is at work"
   # an earlier install that was cut short comes to its end first
   recover
   [ ! -f "$KEEP/complete" ] || heal || say "an earlier install was cut short, and the version from before it cannot be put back"
   pick_source
   room
   repair_status || die "refused: opkg's list of installed packages is cut off and could not be put back, its copy is $KEEP/opkg-status"
   rebuild_status || die "refused: opkg's list of installed packages, $STATUS, is cut off and could not be made anew"
   noaction
}

# finish_legacy: plain opkg was cut short while it replaced stock or v0.48.002_p1. What runs, if anything,
# may run with half of the settings. $LEGACY has all: the new package's uci-defaults puts them back
finish_legacy() {
   local new disk rc
   takes_legacy
   say "an install with plain opkg was cut short: it is finished, with the settings kept in $LEGACY"
   new=$(echo "$NEW_FILES" | awk 'NF { n += int(($1 + 4095) / 4096) * 4 } END { print n + 0 }') disk=$(free_kb /etc)
   [ "$disk" -ge "$((new + DISK_SPARE))" ] || die "refused, nothing was changed: not enough space on the disk ($disk kB free, $((new + DISK_SPARE)) kB needed)"
   no_opkg || die "refused, nothing was changed: opkg is at work"
   rebuild_status || die "refused: opkg's list of installed packages, $STATUS, is cut off and could not be made anew"
   noaction
   opkg install --force-downgrade --force-reinstall "$IPK" > "$LOG" 2>&1 9>&-
   rc=$?
   cat "$LOG"
   others_done
   # opkg may have been killed while it wrote its list, also just between two packages
   rebuild_status || die "FAILED: opkg's list of installed packages, $STATUS, is cut off and could not be made anew (opkg: $rc, see $LOG): free some space and run this again"
   interrupted || ! whole || [ -e "$LEGACY" ] || [ "$(installed_version)" != "$VERSION" ] || { say "done, OpenClash was started anew"; exit 0; }
   die "FAILED (opkg: $rc, see $LOG). The settings are in $LEGACY: free some space and run this again"
}

# starting: a service script of an instance is at work, or the boot has not come to its end
starting() { pgrep -f '/etc/rc\.common /etc/(init\.d/openclash(_[0-9]+)? (boot|start|stop|restart|reload)|rc\.d/S)' >/dev/null; }
# still: waits for that, up to 90 s, and not longer: something else may hang in the boot
still() {
   local i=0 quiet=0
   starting || return 0
   say "waiting until OpenClash and the boot have finished starting"
   while [ "$quiet" -lt 2 ] && [ "$i" -lt 90 ]; do
      sleep 1; i=$((i + 1))
      if starting; then quiet=0; else quiet=$((quiet + 1)); fi
   done
   [ "$quiet" = 2 ] || say "they have not after $i s, going on"
}
install() {
   local before after files_before files_after rc wrong f hint="free some space"
   trap '' HUP # the ssh session it was started from may end
   read_package
   lock || die "refused, nothing was changed: another install is running"
   if [ -f "$LEGACY/complete" ]; then
      # settings written long after that are the user's. Aside, not deleted: OpenClash itself may have
      # written them. Otherwise the setup has not ended, even when its script is gone: after a power cut
      # that may have been an empty file, which the boot ran and deleted
      if [ -f "$KEEP/complete" ] || legacy_stale; then
         say "the settings are newer than those kept by an unfinished upgrade, which are now in $LEGACY.old"
         rm -rf "$LEGACY.old" && mv "$LEGACY" "$LEGACY.old"
      else finish_legacy; fi
   fi
   check
   # just after a boot OpenClash may be about to start: the package would start a second core beside that one
   still
   before=$(running) files_before=$(stamps)
   say "running cores (instance:pid):${before:- none}"
   say "open files (path:inode):${files_before:- none}"
   watch_over $$ || die "refused, nothing was changed: $HOOK could not be written"
   keep || { rm -rf "$KEEP.new" "$KEEP_TMP.new"; die "refused, nothing was changed: the settings could not be copied to $KEEP"; }

   trap '' INT TERM
   echo "$NEW_FILES" | awk 'NF { print $2 }' >> "$KEEP/new_files"
   trap 'watchdogs CONT' EXIT
   watchdogs STOP
   if [ -f "$INFO/$PKG.control" ]; then
      for f in prerm postrm; do
         printf '#!/bin/sh\n# replaced by openclash_hot_install.sh\nexit 0\n' > "$INFO/$PKG.$f.oc_new" && chmod 0755 "$INFO/$PKG.$f.oc_new" && mv -f "$INFO/$PKG.$f.oc_new" "$INFO/$PKG.$f" || {
            undo_scripts && forget; die "the package's scripts could not be replaced, nothing was installed"; }
      done
      rm -f "$INFO/$PKG.prerm-pkg" "$INFO/$PKG.postrm-pkg"
   fi
   # an earlier version's preinst copies whole homes to /tmp, and its uci-defaults copies them back
   # over the files the cores hold open, unless it finds a copy: the settings and nothing else
   rm -rf /tmp/openclash.bak /tmp/openclash /tmp/openclash_ui /tmp/openclash_instances.bak
   if [ -f "$KEEP/settings" ]; then
      cp -p "$KEEP/settings" /tmp/openclash.bak
      mkdir -p "$KEEP/home"
      ln -s "$KEEP/home" /tmp/openclash
      mkdir /tmp/openclash_instances.bak
   fi

   mark started || { undo_scripts && forget; die "$KEEP could not be written, nothing was installed"; }
   OC_HOT_INSTALL=1 opkg install --force-downgrade --force-reinstall "$IPK" > "$LOG" 2>&1 9>&-
   rc=$?
   cat "$LOG"
   others_done
   grep -qs "Could not lock" "$LOG" && hint="another opkg was at work"
   rm -rf /tmp/openclash_ui /tmp/openclash_instances.bak

   wrong=$(wrong_files)
   for f in $ROUTER_CONFIGS; do [ ! -f "$KEEP/etc/$f" ] || config_ok "$f" || wrong="$wrong /etc/config/$f"; done
   if [ "$rc" != 0 ] || [ -n "$wrong" ] || ! status_ok || [ "$(installed_version)" != "$VERSION" ]; then
      [ -n "$wrong" ] && say "not installed as the package has them, such as: $(echo "$wrong" | head -n 3 | tr '\n' ' ')"
      if roll_back; then
         forget
         die "FAILED (opkg: $rc, see $LOG). The version that was installed is back, with its settings: $hint, run this again"
      fi
      undo_scripts
      repair_status || say "opkg's list of installed packages could not be put back, its copy is $KEEP/opkg-status"
      for f in $ROUTER_CONFIGS; do
         [ -f "$KEEP/etc/$f" ] && { put "$KEEP/etc/$f" "/etc/config/$f" || say "/etc/config/$f could not be put back, its copy is $KEEP/etc/$f"; }
      done
      restore failed || { trap - EXIT; die "FAILED, and the settings could not be put back: they are in $KEEP, and OpenClash's watchdogs are paused. Free some space: it is tried again every 30 s"; }
      die "FAILED (opkg: $rc, see $LOG). The settings are as before, but files of the package are missing: free some space and run this again, before the next reboot"
   fi
   restore || { trap - EXIT; die "FAILED: the package is installed, but the settings could not all be put back: they are in $KEEP, and OpenClash's watchdogs are paused. Free some space: the version from before is put back then"; }

   after=$(running) files_after=$(stamps)
   say "running cores after (instance:pid):${after:- none}"
   say "open files after (path:inode):${files_after:- none}"
   forget
   if [ -n "$before" ]; then
      [ "$before" = "$after" ] || die "$VERSION is installed, but the running cores changed:$before ->$after"
      [ "$files_before" = "$files_after" ] || die "$VERSION is installed, but files the cores hold open were replaced:$files_before ->$files_after"
      say "done, every core kept its pid and its open files"
   else
      say "done, no core was running"
   fi
}

LESS="" START="" LOCKED=""
case "$1" in
   --check) IPK=$2; check; say "$VERSION can be installed" ;;
   # plain opkg, prerm of the installed package: refuse the upgrade or keep the settings. The guard it
   # starts holds the lock until opkg has ended
   --keep) NEW_FILES=""
      lock || die "refused, nothing was changed: another install is running"
      recover
      [ ! -f "$KEEP/complete" ] || heal || die "refused, nothing was changed: an earlier install was cut short, finish it with openclash_hot_install.sh"
      pick_source; room; p=$(pidof opkg | awk '{ print $1 }')
      # plain: for the preinst of the new package
      watch_over "${p:-$$}" plain && keep && : > "$KEEP/plain" && mark started || exit 1 ;;
   --guard) guard "$2" "$3" "$4" ;;
   --boot) after_boot ;;
   # plain opkg, uci-defaults of the new package. opkg writes its list of packages after that: the guard
   # removes $KEEP when it has ended, and this does if the guard is gone
   --restore) recover; restore || exit 1
      [ "$OC_HOT_INSTALL" = 1 ] || (while pidof opkg >/dev/null; do sleep 1; done; lock && heal) </dev/null >/dev/null 2>&1 & ;;
   *) case "$0" in /usr/share/openclash/*) die "run a copy outside /usr/share/openclash, see the header of this script" ;; esac
      [ "$1" = --without-rollback ] && { LESS=1; shift; }
      IPK=$1; install ;;
esac
