# load.sh: the numbers of the test plan's section 6, for ops/load-<n>.sh. The office's own load is the same with 0, 2 and 31
# engineers, so that the office's delay says what engineers cost it; each engineer has a load of their own besides:
#   laptop (through Clash) and lab (past it): 25 new connections a second and 20 Mbit/s each way, each of them
#   every engineer (through their own core): 5 new connections a second and 2 Mbit/s each way
# The engineers' usual probes are left out: 31 of them open more than 1,000 connections a second, which is no office.
# phases: idle 60 s (one connection a second only, to see the delay), load 200 s, most 20 s (the laptop as fast as it goes)
export WORLD_WORKERS=12
load_router() { # <phase> <seconds>: every 5 s, on the router
   vm "end=\$((\$(cut -d. -f1 /proc/uptime) + $2)); while [ \$(cut -d. -f1 /proc/uptime) -lt \$end ]; do
      o=0 e=0 n=0
      for p in \$(pidof clash); do r=\$(awk '/^VmRSS/ { print int(\$2 / 1024) }' /proc/\$p/status 2>/dev/null); [ -n \"\$r\" ] || continue
         if tr '\\0' ' ' < /proc/\$p/cmdline | grep -q 'openclash_[0-9]'; then e=\$((e + r)) n=\$((n + 1)); else o=\$((o + r)); fi; done
      echo \"\$(cut -d' ' -f1 /proc/uptime) \$(awk '/^cpu / { a = 0; for (i = 2; i <= 9; i++) a += \$i; print a - \$5 - \$6, a }' /proc/stat) \$(awk '/^MemAvailable/ { print int(\$2 / 1024) }' /proc/meminfo) \$(cat /proc/sys/net/netfilter/nf_conntrack_count) \$(df -k / | awk 'END { print \$3 }') \$(df -k /tmp | awk 'END { print \$3 }') \$o \$e \$n\"
      sleep 5; done" > "$OUT/load/$1.router"
}
load_phase() { # <phase> <seconds> <office connections/s> <office Mbit/s> <engineer connections/s> <engineer Mbit/s>
   local c s pids=()
   for c in laptop lab; do ip netns exec $c python3 "$OFF/inside/load.py" 203.0.113.200 "$2" "$3" "$4" "$OUT/load/$1.$c.json" & pids+=($!); done
   for s in $(seq 1 "$OFFICE_ENGINEERS"); do ip netns exec "eng$s" python3 "$OFF/inside/load.py" 203.0.113.241 "$2" "$5" "$6" "$OUT/load/$1.eng$s.json" & pids+=($!); done
   load_router "$1" "$2" & pids+=($!)
   wait "${pids[@]}"
}
load_all() {
   mkdir -p "$OUT/load"
   load_phase idle 60 1 0 1 0
   load_phase load 200 25 20 5 2
   ip netns exec laptop python3 "$OFF/inside/load.py" 203.0.113.200 20 0 -1 "$OUT/load/most.laptop.json" & load_router most 20; wait $!
   # the same load on the test internet without the router between: what the frame itself adds
   for c in 1 2 3 4; do python3 "$OFF/inside/load.py" 203.0.113.200 20 50 20 "$OUT/load/frame.lab$c.json" & done; wait $(jobs -p)
   load-sum.py "$OUT/load" | tee "$OUT/load.txt"
   prove measured grep -c '^load: ' "$OUT/load.txt"
}
