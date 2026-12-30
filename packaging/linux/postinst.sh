#!/bin/sh
# postinst of the logcreel .deb (specification §14.2).
#
#   configure ""         a first install: the user and group logcreel, then
#                        the service enabled and started
#   configure <version>  an upgrade from <version>: the service restarted
#
# The systemctl steps are taken only when systemd is running, so that the
# package also installs in a container or a sandbox; there LogCreel is
# run with `logcreel start`.
set -e

case "$1" in
configure)
    if ! getent group logcreel >/dev/null; then
        groupadd --system logcreel
    fi
    if ! getent passwd logcreel >/dev/null; then
        useradd --system --gid logcreel --no-create-home --home-dir /nonexistent \
            --shell /usr/sbin/nologin --comment LogCreel logcreel
    fi
    # The state directory of the usage log and of the pid and log files of
    # `logcreel start --daemon` (/etc/logcreel/config.yaml). Under systemd,
    # StateDirectory=logcreel makes it as well; without systemd it is
    # made here, so that `logcreel start` run as logcreel can write it.
    install -d -o logcreel -g logcreel -m 0755 /var/lib/logcreel

    if [ -d /run/systemd/system ]; then
        systemctl daemon-reload
        if [ -z "$2" ]; then
            systemctl enable logcreel.service
            systemctl start logcreel.service
        else
            systemctl restart logcreel.service
        fi
    fi
    ;;
esac
exit 0
