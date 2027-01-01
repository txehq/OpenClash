# plain opkg over the released v0.48.002_p1, with an old copy from an unfinished upgrade in
# /etc/openclash.legacy, and settings changed long after it: the user's settings stay, and the old copy is
# put aside. The kept homes are real copies, but for the cores (TXE-13744)
. "$OFF/router/helpers.sh"
proves installed newer-stay
allow_package_files
known_plain one
known_old_postrm 20
allow "file /etc/openclash/custom/openclash_custom_rules.list*" "the user's change, below"
prepare() { hot_install "$RELEASE" && next_version "$PACKAGE" /work/next.ipk && put_package /work/next.ipk /tmp/next.ipk; }
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   on_router 60 'f=custom/openclash_custom_rules.list old=/etc/openclash.legacy
      (umask 077; mkdir -p $old/1); cp -p /etc/config/openclash $old/1/uci; cp -a /etc/openclash $old/1/home
      printf "%s\n" "#- DOMAIN,old.example,DIRECT" > $old/1/home/$f; : > $old/complete
      touch -d "$(date -d "@$(($(date +%s) - 86400))" "+%Y-%m-%d %H:%M:%S")" $old/complete
      printf "%s\n" "#- DOMAIN,new.example,DIRECT" > /etc/openclash/$f; touch /etc/config/openclash
      sh /tmp/office-sums.sh settings > /tmp/was'
   # what the preinst keeps, seen from outside while opkg runs: a file with two links is not a copy
   install_with /work/next.ipk on_router 300 'old=/etc/openclash.legacy
      (while [ ! -f $old.old/complete ] || [ ! -f $old/complete ]; do [ ! -f /tmp/office-done ] || exit; done
       find $old -type f ! -path "*/core/*" -exec ls -ln {} + | tee /tmp/kept.ls | awk "\$2 > 1" > /tmp/links; wc -l < /tmp/kept.ls > /tmp/kept; ls -ld $old > /tmp/mode) &
      rc=0; opkg install /tmp/next.ipk || rc=$?; : > /tmp/office-done; wait; exit $rc'
   on_router 60 'old=/etc/openclash.legacy
      sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { echo "not the settings of the user"; exit 1; }
      [ -s /tmp/mode ] || { echo "the preinst kept nothing"; exit 1; }
      [ "$(cat /tmp/kept)" -gt 5 ] && [ ! -s /tmp/links ] && grep -q "^drwx------" /tmp/mode || { cat /tmp/mode; head -n 5 /tmp/links; exit 1; }
      [ ! -e $old ] && [ -d $old.old ] || { ls -d $old*; exit 1; }
      echo "the newer settings stay, the old copy is aside; the new one had $(cat /tmp/kept) files, $(wc -l < /tmp/links) of them links, $(cut -c1-10 /tmp/mode)" > /tmp/office-evidence; rm -rf $old.old'
   prove newer-stay evidence
   core_ready 1
}
