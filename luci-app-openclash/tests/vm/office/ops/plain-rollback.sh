# plain opkg puts stock in place of our package, once as a downgrade and once with --force-reinstall: stock
# has to stay, as it says nothing to the guard of our package, and the settings are the same (TXE-13744)
. "$OFF/router/helpers.sh"
proves installed stays installed installed stays
allow_package_files
known_plain one 2 60
known_web_restart 2 2 90
prepare() { hot_install "$PACKAGE"; }
# nothing of our package's recovery is left, and the version is still the one that opkg installed
stays() {
   on_router 120 "i=0; while [ -e /etc/openclash.keep ] && [ \$i -lt 90 ]; do sleep 1; i=\$((i + 1)); done; sleep 5
      ls -d /etc/openclash.keep* /etc/uci-defaults/*openclash* 2>/dev/null && { echo 'left over'; exit 1; }
      v=\$(opkg status luci-app-openclash | sed -n 's/^Version: //p'); [ \"\$v\" = $(ipk_field "$1" Version) ] || { echo \"version \$v\"; exit 1; }
      [ \"\$(sha256sum /$PKG_FILE | cut -d' ' -f1)\" = $(ipk_sha "$1" "$PKG_FILE") ] || { echo 'files of another version'; exit 1; }
      sh /tmp/office-sums.sh settings > /tmp/now; cmp /tmp/was /tmp/now || { grep -vxFf /tmp/was /tmp/now; echo ---; grep -vxFf /tmp/now /tmp/was; exit 1; }
      echo \"version \$v is still there, with the same \$(wc -l < /tmp/was) settings, files and boot links\" > /tmp/office-evidence"
   prove stays evidence
}
op() {
   vm "cat > /tmp/office-sums.sh" < "$OFF/router/sums.sh"
   on_router 60 'sh /tmp/office-sums.sh settings > /tmp/was'
   opkg_install "$STOCK" --force-downgrade
   stays "$STOCK"
   core_ready 1
   hot_install "$PACKAGE"
   put_package "$STOCK" /tmp/office-pkg.ipk
   install_with "$STOCK" on_router 300 "opkg install --force-downgrade --force-reinstall /tmp/office-pkg.ipk"
   stays "$STOCK"
   core_ready 1
}
