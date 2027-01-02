#!/bin/sh
# provision.sh: turns the pinned Debian base container into the test host image (TXE-12963):
# qemu, the client network tools, DHCP and router advertisement clients, and Python for the
# test exits. Packages come from a fixed
# snapshot.debian.org date; apt checks each against the snapshot's signed index.
set -eu
rm -f /etc/apt/sources.list.d/debian.sources
echo 'deb [check-valid-until=no] http://snapshot.debian.org/archive/debian/20261220T000000Z trixie main' > /etc/apt/sources.list
apt-get -o Acquire::Retries=5 update
DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::Retries=5 install -y --no-install-recommends \
   qemu-system-x86 qemu-utils seabios ipxe-qemu python3 iproute2 bind9-dnsutils curl ca-certificates \
   sudo openssh-client fdisk e2fsprogs gzip procps socat \
   udhcpc ndisc6 wireguard-tools
rm -rf /var/lib/apt/lists/*
