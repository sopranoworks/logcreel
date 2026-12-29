#!/bin/sh
# prerm of the logcreel .deb (specification §14.2).
#
#   remove   the service stopped and disabled
#   upgrade  nothing: postinst restarts it
#
# On purge nothing more is done: the user and group logcreel are left, as
# they may own files. The systemctl steps are taken only when systemd is
# running.
set -e

case "$1" in
remove)
    if [ -d /run/systemd/system ]; then
        systemctl stop logcreel.service
        systemctl disable logcreel.service
    fi
    ;;
esac
exit 0
