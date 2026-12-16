#!/bin/zsh -f
# Install the agent in the logged-in user's GUI domain.
set -eu
umask 077
dir=${1:?usage: install.sh /absolute/analytics/directory}
hour=${HOUR:-6}
minute=${MINUTE:-0}
language=${LANGUAGE:-en}
label=com.lingq-upload.analytics-snapshot
domain=gui/$UID
agents=$HOME/Library/LaunchAgents
plist=$agents/$label.plist

[[ $dir == /* && -d $dir && -O $dir && ! -L $dir && -x $dir/analytics && -f $dir/analytics.sqlite ]] ||
    { print -u2 'Expected an owned, absolute directory with analytics and analytics.sqlite'; exit 1; }
[[ $hour == <0-23> && $minute == <0-59> && $language =~ '^[a-z]{2,3}([-_][a-zA-Z]{2,4})?$' ]] ||
    { print -u2 'Invalid HOUR, MINUTE or LANGUAGE'; exit 1; }
[[ -f $HOME/.config/lingq/env.zsh && -O $HOME/.config/lingq/env.zsh ]] ||
    { print -u2 'Missing private ~/.config/lingq/env.zsh'; exit 1; }
sqlite3 -batch -bail -init /dev/null -readonly "$dir/analytics.sqlite" \
    'SELECT job FROM job_runs LIMIT 0; SELECT completed_month FROM job_schedules LIMIT 0;' 2>/dev/null ||
    { print -u2 'Run analytics init to upgrade the scheduler database first'; exit 1; }
# An existing archive suppresses catch-up. Its presence alone cannot tell
# us when the old runner ran or how long the export took.
today=$(TZ=Asia/Singapore date +%Y-%m-%d)
month=${today%-*}
[[ $month =~ '^[0-9]{4}-[0-9]{2}$' ]] || exit 1
completed=NULL
if [[ -f $dir/reports/revenue-$month.json && ! -L $dir/reports/revenue-$month.json ]]; then
    completed="'$month'"
fi
chmod 700 "$dir"
chmod 600 "$dir/analytics.sqlite"
mkdir -p "$agents"
install -m 700 "${0:A:h}/snapshot.sh" "$dir/snapshot.sh"
temp=$(mktemp "$agents/.$label.XXXXXX")
trap 'rm -f "$temp"' EXIT
plutil -create xml1 "$temp"
plutil -insert Label -string "$label" "$temp"
plutil -insert ProgramArguments -array "$temp"
plutil -insert ProgramArguments.0 -string "$dir/snapshot.sh" "$temp"
plutil -insert ProgramArguments.1 -string "$language" "$temp"
plutil -insert StartCalendarInterval -dictionary "$temp"
plutil -insert StartCalendarInterval.Hour -integer "$hour" "$temp"
plutil -insert StartCalendarInterval.Minute -integer "$minute" "$temp"
plutil -lint "$temp"
if launchctl print "$domain/$label" >/dev/null 2>&1; then
    launchctl bootout "$domain/$label"
fi
mv "$temp" "$plist"
launchctl bootstrap "$domain" "$plist"
# Reinstalling an unchanged schedule must not reset missed-run detection.
sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' "$dir/analytics.sqlite" "
    BEGIN IMMEDIATE;
    INSERT INTO job_schedules(job,hour,minute,timezone)
    VALUES ('snapshot',$hour,$minute,'Local'),
           ('points',$hour,$minute,'Local'),
           ('monthly',$hour,$minute,'Local')
    ON CONFLICT(job) DO UPDATE SET
        hour=excluded.hour,minute=excluded.minute,timezone=excluded.timezone,
        enabled=1,configured_at=unixepoch()
    WHERE enabled=0 OR hour<>excluded.hour OR minute<>excluded.minute OR timezone<>excluded.timezone;
    UPDATE job_schedules SET completed_month=$completed WHERE job='monthly';
    COMMIT;
"
printf 'Scheduled %s at %02d:%02d local time\n' "$label" "$hour" "$minute"
