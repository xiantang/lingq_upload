#!/bin/zsh -f
set -eu
label=com.lingq-upload.analytics-snapshot
plist=$HOME/Library/LaunchAgents/$label.plist
if launchctl print "gui/$UID/$label" >/dev/null 2>&1; then
    launchctl bootout "gui/$UID/$label"
fi
if [[ -f $plist ]]; then
    runner=$(plutil -extract ProgramArguments.0 raw "$plist")
    db="${runner:h}/analytics.sqlite"
    # Older installations may predate scheduler monitoring.
    if [[ $runner == /*/snapshot.sh && -f $db && -O $db && ! -L $db ]]; then
        monitored=$(sqlite3 -batch -init /dev/null -readonly "$db" \
            "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='job_schedules';")
        if [[ $monitored == 1 ]]; then
            sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' "$db" \
                "UPDATE job_schedules SET enabled=0 WHERE job IN ('snapshot','points','monthly');"
        fi
    fi
    rm "$plist"
fi
print 'Snapshot agent disabled. Local data retained.'
