# a firmware upgrade that keeps the settings, and every package installed again, with stock OpenClash: what it does without us
. "$OFF/router/firmware.sh"
proves too-big flashed rebooted
known_firmware
known_nginx_files
known_after_start 30
prepare() { fw_keep; fw_image /work/fw.gz; }
op() { fw_flash /work/fw.gz; fw_packages "$STOCK"; fw_reboot; }
