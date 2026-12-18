#!/usr/bin/env bash
set -Eeuo pipefail

# Standalone entry point: only Bash and apt are required initially.
[[ ${1:-} != --help ]] || { echo 'Запуск: bash bootstrap.sh (от root в Debian/Ubuntu LXC)'; exit 0; }
[[ $# == 0 ]] || { echo 'Неизвестный аргумент.' >&2; exit 1; }
[[ $(uname -s) == Linux && $EUID == 0 && -t 0 ]] || { echo 'Запустите от root в интерактивном Linux-терминале.' >&2; exit 1; }
. /etc/os-release
[[ ${ID:-} == debian || ${ID:-} == ubuntu ]] || { echo 'Поддерживаются Debian и Ubuntu.' >&2; exit 1; }
[[ $(ps -p 1 -o comm=) == systemd ]] || { echo 'Требуется systemd.' >&2; exit 1; }

ask() { local answer; read -r -p "$1 [$2]: " answer; printf '%s' "${answer:-$2}"; }
confirm() { local answer; read -r -p "$1 [y/N]: " answer; [[ ${answer,,} =~ ^(y|yes|д|да)$ ]]; }
missing=()
for package in git ca-certificates; do
    if [[ $package == git ]] && command -v git >/dev/null; then continue; fi
    dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -qx 'install ok installed' || missing+=("$package")
done
if ((${#missing[@]})); then
    echo "Не установлены: ${missing[*]}"
    confirm 'Установить через apt?' || exit 0
    apt-get update
    apt-get install -y --no-install-recommends "${missing[@]}"
fi
repo=$(ask 'Репозиторий Git' https://github.com/heavenlybilly/reelshelf.git)
folder=$(ask 'Каталог исходников' /usr/local/src/reelshelf)
[[ $folder == /* ]] || { echo 'Укажите абсолютный путь.' >&2; exit 1; }
folder=$(realpath -m -- "$folder")
case $folder in /|/opt/reelshelf|/opt/reelshelf/*|/etc|/etc/*|/var/lib/reelshelf|/var/lib/reelshelf/*) echo 'Выберите отдельный каталог исходников.' >&2; exit 1 ;; esac
if [[ -d $folder/.git || -f $folder/.git ]]; then
    git -c safe.directory="$folder" -C "$folder" status --short --branch
    if [[ -n $(git -c safe.directory="$folder" -C "$folder" status --porcelain) ]]; then
        echo 'Есть локальные изменения. Автоматическое обновление пропущено.'
    elif confirm 'Получить обновления текущей ветки (git pull --ff-only)?'; then
        git -c safe.directory="$folder" -C "$folder" pull --ff-only
    fi
else
    [[ ! -e $folder || -d $folder && -z $(ls -A "$folder") ]] || { echo 'Каталог занят. Укажите пустой каталог.' >&2; exit 1; }
    branch=$(ask 'Ветка' main)
    confirm "Клонировать $repo в $folder?" || exit 0
    mkdir -p -- "$(dirname -- "$folder")"
    git clone --branch "$branch" -- "$repo" "$folder"
fi
[[ -f $folder/install.sh && -f $folder/apps/server-go/go.mod ]] || { echo 'В репозитории отсутствует ReelShelf.' >&2; exit 1; }
if confirm 'Открыть мастер установки ReelShelf?'; then
    exec bash "$folder/install.sh"
fi
printf 'Исходники готовы: %s\n' "$folder"
