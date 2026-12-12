#!/usr/bin/env bash
# Only the external acceptance harness uses the historical fixture and its locked dependencies.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
case ${1:-} in
    portainer) script=compat/portainer/isolated.py ;;
    ssh) script=compat/ssh/native.py ;;
    handshake) script=compat/ssh/handshake.py ;;
    *) echo 'usage: bash compat/fixture/run-live.sh {portainer|ssh|handshake}' >&2; exit 2 ;;
esac
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
trap 'rm -rf -- "$work"' EXIT
export TMPDIR=$work TMP=$work TEMP=$work PYTHONDONTWRITEBYTECODE=1
base=600f0f87ad8eb590b76eff5636e5fc2c81652565
git archive "$base" backend/{pyproject.toml,uv.lock,src,dbmate/migrations,tests/real_portainer_fixture.py} | tar -x -C "$work"
PYTHONPATH="$work/backend/tests" uv run --project "$work/backend" --locked --extra dev python "$script"
