#!/bin/sh
# Hot install (TXE-12019, TXE-13744; docs/multi-instance.md "Hot install"): installs, upgrades or
# rolls back luci-app-openclash from an .ipk on a router that people are using. Every running core
# keeps its process, and no nft rule of any instance is touched, so the connections they carry
# survive.
#
#   sh openclash_hot_install.sh <luci-app-openclash .ipk>
#   sh openclash_hot_install.sh --check <.ipk>   only say whether it would be refused
#   openclash_hot_install.sh --keep | --restore  for the package's own scripts (plain opkg)
#
# A plain "opkg install" runs the maintainer scripts of the installed package first; those of
# upstream 0.48.002 (and of the earlier builds of this fork) stop OpenClash in prerm and
# delete /etc/openclash and /etc/config/openclash in postrm. This script:
#   1. checks the package, the disk, /tmp and the memory. Until here nothing has changed: it
#      refuses with exit code 1;
#   2. copies the settings to $KEEP, on the disk, so that a power cut does not lose them;
#   3. replaces the two scripts of the installed package with ones that do nothing, runs opkg with
#      OC_HOT_INSTALL=1, and compares every installed file with the package: opkg itself ignores
#      write errors and reports success;
#   4. puts back the settings and the boot links as they were, each file by rename, and checks them.
# If anything fails after step 2 the settings are put back and the exit code is 1. If it is killed,
# run it again: it goes on from $KEEP, not from what the killed run left.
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
# what an interrupted run goes on from. It exists under this name only when it is complete
KEEP="/etc/openclash.keep"
# the data files and dashboards, when the disk has no room for them: they can be downloaded again
KEEP_TMP="/tmp/openclash_keep_data"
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
# kb_of: the disk space of the files named on stdin, in kB; files that do not exist count nothing
kb_of() { tr '\n' '\0' | xargs -0 ls -lnd 2>/dev/null | awk '/^-/ { n += int(($5 + 4095) / 4096) * 4 } END { print n + 0 }'; }
# on_upper: the files named on stdin, as they are in the writable layer. What is only in the
# firmware's read-only layer frees nothing when it is deleted, and a link to it is a copy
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
# link <from> <to>: a hard link, or a copy where there can be none
link() {
   mkdir -p "${2%/*}"
   ln "$1" "$2" 2>/dev/null || { cp -p "$1" "$2" 2>/dev/null && cmp -s "$1" "$2"; }
}
# put_data <from> <to>: the same as put for a data file: no space for a second copy of it is needed
put_data() {
   cmp -s "$1" "$2" && return 0
   mkdir -p "${2%/*}"
   rm -f "$2.oc_new"
   if ln "$1" "$2.oc_new" 2>/dev/null; then mv -f "$2.oc_new" "$2"
   else rm -f "$2"; cp -p "$1" "$2" 2>/dev/null; fi
   cmp -s "$1" "$2"
}

# the boot link, also when its target is gone for the moment
boots() { [ -n "$(find /etc/rc.d -name 'S[0-9]*openclash' 2>/dev/null)" ]; }
settings_ok() { [ -s "$1" ] && grep -q "^config openclash 'config'" "$1"; }

# opkg writes its list of installed packages into the live file, as the last thing it does: a full
# disk or a kill at that moment leaves it cut off, and then opkg can install nothing any more. Every
# entry of a whole one ends with an empty line
status_ok() { [ -s "$STATUS" ] && [ -z "$(tail -n 1 "$STATUS")" ]; }
repair_status() {
   status_ok || [ ! -f "$KEEP/complete" ] || [ ! -s "$KEEP/opkg-status" ] && return 0
   say "opkg's list of installed packages was cut off, the kept one is put back"
   put "$KEEP/opkg-status" "$STATUS"
}

# changed_since <file>: a failed install has put the settings back, and after that the user changed
# this file (opkg gives its files the package's older date)
changed_since() { [ -f "$KEEP/restored" ] && [ -s "$1" ] && [ "$1" -nt "$KEEP/restored" ]; }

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

