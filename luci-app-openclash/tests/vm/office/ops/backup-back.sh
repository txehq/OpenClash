# a backup of the settings from before, put back after two engineers were at work, and the reboot that LuCI does then.
# They are turned off and removed first: "sysupgrade -r" only writes files, so what is newer than the backup stays, and
# instances that are still there start again with the boot (tried on 2027-01-02)
DEVICES=2
. "$OFF/router/engineers.sh"
proves backup installed rebooted
allow_package_files
known_nginx_files
allow_reboot
known_after_start 30
op() {
   on_router 60 "sysupgrade -b /root/backup.tar.gz"
   prove backup vm "tar -tzf /root/backup.tar.gz | grep -c ."
   engineers_up
   on_router 60 "$NETCTL off"; engineers_gone 1 2
   on_router 20 "rm $NETCTL /etc/config/openclash_instances"; table_as_before
   on_router 60 "sysupgrade -r /root/backup.tar.gz && rm /root/backup.tar.gz"
   reboot_router
}
