#!/bin/zsh -f
# Install a per-user discovery agent independently of the credentialed snapshot job.
set -eu
umask 077
unset APIKey
dir=${1:?usage: install.sh /absolute/service/directory}
zone=${DISCOVERY_TZ:-Asia/Singapore}
limit=${DISCOVERY_LIMIT:-5}
weekly=${DISCOVERY_WEEKLY:-0}
englishereader=${DISCOVERY_ENGLISHEREADER:-0}
label=com.lingq-upload.discovery
domain=gui/$UID
agents=$HOME/Library/LaunchAgents
plist=$agents/$label.plist

[[ $dir == /* && -d $dir && -O $dir && ! -L $dir &&
   -x $dir/discover && -f $dir/analytics.sqlite && -O $dir/analytics.sqlite && ! -L $dir/analytics.sqlite ]] ||
    { print -u2 'Expected an owned directory with discover and analytics.sqlite'; exit 1; }
[[ $zone =~ '^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$' && ${#zone} -le 64 && -f /usr/share/zoneinfo/$zone &&
   $limit =~ '^([1-9][0-9]?|100)$' && ( $weekly == 0 || ( $weekly == 1 && -x $dir/weekly ) ) &&
   ( $englishereader == 0 || $englishereader == 1 ) ]] ||
    { print -u2 'Check DISCOVERY_TZ, DISCOVERY_LIMIT, DISCOVERY_ENGLISHEREADER and the optional weekly binary'; exit 2; }
if [[ -e $plist ]]; then
    [[ $(plutil -extract ProgramArguments.0 raw "$plist") == "$dir/discovery.sh" ]] ||
        { print -u2 'Disable the previous discovery agent before moving it'; exit 2; }
fi
sqlite3 -batch -bail -init /dev/null -readonly "$dir/analytics.sqlite" \
    'SELECT job FROM job_runs LIMIT 0; SELECT timezone FROM job_schedules LIMIT 0; SELECT recording_id FROM discovery_recordings LIMIT 0;' 2>/dev/null ||
    { print -u2 'Initialize or upgrade analytics.sqlite before installing'; exit 1; }

chmod 700 "$dir"
chmod 600 "$dir/analytics.sqlite"
zmodload zsh/system
touch "$dir/discovery.lock"
zsystem flock -t 0 -f lockfd "$dir/discovery.lock"
mkdir -p "$agents"
temp=$(mktemp "$agents/.$label.XXXXXX")
trap 'rm -f "$temp"' EXIT
plutil -create xml1 "$temp"
plutil -insert Label -string "$label" "$temp"
plutil -insert EnvironmentVariables -dictionary "$temp"
plutil -insert EnvironmentVariables.PATH -string /usr/bin:/bin:/usr/sbin:/sbin "$temp"
plutil -insert ProgramArguments -array "$temp"
plutil -insert ProgramArguments.0 -string "$dir/discovery.sh" "$temp"
plutil -insert ProgramArguments.1 -string due "$temp"
plutil -insert ProgramArguments.2 -string "$zone" "$temp"
plutil -insert ProgramArguments.3 -string "$limit" "$temp"
plutil -insert ProgramArguments.4 -string "$englishereader" "$temp"
# Calendar triggers use the host clock. The runner checks the selected zone
# at each quarter hour, covering half-hour and quarter-hour UTC offsets.
plutil -insert StartCalendarInterval -array "$temp"
for n in 0 1 2 3; do
    plutil -insert StartCalendarInterval.$n -dictionary "$temp"
    plutil -insert StartCalendarInterval.$n.Minute -integer "$((n * 15))" "$temp"
done
plutil -lint "$temp"
if launchctl print "$domain/$label" >/dev/null 2>&1; then
    launchctl bootout "$domain/$label"
fi
install -m 700 "${0:A:h}/discovery.sh" "$dir/discovery.sh"
mv "$temp" "$plist"
if ! launchctl bootstrap "$domain" "$plist"; then
    # The previous job may still be unloading after bootout.
    sleep 1
    launchctl bootstrap "$domain" "$plist" || {
        sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' "$dir/analytics.sqlite" \
            "UPDATE job_schedules SET enabled=0 WHERE job IN ('discovery','audio','ranking','weekly');"
        exit 1
    }
fi
# Reinstalling an unchanged schedule must preserve missed-run detection.
sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' "$dir/analytics.sqlite" "
    INSERT INTO job_schedules(job,hour,minute,timezone,enabled)
    VALUES ('discovery',6,0,'$zone',1), ('audio',6,30,'$zone',1),
           ('ranking',7,0,'$zone',1), ('weekly',7,30,'$zone',$weekly)
    ON CONFLICT(job) DO UPDATE SET
        hour=excluded.hour,minute=excluded.minute,timezone=excluded.timezone,
        enabled=excluded.enabled,configured_at=unixepoch()
    WHERE enabled<>excluded.enabled OR hour<>excluded.hour OR minute<>excluded.minute
        OR timezone<>excluded.timezone;" || { launchctl bootout "$domain/$label"; exit 1; }
print "Discovery scheduled at 06:00, 06:30 and 07:00 in $zone"
if [[ $englishereader == 1 ]]; then print 'English e-Reader sitemap refresh enabled at 06:00'; fi
if [[ $weekly == 1 ]]; then print "Weekly review scheduled on Saturday at 07:30 in $zone"; fi
