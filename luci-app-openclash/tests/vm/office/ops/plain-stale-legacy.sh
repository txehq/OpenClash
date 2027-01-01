# plain opkg over the released v0.48.002_p1, with an old copy from an unfinished upgrade in
# /etc/openclash.legacy, and settings changed long after it: the user's settings stay, and the old copy is
# put aside. The kept homes are real copies, but for the cores (TXE-13744)
. "$OFF/router/plain-allow.sh"
allow_package_files
plain_allow
allow "process uhttpd/*" "the released version restarts the web servers (prepare)"
allow "file /etc/openclash/custom/openclash_custom_rules.list*" "the user's change, below"
prepare() { hot_install "$RELEASE" && next_version "$PACKAGE" /work/next.ipk && put_package /work/next.ipk /tmp/office-pkg.ipk; }
op() {
   on_router 300 'f=custom/openclash_custom_rules.list old=/etc/openclash.legacy
      (umask 077; mkdir -p $old/1); cp -p /etc/config/openclash $old/1/uci; cp -a /etc/openclash $old/1/home
      printf "%s\n" "#- DOMAIN,old.example,DIRECT" > $old/1/home/$f; : > $old/complete
      touch -d "$(date -d "@$(($(date +%s) - 86400))" "+%Y-%m-%d %H:%M:%S")" $old/complete
      printf "%s\n" "#- DOMAIN,new.example,DIRECT" > /etc/openclash/$f; touch /etc/config/openclash
      sums() { (cd /etc && sha256sum config/openclash openclash/custom/* openclash/overwrite/* openclash/config/*; ls rc.d | grep openclash); }
      sums > /tmp/was
      # what the preinst keeps, seen from outside while opkg runs: a file with two links is not a copy
      (while [ ! -f /etc/openclash.legacy.old/complete ] || [ ! -f $old/complete ]; do :; done
       find $old -type f ! -path "*/core/*" -exec ls -ln {} + | tee /tmp/kept.ls | awk "\$2 > 1" > /tmp/links; wc -l < /tmp/kept.ls > /tmp/kept; ls -ld $old > /tmp/mode) &
      opkg install /tmp/office-pkg.ipk; rc=$?; echo "rc=$rc"; [ "$rc" = 0 ] || { kill $!; exit 1; }
      sums > /tmp/now; cmp /tmp/was /tmp/now || { echo "not the settings of the user"; exit 1; }
      [ -s /tmp/mode ] || { kill $!; echo "the preinst kept nothing"; exit 1; }
      wait; echo "kept: $(cat /tmp/kept) files, $(wc -l < /tmp/links) of them links; $(cut -c1-10 /tmp/mode)"
      [ "$(cat /tmp/kept)" -gt 5 ] && [ ! -s /tmp/links ] && grep -q "^drwx------" /tmp/mode || { head -n 5 /tmp/links; exit 1; }
      [ ! -e $old ] && [ -d $old.old ] || { ls -d $old*; exit 1; }
      echo "the newer settings stayed, the old copy is aside"; rm -rf $old.old' && core_ready 1
}
