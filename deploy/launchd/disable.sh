#!/bin/zsh -f
set -eu
label=com.lingq-upload.analytics-snapshot
if launchctl print "gui/$UID/$label" >/dev/null 2>&1; then
    launchctl bootout "gui/$UID/$label"
fi
rm -f "$HOME/Library/LaunchAgents/$label.plist"
print 'Snapshot agent disabled. Local data retained.'
