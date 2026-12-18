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
    bootstrap)
        if [ "$3" = "$HOME/Library/LaunchAgents/com.lingq-upload.dashboard.plist" ]; then
            echo bootstrap >> "$HOME/attempts"
            case "${BOOTSTRAP_FAILURE:-}" in
                once) [ "$(wc -l < "$HOME/attempts")" -gt 1 ] || exit 5 ;;
                5|7) exit "$BOOTSTRAP_FAILURE" ;;
            esac
        fi
        touch "$HOME/loaded" ;;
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
    [ ! -e timeout-points ] || exit 124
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
sqlite3 "$dir/analytics.sqlite" < ../../internal/storage/migrations/010_jobs.sql
check_db() {
    local output
    output=$(sqlite3 -batch -bail -init /dev/null -readonly "$dir/analytics.sqlite" "$1")
    [[ $output == "$2" ]] || { print -u2 "Scheduler check failed: expected $2, got $output"; exit 1; }
}
HOUR=7 MINUTE=15 LANGUAGE=en ./install.sh "$dir"
check_db "SELECT count(*) FROM job_schedules
    WHERE enabled=1 AND hour=7 AND minute=15 AND timezone='Local';" 3
sqlite3 "$dir/analytics.sqlite" "UPDATE job_schedules SET configured_at=1000;"
mkdir "$dir/reports"
print '{}' > "$dir/reports/revenue-2026-01.json"
HOUR=7 MINUTE=15 LANGUAGE=en ./install.sh "$dir"
check_db 'SELECT count(*) FROM job_schedules WHERE configured_at=1000;' 3
check_db "SELECT completed_month FROM job_schedules WHERE job='monthly';" 2026-01
check_db 'SELECT count(*) FROM job_runs;' 0
rm "$dir/reports/revenue-2026-01.json"
HOUR=7 MINUTE=15 LANGUAGE=en ./install.sh "$dir"
check_db "SELECT count(*) FROM job_schedules WHERE completed_month IS NOT NULL;" 0
plist=$HOME/Library/LaunchAgents/com.lingq-upload.analytics-snapshot.plist
[[ $(plutil -extract StartCalendarInterval.Hour raw "$plist") == 7 ]]
[[ $(plutil -extract StartCalendarInterval.Minute raw "$plist") == 15 ]]
[[ ! -e $dir/calls ]]
if ./status.sh "$dir"; then exit 1; fi
# A previous process was interrupted. Only its own jobs should be recovered.
sqlite3 "$dir/analytics.sqlite" "INSERT INTO job_runs(job) VALUES ('snapshot'), ('weekly');"
# Simulate a delayed calendar trigger after wake, outside its scheduled minute.
"$dir/snapshot.sh" en
check_db "SELECT group_concat(job || ':' || result, ',') FROM
    (SELECT * FROM job_runs ORDER BY id);" 'snapshot:failed,weekly:running,snapshot:success,points:success'
check_db "SELECT error_code FROM job_runs WHERE id=1;" interrupted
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
check_db "SELECT count(*) FROM job_runs WHERE result='running' AND job='snapshot';" 1
rm "$dir/hold"
wait "$worker"
[[ $(wc -l < "$dir/calls") -eq 3 ]]
report=$dir/reports/revenue-2026-01.json
[[ $(<"$report") == '{"fixture":true}' && $(stat -f %Lp "$report") == 600 ]]
[[ $(wc -l < "$dir/points-called") -eq 2 ]]
check_db "SELECT result FROM job_runs WHERE job='monthly';" success
touch "$dir/fail"
if "$dir/snapshot.sh" en; then exit 1; fi
[[ $(wc -l < "$dir/calls") -eq 6 ]]
grep -q 'Snapshot retries exhausted' "$dir/snapshot.log"
check_db "SELECT error_code FROM job_runs WHERE job='snapshot' ORDER BY id DESC LIMIT 1;" sync
check_db "SELECT completed_month FROM job_schedules WHERE job='monthly';" 2026-01
# A failed catalog must not block points. A second run must not rewrite the report.
[[ $(wc -l < "$dir/points-called") -eq 3 && $(wc -l < "$dir/reports-called") -eq 1 ]]
rm "$dir/fail"
print 2026-02-05 > "$HOME/today"
touch "$dir/fail-points"
if "$dir/snapshot.sh" en; then exit 1; fi
[[ $(wc -l < "$dir/points-called") -eq 6 && $(wc -l < "$dir/calls") -eq 7 ]]
grep -q 'Points retries exhausted' "$dir/snapshot.log"
check_db "SELECT error_code FROM job_runs WHERE job='points' ORDER BY id DESC LIMIT 1;" points
check_db "SELECT count(*) FROM job_runs WHERE job='monthly';" 1
[[ ! -e $dir/reports/revenue-2026-02.json ]]
rm "$dir/fail-points"
print 2026-02-08 > "$HOME/today"
touch "$dir/invalid-json"
if "$dir/snapshot.sh" en; then exit 1; fi
[[ ! -e $dir/reports/revenue-2026-02.json ]]
check_db "SELECT error_code FROM job_runs WHERE job='monthly' ORDER BY id DESC LIMIT 1;" report
rm "$dir/invalid-json"
"$dir/snapshot.sh" en
[[ $(<"$dir/reports/revenue-2026-02.json") == '{"fixture":true}' ]]
[[ -z $(find "$dir/reports" -name '.revenue.*') ]]
check_db "SELECT count(*) FROM job_runs WHERE job='monthly' AND result='success';" 2
touch "$dir/timeout-points"
if "$dir/snapshot.sh" en; then exit 1; fi
check_db "SELECT error_code FROM job_runs WHERE job='points' ORDER BY id DESC LIMIT 1;" timeout
rm "$dir/timeout-points"
print 'export APIKey=""' > "$HOME/.config/lingq/env.zsh"
if "$dir/snapshot.sh" en; then exit 1; fi
check_db "SELECT count(*) FROM job_runs WHERE error_code='configuration';" 2
check_db "SELECT count(*) FROM job_runs WHERE job<>'weekly' AND
    (finished_at IS NULL OR finished_at<started_at);" 0
