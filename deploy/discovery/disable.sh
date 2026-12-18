#!/bin/zsh -f
set -eu
umask 077
label=com.lingq-upload.discovery
plist=$HOME/Library/LaunchAgents/$label.plist
[[ -f $plist ]] || exit 0
runner=$(plutil -extract ProgramArguments.0 raw "$plist")
dir=${runner:h}
[[ $runner == /*/discovery.sh && -O $dir && -f $dir/analytics.sqlite && ! -L $dir/analytics.sqlite ]] || exit 1
zmodload zsh/system
touch "$dir/discovery.lock"
zsystem flock -t 0 -f lockfd "$dir/discovery.lock"
if launchctl print "gui/$UID/$label" >/dev/null 2>&1; then
    launchctl bootout "gui/$UID/$label"
fi
sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' "$dir/analytics.sqlite" \
    "UPDATE job_schedules SET enabled=0 WHERE job IN ('discovery','audio','ranking','weekly');"
rm "$plist"
print 'Discovery agent disabled. Reports and observations retained.'
