#!/bin/zsh -f
# Prepare an isolated worker without enabling a dashboard listener.
set -eu
umask 077
unset APIKey
service=${1:?expected absolute service directory}
[[ $service == /* && -d $service && -O $service && ! -L $service ]] || exit 2
runtime="$service/publisher"
[[ ! -L $runtime ]] || exit 2
mkdir -p "$runtime"
[[ -O $runtime && ! -L $runtime/venv ]] || exit 2
chmod 700 "$runtime"
cd "${0:A:h}/../.."
if [[ ! -x $runtime/venv/bin/python ]]; then
  "${PYTHON:-python3}" -m venv "$runtime/venv"
fi
"$runtime/venv/bin/python" -m pip install --disable-pip-version-check -r requirements.txt
for file in dashboard_upload prepare_reader prepare_storybook synthesize_lesson upload_book upload_policy upload_history lingq_catalog update_lesson generate_timestamp; do
  install -m 600 "$file.py" "$runtime/$file.py"
done
install -m 700 deploy/launchd/read-key "$runtime/read-key"
(
  cd "$runtime"
  PATH=/usr/bin:/bin PYTHON_DOTENV_DISABLED=1 ./venv/bin/python -B -c 'import dashboard_upload, prepare_reader, prepare_storybook, synthesize_lesson, upload_book'
)