if grep -q 'dummy-secret' "$plist" "$dir/snapshot.log" "$dir"/reports/*.json; then exit 1; fi
./disable.sh
check_db 'SELECT count(*) FROM job_schedules WHERE enabled=0;' 3
check_db "SELECT count(*) FROM job_runs WHERE job='monthly' AND result='success';" 2
[[ ! -e $plist && ! -e $HOME/loaded && -f $dir/analytics.sqlite ]]
print 'Snapshot agent tests passed'

# Exercise a dashboard replacement without talking to the real launchd.
plist=$HOME/Library/LaunchAgents/com.lingq-upload.dashboard.plist
export LINGQ_MEDIA_ROOT="$dir/Test Media" TAILSCALE_IP=100.64.0.1 TAILSCALE_PEER=100.64.0.2
mkdir "$LINGQ_MEDIA_ROOT"
touch "$dir/dashboard"
chmod +x "$dir/dashboard"
dashboard_install() {
    : > "$HOME/attempts"
    : > "$HOME/delays"
    BOOTSTRAP_FAILURE=$1 ./dashboard.sh install "$dir"
}
touch "$HOME/loaded"
dashboard_install once
[[ -e $HOME/loaded && $(wc -l < "$HOME/attempts") -eq 2 && $(<"$HOME/delays") == 1 ]]
[[ $(plutil -extract EnvironmentVariables.LINGQ_MEDIA_ROOT raw "$plist") == "$LINGQ_MEDIA_ROOT" ]]
[[ $(plutil -extract ProgramArguments.3 raw "$plist") == -tailscale-ip ]]
[[ $(plutil -extract ProgramArguments.4 raw "$plist") == "$TAILSCALE_IP" ]]
[[ $(plutil -extract ProgramArguments.5 raw "$plist") == -peer ]]
[[ $(plutil -extract ProgramArguments.6 raw "$plist") == "$TAILSCALE_PEER" ]]
# Preserve the device list as a single argument across a service replacement.
mkdir "$dir/discovery-reviews"
export TAILSCALE_PEER=100.64.0.2,100.64.0.3
dashboard_install 0
[[ $(plutil -extract ProgramArguments.6 raw "$plist") == "$TAILSCALE_PEER" ]]
[[ $(plutil -extract ProgramArguments.7 raw "$plist") == -review ]]
[[ $(plutil -extract ProgramArguments.8 raw "$plist") == "$dir/discovery-reviews" ]]
# Publishing requires an explicit flag and a prepared private worker.
if DASHBOARD_PUBLISH=1 dashboard_install 0; then exit 1; else [[ $? == 2 ]]; fi
mkdir -p "$dir/publisher/venv/bin"
touch "$dir/publisher/read-key" "$dir/publisher/dashboard_upload.py" "$dir/publisher/venv/bin/python"
chmod 700 "$dir/publisher/read-key" "$dir/publisher/venv/bin/python"
DASHBOARD_PUBLISH=1 dashboard_install 0
[[ $(plutil -extract ProgramArguments.9 raw "$plist") == -publish-dir ]]
[[ $(plutil -extract ProgramArguments.10 raw "$plist") == "$dir/publisher" ]]
dashboard_install 0
if grep -qE 'publish-dir|APIKey|dummy-secret' "$plist"; then exit 1; fi
if dashboard_install 5; then exit 1; else [[ $? == 5 ]]; fi
[[ ! -e $HOME/loaded && $(wc -l < "$HOME/attempts") -eq 3 && $(wc -l < "$HOME/delays") -eq 2 ]]
# A new install and unrelated errors both fail immediately.
if dashboard_install 5; then exit 1; else [[ $? == 5 ]]; fi
[[ $(wc -l < "$HOME/attempts") -eq 1 && ! -s $HOME/delays ]]
touch "$HOME/loaded"
if dashboard_install 7; then exit 1; else [[ $? == 7 ]]; fi
[[ $(wc -l < "$HOME/attempts") -eq 1 && ! -s $HOME/delays ]]
unset TAILSCALE_IP TAILSCALE_PEER
dashboard_install 0
[[ $(plutil -extract ProgramArguments.3 raw "$plist") == -review ]]
[[ $(plutil -extract ProgramArguments.4 raw "$plist") == "$dir/discovery-reviews" ]]
rmdir "$dir/discovery-reviews"
ln -s "$dir" "$dir/discovery-reviews"
if dashboard_install 0; then exit 1; else [[ $? == 2 ]]; fi
print 'Dashboard agent tests passed'
