#!/usr/bin/env bash
set -Eeuo pipefail

SOURCE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=scripts/linux-common.sh
. "$SOURCE/scripts/linux-common.sh"

if [[ ${1:-} == --help ]]; then
    echo 'Запуск: bash update.sh (после git pull, от root в Linux-контейнере)'
    exit 0
fi
[[ $# == 0 ]] || { die 'Неизвестный аргумент.'; exit 1; }
require_linux
lock_installation
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
trap 'say "Обновление прервано (строка $LINENO). Проверьте журнал: journalctl -u reelshelf -n 50"' ERR
root=$(installed_root) || { die 'ReelShelf не установлен. Запустите install.sh.'; exit 1; }
[[ -f $ENV_FILE ]] || { die "Не найдена конфигурация $ENV_FILE."; exit 1; }
systemctl cat "$SERVICE" >/dev/null
ensure_build_tools
read_database "$root"
check_database_mounts
check_media_mounts
[[ -f $database ]] || { die "SQLite не найдена: $database. Проверьте конфигурацию и хранилище."; exit 1; }
release_dir=$(mktemp -d "$work/release.XXXXXX")
build_release "$release_dir"
deploy_release "$release_dir"
systemctl start "$SERVICE"
if ! wait_health live; then die 'Обновлённая служба не прошла проверку API. Предыдущий релиз и резервная копия сохранены.'; exit 1; fi
say 'ReelShelf обновлён. API доступен.'
