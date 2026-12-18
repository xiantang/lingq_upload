#!/bin/zsh -f
# Exercise only a disposable LaunchAgents directory, fake launchctl and fake Python.
set -eu
umask 077
unset APIKey
sandbox=$(mktemp -d)
trap '/bin/rm -r "$sandbox"' EXIT
export HOME="$sandbox" PATH="$sandbox/bin:/usr/bin:/bin"
root="$HOME/fixture checkout"
dir="$HOME/Fake & Private"
runtime="$dir/catalog-checks"
credentials="$HOME/.config/lingq/env.zsh"
label=com.lingq-upload.catalog-checks
plist="$HOME/Library/LaunchAgents/$label.plist"
script="$root/deploy/launchd/catalog-checks.sh"
python="$dir/publisher/venv/bin/python"
mkdir -p "$HOME/bin" "${script:h}" "${credentials:h}" "${python:h}"
cp "${0:A:h}/catalog-checks.sh" "${0:A:h}/read-key" "${script:h}"
for file in catalog_sweep.py lingq_catalog.py upload_policy.py; do
    cp "${0:A:h:h:h}/$file" "$root/$file"
done
print 'unmodified' > "$dir/publisher/lingq_catalog.py"
touch "$dir/analytics.sqlite"
cat > "$HOME/bin/launchctl" <<'MOCK'
#!/bin/sh
set -eu
test -z "${APIKey:-}" || exit 9
label=com.lingq-upload.catalog-checks
case "$1" in
    print)
        echo 'dummy-secret launchctl diagnostics'
        test "$2" = "gui/$(id -u)/$label" && test -e "$HOME/loaded" ;;
    bootstrap)
        test "$2" = "gui/$(id -u)"
        test "$3" = "$HOME/Library/LaunchAgents/$label.plist"
        test -f "$3"
        if test -e "$HOME/retry"; then unlink "$HOME/retry"; exit 5; fi
        touch "$HOME/loaded" ;;
    bootout)
        test "$2" = "gui/$(id -u)/$label"
        unlink "$HOME/loaded" ;;
    *) exit 99 ;;
esac
MOCK
cat > "$python" <<'MOCK'
#!/bin/sh
set -eu
dir="$HOME/Fake & Private"
test "$#" -eq 4
test "$1" = -B && test "$2" = "$dir/catalog-checks/catalog_sweep.py" || exit 2
test "$3" = --db && test "$4" = "$dir/analytics.sqlite" || exit 2
test "$APIKey" = 'Token dummy-secret'
test "$PYTHON_DOTENV_DISABLED" = 1
test -z "${PYTHONPATH:-}"
echo "$APIKey"
echo "$APIKey" >&2
echo invoked >> "$HOME/calls"
test ! -e "$HOME/fail" || exit 42
MOCK
cat > "$credentials" <<'MOCK'
print 'dummy-secret credential setup'
print -u2 'dummy-secret credential diagnostics'
touch "$HOME/sourced"
APIKey="Token dummy-secret"
MOCK
chmod 700 "$HOME/bin/launchctl" "$python" "$script"
[[ $(command -v launchctl) == "$HOME/bin/launchctl" ]] || exit 1
export APIKey="Token inherited-secret" PYTHONPATH="$HOME/ignored"
exercise() {
    if "$script" status; then exit 1; fi
    ln -s "$dir" "$HOME/alias"
    if "$script" install "$HOME/alias"; then exit 1; fi
    ln -s "$dir/publisher" "$runtime"
    if "$script" install "$dir"; then exit 1; fi
    unlink "$runtime"
    "$script" install "$dir"
    "$script" status
    [[ -f $HOME/loaded && ! -e $HOME/sourced && ! -e $HOME/calls ]]
    [[ $(plutil -extract Label raw "$plist") == "$label" ]]
    [[ $(plutil -extract StartInterval raw "$plist") == 1800 ]]
    [[ $(plutil -extract RunAtLoad raw "$plist") == true ]]
    [[ $(plutil -extract ProgramArguments.0 raw "$plist") == "$runtime/run" ]]
    [[ $(plutil -extract ProgramArguments raw "$plist") == 1 ]]
    [[ $(stat -f %Lp "$runtime") == 700 && $(stat -f %Lp "$runtime/run") == 700 ]]
    for file in catalog_sweep.py lingq_catalog.py upload_policy.py; do
        cmp "$root/$file" "$runtime/$file"
        [[ $(stat -f %Lp "$runtime/$file") == 600 ]]
    done
    # No inherited key or credential-file output may escape the isolated runner.
    chmod 644 "$credentials"
    if "$runtime/run"; then exit 1; else [[ $? == 78 ]]; fi
    chmod 600 "$credentials"
    mv "$credentials" "$HOME/key"
    ln -s "$HOME/key" "$credentials"
    if "$runtime/run"; then exit 1; else [[ $? == 78 ]]; fi
    unlink "$credentials"
    mv "$HOME/key" "$credentials"
    [[ ! -e $HOME/sourced && ! -e $HOME/calls ]]
    "$runtime/run"
    [[ -e $HOME/sourced && $(<"$HOME/calls") == invoked ]]
    touch "$HOME/fail"
    if "$runtime/run"; then exit 1; else [[ $? == 42 ]]; fi
    # A failed replacement must leave the installed checker available.
    mv "$root/catalog_sweep.py" "$HOME/backup"
    if "$script" install "$dir"; then exit 1; fi
    [[ -e $HOME/loaded ]]
    mv "$HOME/backup" "$root/catalog_sweep.py"
    print '# replacement' >> "$root/catalog_sweep.py"
    touch "$HOME/retry"
    "$script" install "$dir"
    cmp "$root/catalog_sweep.py" "$runtime/catalog_sweep.py"
    [[ -e $HOME/loaded && ! -e $HOME/retry ]]
    [[ $(<"$dir/publisher/lingq_catalog.py") == unmodified ]]
    mv "$runtime/catalog_sweep.py" "$HOME/file"
    ln -s "$HOME/file" "$runtime/catalog_sweep.py"
    if "$runtime/run"; then exit 1; else [[ $? == 78 ]]; fi
    [[ $(wc -l < "$HOME/calls") -eq 2 ]]
    if grep -qE 'APIKey|dummy-secret|inherited-secret' "$plist"; then exit 1; fi
    "$script" disable
    "$script" disable
    [[ ! -e $HOME/loaded && ! -e $plist && -f $dir/analytics.sqlite ]]
    if "$script" status; then exit 1; fi
}
exercise > "$HOME/diagnostics" 2>&1
if grep -qE 'dummy-secret|inherited-secret' "$HOME/diagnostics"; then
    print -u2 'Credential or worker output escaped'
    exit 1
fi
print 'Catalog check agent tests passed'
