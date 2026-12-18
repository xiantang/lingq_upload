#!/bin/zsh -f
# Offline tests. Use a fake launchctl and local files for every provider.
set -eu
umask 077
cd "${0:A:h}"
sandbox=$(mktemp -d)
trap 'rm -rf "$sandbox"' EXIT
# Build with the caller's Go toolchain before isolating HOME and PATH.
unset APIKey
mkdir "$sandbox/bin"
GOPROXY=off go build -o "$sandbox/bin" ../../cmd/discover ../../cmd/weekly
export HOME=$sandbox PATH="$sandbox:/usr/bin:/bin" APIKey=never-expose-this
unset DISCOVERY_ENGLISHEREADER
dir="$HOME/Discovery Test"
mkdir "$dir"
cat > "$HOME/launchctl" <<'MOCK'
#!/bin/sh
case "$1" in
    bootstrap) touch "$HOME/loaded" ;;
    bootout) rm "$HOME/loaded" ;;
    print) test -f "$HOME/loaded" ;;
    *) exit 1 ;;
esac
MOCK
cat > "$HOME/date" <<'MOCK'
#!/bin/sh
if [ "$1" = '+%s' ]; then
    cat "$HOME/now"
else
    exec /bin/date "$@"
fi
MOCK
print '#!/bin/sh\nexit 0' > "$HOME/sleep"
cat > "$dir/discover" <<'MOCK'
#!/bin/sh
[ -z "${APIKey:-}" ] || exit 1
echo "$1" >> calls
[ "$2" = "-db" ] && [ "$3" = "$PWD/analytics.sqlite" ] || exit 1
echo never-expose-this >&2
case "$1" in
    gutenberg)
        [ "$4" = -limit ] && [ "$5" = 12 ] || exit 1
        if [ -e slow ]; then exec /bin/sleep 30; fi
        if [ -e hold ]; then
            touch ready
            while [ -e hold ]; do /bin/sleep 0.05; done
        fi
        [ ! -e fail ] ;;
    englishereader)
        [ "$#" = 5 ] && [ "$4" = -limit ] && [ "$5" = 100 ] || exit 1
        echo never-expose-this
        [ ! -e fail-extra ] ;;
    librivox)
        [ "$4" = -title ] && [ "$5" = 'Secret $(touch danger)' ] && [ "$7" = 3 ] ;;
    archive) [ "$4" = -all ] ;;
    match) echo '[]' ;;
    rank)
        if [ -e block-rank ]; then echo $$ > child.pid; exec /bin/sleep 30; fi
        if [ -d discovery-reviews ]; then
            [ "$4" = -review ] && [ "$5" = "$PWD/discovery-reviews/private review.json" ] || exit 1
        else
            [ "$#" = 3 ] || exit 1
        fi
        if [ -e malformed ]; then echo '{'; else echo '{"ranked":[],"blocked":[],"incomplete":[],"unmatched":[]}'; fi ;;
    *) touch unexpected; exit 1 ;;
