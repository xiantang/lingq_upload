#!/bin/zsh -f
# A separate launch agent for public catalog reads and local check results.
set -eu
umask 077
unset APIKey

owned_directory() {
    local mode
    [[ -d $1 && -O $1 && ! -L $1 ]] || return 1
    mode=$(/usr/bin/stat -f %Lp "$1") || return 1
    (( (8#$mode & 8#22) == 0 ))
}

check_service() {
    local folder
    [[ $dir == /* && -f $db && -O $db && ! -L $db && -f $python && -x $python ]] || return 1
    for folder in "$dir" "$dir/publisher" "$dir/publisher/venv" "$dir/publisher/venv/bin"; do
        owned_directory "$folder" || return 1
    done
}

catalog_sources=(catalog_sweep.py lingq_catalog.py upload_policy.py)
# The installed copy runs without arguments. Do not evaluate credentials
# during installation, status checks or removal.
if [[ ${0:t} == run ]]; then
    exec </dev/null >/dev/null 2>&1
    export PATH=/usr/bin:/bin
    runtime=${0:a:h}
    dir=${runtime:h}
    db=$dir/analytics.sqlite
    python=$dir/publisher/venv/bin/python
    [[ $# == 0 && ${runtime:t} == catalog-checks ]] || exit 78
    check_service && owned_directory "$runtime" || exit 78
    cd "$runtime"
    for file in run read-key $catalog_sources; do
        [[ -f $file && -O $file && ! -L $file ]] || exit 78
        mode=$(/usr/bin/stat -f %Lp "$file")
        (( (8#$mode & 8#22) == 0 )) || exit 78
    done
    unset PYTHONPATH PYTHONHOME
    export PYTHON_DOTENV_DISABLED=1 PYTHONNOUSERSITE=1
    APIKey=$(./read-key) || exit 78
    [[ -n $APIKey ]] || exit 78
    export APIKey
    exec "$python" -B "$runtime/catalog_sweep.py" --db "$db"
fi

label=com.lingq-upload.catalog-checks
domain=gui/$UID
agents=$HOME/Library/LaunchAgents
plist=$agents/$label.plist
loaded() { launchctl print "$domain/$label" >/dev/null 2>&1; }

case ${1:-} in
    status)
        loaded || { print -u2 "$label is not loaded"; exit 1; }
        print "$label is loaded (every 30 minutes)"
        ;;
    disable)
        if loaded; then launchctl bootout "$domain/$label"; fi
        if [[ -f $plist || -L $plist ]]; then unlink "$plist"; fi
        ;;
    install)
        dir=${2:?expected absolute service directory}
        dir=${dir%/}
        db=$dir/analytics.sqlite
        python=$dir/publisher/venv/bin/python
        check_service || { print -u2 'Expected an owned service, analytics.sqlite and publisher virtualenv'; exit 2; }
        runtime=$dir/catalog-checks
        root=${0:A:h:h:h}
        [[ ! -L $runtime && ! -L $agents && ! -L $plist ]] || exit 2
        mkdir -p "$runtime" "$agents"
        owned_directory "$runtime" && owned_directory "$agents" || exit 2
        chmod 700 "$runtime"
        for file in run read-key $catalog_sources; do
            [[ ! -L $runtime/$file && ( ! -e $runtime/$file || ( -f $runtime/$file && -O $runtime/$file ) ) ]] || exit 2
        done
        # Stage a complete replacement before stopping an existing schedule.
        stage=$(mktemp -d "$runtime/.install.XXXXXX")
        trap '[[ ! -d $stage ]] || /bin/rm -r "$stage"' EXIT
        for file in $catalog_sources; do
            install -m 600 "$root/$file" "$stage/$file"
        done
        install -m 700 "$root/deploy/launchd/read-key" "$stage/read-key"
        install -m 700 "${0:A}" "$stage/run"
        temp=$stage/$label.plist
        plutil -create xml1 "$temp"
        plutil -insert Label -string "$label" "$temp"
        plutil -insert ProgramArguments -array "$temp"
        plutil -insert ProgramArguments.0 -string "$runtime/run" "$temp"
        plutil -insert RunAtLoad -bool true "$temp"
        plutil -insert StartInterval -integer 1800 "$temp"
        plutil -lint "$temp" >/dev/null
        retries=0
        if loaded; then
            launchctl bootout "$domain/$label"
            retries=2
        fi
        for file in run read-key $catalog_sources; do
            mv "$stage/$file" "$runtime/$file"
        done
        mv "$temp" "$plist"
        # A replacement can race the old launchd job unloading.
        until launchctl bootstrap "$domain" "$plist"; do
            code=$?
            (( code == 5 && retries > 0 )) || exit "$code"
            retries=$((retries - 1))
            sleep 1
        done
        print "$label scheduled every 30 minutes"
        ;;
    *)
        print -u2 "Usage: $0 install DIR | status | disable"
        exit 2
        ;;
esac
