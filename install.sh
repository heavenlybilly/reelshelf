#!/usr/bin/env bash
set -Eeuo pipefail

# Native Debian/Ubuntu installation from a trusted ReelShelf checkout.
SOURCE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
CONFIG=/etc/reelshelf
INSTALL=/opt/reelshelf
SERVICE=reelshelf.service
ACCOUNT=reelshelf

say() { printf '%s\n' "$*" >&2; }
die() { say "Ошибка: $*"; exit 1; }
ask() {
    local answer
    read -r -p "$1 [$2]: " answer || die 'Ввод прерван.'
    printf '%s' "${answer:-$2}"
}
confirm() {
    local answer
    read -r -p "$1 [y/N]: " answer || die 'Ввод прерван.'
    [[ $answer == [yY] || $answer == [yY][eE][sS] || $answer == [дД] || $answer == [дД][аА] ]]
}
secret() {
    local answer
    read -r -s -p "$1: " answer || die 'Ввод прерван.'
    say ''
    printf '%s' "$answer"
}

[[ ${1:-} != --help ]] || { say 'Запуск: sudo bash install.sh (установка, обновление или проверка установки)'; exit 0; }
[[ $# == 0 ]] || die 'Неизвестный аргумент. Используйте --help.'
[[ $(uname -s) == Linux ]] || die 'Запустите скрипт внутри Linux-контейнера.'
[[ $EUID == 0 ]] || die 'Запустите sudo bash install.sh.'
[[ -t 0 ]] || die 'Требуется интерактивный терминал.'
[[ $(ps -p 1 -o comm=) == systemd ]] || die 'Требуется systemd как PID 1.'
[[ -f $SOURCE/apps/server-go/go.mod && -f $SOURCE/pnpm-lock.yaml ]] || die 'Запустите из полного клона репозитория.'
# shellcheck source=/dev/null
. /etc/os-release
[[ ${ID:-} == debian || ${ID:-} == ubuntu ]] || die 'Поддерживаются Debian и Ubuntu.'
case $(uname -m) in
    x86_64) go_arch=amd64; node_arch=x64 ;;
    aarch64) go_arch=arm64; node_arch=arm64 ;;
    *) die 'Поддерживаются Linux amd64 и arm64.' ;;
esac

# Serialize different invocations, including repair and upgrade.
exec 9>/run/lock/reelshelf-install.lock
flock -n 9 || die 'Другой установщик уже запущен.'
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
trap 'say "Установка прервана (строка $LINENO). Проверьте журнал и предыдущую копию базы, если она была создана."' ERR

say 'ReelShelf — нативная установка Linux'
mode=install
if [[ -f $CONFIG/installation ]]; then
    mode=$(ask 'Режим: update (обновить), repair (проверить права и запуск)' update)
    [[ $mode == update || $mode == repair ]] || die 'Неизвестный режим.'
elif [[ -e $CONFIG/reelshelf.env || -e $INSTALL/current ]]; then
    die 'Обнаружена неполная установка. Проверьте конфигурацию и ссылку current перед повторным запуском.'
fi

missing=()
for package in ca-certificates curl python3 sqlite3 build-essential; do
    dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -qx 'install ok installed' || missing+=("$package")
