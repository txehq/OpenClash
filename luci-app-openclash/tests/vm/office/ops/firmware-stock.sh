# a firmware upgrade that keeps the settings, and every package installed again, with stock OpenClash: what it does without us
. "$OFF/router/firmware.sh"
proves flashed rebooted
allow_reboot
known_after_start 30
prepare() { fw_keep; fw_image /work/fw.gz; }
op() { local from; from=$(mono); fw_flash /work/fw.gz; fw_packages "$STOCK"; reboot_router; }
