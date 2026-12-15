#!/bin/zsh -f
# Offline integration test. All service management is simulated in a fake HOME.
set -eu
umask 077
cd "${0:A:h}"
sandbox=$(mktemp -d)
trap 'rm -rf "$sandbox"' EXIT
export HOME=$sandbox PATH="$sandbox:/usr/bin:/bin"
dir="$HOME/Fake & Private"
mkdir -p "$dir" "$HOME/.config/lingq"
print 'export APIKey="Token dummy-secret"' > "$HOME/.config/lingq/env.zsh"
cat > "$HOME/launchctl" <<'MOCK'
#!/bin/sh
case "$1" in
    bootstrap) touch "$HOME/loaded" ;;
    print) test -f "$HOME/loaded" ;;
    bootout) rm "$HOME/loaded" ;;
    *) exit 1 ;;
esac
MOCK
printf '#!/bin/sh\necho "$1" >> "$HOME/delays"\n' > "$HOME/sleep"
cat > "$HOME/date" <<'MOCK'
#!/bin/sh
if [ "$1" = '+%Y-%m-%d' ]; then
    [ "$TZ" = Asia/Singapore ] || exit 1
    cat "$HOME/today"
else
    exec /bin/date "$@"
fi
MOCK
print 2026-01-04 > "$HOME/today"
cat > "$dir/analytics" <<'MOCK'
#!/bin/sh
echo "$APIKey" >&2
if [ "$1" = revenue ]; then
    [ "$*" = "revenue -db $PWD/analytics.sqlite" ] && [ -z "$APIKey" ] || exit 1
    echo revenue >> reports-called
    if [ -e invalid-json ]; then echo '{'; exit 0; fi
    echo '{"fixture":true}'
    exit 0
fi
echo "$APIKey"
[ "$APIKey" = 'Token dummy-secret' ] || exit 1
if [ "$1" = points ]; then
    [ "$*" = "points -db $PWD/analytics.sqlite" ] || exit 1
    echo points >> points-called
    [ ! -e fail-points ] || exit 1
    exit 0
fi
[ "$*" = "sync -language en -db $PWD/analytics.sqlite" ] || exit 1
echo sync >> calls
if [ -e hold ]; then
    touch ready
    while [ -e hold ]; do /bin/sleep 0.1; done
fi
[ ! -e fail ] && [ "$(wc -l < calls)" -ge 2 ]
MOCK
chmod +x "$HOME/date" "$HOME/launchctl" "$HOME/sleep" "$dir/analytics"
[[ $(command -v launchctl) == "$HOME/launchctl" ]] || exit 1
sqlite3 "$dir/analytics.sqlite" "
CREATE TABLE sync_runs(account_id, run_id, status, observed_at);
CREATE TABLE run_languages(account_id, run_id, language);
INSERT INTO sync_runs VALUES (1, 'old', 'complete', '2001-01-01T00:00:00Z');
INSERT INTO run_languages VALUES (1, 'old', 'en');"
HOUR=7 MINUTE=15 LANGUAGE=en ./install.sh "$dir"
plist=$HOME/Library/LaunchAgents/com.lingq-upload.analytics-snapshot.plist
[[ $(plutil -extract StartCalendarInterval.Hour raw "$plist") == 7 ]]
[[ $(plutil -extract StartCalendarInterval.Minute raw "$plist") == 15 ]]
[[ ! -e $dir/calls ]]
if ./status.sh "$dir"; then exit 1; fi
# Simulate a delayed calendar trigger after wake, outside its scheduled minute.
"$dir/snapshot.sh" en
[[ $(<"$HOME/delays") == 60 && $(<"$dir/points-called") == points && ! -e $dir/reports-called ]]
grep -q 'WARNING: snapshot stale' "$dir/snapshot.log"
sqlite3 "$dir/analytics.sqlite" "UPDATE sync_runs SET observed_at=strftime('%Y-%m-%dT%H:%M:%SZ','now');"
./status.sh "$dir"
print 2026-01-05 > "$HOME/today"
touch "$dir/hold"
"$dir/snapshot.sh" en &
worker=$!
for i in {1..40}; do
    if [[ -e $dir/ready ]]; then break; fi
    /bin/sleep 0.1
done
[[ -e $dir/ready ]]
if "$dir/snapshot.sh" en; then exit 1; fi
rm "$dir/hold"
wait "$worker"
[[ $(wc -l < "$dir/calls") -eq 3 ]]
report=$dir/reports/revenue-2026-01.json
[[ $(<"$report") == '{"fixture":true}' && $(stat -f %Lp "$report") == 600 ]]
[[ $(wc -l < "$dir/points-called") -eq 2 ]]
touch "$dir/fail"
if "$dir/snapshot.sh" en; then exit 1; fi
[[ $(wc -l < "$dir/calls") -eq 6 ]]
grep -q 'Snapshot retries exhausted' "$dir/snapshot.log"
# A failed catalog must not block points. A second run must not rewrite the report.
[[ $(wc -l < "$dir/points-called") -eq 3 && $(wc -l < "$dir/reports-called") -eq 1 ]]
rm "$dir/fail"
print 2026-02-05 > "$HOME/today"
touch "$dir/fail-points"
if "$dir/snapshot.sh" en; then exit 1; fi
[[ $(wc -l < "$dir/points-called") -eq 6 && $(wc -l < "$dir/calls") -eq 7 ]]
grep -q 'Points retries exhausted' "$dir/snapshot.log"
[[ ! -e $dir/reports/revenue-2026-02.json ]]
rm "$dir/fail-points"
print 2026-02-08 > "$HOME/today"
touch "$dir/invalid-json"
if "$dir/snapshot.sh" en; then exit 1; fi
[[ ! -e $dir/reports/revenue-2026-02.json ]]
rm "$dir/invalid-json"
"$dir/snapshot.sh" en
[[ $(<"$dir/reports/revenue-2026-02.json") == '{"fixture":true}' ]]
[[ -z $(find "$dir/reports" -name '.revenue.*') ]]
if grep -q 'dummy-secret' "$plist" "$dir/snapshot.log" "$dir"/reports/*.json; then exit 1; fi
./disable.sh
[[ ! -e $plist && ! -e $HOME/loaded && -f $dir/analytics.sqlite ]]
print 'Snapshot agent tests passed'
