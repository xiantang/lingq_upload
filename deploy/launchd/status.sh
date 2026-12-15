#!/bin/zsh -f
set -eu
dir=${1:?usage: status.sh /absolute/analytics/directory}
label=com.lingq-upload.analytics-snapshot
plist=$HOME/Library/LaunchAgents/$label.plist
if ! launchctl print "gui/$UID/$label" >/dev/null 2>&1; then
    print -u2 'Snapshot agent is not loaded'
    exit 1
fi
[[ $(plutil -extract ProgramArguments.0 raw "$plist") == "$dir/snapshot.sh" ]] ||
    { print -u2 'Agent uses a different directory'; exit 1; }
print 'Snapshot agent loaded'
"$dir/snapshot.sh" "$(plutil -extract ProgramArguments.1 raw "$plist")" --check