# the package's own files below /etc/openclash, one path relative to it per line: those of the
# installed package and, when there is one, of the package to install
home_files() {
   {  cat "$INFO/$PKG.list" 2>/dev/null
      echo "$NEW_FILES" | awk 'NF { print $2 }'
      [ -d "$KEEP/home" ] && (cd "$KEEP/home" && find . -type f) | sed "s#^\.#$HOME_DIR#"
   } | sed -n "s#^$HOME_DIR/##p" | grep -v '/$' | sort -u
}
is_setting() { case "$1" in custom/*|overwrite/*) return 0 ;; esac; return 1; }

# replaced: the installed package's scripts are already those of this script
replaced() { grep -q 'replaced by openclash_hot_install.sh' "$INFO/$PKG.prerm" 2>/dev/null; }

# where the user's copy of a file is: live, in $KEEP, or in /tmp, where a killed install of an
# earlier version left it
pick_source() {
   SOURCE=live
   interrupted || return 0
   if [ -f "$KEEP/complete" ]; then
      SOURCE=keep
      # an install that failed has put the settings back: they may have been changed since
      [ -f "$KEEP/restored" ] && settings_ok "$CONF" && SOURCE=restored
   elif settings_ok /tmp/openclash.bak && [ ! -L /tmp/openclash ]; then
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

# room: what the install needs at its worst moment, and where the data files go meanwhile
room() {
   local f s new kept="" copies=0 data=0 linked=0 freed disk_need tmp_need disk tmp mem
   new=$(echo "$NEW_FILES" | awk 'NF { n += int(($1 + 4095) / 4096) * 4 } END { print n + 0 }')
   if [ "$SOURCE" = keep ]; then
      copies=0; kept=$(home_files | sed "s#^#$HOME_DIR/#")
   else
      copies=$({ src settings; for f in $(home_files); do is_setting "$f" && src "home/$f"; done; ls "$STATUS" /etc/config/firewall /etc/config/dhcp /etc/config/uhttpd /etc/config/ucitrack 2>/dev/null; } | kb_of)
      kept=$({ for f in $(home_files); do is_setting "$f" || src "home/$f"; done; s=$(src ui) && find "$s" -type f; })
      data=$(echo "$kept" | kb_of)
      linked=$(echo "$kept" | on_upper | kb_of)
   fi
   # deleting a file that $KEEP links to frees nothing
   freed=$(grep -v "^$HOME_DIR/\|^$UI/" "$INFO/$PKG.list" 2>/dev/null | on_upper | kb_of)
   disk=$(free_kb /etc) tmp=$(free_kb /tmp) mem=$(mem_kb)
   disk_need=$((new + copies + data - linked - freed + DISK_SPARE)) tmp_need=$TMP_SPARE
   [ "$disk_need" -lt "$DISK_SPARE" ] && disk_need=$DISK_SPARE
   DATA_AT=disk
   if [ "$disk" -lt "$disk_need" ] && [ "$data" -gt 0 ]; then
      # the data files and dashboards to /tmp instead: then deleting them does free the space
      DATA_AT=tmp
      disk_need=$((disk_need - data))
      [ "$disk_need" -lt "$DISK_SPARE" ] && disk_need=$DISK_SPARE
      tmp_need=$((tmp_need + data))
   fi
   say "space (kB): disk $disk free, $disk_need needed; /tmp $tmp free, $tmp_need needed; memory $mem available, $((MEM_SPARE + tmp_need - TMP_SPARE)) needed"
   [ "$disk" -ge "$disk_need" ] || die "refused, nothing was changed: not enough space on the disk ($disk kB free, $disk_need kB needed)"
   [ "$tmp" -ge "$tmp_need" ] || die "refused, nothing was changed: not enough space in /tmp ($tmp kB free, $tmp_need kB needed)"
   [ "$mem" -ge "$((MEM_SPARE + tmp_need - TMP_SPARE))" ] || die "refused, nothing was changed: not enough memory ($mem kB available, $((MEM_SPARE + tmp_need - TMP_SPARE)) kB needed)"
}

# keep: the settings, the package's data files and the boot link, to $KEEP
keep() {
   local f s data
   if [ "$SOURCE" = keep ]; then
      say "going on from an interrupted install, with the settings kept in $KEEP"
      rm -f "$KEEP/restored"
      # the router's other settings may have been changed since: only a damaged file is the kept one
      for f in firewall dhcp uhttpd ucitrack; do
         [ -s "/etc/config/$f" ] && uci -q show "$f" >/dev/null && { put "/etc/config/$f" "$KEEP/etc/$f" || return 1; }
      done
      return 0
   fi
   [ "$SOURCE" = tmp ] && say "the settings that an earlier install or removal left in /tmp are used"
   rm -rf "$KEEP.new" && mkdir -m 700 "$KEEP.new" || return 1
   if s=$(src settings); then cp -p "$s" "$KEEP.new/settings" && cmp -s "$s" "$KEEP.new/settings" || return 1; fi
   # uci replaces these with an empty file when it commits them on a full disk
   mkdir "$KEEP.new/etc" || return 1
   for f in firewall dhcp uhttpd ucitrack; do
      [ -s "/etc/config/$f" ] || continue
      cp -p "/etc/config/$f" "$KEEP.new/etc/$f" && cmp -s "/etc/config/$f" "$KEEP.new/etc/$f" || return 1
   done
   if status_ok; then cp -p "$STATUS" "$KEEP.new/opkg-status" && cmp -s "$STATUS" "$KEEP.new/opkg-status" || return 1; fi
   data="$KEEP.new/data"
   rm -rf "$KEEP_TMP.new"
   [ "$DATA_AT" = tmp ] && data="$KEEP_TMP.new"
   mkdir -m 700 "$data" || return 1
   for f in $(home_files); do
      s=$(src "home/$f") || continue
      if is_setting "$f"; then
         mkdir -p "$KEEP.new/home/${f%/*}" && cp -p "$s" "$KEEP.new/home/$f" && cmp -s "$s" "$KEEP.new/home/$f" || return 1
      else
         link "$s" "$data/home/$f" || return 1
      fi
   done
   if s=$(src ui) && { [ -d "$s/metacubexd" ] || [ -d "$s/zashboard" ] || [ -d "$s/yacd" ] || [ -d "$s/dashboard" ]; }; then
      mkdir -p "$data/ui" && { cp -al "$s/." "$data/ui/" 2>/dev/null || { rm -rf "$data/ui"; mkdir -p "$data/ui"; cp -a "$s/." "$data/ui/"; }; } || return 1
   fi
   mkdir "$KEEP.new/scripts" || return 1
   for f in prerm postrm prerm-pkg postrm-pkg; do
      s="$INFO/$PKG.$f"; replaced && s="$KEEP/scripts/$f"
      if [ -f "$s" ]; then cp -p "$s" "$KEEP.new/scripts/$f" || return 1; fi
   done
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
   rm -rf "$KEEP.old"
}

tree_sum() { (cd "$1" 2>/dev/null && find . -type f | sort | tr '\n' '\0' | xargs -0 md5sum) | md5sum; }

# restore [failed]: everything in $KEEP back to where it was; what is already right is not written.
# After a failed install only the settings decide whether it succeeded: $KEEP stays for the next run
restore() {
   local f rc=0 drc=0
   [ -f "$KEEP/complete" ] || return 0
   # copies that a killed run was writing
   find "$HOME_DIR" /etc/config "$INFO" "$STATUS.oc_new" -name '*.oc_new' -type f -exec rm -f {} + 2>/dev/null
   if [ -f "$KEEP/settings" ] && ! changed_since "$CONF"; then put "$KEEP/settings" "$CONF" || rc=1; fi
   if [ -d "$KEEP/home" ]; then
      for f in $(cd "$KEEP/home" && find . -type f); do
         changed_since "$HOME_DIR/${f#./}" || put "$KEEP/home/$f" "$HOME_DIR/${f#./}" || rc=1
      done
   fi
   # the data: what the user has downloaded stays, unless the package brings a newer one, or the
   # list has the format of the other firewall
   if [ -d "$KEEP/data/home" ]; then
      for f in $(cd "$KEEP/data/home" && find . -type f); do
         f=${f#./}
         changed_since "$HOME_DIR/$f" && continue
         case "$f" in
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
      else
         rm -rf "$UI.oc_new" "$UI"
         mkdir -p "$UI" && cp -a "$KEEP/data/ui/." "$UI/" 2>/dev/null || drc=1
      fi
      rm -rf "$UI.oc_new" "$UI.oc_old"
   fi
   [ -n "$1" ] || [ "$drc" = 0 ] || rc=1
   # a first install keeps the link that the package made
   if [ -x /etc/init.d/openclash ] && [ -f "$KEEP/settings" ]; then
      if [ -f "$KEEP/boots" ]; then boots && /etc/init.d/openclash enabled || /etc/init.d/openclash enable >/dev/null 2>&1
      elif boots; then /etc/init.d/openclash disable >/dev/null 2>&1; fi
      if [ -f "$KEEP/boots" ]; then /etc/init.d/openclash enabled || rc=1; fi
   fi
   sync
   if [ "$rc" = 0 ]; then : > "$KEEP/restored" 2>/dev/null; fi
   return $rc
}

# forget: the install is complete. The name goes first, so that what is left is never half of it
forget() {
   [ -L /tmp/openclash ] && rm -f /tmp/openclash /tmp/openclash.bak
   sync
   rm -rf "$KEEP.old"
   if [ -e "$KEEP" ]; then mv "$KEEP" "$KEEP.old"; fi
   rm -rf "$KEEP.old" "$KEEP.new" "$KEEP_TMP" "$KEEP_TMP.new"
}

# wrong_files: the package's files that are not on the disk as the package has them. A file the user
# has a copy of may also be that copy, and uci-defaults rewrites the China lists
wrong_files() {
   local f rel
   [ -f "$DEFAULTS" ] && echo "$DEFAULTS"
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
# the whole router. So it is paused; after a kill it stays so until the next run has put them back
watchdogs() { local p; p=$(pidof openclash_watchdog.sh); [ -z "$p" ] || kill "-$1" $p 2>/dev/null; }

read_package() {
   local control
   [ -n "$IPK" ] && [ -f "$IPK" ] || die "usage: $0 [--check] <$PKG .ipk>"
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

check() {
   local out n
   read_package
   case "$NEW_FILES" in *" /usr/share/openclash/openclash_instance.sh"*) ;; *)
      n=$(instances | sed 1d | tr '\n' ' ')
      [ -z "$n" ] || die "refused, nothing was changed: $VERSION knows only one instance, remove the others first (openclash_instance.sh remove <n>): $n" ;;
   esac
   pick_source
   room
   repair_status || die "refused: opkg's list of installed packages is cut off and could not be put back, its copy is $KEEP/opkg-status"
   out=$(opkg install --noaction --force-downgrade --force-reinstall "$IPK" 2>&1) || die "refused, nothing was changed: opkg cannot install it: $(echo "$out" | tail -n 5 | tr '\n' ' ')"
}

install() {
   local before after files_before files_after rc wrong f
   trap '' HUP # the ssh session it was started from may end
   mkdir -p /var/lock
   exec 9>/var/lock/openclash_hot_install.lock
   flock -n 9 || die "refused, nothing was changed: another hot install is running"
   check
   before=$(running) files_before=$(stamps)
   say "running cores (instance:pid):${before:- none}"
   say "open files (path:inode):${files_before:- none}"
   keep || { rm -rf "$KEEP.new" "$KEEP_TMP.new"; die "refused, nothing was changed: the settings could not be copied to $KEEP"; }

   trap '' INT TERM
   trap 'watchdogs CONT' EXIT
   watchdogs STOP
   if [ -f "$INFO/$PKG.control" ]; then
      for f in prerm postrm; do
         printf '#!/bin/sh\n# replaced by openclash_hot_install.sh\nexit 0\n' > "$INFO/$PKG.$f.oc_new" && chmod 0755 "$INFO/$PKG.$f.oc_new" && mv -f "$INFO/$PKG.$f.oc_new" "$INFO/$PKG.$f" || {
            undo_scripts; forget; die "the package's scripts could not be replaced, nothing was installed"; }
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

   OC_HOT_INSTALL=1 opkg install --force-downgrade --force-reinstall "$IPK" > "$LOG" 2>&1 9>&-
   rc=$?
   cat "$LOG"
   rm -rf /tmp/openclash_ui /tmp/openclash_instances.bak

   wrong=$(wrong_files)
   if [ "$rc" != 0 ] || [ -n "$wrong" ] || ! status_ok || [ "$(installed_version)" != "$VERSION" ]; then
      undo_scripts
      repair_status || say "opkg's list of installed packages could not be put back, its copy is $KEEP/opkg-status"
      for f in firewall dhcp uhttpd ucitrack; do
         [ -f "$KEEP/etc/$f" ] && { put "$KEEP/etc/$f" "/etc/config/$f" || say "/etc/config/$f could not be put back, its copy is $KEEP/etc/$f"; }
      done
      restore failed || { trap - EXIT; die "FAILED, and the settings could not be put back: they are in $KEEP, and OpenClash's watchdogs are paused. Free some space and run this again"; }
      [ -n "$wrong" ] && say "not installed as the package has them: $(echo "$wrong" | wc -l) files, such as $(echo "$wrong" | head -n 3 | tr '\n' ' ')"
      die "FAILED (opkg: $rc, see $LOG). The settings are as before, but files of the package are missing: free some space and run this again, before the next reboot"
   fi
   restore || { trap - EXIT; die "FAILED: the package is installed, but the settings could not all be put back: they are in $KEEP, and OpenClash's watchdogs are paused. Free some space and run this again"; }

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
installed_version() { opkg status "$PKG" 2>/dev/null | sed -n 's/^Version: //p'; }
# the installed package's own scripts, if opkg did not get as far as removing it
undo_scripts() {
   local f
   [ -f "$INFO/$PKG.control" ] && replaced || return 0
   for f in prerm postrm prerm-pkg postrm-pkg; do
      [ -f "$KEEP/scripts/$f" ] && put "$KEEP/scripts/$f" "$INFO/$PKG.$f"
   done
}

case "$1" in
   --check) IPK=$2; check; say "$VERSION can be installed" ;;
   # plain opkg, prerm of the installed package: refuse the upgrade or keep the settings
   --keep) NEW_FILES=""; pick_source; room && keep || exit 1 ;;
   # plain opkg, uci-defaults of the new package, or the boot after a power cut
   --restore) restore && { [ "$OC_HOT_INSTALL" = 1 ] || forget; } ;;
   *) case "$0" in /usr/share/openclash/*) die "run a copy outside /usr/share/openclash, see the header of this script" ;; esac
      IPK=$1; install ;;
esac
