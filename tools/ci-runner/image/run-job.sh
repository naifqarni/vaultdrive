#!/bin/bash
# At boot: run the one job this VM was made for, then power off.
set -u
say() { echo "VDCI: $*" >/dev/ttyS0; }
disk=/dev/disk/by-id/virtio-vdcijit
[ -e $disk ] || { say "no job disk"; exit 0; }
jit=$(tr -d '\0\r\n' <$disk)
cd /home/runner/actions-runner || exit 1
say "waiting for the job"
low=999999
while sleep 2; do
    a=$(awk '/MemAvailable/{print int($2/1024)}' /proc/meminfo)
    if [ "$a" -lt "$low" ]; then low=$a; echo "$low" >/run/vdci-low; fi
done &
runuser -u runner -- env -i HOME=/home/runner USER=runner LOGNAME=runner SHELL=/bin/bash LANG=C.UTF-8 \
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    RUNNER_TOOL_CACHE=/opt/hostedtoolcache AGENT_TOOLSDIRECTORY=/opt/hostedtoolcache \
    ACTIONS_RUNNER_HOOK_JOB_STARTED=/opt/vdci/job-started.sh \
    ./run.sh --jitconfig "$jit" >/var/log/vdci-runner.log 2>&1
code=$?
grep -E 'Running job|completed with result|rror' /var/log/vdci-runner.log | tail -4 | while read -r l; do say "$l"; done
say "lowest free memory $(cat /run/vdci-low 2>/dev/null) MB"
say "runner exit $code"
systemctl poweroff
