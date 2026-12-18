#!/bin/zsh -f
# Manage the current user's local dashboard.
set -eu
umask 077
label=com.lingq-upload.dashboard
domain=gui/$UID
plist=$HOME/Library/LaunchAgents/$label.plist
case ${1:-} in
  status)
    launchctl print "$domain/$label" | grep -E 'state =|pid =|last exit code ='
    curl -fsS --noproxy '*' http://127.0.0.1:8765/api/overview
    print
    ;;
  disable)
    if launchctl print "$domain/$label" >/dev/null 2>&1; then
      launchctl bootout "$domain/$label"
    fi
    rm -f "$plist"
    ;;
  install)
    dir=${2:?expected absolute service directory}
    [[ $dir == /* && -d $dir && -O $dir && ! -L $dir && -x $dir/dashboard && -f $dir/analytics.sqlite ]] ||
        { print -u2 'Expected an owned directory with dashboard and analytics.sqlite'; exit 1; }
    mkdir -p "${plist:h}"
    temp=$(mktemp "${plist:h}/.$label.XXXXXX")
    trap 'rm -f "$temp"' EXIT
    plutil -create xml1 "$temp"
    plutil -insert Label -string "$label" "$temp"
    plutil -insert ProgramArguments -array "$temp"
    plutil -insert ProgramArguments.0 -string "$dir/dashboard" "$temp"
    plutil -insert ProgramArguments.1 -string '-db' "$temp"
    plutil -insert ProgramArguments.2 -string "$dir/analytics.sqlite" "$temp"
    if [[ -n ${LINGQ_MEDIA_ROOT:-} ]]; then
      [[ "$LINGQ_MEDIA_ROOT" == /* && -d "$LINGQ_MEDIA_ROOT" && ! -L "$LINGQ_MEDIA_ROOT" ]] ||
          { print -u2 'Expected an absolute media directory without a symlink'; exit 2; }
      plutil -insert EnvironmentVariables -dictionary "$temp"
      plutil -insert EnvironmentVariables.LINGQ_MEDIA_ROOT -string "$LINGQ_MEDIA_ROOT" "$temp"
    fi
    next=3
    if [[ -n ${TAILSCALE_IP:-} || -n ${TAILSCALE_PEER:-} ]]; then
      [[ -n ${TAILSCALE_IP:-} && -n ${TAILSCALE_PEER:-} ]] || exit 2
      plutil -insert ProgramArguments.3 -string '-tailscale-ip' "$temp"
      plutil -insert ProgramArguments.4 -string "$TAILSCALE_IP" "$temp"
      plutil -insert ProgramArguments.5 -string '-peer' "$temp"
      plutil -insert ProgramArguments.6 -string "$TAILSCALE_PEER" "$temp"
      next=7
    fi
    reviews="$dir/discovery-reviews"
    if [[ -e $reviews || -L $reviews ]]; then
      [[ -d $reviews && -O $reviews && ! -L $reviews ]] ||
          { print -u2 'Expected an owned review directory without a symlink'; exit 2; }
      plutil -insert ProgramArguments.$next -string '-review' "$temp"
      plutil -insert ProgramArguments.$((next+1)) -string "$reviews" "$temp"
      next=$((next+2))
    fi
    if [[ ${DASHBOARD_PUBLISH:-0} == 1 ]]; then
      worker="$dir/publisher"
      [[ -n ${LINGQ_MEDIA_ROOT:-} && -O $worker && ! -L $worker &&
         -x $worker/read-key && -x $worker/venv/bin/python && -f $worker/dashboard_upload.py ]] ||
         { print -u2 'Prepare the publishing worker and media root before enabling uploads'; exit 2; }
      plutil -insert ProgramArguments.$next -string '-publish-dir' "$temp"
      plutil -insert ProgramArguments.$((next+1)) -string "$worker" "$temp"
    fi
    plutil -insert KeepAlive -bool true "$temp"
    plutil -insert ThrottleInterval -integer 30 "$temp"
    plutil -insert StandardErrorPath -string "$dir/dashboard.log" "$temp"
    plutil -lint "$temp"
    retries=0
    if launchctl print "$domain/$label" >/dev/null 2>&1; then
      launchctl bootout "$domain/$label"
      # launchd can briefly return EIO while the old job is unloading.
      retries=2
    fi
    mv "$temp" "$plist"
    until launchctl bootstrap "$domain" "$plist"; do
      code=$?
      (( code == 5 && retries > 0 )) || exit "$code"
      retries=$((retries - 1))
      sleep 1
    done
    ;;
  *)
    print -u2 "Usage: $0 install DIR | status | disable"
    exit 2
    ;;
esac