esac
MOCK
cat > "$dir/weekly" <<'MOCK'
#!/bin/sh
[ -z "${APIKey:-}" ] && [ "$1" = -db ] && [ "$3" = -timezone ] && [ "$4" = America/New_York ] || exit 1
[ "$5" = -review ] && [ "$6" = "$PWD/discovery-reviews/private review.json" ] || exit 1
echo weekly >> calls
echo '{"eligible":[],"unresolved":[],"failed_jobs":[]}'
MOCK
chmod +x "$HOME/launchctl" "$HOME/date" "$HOME/sleep" "$dir/discover" "$dir/weekly"
[[ $(command -v launchctl) == "$HOME/launchctl" ]] || exit 1
mkdir "$dir/discovery-reviews"
touch "$dir/discovery-reviews/private review.json"
print -r -- 'Secret $(touch danger)' > "$dir/discovery-titles.txt"
db=$dir/analytics.sqlite
sqlite3 "$db" < ../../internal/storage/migrations/010_jobs.sql
sqlite3 "$db" 'CREATE TABLE discovery_recordings(recording_id TEXT); INSERT INTO discovery_recordings VALUES ("librivox:1");'
sqlite3 "$db" "INSERT INTO job_runs(job) VALUES ('points');"
check() {
    local got
    got=$(sqlite3 -batch -init /dev/null -readonly "$db" "$1")
    [[ $got == "$2" ]] || { print -u2 "Expected $2, got $got"; exit 1; }
}
zone=America/New_York
clock() { TZ=$zone /bin/date -j -f '%Y-%m-%d %H:%M:%S' "${1}:00" '+%s' > "$HOME/now"; }
dispatch() {
    "$dir/discovery.sh" due "$zone" 12 "$(plutil -extract ProgramArguments.4 raw "$plist")" >> "$HOME/output" 2>&1
}
resume() { "$dir/discovery.sh" resume >> "$HOME/output" 2>&1; }
if DISCOVERY_TZ=../etc/passwd ./install.sh "$dir"; then exit 1; fi
if DISCOVERY_LIMIT=101 ./install.sh "$dir"; then exit 1; fi
if DISCOVERY_ENGLISHEREADER=yes ./install.sh "$dir"; then exit 1; fi
DISCOVERY_TZ=$zone DISCOVERY_LIMIT=12 DISCOVERY_WEEKLY=1 ./install.sh "$dir"
plist=$HOME/Library/LaunchAgents/com.lingq-upload.discovery.plist
[[ -e $HOME/loaded && $(plutil -extract ProgramArguments.2 raw "$plist") == "$zone" ]]
[[ $(plutil -extract ProgramArguments.4 raw "$plist") == 0 ]]
[[ $(plutil -extract EnvironmentVariables.PATH raw "$plist") == /usr/bin:/bin:/usr/sbin:/sbin ]]
for n in 0 1 2 3; do [[ $(plutil -extract StartCalendarInterval.$n.Minute raw "$plist") == "$((n*15))" ]]; done
check "SELECT group_concat(job||'='||hour||':'||minute) FROM (SELECT * FROM job_schedules
    WHERE timezone='$zone' AND enabled=1 ORDER BY hour,minute);" 'discovery=6:0,audio=6:30,ranking=7:0,weekly=7:30'
# Saturday before the spring DST transition in New York.
clock '2032-03-13 05:59'
dispatch
[[ ! -e $dir/calls ]]
clock '2032-03-13 06:00'
touch "$dir/hold"
dispatch &
worker=$!
for n in {1..80}; do
    if [[ -e $dir/ready ]]; then break; fi
    /bin/sleep 0.05
