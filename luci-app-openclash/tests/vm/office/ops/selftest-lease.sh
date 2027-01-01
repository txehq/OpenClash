# self-test: an existing client gets another address
want "lease client laptop" "the laptop's lease moved"
want "lease of *" "the router's record of it moved"
op() {
   local from; from=$(mono)
   ip netns exec laptop "$OFF/inside/renew.py" laptop 192.0.2.102 192.0.2.1 release && sleep 1
   dhcp.sh laptop -r 192.0.2.149 | tee /dev/stderr | grep -q "ip=192.0.2.149 "
   away "$from" "the laptop's open connections do not survive another address"
}
