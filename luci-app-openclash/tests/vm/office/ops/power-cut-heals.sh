# the power fails half-way through the upgrade and nobody runs it again: the next boot puts the installed
# version back, whole, with its settings and boot links, and removes its copy of them (TXE-13744).
# What the clients notice is upgrade-power-cut's part
allow_package_files; allow_reboot
known_instance2_boot
prepare() { hot_install "$RELEASE" && instance2_add && next_version "$PACKAGE" /work/next.ipk; }
op() {
   vm "cat > /root/office-sums.sh" < "$OFF/router/sums.sh"
   on_router 60 'sh /root/office-sums.sh > /root/was; cat /proc/sys/kernel/random/boot_id > /root/boot.was; grep "^Version" /root/was' || return 1
   hot_install_killed /work/next.ipk power && boot "$IMG" && { office_ready 240; core_ready 1 30; true; } || return 1
   on_router 60 'cmp -s /root/boot.was /proc/sys/kernel/random/boot_id && { echo "it did not boot"; exit 1; }
      # not config/firewall: its bytes differ, its content does not. The office compares the content
      sh /root/office-sums.sh | grep -v " config/firewall$" > /root/now; sed -i "/ config\/firewall$/d" /root/was
      cmp /root/was /root/now && echo "the same $(wc -l < /root/was) lines after the boot" && rm -f /root/was /root/now /root/boot.was /root/office-sums.sh && exit 0
      grep -vxFf /root/was /root/now | head -n 20; echo ---; grep -vxFf /root/now /root/was | head -n 20; exit 1'
}
