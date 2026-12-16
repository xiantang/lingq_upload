#!/bin/zsh -f
# Installed beside the private analytics binary and database.
set -eu
umask 077
unset APIKey
cd "${0:A:h}"
language=${1:?missing language}
[[ $language =~ '^[a-z]{2,3}([-_][a-zA-Z]{2,4})?$' ]] || exit 2

# Use committed observations so manual syncs also count toward freshness.
freshness=$(sqlite3 -batch -init /dev/null -readonly analytics.sqlite "
    SELECT CASE WHEN max(observed_at) >= strftime('%Y-%m-%dT%H:%M:%SZ','now','-36 hours')
                THEN 'fresh' ELSE 'stale' END
    FROM sync_runs JOIN run_languages USING (account_id, run_id)
    WHERE status = 'complete' AND language = '$language';
") || freshness=unavailable
if [[ ${2:-} == --check ]]; then
    print "Snapshot health: $freshness"
    [[ $freshness == fresh ]]
    exit
fi

log() { printf '%s %s\n' "$(date -u +%FT%TZ)" "$1" >> snapshot.log; }
zmodload zsh/system
touch snapshot.lock
if ! zsystem flock -t 0 -f lockfd snapshot.lock; then
    log 'Skipped overlapping snapshot'
    exit 1
fi
[[ $freshness == fresh ]] || log "WARNING: snapshot $freshness"
[[ -f analytics.sqlite ]] || { log 'Missing database'; exit 1; }

job_sql() {
    sqlite3 -batch -bail -init /dev/null -cmd '.timeout 5000' analytics.sqlite "$1" 2>/dev/null
}

# Once this invocation owns the lock, no earlier runner can be active.
# Leave other schedulers' jobs alone.
job_sql "UPDATE job_runs SET result='failed',error_code='interrupted',
    finished_at=max(started_at,unixepoch())
    WHERE result='running' AND job IN ('snapshot','points','monthly');" ||
    { log 'Cannot recover job history'; exit 1; }

# Record the whole job, including its retries. Only fixed local job and error
# names enter SQL. Never store CLI output, arguments or API responses.
run_job() {
    local name=$1 code=$2 id rc=0 result=success error=NULL
    shift 2
    id=$(job_sql "INSERT INTO job_runs(job) VALUES ('$name') RETURNING id;") ||
        { log 'Cannot record job start'; return 1; }
    [[ $id == <1-> ]] || return 1
    "$@" || rc=$?
    if (( rc )); then
        result=failed
        case $rc in
            69)  code=unavailable ;;
            78)  code=configuration ;;
            124) code=timeout ;;
        esac
        error="'$code'"
    fi
    job_sql "UPDATE job_runs SET result='$result',error_code=$error,
        finished_at=max(started_at,unixepoch()) WHERE id=$id AND result='running';" ||
        { log 'Cannot record job result'; return 1; }
    return "$rc"
}

sync_once() (
    [[ -x ./analytics ]] || exit 69
    source "$HOME/.config/lingq/env.zsh" || exit 78
    [[ -n ${APIKey:-} ]] || exit 78
    export APIKey
    exec ./analytics "$@" -db "$PWD/analytics.sqlite"
)

retry_sync() {
    local job=$1 attempt rc
    shift
    for attempt in 1 2 3; do
        if sync_once "$@" >/dev/null 2>&1; then
            log "$job completed"
            return 0
        else
            rc=$?
        fi
        log "$job attempt $attempt failed"
        if (( rc == 69 || rc == 78 )); then return "$rc"; fi
        if (( attempt < 3 )); then sleep $((60 * attempt)); fi
    done
    log "WARNING: $job retries exhausted"
    return "$rc"
}

# A missed fifth catches up on the next successful points sync that month.
monthly_report() (
    report=$1
    mkdir -p reports || exit 1
    temp=$(mktemp reports/.revenue.XXXXXX) || exit 1
    trap 'rm -f "$temp"' EXIT
    ./analytics revenue -db "$PWD/analytics.sqlite" > "$temp" || exit 1
    [[ $(sqlite3 -batch -init /dev/null :memory: "
        SELECT json_type(CAST(readfile('$temp') AS TEXT));
    ") == object ]] || exit 1
    ln "$temp" "$report" || exit 1
    log 'Monthly report saved'
)

outcome=0
run_job snapshot sync retry_sync Snapshot sync -language "$language" || outcome=1
if run_job points points retry_sync Points points; then
    today=$(TZ=Asia/Singapore date +%Y-%m-%d)
    month=${today%-*}
    [[ $month =~ '^[0-9]{4}-[0-9]{2}$' ]] || exit 1
    report="reports/revenue-$month.json"
    if [[ -f $report && ! -L $report ]]; then
        job_sql "UPDATE job_schedules SET completed_month='$month'
            WHERE job='monthly' AND completed_month IS NOT '$month';" ||
            { log 'Cannot update monthly report status'; outcome=1; }
    elif [[ ${today##*-} > 04 ]] && ! run_job monthly report monthly_report "$report" >/dev/null 2>&1; then
        log 'WARNING: monthly report failed'
        outcome=1
    fi
else
    outcome=1
fi
exit "$outcome"
