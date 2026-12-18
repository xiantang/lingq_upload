#!/bin/zsh -f
# Install optional offline narration without starting a server or loading a key.
set -euo pipefail
umask 077
unset APIKey
service=${1:?expected absolute service directory}
[[ $service == /* && -O $service && -d $service && ! -L $service ]] || exit 2
runtime="$service/publisher"
model="$runtime/kokoro"
[[ -O $runtime && ! -L $runtime && ! -L $model && ! -L "$model/venv" ]] || exit 2
[[ -x /opt/homebrew/bin/ffmpeg || -x /usr/bin/ffmpeg ]] || { print -u2 'Install FFmpeg first.'; exit 2; }
mkdir -p "$model"
[[ -O $model ]] || exit 2
chmod 700 "$model"
cd "${0:A:h}/../.."
if [[ ! -x $model/venv/bin/python ]]; then
  "${KOKORO_PYTHON:-python3.13}" -m venv "$model/venv"
fi
python="$model/venv/bin/python"
"$python" -I -c 'import sys; sys.exit(not (3,11) <= sys.version_info[:2] <= (3,13))'
"$python" -I -m pip --version >/dev/null 2>&1 || "$python" -I -m ensurepip
"$python" -I -m pip install --only-binary=:all: --disable-pip-version-check -r requirements-kokoro.txt
install -m 600 synthesize_lesson.py "$runtime/synthesize_lesson.py"
base=https://github.com/thewh1teagle/kokoro-onnx/releases/download/model-files-v1.0
staging=$(mktemp -d "$model/.install-XXXXXX")
trap 'rm -rf "$staging"' EXIT
for name in kokoro-v1.0.onnx voices-v1.0.bin; do
  curl --proto '=https' --proto-redir '=https' --location --fail --silent --show-error \
    --max-time 1200 --output "$staging/$name" "$base/$name"
done
# The speech worker checks both SHA-256 digests before loading the model.
print 'Welcome to your private lesson. This short sample was created here on the Mac.' |
  env -i PATH=/usr/bin:/bin LC_ALL=en_US.UTF-8 "$python" -I -B \
    "$runtime/synthesize_lesson.py" "$staging" > "$staging/sample.mp3"
for name in kokoro-v1.0.onnx voices-v1.0.bin sample.mp3; do
  mv "$staging/$name" "$model/$name"
done
