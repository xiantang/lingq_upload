#!/bin/zsh -f
# Installed beside discover. Accept only scheduled dispatch or manual catch-up.
set -eu
umask 077
unset APIKey
cd "${0:A:h}"
db=$PWD/analytics.sqlite
mode=${1:-}
if [[ $mode == resume && $# == 1 ]]; then
    plist=$HOME/Library/LaunchAgents/com.lingq-upload.discovery.plist
    runner=$(plutil -extract ProgramArguments.0 raw "$plist")
    [[ ${runner:A} == "${0:A}" ]] || exit 2
    zone=$(plutil -extract ProgramArguments.2 raw "$plist")
    limit=$(plutil -extract ProgramArguments.3 raw "$plist")
    englishereader=$(plutil -extract ProgramArguments.4 raw "$plist")
elif [[ $mode == due && ( $# == 3 || $# == 4 ) ]]; then
    zone=$2
    limit=$3
    englishereader=${4-0}
else
    print -u2 'Use discovery.sh resume to catch up on due jobs'
    exit 2
fi
[[ $zone =~ '^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$' && ${#zone} -le 64 && -f /usr/share/zoneinfo/$zone &&
   $limit =~ '^([1-9][0-9]?|100)$' && ( $englishereader == 0 || $englishereader == 1 ) &&
   -f $db && ! -L $db ]] || exit 2

sql() {
    sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' "$db" "$1" 2>/dev/null
}

# Reap both workers while the parent still owns the lock. This also covers
# a manual resume interrupted while it waits for a slow public provider.
stop_workers() {
    trap '' HUP INT TERM
    local pid
    for pid in "${timer:-}" "${child:-}"; do
        [[ -n $pid ]] || continue
        kill -TERM "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    done
    exit 130
}

# Share one deadline across a stage's CLI calls. The macOS system shell
# provides an interruptible timer, so no external timeout utility is needed.
bounded() {
    local child timer rc=0 remaining=$((deadline - EPOCHSECONDS))
    (( remaining > 0 )) || return 124
    "$@" &
    child=$!
    (zselect -t $((remaining * 100)) || kill -TERM "$child") &
    timer=$!
    wait "$child" || rc=$?
    child=''
    kill "$timer" 2>/dev/null || true
    wait "$timer" 2>/dev/null || true
    if (( rc == 143 )); then return 124; fi
    return "$rc"
}

# Build arguments from private regular files. Never source a configuration
# file or interpolate its content into a shell command.
prepare_reviews() {
    reviews=()
    [[ ! -L discovery-reviews ]] || return 78
    [[ -d discovery-reviews || ! -e discovery-reviews ]] || return 78
    local file
    for file in discovery-reviews/*.json(N); do
        [[ -f $file && ! -L $file ]] || return 78
        reviews+=(-review "$PWD/$file")
    done
}

# Claim this day's optional request before starting the CLI. Even if the
# runner is interrupted, retrying Gutenberg won't fetch the sitemap again.
refresh_englishereader() {
    local log="reports/englishereader-$day.log" deadline=$((EPOCHSECONDS + 60))
    [[ ! -L reports && ! -L $log && ! -e $log ]] || return 0
    mkdir -p reports || return 1
    (setopt noclobber; print 'English e-Reader refresh started' > "$log") || return 1
    if bounded ./discover englishereader -db "$db" -limit 100; then
        print 'English e-Reader refresh succeeded' >> "$log"
    else
        print 'English e-Reader refresh failed' >> "$log"
    fi
}

refresh_audio() {
    local line title count
    local -a titles
    if [[ -e discovery-titles.txt || -L discovery-titles.txt ]]; then
        [[ -f discovery-titles.txt && ! -L discovery-titles.txt ]] || return 78
        while IFS= read -r line || [[ -n $line ]]; do
            [[ -n $line && $line != '#'* ]] || continue
            [[ ${#titles} -lt 10 && ${#line} -le 512 && $line != *[[:cntrl:]]* ]] || return 78
            titles+=("$line")
        done < discovery-titles.txt || return 78
    fi
    for title in "${titles[@]}"; do
        bounded ./discover librivox -db "$db" -title "$title" -limit 3 || return $?
        sleep 2 || return 1
    done
    count=$(sql 'SELECT count(*) FROM discovery_recordings;') || return 1
    if (( count )); then
        bounded ./discover archive -db "$db" -all || return $?
    fi
    export_report matches
}

# Replace a dated report only after a successful CLI exit and shape check.
export_report() {
    local kind=$1 temp check target="reports/$1-$day.json"
    [[ ! -L reports && ! -L $target && ! -d $target ]] || return 78
    mkdir -p reports || return 1
    temp=$(mktemp "reports/.$kind.XXXXXX") || return 1
    trap "rm -f -- ${(q)temp}" EXIT
    case $kind in
        matches)
            bounded ./discover match -db "$db" > "$temp" || return $?
            check="json_type(doc)='array'" ;;
        discovery)
            prepare_reviews || return 78
            bounded ./discover rank -db "$db" "${reviews[@]}" > "$temp" || return $?
            check="json_type(doc,'$.ranked')='array' AND json_type(doc,'$.blocked')='array'
                AND json_type(doc,'$.incomplete')='array' AND json_type(doc,'$.unmatched')='array'" ;;
        weekly)
            prepare_reviews || return 78
            [[ -x ./weekly ]] || return 69
            bounded ./weekly -db "$db" -timezone "$zone" "${reviews[@]}" > "$temp" || return $?
            check="json_type(doc,'$.eligible')='array' AND json_type(doc,'$.unresolved')='array'
                AND json_type(doc,'$.failed_jobs')='array'" ;;
        *) return 78 ;;
    esac
    [[ $(sqlite3 -batch -bail -init /dev/null :memory: \
        "SELECT $check FROM (SELECT CAST(readfile('$temp') AS TEXT) doc);") == 1 ]] || return 1
    mv -f "$temp" "$target"
}

# The job name is fixed by the dispatch loop. Never execute arbitrary flags.
run_stage() {
    [[ $1 == weekly || -x ./discover ]] || return 69
    local deadline=$((EPOCHSECONDS + 1500))
    case $1 in
        discovery)
            local rc=0
            bounded ./discover gutenberg -db "$db" -limit "$limit" || rc=$?
            if [[ $englishereader == 1 ]]; then refresh_englishereader || true; fi
            return "$rc" ;;
        audio) refresh_audio ;;
        ranking) export_report discovery ;;
        weekly) export_report weekly ;;
        *) return 78 ;;
    esac
}

zmodload zsh/system zsh/datetime zsh/zselect
touch discovery.lock
zsystem flock -t 0 -f lockfd discovery.lock || exit 1
trap stop_workers HUP INT TERM
# Only the owner of this lock can have active discovery jobs.
sql "UPDATE job_runs SET result='failed',error_code='interrupted',
    finished_at=max(started_at,unixepoch())
    WHERE result='running' AND job IN ('discovery','audio','ranking','weekly');"
now=$(date +%s)
day=$(TZ=$zone date -r "$now" +%Y-%m-%d)
weekday=$(TZ=$zone date -r "$now" +%u)
ready=1
recovered=0
outcome=0
for job clock in discovery 06:00 audio 06:30 ranking 07:00 weekly 07:30; do
    if [[ $job == weekly && $weekday != 6 ]]; then break; fi
    slot=$(TZ=$zone date -j -f '%Y-%m-%d %H:%M:%S' "$day ${clock}:00" +%s)
    (( slot <= now )) || break
    configured=$(sql "SELECT configured_at FROM job_schedules WHERE job='$job' AND enabled=1 AND timezone='$zone';")
    [[ -n $configured ]] || break
    # Never run the same completed slot twice, including after delayed wake.
    state=$(sql "SELECT result FROM job_runs WHERE job='$job' AND started_at BETWEEN $slot AND $now
        ORDER BY id DESC LIMIT 1;")
    # Refresh a stale Saturday export if this resume repaired the inputs.
    if [[ $state == success && ! ( $job == weekly && $mode == resume && $recovered == 1 && $ready == 1 ) ]]; then
        continue
    fi
    if [[ $mode == due && ( -n $state || $configured -gt $slot ) ]]; then
        ready=0
        continue
    fi
    start=$(date +%s)
    [[ $(TZ=$zone date -r "$start" +%Y-%m-%d) == "$day" ]] || break
    id=$(sql "INSERT INTO job_runs(job,started_at) VALUES('$job',$start) RETURNING id;")
    [[ $id == <1-> ]] || exit 1
    result=success
    code=NULL
    # Block stale matching and scoring. The weekly digest still reports
    # failed jobs and marks stale source observations for the reviewer.
    if (( ! ready )) && [[ $job != weekly ]]; then
        code="'unavailable'"
    elif run_stage "$job" >/dev/null 2>&1; then
        recovered=1
    else
        case $? in
            69) code="'unavailable'" ;;
            78) code="'configuration'" ;;
            124) code="'timeout'" ;;
            *) code="'report'" ;;
        esac
    fi
    if [[ $code != NULL ]]; then
        ready=0
        result=failed
        outcome=1
    fi
    sql "UPDATE job_runs SET finished_at=max(started_at,unixepoch()), result='$result',error_code=$code
        WHERE id=$id AND result='running';"
    print "$job $result"
done
exit "$outcome"