done
if ((${#missing[@]})); then
    say "Требуются пакеты: ${missing[*]}"
    confirm 'Установить через apt?' || die 'Установите пакеты и запустите скрипт снова.'
    apt-get update
    apt-get install -y --no-install-recommends "${missing[@]}"
fi

# Select a canonical, dedicated directory. Refuse filesystem root and system trees.
path_input() {
    local path
    path=$(ask "$1" "$2")
    validate_path "$path"
}

validate_path() {
    local path=$1
    [[ $path == /* && $path != *$'\n'* && $path != *$'\r'* && $path != *$'\t'* ]] || die 'Нужен абсолютный путь без управляющих символов.'
    path=$(realpath -m -- "$path")
    case $path in
        /|/etc|/etc/*|/usr|/usr/*|/bin|/bin/*|/sbin|/sbin/*|/lib*|/proc|/proc/*|/sys|/sys/*|/dev|/dev/*|/run|/run/*|/root|/home|/var|/var/lib|/mnt|/media|/opt|/opt/reelshelf|/opt/reelshelf/*)
            die "Выберите отдельный каталог данных: $path" ;;
    esac
    printf '%s' "$path"
}

mount_for() {
    local path=$1 probe=$1 mount expected
    while [[ ! -e $probe ]]; do probe=$(dirname -- "$probe"); done
    mount=$(findmnt -n -o TARGET --target "$probe") || die "Не удалось определить файловую систему: $probe"
    say "$path — текущая точка монтирования: $mount ($(findmnt -n -o FSTYPE --target "$probe"))"
    local default_mount=none
    if [[ $mount != / ]]; then default_mount=$mount; fi
    expected=$(ask 'Обязательная точка монтирования ("none" для локального каталога)' "$default_mount")
    if [[ $expected != none ]]; then
        [[ $expected == /* ]] || die 'Точка монтирования должна быть абсолютной.'
        expected=$(realpath -m -- "$expected")
        mountpoint -q -- "$expected" || die "Точка $expected не смонтирована. Смонтируйте её на хосте или в контейнере и повторите запуск."
        [[ $path == "$expected" || $path == "$expected/"* ]] || die "Каталог должен находиться внутри $expected."
    fi
    printf '%s' "$expected"
}

check_mount() {
    if [[ $1 != none ]]; then
        mountpoint -q -- "$1" || die "Не смонтирована обязательная точка $1. Исправьте монтирование и повторите запуск."
        [[ $2 == "$1" || $2 == "$1/"* ]] || die "Каталог $2 больше не находится внутри $1."
    fi
}

if [[ $mode == install ]]; then
    db_dir=$(path_input 'Каталог SQLite (локальный диск)' /var/lib/reelshelf)
    backup_dir=$(path_input 'Каталог резервных копий' /var/lib/reelshelf/backups)
    media_dir=$(path_input 'Каталог медиатеки' /srv/reelshelf/media)
    download_dir=$(path_input 'Каталог загрузок Transmission' /srv/reelshelf/downloads)
    db_mount=$(mount_for "$db_dir")
    backup_mount=$(mount_for "$backup_dir")
    media_mount=$(mount_for "$media_dir")
    download_mount=$(mount_for "$download_dir")
    port=$(ask 'HTTP-порт' 3000)
    [[ $port =~ ^[0-9]{1,5}$ ]] && (( 10#$port >= 1 && 10#$port <= 65535 )) || die 'Порт должен быть от 1 до 65535.'
    port=$((10#$port))
    host=$(ask 'Адрес HTTP (0.0.0.0 для доступа из сети)' 0.0.0.0)
    [[ $host == 0.0.0.0 || $host == 127.0.0.1 ]] || die 'Выберите 0.0.0.0 или 127.0.0.1.'
    secure=false
    if confirm 'Использовать HTTPS через reverse proxy (secure cookies)?'; then secure=true; fi
else
    mapfile -t state < "$CONFIG/installation"
    [[ ${#state[@]} == 10 && -f $CONFIG/reelshelf.env && -x $INSTALL/current/reelshelf ]] || die 'Установка неполная. Проверьте /etc/reelshelf и /opt/reelshelf/current.'
    db_dir=${state[0]}; backup_dir=${state[1]}; media_dir=${state[2]}; download_dir=${state[3]}
    db_mount=${state[4]}; backup_mount=${state[5]}; media_mount=${state[6]}; download_mount=${state[7]}
    port=${state[8]}; host=${state[9]}
    # The EnvironmentFile is the authoritative runtime configuration.
    mapfile -t runtime < <(python3 - "$CONFIG/reelshelf.env" <<'PY'
import shlex, sys
config = {}
for line in open(sys.argv[1]):
    if line.strip() and not line.lstrip().startswith(("#", ";")):
        key, value = line.strip().split("=", 1)
        config[key] = " ".join(shlex.split(value))
print(config.get("DATABASE_PATH", ""))
print(config.get("PORT", "3000"))
print(config.get("HOST", "127.0.0.1"))
PY
)
    [[ ${#runtime[@]} == 3 && ${runtime[0]} == "$db_dir/reelshelf.sqlite" ]] || die 'DATABASE_PATH не соответствует установленному каталогу SQLite. Проверьте конфигурацию.'
    port=${runtime[1]}; host=${runtime[2]}
    [[ $port =~ ^[0-9]{1,5}$ ]] && (( 10#$port >= 1 && 10#$port <= 65535 )) || die 'Некорректный PORT в конфигурации.'
    [[ $host == 0.0.0.0 || $host == 127.0.0.1 ]] || die 'Некорректный HOST в конфигурации.'
fi

database=$db_dir/reelshelf.sqlite
# Use the actual library settings on update, even after edits in the web UI.
if [[ -f $database ]]; then
    if [[ $(sqlite3 -readonly "$database" "SELECT count(*) FROM sqlite_master WHERE name='app_settings' AND type='table';") == 1 ]]; then
        current_media=$(sqlite3 -readonly "$database" 'SELECT coalesce(media_path, "") FROM app_settings WHERE id=1;')
        current_download=$(sqlite3 -readonly "$database" 'SELECT coalesce(downloads_path, "") FROM app_settings WHERE id=1;')
        if [[ -n $current_media && $current_media != "$media_dir" ]]; then
            media_dir=$(validate_path "$current_media")
            media_mount=$(mount_for "$media_dir")
        fi
        if [[ -n $current_download && $current_download != "$download_dir" ]]; then
            download_dir=$(validate_path "$current_download")
            download_mount=$(mount_for "$download_dir")
        fi
    fi
fi

# Separate media/archive from download and database trees. Backups may be inside the DB directory.
for left in "$media_dir" "$download_dir"; do
    [[ $left != "$db_dir" && $left != "$db_dir/"* && $db_dir != "$left/"* && $left != "$backup_dir" && $left != "$backup_dir/"* && $backup_dir != "$left/"* ]] || die 'Медиатека, загрузки и каталоги SQLite/копий не должны пересекаться.'
done
[[ $backup_dir != "$db_dir" && $db_dir != "$backup_dir/"* ]] || die 'Каталог копий должен быть отдельным от SQLite.'
[[ $media_dir != "$download_dir" && $media_dir != "$download_dir/"* && $download_dir != "$media_dir/"* ]] || die 'Медиатека и загрузки должны быть отдельными каталогами.'

for pair in db backup media download; do
    dir_var=${pair}_dir; mount_var=${pair}_mount
    check_mount "${!mount_var}" "${!dir_var}"
done
probe=$db_dir
while [[ ! -e $probe ]]; do probe=$(dirname -- "$probe"); done
case $(findmnt -n -o FSTYPE --target "$probe") in
    nfs*|cifs|smb*|fuse.sshfs) die 'SQLite необходимо разместить на локальной файловой системе.' ;;
esac
say "SQLite: $database; копии: $backup_dir"
say "Медиатека: $media_dir; загрузки: $download_dir"
confirm 'Продолжить с этими каталогами?' || exit 0

getent group "$ACCOUNT" >/dev/null || groupadd --system "$ACCOUNT"
if ! id "$ACCOUNT" >/dev/null 2>&1; then
    useradd --system --gid "$ACCOUNT" --home-dir "$INSTALL" --no-create-home --shell /usr/sbin/nologin "$ACCOUNT"
fi
[[ $(id -u "$ACCOUNT") != 0 ]] || die 'Системный пользователь не должен быть root.'
[[ $(id -gn "$ACCOUNT") == "$ACCOUNT" ]] || usermod -aG "$ACCOUNT" "$ACCOUNT"

prepare_dir() {
    local dir=$1 access=$2
    if [[ ! -d $dir ]]; then
        confirm "Создать каталог $dir?" || die "Каталог отсутствует: $dir"
        mkdir -p -- "$dir"
        chown "$ACCOUNT:$ACCOUNT" -- "$dir"
        chmod "$access" -- "$dir"
    fi
    if ! runuser -u "$ACCOUNT" -- test -r "$dir" || ! runuser -u "$ACCOUNT" -- test -w "$dir" || ! runuser -u "$ACCOUNT" -- test -x "$dir"; then
        say "Текущие права: $(stat -c '%A %U:%G %n' "$dir")"
        if [[ $access == 0700 ]]; then
            confirm "Назначить владельца $ACCOUNT и приватные права 0700 для $dir?" || die "Исправьте доступ к $dir на хосте."
            chown "$ACCOUNT:$ACCOUNT" -- "$dir"
            chmod 0700 -- "$dir"
        else
            confirm "Назначить группу $ACCOUNT, g+rwx и setgid для $dir?" || die "Исправьте доступ к $dir на хосте."
            chgrp "$ACCOUNT" -- "$dir"
            chmod g+rwx,g+s -- "$dir"
        fi
    fi
    if [[ $access == 2770 && ( $(stat -c %G "$dir") != "$ACCOUNT" || ! -g $dir ) ]]; then
        if confirm "Установить общую группу $ACCOUNT и setgid для $dir?"; then
            chgrp "$ACCOUNT" -- "$dir"
            chmod g+rwx,g+s -- "$dir"
        fi
    fi
    runuser -u "$ACCOUNT" -- bash -c 'test -r "$1" && test -w "$1" && test -x "$1" && f=$(mktemp "$1/.reelshelf-write.XXXXXX") && rm -- "$f"' _ "$dir" || die "Запись в $dir невозможна. Проверьте UID/GID и права родительских каталогов (namei -l)."
}
prepare_dir "$db_dir" 0700
prepare_dir "$backup_dir" 0700
prepare_dir "$media_dir" 2770
prepare_dir "$download_dir" 2770
for dir in "$media_dir" "$download_dir"; do
    inaccessible=$(runuser -u "$ACCOUNT" -- find "$dir" -xdev \( -type d \( ! -readable -o ! -writable -o ! -executable \) -o -type f ! -readable \) -print -quit 2>/dev/null || true)
    if [[ -n $inaccessible ]]; then say "Обнаружен недоступный объект: $inaccessible"; fi
    if confirm "Исправить группу и групповые права существующих файлов в $dir рекурсивно (без перехода на другие ФС)?"; then
        find "$dir" -xdev -type d -exec chgrp "$ACCOUNT" -- {} + -exec chmod g+rwx,g+s -- {} +
        find "$dir" -xdev -type f -exec chgrp "$ACCOUNT" -- {} + -exec chmod g+rw -- {} +
    fi
done
for file in "$database" "$database-wal" "$database-shm"; do
    if [[ -e $file ]] && ! runuser -u "$ACCOUNT" -- test -w "$file"; then
        confirm "Передать файл $file пользователю $ACCOUNT?" || die 'SQLite недоступна на запись.'
        chown "$ACCOUNT:$ACCOUNT" -- "$file"
        chmod 600 -- "$file"
    fi
done

# Optional local Transmission installation; existing installations are preserved.
if [[ $mode == install ]]; then
    transmission_url=''
    transmission_user=''
    transmission_password=''
    transmission_mode=$(ask 'Transmission: local (настроить новый демон), existing (подключить существующий), skip' existing)
    case $transmission_mode in
        local)
            if dpkg-query -W -f='${Status}' transmission-daemon 2>/dev/null | grep -qx 'install ok installed'; then
                die 'Transmission уже установлен. Повторите запуск и выберите existing.'
            fi
            confirm 'Установить transmission-daemon и настроить RPC на 127.0.0.1?' || die 'Установка отменена.'
            transmission_user=$(ask 'Имя пользователя RPC' reelshelf)
            transmission_password=$(secret 'Пароль RPC (обязательный)')
            [[ -n $transmission_password ]] || die 'Пароль RPC не может быть пустым.'
            apt-get update
            apt-get install -y --no-install-recommends transmission-daemon
            systemctl stop transmission-daemon.service
            usermod -aG "$ACCOUNT" debian-transmission
            install -d -o debian-transmission -g "$ACCOUNT" -m 2770 -- "$download_dir/incomplete"
            runuser -u debian-transmission -- test -w "$download_dir" || die 'Transmission не может записывать в каталог загрузок.'
            # Input is passed through stdin to avoid exposing the password in arguments.
            printf '%s\0%s\0%s' "$transmission_user" "$transmission_password" "$download_dir" | python3 -c '
import json, pathlib, sys
user, password, downloads = sys.stdin.buffer.read().decode().split("\0")
path = pathlib.Path("/etc/transmission-daemon/settings.json")
settings = json.loads(path.read_text())
settings.update({"rpc-bind-address": "127.0.0.1", "rpc-whitelist-enabled": True,
    "rpc-whitelist": "127.0.0.1", "rpc-authentication-required": True,
    "rpc-username": user, "rpc-password": password, "download-dir": downloads,
    "incomplete-dir": downloads + "/incomplete", "incomplete-dir-enabled": True, "umask": 2})
path.write_text(json.dumps(settings, indent=4) + "\n")
'
            systemctl enable --now transmission-daemon.service
            transmission_url=http://127.0.0.1:9091/transmission/rpc
            ;;
        existing)
            transmission_url=$(ask 'URL Transmission RPC' http://127.0.0.1:9091/transmission/rpc)
            [[ $transmission_url == http://* || $transmission_url == https://* ]] || die 'Укажите URL HTTP(S).'
            transmission_user=$(ask 'Имя пользователя RPC ("none" без авторизации)' reelshelf)
            if [[ $transmission_user == none ]]; then transmission_user=''; fi
            transmission_password=$(secret 'Пароль RPC (можно оставить пустым)')
            local_account=$(ask 'Локальный пользователь Transmission для общей группы ("none" для удалённого)' none)
            if [[ $local_account != none ]]; then
                id "$local_account" >/dev/null || die "Пользователь $local_account не существует."
                usermod -aG "$ACCOUNT" "$local_account"
                say 'Перезапустите существующий демон Transmission для применения новой группы.'
            fi
            ;;
        skip) ;;
        *) die 'Неизвестный режим Transmission.' ;;
    esac
    tmdb_token=$(secret 'TMDB API Read Access Token (можно оставить пустым)')
fi

# Build isolated release; dependency files are copied explicitly, never local data or .env.
if [[ $mode != repair ]]; then
    say 'Подготовка инструментов сборки Go и Node.js.'
    mkdir -p "$work/tools" "$work/source/apps" "$work/source/packages"
    if ! command -v go >/dev/null || ! go version | grep -Eq 'go1\.(2[5-9]|[3-9][0-9])\.'; then
        # Select the current stable Go release and its published SHA-256 digest.
        curl -fsSL 'https://go.dev/dl/?mode=json' -o "$work/go.json"
        read -r go_file go_sha < <(python3 - "$work/go.json" "$go_arch" <<'PY'
import json, sys
releases = json.load(open(sys.argv[1]))
entry = next(f for r in releases if r['stable'] for f in r['files']
             if f['os'] == 'linux' and f['arch'] == sys.argv[2] and f['kind'] == 'archive')
print(entry['filename'], entry['sha256'])
PY
)
        curl -fsSL "https://go.dev/dl/$go_file" -o "$work/$go_file"
        printf '%s  %s\n' "$go_sha" "$work/$go_file" | sha256sum -c -
        tar -xzf "$work/$go_file" -C "$work/tools"
        export PATH="$work/tools/go/bin:$PATH"
    fi
    if ! command -v node >/dev/null || ! node --version | grep -Eq '^v24\.'; then
        curl -fsSL https://nodejs.org/dist/index.json -o "$work/node.json"
        node_version=$(python3 -c 'import json,sys; print(next(r["version"] for r in json.load(open(sys.argv[1])) if r["version"].startswith("v24.")))' "$work/node.json")
        node_file=node-$node_version-linux-$node_arch.tar.xz
        curl -fsSL "https://nodejs.org/dist/$node_version/$node_file" -o "$work/$node_file"
        curl -fsSL "https://nodejs.org/dist/$node_version/SHASUMS256.txt" -o "$work/node.sha"
        (cd "$work"; awk -v file="$node_file" '$2 == file { print }' node.sha | sha256sum -c -)
        tar -xJf "$work/$node_file" -C "$work/tools"
        export PATH="$work/tools/node-$node_version-linux-$node_arch/bin:$PATH"
    fi
    if ! command -v pnpm >/dev/null || [[ $(pnpm --version) != 11.25.0 ]]; then
        npm install --prefix "$work/tools/pnpm" --no-audit --no-fund pnpm@11.25.0
        export PATH="$work/tools/pnpm/node_modules/.bin:$PATH"
    fi
    cp "$SOURCE"/{package.json,pnpm-lock.yaml,pnpm-workspace.yaml,tsconfig.base.json} "$work/source/"
    # Copy the exact source trees while omitting prior build outputs/dependencies.
    tar -C "$SOURCE" --exclude=node_modules --exclude=dist --exclude=.env --exclude=.git -cf - apps/web apps/server-go packages/contracts | tar -C "$work/source" -xf -
    (cd "$work/source"; pnpm --filter @reelshelf/web... install --frozen-lockfile; pnpm --filter @reelshelf/web... build)
    mkdir -p "$work/release/apps/web" "$work/release/apps/server-go"
    CGO_ENABLED=1 go -C "$work/source/apps/server-go" build -trimpath -o "$work/release/reelshelf" ./cmd/reelshelf
    cp -a "$work/source/apps/web/dist" "$work/release/apps/web/"
    cp -a "$work/source/apps/server-go/migrations" "$work/release/apps/server-go/"
fi

install -d -m 0750 -o root -g "$ACCOUNT" "$CONFIG"
install -d -m 0755 -o root -g root "$INSTALL" "$INSTALL/releases"
# EnvironmentFile uses systemd double-quoted value syntax, not shell evaluation.
env_line() {
    local value=$2
    [[ $value != *$'\n'* && $value != *$'\r'* ]] || die "Недопустимое значение $1."
    value=${value//\\/\\\\}; value=${value//\"/\\\"}
    printf '%s="%s"\n' "$1" "$value"
}
if [[ $mode == install ]]; then
    [[ ! -e $CONFIG/reelshelf.env ]] || die 'Конфигурация существует без installation. Сохраните её и разберитесь с предыдущей установкой.'
    (
        umask 077
        {
            env_line HOST "$host"
            env_line PORT "$port"
            env_line DATABASE_PATH "$database"
            env_line AUTH_SECURE_COOKIES "$secure"
            env_line TMDB_API_TOKEN "$tmdb_token"
            if [[ -n $transmission_url ]]; then
                env_line TRANSMISSION_URL "$transmission_url"
                env_line TRANSMISSION_USERNAME "$transmission_user"
                env_line TRANSMISSION_PASSWORD "$transmission_password"
            fi
        } > "$work/reelshelf.env"
    )
fi

# Stop only after a successful build, and take a verified consistent backup before migration.
if [[ $mode == repair ]]; then
    release=$(readlink -f "$INSTALL/current")
else
    release=$(mktemp -d "$INSTALL/releases/release-$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX")
    cp -a "$work/release/." "$release/"
    chown -R root:root "$release"
    chmod 0755 "$release"
fi
old_release=$(readlink -f "$INSTALL/current" 2>/dev/null || true)
run_cli() {
    runuser -u "$ACCOUNT" -- env REELSHELF_ROOT="$release" DATABASE_PATH="$database" "$@"
}
if systemctl is-active --quiet "$SERVICE"; then systemctl stop "$SERVICE"; fi
if [[ $mode != repair && -f $database ]]; then
    backup=$backup_dir/reelshelf-$(date -u +%Y%m%dT%H%M%SZ)-$(basename "$release").sqlite
    if ! run_cli BACKUP_PATH="$backup" "$release/reelshelf" backup; then
        [[ -n $old_release ]] && systemctl start "$SERVICE"
        die 'Не удалось создать резервную копию. Обновление отменено.'
    fi
fi
if ! run_cli "$release/reelshelf" migrate; then
    if [[ -n $old_release && -x $old_release/reelshelf ]]; then systemctl start "$SERVICE" || true; fi
    die 'Миграции завершились ошибкой. Проверьте журнал и резервную копию.'
fi
# Only initialize paths that are unset; preserve prior settings and library history.
runuser -u "$ACCOUNT" -- python3 - "$database" "$media_dir" "$download_dir" <<'PY'
import sqlite3, sys
with sqlite3.connect(sys.argv[1]) as db:
    db.execute("""UPDATE app_settings SET media_path=coalesce(media_path, ?),
        downloads_path=coalesce(downloads_path, ?), revision=revision+1
        WHERE id=1 AND (media_path IS NULL OR downloads_path IS NULL)""", sys.argv[2:])
PY

# Unit arguments use quoted systemd syntax, with literal percent escaping.
unit_path() {
    local value=$1
    value=${value//\\/\\\\}; value=${value//\"/\\\"}; value=${value//%/%%}
    printf '"%s"' "$value"
}
{
    cat <<UNIT
[Unit]
Description=ReelShelf media library
After=network-online.target
Wants=network-online.target
RequiresMountsFor=$(unit_path "$db_dir") $(unit_path "$backup_dir") $(unit_path "$media_dir") $(unit_path "$download_dir")
UNIT
    cat <<UNIT

[Service]
Type=simple
User=$ACCOUNT
Group=$ACCOUNT
WorkingDirectory=$INSTALL/current
Environment=REELSHELF_ROOT=$INSTALL/current
EnvironmentFile=$CONFIG/reelshelf.env
UNIT
    for mount in "$db_mount" "$backup_mount" "$media_mount" "$download_mount"; do
        if [[ $mount != none ]]; then printf 'ExecStartPre=/usr/bin/mountpoint -q -- %s\n' "$(unit_path "$mount")"; fi
    done
    cat <<UNIT
ExecStart=$INSTALL/current/reelshelf serve
Restart=on-failure
RestartSec=3
TimeoutStopSec=130
UMask=0007
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
UNIT
} > "$work/reelshelf.service"
if [[ $mode == install ]]; then install -m 0600 "$work/reelshelf.env" "$CONFIG/reelshelf.env"; fi
install -m 0644 "$work/reelshelf.service" "/etc/systemd/system/$SERVICE"
ln -sfn "$release" "$INSTALL/.current-new"
mv -Tf "$INSTALL/.current-new" "$INSTALL/current"
printf '%s\n' "$db_dir" "$backup_dir" "$media_dir" "$download_dir" "$db_mount" "$backup_mount" "$media_mount" "$download_mount" "$port" "$host" > "$work/installation"
install -m 0600 "$work/installation" "$CONFIG/installation"
systemctl daemon-reload
systemctl enable --now "$SERVICE"
for ((i=0; i<30; i++)); do
    if systemctl is-active --quiet "$SERVICE" && curl -fsS --max-time 2 "http://127.0.0.1:$port/api/health/ready" >/dev/null 2>&1; then
        say 'ReelShelf запущен: API и медиатека готовы.'
        # Check the Transmission RPC handshake without exposing credentials.
        python3 - "$CONFIG/reelshelf.env" <<'PYRPC' || say 'Transmission недоступен. Проверьте URL, учётные данные, сетевой доступ и общую группу.'
import base64, json, shlex, sys, urllib.error, urllib.request
config = {}
for line in open(sys.argv[1]):
    if line.strip() and not line.lstrip().startswith(("#", ";")):
        key, value = line.strip().split("=", 1)
        config[key] = " ".join(shlex.split(value))
url = config.get("TRANSMISSION_URL")
if not url:
    print("Transmission не настроен.")
    sys.exit(0)
headers = {"Content-Type": "application/json"}
if config.get("TRANSMISSION_USERNAME") or config.get("TRANSMISSION_PASSWORD"):
    credentials = config.get("TRANSMISSION_USERNAME", "") + ":" + config.get("TRANSMISSION_PASSWORD", "")
    headers["Authorization"] = "Basic " + base64.b64encode(credentials.encode()).decode()
body = b'{"method":"session-get"}'
try:
    for _ in range(2):
        try:
            request = urllib.request.Request(url, data=body, headers=headers)
            with urllib.request.urlopen(request, timeout=5) as response:
                if json.load(response).get("result") != "success":
                    raise RuntimeError("RPC failed")
            print("Transmission RPC доступен.")
            break
        except urllib.error.HTTPError as error:
            if error.code != 409 or not error.headers.get("X-Transmission-Session-Id"):
                raise
            headers["X-Transmission-Session-Id"] = error.headers["X-Transmission-Session-Id"]
    else:
        sys.exit(1)
except Exception:
    sys.exit(1)
PYRPC
        say "Откройте http://<IP-контейнера>:$port (или используйте reverse proxy)."
        say "Служба: systemctl status $SERVICE; журнал: journalctl -u $SERVICE -n 100"
        exit 0
    fi
    sleep 1
done
journalctl -u "$SERVICE" -n 30 --no-pager >&2 || true
die 'Проверка готовности не прошла. Используйте журнал службы; резервная копия и предыдущий релиз сохранены.'
