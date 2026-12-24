#!/usr/bin/env sh
# SPDX-License-Identifier: GPL-3.0-or-later
# Cancels this GitHub Actions run if no runner takes one of its jobs in time.
# GitHub gives up after 15 minutes and fails the run; a cancelled run isn't a
# failure. Usage: macos-watchdog.sh JOB-NAME
#
# Needs: gh, with GH_TOKEN allowed to write actions.
# Environment (GitHub sets the first two):
#   GITHUB_REPOSITORY, GITHUB_RUN_ID
#   WAIT  seconds to wait for a runner (default 720)
#   POLL  seconds between checks (default 20)
set -eu
JOB=${1:?usage: macos-watchdog.sh JOB-NAME}
export JOB
run="repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID"
deadline=$(($(date +%s) + ${WAIT:-720}))

while :; do
  # A job has steps only once it runs; GitHub can name a runner that then
  # never takes it. When the answer is empty (no such job, GitHub's API
  # failing), nothing is known.
  state=$(gh api "$run/jobs?per_page=100" --jq '.jobs[] | select(.name == env.JOB)
    | if .status == "completed" or (.steps | length) > 0
      then "taken" else "waiting" end') || state=
  if [ "$state" = taken ]; then
    echo "A runner took the job “$JOB”."
    exit 0
  fi
  [ "$(date +%s)" -lt "$deadline" ] || break
  sleep "${POLL:-20}"
done

if [ "$state" != waiting ]; then
  echo "::warning::Can't tell whether a runner took the job “$JOB”: leaving the run alone"
  exit 0
fi
echo "::warning::GitHub had no macOS runner: this commit is untested on macOS"
# The token of a pull request from a fork may not cancel.
gh api -X POST "$run/cancel" || echo "::warning::Couldn't cancel the run: GitHub will fail it"
