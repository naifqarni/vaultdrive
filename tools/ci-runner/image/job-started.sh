#!/bin/bash
# Runs on the PC's VM before a job's first step and before its containers start
# (ACTIONS_RUNNER_HOOK_JOB_STARTED). Anyone can
# open a pull request on a public repository and name any runner label in it, so
# the VM itself refuses a job unless it is ours. It reads the event file the
# runner wrote, not the GITHUB_* variables, which a workflow could try to set.
set -u
PATH=/usr/bin:/bin
repo=$(cat /opt/vdci/repo)
event=/home/runner/actions-runner/_work/_temp/_github_workflow/event.json

# Failing is not enough: steps with "if: always()" would still run. So the VM goes
# off at once, and this script never returns.
refuse() {
    echo "::error::This runner refused the job: $1"
    echo "VDCI: refused the job: $1" | sudo tee /dev/ttyS0 >/dev/null || true
    sudo systemctl poweroff -ff || true
    while :; do sleep 60; done
}

[ -f "$event" ] || refuse "no event file"
verdict=$(jq -r --arg repo "$repo" --arg owner "${repo%%/*}" '
  if .repository.full_name != $repo then "another repository"
  elif .pull_request then
    if .pull_request.head.repo.full_name != $repo then "a pull request from a fork"
    elif .pull_request.user.login != $owner then "a pull request by someone else"
    elif (.action | IN("opened", "synchronize", "reopened")) | not then "an unexpected event"
    else "ok" end
  elif .ref and (.pusher or .workflow) then
    if .sender.login == $owner then "ok" else "started by someone else" end
  else "an unexpected event" end' "$event") || refuse "unreadable event"
[ "$verdict" = ok ] || refuse "$verdict"
echo "Job accepted on the PC runner."
