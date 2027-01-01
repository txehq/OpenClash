# the router's disk is full for 80 s and then freed, nothing is installed: the control of disk-full
proves disk-full disk-freed
op() { fill_disk / /fill 0; sleep 80; free_disk / /fill; }