done
[[ -e $dir/ready ]]
if resume; then exit 1; fi
check "SELECT count(*) FROM job_runs WHERE result='running' AND job='discovery';" 1
rm "$dir/hold"
wait "$worker"
[[ $(<"$dir/calls") == gutenberg ]]
clock '2032-03-13 06:30'
dispatch
[[ -s $dir/reports/matches-2032-03-13.json && ! -e $dir/reports/discovery-2032-03-13.json ]]
clock '2032-03-13 07:00'
dispatch
[[ $(stat -f %Lp "$dir/reports/discovery-2032-03-13.json") == 600 ]]
clock '2032-03-13 07:30'
dispatch
[[ $(stat -f %Lp "$dir/reports/weekly-2032-03-13.json") == 600 ]]
dispatch
resume
[[ $(tr '\n' ' ' < "$dir/calls") == 'gutenberg librivox archive match rank weekly ' ]]
check "SELECT count(*) FROM job_runs WHERE result='success';" 4
# Midnight, DST and delayed wake. Yesterday's successful discovery cannot
# satisfy a failed refresh. Scheduled ticks do not loop on provider errors.
clock '2032-03-14 00:10'
dispatch
clock '2032-03-14 05:59'
dispatch
[[ $(wc -l < "$dir/calls") -eq 6 ]]
clock '2032-03-14 09:20'
touch "$dir/fail"
if dispatch; then exit 1; fi
dispatch
[[ $(wc -l < "$dir/calls") -eq 7 ]]
check "SELECT count(*) FROM job_runs WHERE error_code='unavailable';" 2
rm "$dir/fail"
touch "$dir/malformed"
if resume; then exit 1; fi
[[ ! -e $dir/reports/discovery-2032-03-14.json ]]
rm "$dir/malformed"
ln -s /dev/null "$dir/discovery-reviews/symlink.json"
if resume; then exit 1; fi
check "SELECT error_code FROM job_runs ORDER BY id DESC LIMIT 1;" configuration
rm "$dir/discovery-reviews/symlink.json"
resume
resume
[[ -s $dir/reports/discovery-2032-03-14.json && ! -e $dir/reports/weekly-2032-03-14.json ]]
check "SELECT count(*) FROM job_runs WHERE result='success';" 7
# Exercise a real sleeper with a short deadline only in the sandbox.
clock '2032-03-15 06:00'
sed -i '' 's/EPOCHSECONDS + 1500/EPOCHSECONDS + 1/' "$dir/discovery.sh"
touch "$dir/slow"
if dispatch; then exit 1; fi
check "SELECT error_code FROM job_runs ORDER BY id DESC LIMIT 1;" timeout
rm "$dir/slow"
DISCOVERY_TZ=$zone DISCOVERY_LIMIT=12 ./install.sh "$dir"
check "SELECT enabled FROM job_schedules WHERE job='weekly';" 0
resume
check "SELECT count(*) FROM job_runs WHERE result='success';" 8
sqlite3 "$db" "INSERT INTO job_runs(job) VALUES ('audio');"
dispatch
check "SELECT error_code FROM job_runs ORDER BY id DESC LIMIT 1;" interrupted
check "SELECT result FROM job_runs WHERE job='points';" running
# A clean installation can run before a reviewer selects any recordings.
clock '2032-03-16 08:00'
rm "$dir/discovery-titles.txt" "$dir/discovery-reviews/private review.json"
rmdir "$dir/discovery-reviews"
sqlite3 "$db" 'DELETE FROM discovery_recordings;'
dispatch
[[ $(tail -n 3 "$dir/calls" | tr '\n' ' ') == 'gutenberg match rank ' ]]
check "SELECT count(*) FROM job_runs WHERE result='success';" 11
# A broken Saturday refresh still generates the failure digest. Recovering
# the missed inputs regenerates it once without scheduling future reruns.
DISCOVERY_TZ=$zone DISCOVERY_LIMIT=12 DISCOVERY_WEEKLY=1 ./install.sh "$dir"
mkdir "$dir/discovery-reviews"
touch "$dir/discovery-reviews/private review.json"
clock '2032-03-20 08:15'
touch "$dir/fail"
if dispatch; then exit 1; fi
[[ ! -e $dir/reports/discovery-2032-03-20.json && -s $dir/reports/weekly-2032-03-20.json ]]
check "SELECT count(*) FROM job_runs WHERE job='weekly' AND result='success';" 2
rm "$dir/fail"
resume
resume
check "SELECT count(*) FROM job_runs WHERE job='weekly' AND result='success';" 3
[[ -s $dir/reports/discovery-2032-03-20.json ]]
# Interrupt a real sleeping fixture during a manual report. The next run
# should find no orphan worker, partial file or retained lock.
clock '2032-03-21 08:30'
touch "$dir/block-rank"
"$dir/discovery.sh" resume >> "$HOME/output" 2>&1 &
worker=$!
for n in {1..100}; do
    if [[ -s $dir/child.pid ]]; then break; fi
    /bin/sleep 0.05
