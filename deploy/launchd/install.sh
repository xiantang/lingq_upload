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
printf 'Scheduled %s at %02d:%02d local time\n' "$label" "$hour" "$minute"
