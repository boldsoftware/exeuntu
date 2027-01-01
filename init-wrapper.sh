#!/bin/sh
#
# Wraps systemd init with precursor setup.
#
# Generally, "--privileged" is enough to run; you'll see more
# output with
# 	docker run -it ghcr.io/boldsoftware/exeuntu:latest

if [ -e /.dockerenv ]; then
    echo "Docker users can use Ctrl-P Ctrl-Q to detach."
fi

if [ "$$" != "1" ]; then
    # There's a really opaque error about telinit otherwise...
    echo "Must be run as pid 1 for systemd to start."
    exit 1
fi

[ -d /run/systemd ] || mkdir -p /run/systemd
if [ ! -f /sys/fs/cgroup/cgroup.controllers ]; then
    mount -t cgroup2 none /sys/fs/cgroup
fi

if [ -w /proc/sys/net/ipv4/ip_unprivileged_port_start ]; then
    printf '0\n' >/proc/sys/net/ipv4/ip_unprivileged_port_start
fi
if [ -w /proc/sys/net/ipv6/ip_unprivileged_port_start ]; then
    printf '0\n' >/proc/sys/net/ipv6/ip_unprivileged_port_start
fi

# Kata containers mount /proc/sys separately and readonly, but Docker needs
# to write there to set net.ipv4.ip_forward=1. On VMs /proc/sys is already
# writable, so avoid forking mountpoint unless needed.
if [ ! -w /proc/sys/net/ipv4/ip_forward ] && mountpoint -q /proc/sys; then
    mount -o remount,rw /proc/sys
fi

# Keep normal boots quiet on the virtio console while still surfacing failures
# in operator VM logs. Add --log-level=debug --show-status=true to debug.
exec /sbin/init --log-target=syslog --show-status=error