done
[[ -s $dir/child.pid ]]
child=$(<"$dir/child.pid")
workers=($(pgrep -P "$worker"))
[[ ${#workers} -ge 2 ]]
kill -TERM "$worker"
if wait "$worker"; then exit 1; fi
for pid in "$child" "${workers[@]}"; do
    if kill -0 "$pid" 2>/dev/null; then exit 1; fi
done
[[ ! -e $dir/reports/discovery-2032-03-21.json ]]
[[ -z $(find "$dir/reports" -name '.discovery.*') ]]
rm "$dir/block-rank"
resume
[[ -s $dir/reports/discovery-2032-03-21.json ]]
# The sitemap is opt-in and attempted once even when retrying Gutenberg.
if grep -q '^englishereader$' "$dir/calls"; then exit 1; fi
DISCOVERY_TZ=$zone DISCOVERY_LIMIT=12 DISCOVERY_ENGLISHEREADER=1 ./install.sh "$dir"
[[ $(plutil -extract ProgramArguments.4 raw "$plist") == 1 ]]
clock '2032-03-22 08:00'
touch "$dir/fail"
if dispatch; then exit 1; fi
rm "$dir/fail"
resume
[[ $(grep -c '^englishereader$' "$dir/calls") == 1 ]]
grep -qx 'English e-Reader refresh succeeded' "$dir/reports/englishereader-2032-03-22.log"
# Failure of the optional provider leaves matching and ranking available.
clock '2032-03-23 08:00'
touch "$dir/fail-extra"
resume
dispatch
[[ $(tail -n 4 "$dir/calls" | tr '\n' ' ') == 'gutenberg englishereader match rank ' ]]
[[ -s $dir/reports/discovery-2032-03-23.json ]]
check "SELECT count(*) FROM (SELECT result FROM job_runs ORDER BY id DESC LIMIT 3) WHERE result='success';" 3
log=$dir/reports/englishereader-2032-03-23.log
[[ $(stat -f %Lp "$log") == 600 ]]
[[ $(<"$log") == $'English e-Reader refresh started\nEnglish e-Reader refresh failed' ]]
[[ ! -e $dir/unexpected && ! -e $dir/danger ]]
if grep -qE 'never-expose-this|Secret|private review' "$HOME/output" "$plist"; then exit 1; fi
if "$dir/discovery.sh" upload; then exit 1; fi
./disable.sh
[[ ! -e $plist && ! -e $HOME/loaded && -f $db ]]
check 'SELECT count(*) FROM job_schedules WHERE enabled=1;' 0
print 'Discovery scheduler tests passed'

# Exercise the installed schedule with real binaries and a fresh production
# schema. Only provider requests are replaced by local catalog snapshots.
dir="$HOME/Saturday Test"
mkdir "$dir"
db="$dir/analytics.sqlite"
cp "$HOME/bin/weekly" "$dir/weekly"
print '<h2>Top 100 EBooks last 7 days</h2><ol><li><a href="/ebooks/7">Lantern (10)</a></li></ol>' > "$dir/chart.html"
cat > "$dir/reader.xml" <<'XML'
<urlset xmlns:image="http://www.google.com/schemas/sitemap-image/1.1"><url>
<loc>https://english-e-reader.net/book/spring"</loc>
<image:image><image:title>Book cover of Spring by Pat Lee</image:title></image:image>
</url></urlset>
XML
cat > "$dir/discover" <<'OFFLINE'
#!/bin/sh
[ -z "${APIKey:-}" ] || exit 1
case "$1" in
    gutenberg) exec "$HOME/bin/discover" "$@" -offline -days 7 -file chart.html ;;
    englishereader) exec "$HOME/bin/discover" "$@" -file reader.xml ;;
    match|rank) exec "$HOME/bin/discover" "$@" ;;
    *) exit 1 ;;
esac
OFFLINE
chmod +x "$dir/discover"
# Import the same chart first to exercise replay without any account data.
"$HOME/bin/discover" gutenberg -offline -days 7 -file "$dir/chart.html" -db "$db" >/dev/null
zone=Asia/Singapore
DISCOVERY_TZ=$zone DISCOVERY_LIMIT=12 DISCOVERY_ENGLISHEREADER=1 DISCOVERY_WEEKLY=1 ./install.sh "$dir"
clock '2032-03-20 07:30'
dispatch
dispatch
check "SELECT count(*) FROM job_runs WHERE result='success';" 4
check 'SELECT count(*) FROM discovery_history;' 2
for kind in matches discovery weekly; do
    report="$dir/reports/$kind-2032-03-20.json"
    [[ $(stat -f %Lp "$report") == 600 ]]
done
check "SELECT json_extract(CAST(readfile('$report') AS TEXT), '$.graded[0].id');" 'englishereader:spring'
check "SELECT json_extract(CAST(readfile('$report') AS TEXT), '$.unresolved[0].source.id');" 'gutenberg:7'
check "SELECT json_array_length(CAST(readfile('$report') AS TEXT), '$.eligible');" 0
./disable.sh
print 'Saturday CLI end-to-end test passed'
