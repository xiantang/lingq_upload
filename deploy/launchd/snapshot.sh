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
[[ -f analytics.sqlite && -x analytics ]] || { log 'Missing database or binary'; exit 1; }
sync_once() (
    source "$HOME/.config/lingq/env.zsh" || exit 1
    [[ -n ${APIKey:-} ]] || exit 1
    export APIKey
    exec ./analytics "$@" -db "$PWD/analytics.sqlite"
)

retry_sync() {
    local job=$1 attempt
    shift
    for attempt in 1 2 3; do
        if sync_once "$@" >/dev/null 2>&1; then
            log "$job completed"
            return 0
        fi
        log "$job attempt $attempt failed"
        if (( attempt < 3 )); then sleep $((60 * attempt)); fi
    done
    log "WARNING: $job retries exhausted"
    return 1
}

# A missed fifth catches up on the next successful points sync that month.
monthly_report() (
    today=$(TZ=Asia/Singapore date +%Y-%m-%d) || exit 1
    [[ ${today##*-} < 05 ]] && exit 0
    report="reports/revenue-${today%-*}.json"
    [[ -f $report ]] && exit 0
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
retry_sync Snapshot sync -language "$language" || outcome=1
if retry_sync Points points; then
    if ! monthly_report >/dev/null 2>&1; then
        log 'WARNING: monthly report failed'
        outcome=1
    fi
else
    outcome=1
fi
exit "$outcome"
