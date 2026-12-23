#!/bin/bash
# Independent ReelShelf tasks keep partial data in their own download directory.
# Never change a pre-existing session that has saved torrent tasks.
set -euo pipefail

config_dir=${1:-/config}
settings="$config_dir/settings.json"

for directory in "$config_dir/torrents" "$config_dir/resume"; do
    if [[ -d "$directory" && -n $(find "$directory" -maxdepth 1 -type f -print -quit) ]]; then
        echo 'ReelShelf: existing Transmission tasks found; incomplete directory setting preserved.'
        exit 0
    fi
done

if jq -e '(has("incomplete-dir-enabled") or has("incomplete_dir_enabled")) and ((has("incomplete-dir-enabled") | not) or .["incomplete-dir-enabled"] == false) and ((has("incomplete_dir_enabled") | not) or .incomplete_dir_enabled == false)' "$settings" >/dev/null; then
    exit 0
fi

# Preserve file ownership/mode and publish only a successfully parsed settings file.
temporary=$(mktemp "$config_dir/.reelshelf-settings.XXXXXX")
trap 'rm -f "$temporary"' EXIT
cp -p "$settings" "$temporary"
jq 'if has("incomplete_dir_enabled") then .incomplete_dir_enabled = false else . end
    | if has("incomplete-dir-enabled") or (has("incomplete_dir_enabled") | not) then .["incomplete-dir-enabled"] = false else . end' "$settings" > "$temporary"
mv "$temporary" "$settings"
echo 'ReelShelf: separate Transmission incomplete directory disabled.'
