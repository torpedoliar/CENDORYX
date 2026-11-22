# Ubuntu 24.04 with systemd as PID 1, to exercise deploy/linux/install.sh the way a real
# server runs it (pilot plan Task 7). PostgreSQL is NOT preinstalled: the installer does it.
#
#   docker build -t cendoryx-systemd-test deploy/linux/test
#   docker run -d --name cdx-linux --privileged --cgroupns=host \
#     -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p 18800:8080 -p 18843:8443 cendoryx-systemd-test
FROM ubuntu:24.04
ENV container=docker DEBIAN_FRONTEND=noninteractive
RUN apt-get update -qq && apt-get install -y -qq systemd systemd-sysv curl ca-certificates ufw socat >/dev/null \
 && apt-get clean && rm -rf /var/lib/apt/lists/* \
 && systemctl mask getty.target console-getty.service systemd-firstboot.service
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
