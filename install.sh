#!/usr/bin/env bash
set -Eeuo pipefail

SOURCE=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=scripts/linux-common.sh
. "$SOURCE/scripts/linux-common.sh"

if [[ ${1:-} == --help ]]; then
    echo 'Запуск: bash install.sh [install|update|repair|dependencies|repository|account|paths|transmission|config|diagnose|backup]'
    exit 0
fi
[[ $# -le 1 ]] || { die 'Неизвестный аргумент.'; exit 1; }
require_linux
[[ -t 0 ]] || { die 'Требуется интерактивный терминал.'; exit 1; }
lock_installation
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

show_mapping() {
    say 'Сопоставление UID/GID контейнера:'
    cat /proc/self/uid_map /proc/self/gid_map >&2
    if id "$ACCOUNT" >/dev/null 2>&1 && getent group "$ACCOUNT" >/dev/null; then
        local uid gid host_uid host_gid
        uid=$(id -u "$ACCOUNT"); gid=$(getent group "$ACCOUNT" | cut -d: -f3)
        host_uid=$(awk -v id="$uid" '$1<=id && id<$1+$3 { print $2+id-$1; exit }' /proc/self/uid_map)
        host_gid=$(awk -v id="$gid" '$1<=id && id<$1+$3 { print $2+id-$1; exit }' /proc/self/gid_map)
        say "reelshelf: UID=$uid GID=$gid; на хосте: UID=${host_uid:-не сопоставлен} GID=${host_gid:-не сопоставлен}"
    fi
}

account_action() {
    if ! getent group "$ACCOUNT" >/dev/null; then
        confirm "Создать системную группу $ACCOUNT?" || return 1
        groupadd --system "$ACCOUNT"
    fi
    if ! id "$ACCOUNT" >/dev/null 2>&1; then
        confirm "Создать системного пользователя $ACCOUNT?" || return 1
        useradd --system --gid "$ACCOUNT" --home-dir "$INSTALL" --no-create-home --shell /usr/sbin/nologin "$ACCOUNT"
    fi
    [[ $(id -u "$ACCOUNT") != 0 && $(getent group "$ACCOUNT" | cut -d: -f3) != 0 ]] || { die 'Системный пользователь и группа не могут иметь UID/GID 0.'; return 1; }
    if ! id -nG "$ACCOUNT" | tr ' ' '\n' | grep -Fxq "$ACCOUNT"; then
        confirm "Добавить пользователя в группу $ACCOUNT?" || return 1
        usermod -aG "$ACCOUNT" "$ACCOUNT"
    fi
    id "$ACCOUNT"
    show_mapping
}

repository_action() {
    apt_missing git ca-certificates
    git -c safe.directory="$SOURCE" -C "$SOURCE" status --short --branch
    if [[ -n $(git -c safe.directory="$SOURCE" -C "$SOURCE" status --porcelain) ]]; then
        say 'Обнаружены локальные изменения. Сохраните их перед git pull.'
        return 1
    fi
    if confirm 'Получить обновления текущей ветки (git pull --ff-only)?'; then
        git -c safe.directory="$SOURCE" -C "$SOURCE" pull --ff-only
        say 'Исходники обновлены. Запустите мастер повторно, чтобы загрузить его новую версию.'
    fi
}

validate_path() {
    local path=$1
    [[ $path == /* && $path != *$'\n'* && $path != *$'\r'* && $path != *$'\t'* ]] || { die 'Укажите абсолютный путь без управляющих символов.'; return 1; }
    path=$(realpath -m -- "$path")
    case $path in /|/etc|/etc/*|/usr|/usr/*|/bin|/bin/*|/sbin|/sbin/*|/lib*|/proc|/proc/*|/sys|/sys/*|/dev|/dev/*|/run|/run/*|/root|/home|/var|/var/lib|/mnt|/media|/opt|/opt/reelshelf|/opt/reelshelf/*|/opt/reelshelf-tools|/opt/reelshelf-tools/*)
        die "Выберите отдельный каталог данных: $path"; return 1 ;;
    esac
    printf '%s' "$path"
}
path_input() { local path; path=$(ask "$1" "$2") && validate_path "$path"; }
show_storage() {
    say 'Доступные файловые системы:'
    findmnt -rn -o TARGET,FSTYPE,SOURCE | awk '$1=="/" || $1 !~ /^\/(proc|sys|dev|run)(\/|$)/' >&2
    say 'Каталоги под /mnt, /media, /srv (до двух уровней):'
    for directory in /mnt /media /srv; do
        if [[ -d $directory ]]; then
            find "$directory" -mindepth 1 -maxdepth 2 -type d -print >&2 || say "Не удалось прочитать все каталоги внутри $directory."
        fi
    done
}
mount_for() {
    local path=$1 saved=${2:-} probe=$1 mount default_mount=none expected
    while [[ ! -e $probe ]]; do probe=$(dirname -- "$probe"); done
    mount=$(findmnt --json -o TARGET --target "$probe" | python3 -c 'import json,sys; print(json.load(sys.stdin)["filesystems"][0]["target"])')
    say "$path — ${mount} ($(findmnt -n -o FSTYPE --target "$probe"))"
    [[ $mount == / ]] || default_mount=$mount
    [[ -z $saved || $saved == none ]] || default_mount=$saved
    if [[ $path == /mnt/* || $path == /media/* ]]; then
        if [[ $mount == / ]]; then say 'Внимание: путь находится на корневой ФС. Если ожидается том Proxmox, укажите его фактическую точку монтирования.'; fi
    fi
    expected=$(ask 'Обязательная точка монтирования (none — локальный каталог)' "$default_mount")
    if [[ $expected != none ]]; then
        [[ $expected == /* ]] || { die 'Точка монтирования должна быть абсолютной.'; return 1; }
        expected=$(realpath -m -- "$expected")
        check_required_mount "$expected" "$path" || return 1
    fi
    printf '%s' "$expected"
}
permission_hint() {
    local dir=$1 host_gid
    namei -l -- "$dir" >&2 || true
    show_mapping
    if ! getent group "$ACCOUNT" >/dev/null; then return 0; fi
    host_gid=$(awk -v id="$(getent group "$ACCOUNT" | cut -d: -f3)" '$1<=id && id<$1+$3 { print $2+id-$1; exit }' /proc/self/gid_map)
    if [[ -n $host_gid ]]; then
        say "Если это bind-mount, на хосте Proxmox найдите исходный каталог (pct config <CTID>) и назначьте GID $host_gid / права g+rwx и setgid."
        say "Пример на хосте: chgrp $host_gid <путь-на-хосте>; chmod g+rwx,g+s <путь-на-хосте>"
    fi
}
can_write() {
    runuser -u "$1" -- bash -c 'test -r "$1" && test -w "$1" && test -x "$1" && f=$(mktemp "$1/.reelshelf-write.XXXXXX") && rm -- "$f"' _ "$2"
}
can_hardlink() {
    runuser -u "$1" -- bash -c 'f=$(mktemp "$1/.reelshelf-link.XXXXXX") || exit 1; if ln -- "$f" "$f.link"; then rm -f -- "$f" "$f.link"; else rm -f -- "$f"; exit 1; fi' _ "$2"
}
prepare_dir() {
    local dir=$1 access=$2
    if [[ ! -d $dir ]]; then
        confirm "Создать каталог $dir?" || return 1
        mkdir -p -- "$dir"
        chown "$ACCOUNT:$ACCOUNT" -- "$dir" && chmod "$access" -- "$dir" || { permission_hint "$dir"; return 1; }
    fi
    say "$(stat -c '%A %U:%G (%u:%g) %n' "$dir")"
    if ! can_write "$ACCOUNT" "$dir"; then
        if [[ $access == 0700 ]]; then
            confirm "Назначить владельца $ACCOUNT и права 0700?" || { permission_hint "$dir"; return 1; }
            chown "$ACCOUNT:$ACCOUNT" -- "$dir" && chmod 0700 -- "$dir" || { permission_hint "$dir"; return 1; }
        else
            confirm "Назначить группу $ACCOUNT, g+rwx и setgid?" || { permission_hint "$dir"; return 1; }
            chgrp "$ACCOUNT" -- "$dir" && chmod g+rwx,g+s -- "$dir" || { permission_hint "$dir"; return 1; }
        fi
    elif [[ $access == 2770 && ( $(stat -c %G "$dir") != "$ACCOUNT" || ! -g $dir ) ]]; then
        if confirm "Установить общую группу $ACCOUNT и setgid для $dir?"; then
            if ! chgrp "$ACCOUNT" -- "$dir" || ! chmod g+rwx,g+s -- "$dir"; then
                permission_hint "$dir"
                say 'Фактическая запись доступна; текущие права сохранены.'
            fi
        fi
    fi
    if ! can_write "$ACCOUNT" "$dir"; then permission_hint "$dir"; die "Нет доступа на запись: $dir"; return 1; fi
    if ! can_hardlink "$ACCOUNT" "$dir"; then permission_hint "$dir"; die "Не удалось создать жёсткую ссылку в $dir. Проверьте права и тип файловой системы."; return 1; fi
    say "OK: $ACCOUNT может читать, записывать и создавать жёсткие ссылки в $dir"
}
read_media_paths() {
    media_dir=''; download_dir=''
    if [[ -f $database ]] && [[ $(sqlite3 -readonly "$database" "SELECT count(*) FROM sqlite_master WHERE name='app_settings' AND type='table';") == 1 ]]; then
        media_dir=$(sqlite3 -readonly "$database" 'SELECT coalesce(media_path, "") FROM app_settings WHERE id=1;')
        download_dir=$(sqlite3 -readonly "$database" 'SELECT coalesce(downloads_path, "") FROM app_settings WHERE id=1;')
    fi
}
load_saved_paths() {
    local root
    root=$(installed_root || true)
    read_database "${root:-$INSTALL/current}"
    check_database_mounts
    read_media_paths
    local saved_media_mount=none saved_download_mount=none
    if [[ -f $STATE_FILE ]]; then
        local state=()
        mapfile -t state < "$STATE_FILE"
        if ((${#state[@]} == 10)); then
            media_dir=${media_dir:-${state[2]}}; download_dir=${download_dir:-${state[3]}}
            saved_media_mount=${state[6]}; saved_download_mount=${state[7]}
        fi
    fi
    media_mount=$(env_get MEDIA_MOUNT "$saved_media_mount"); download_mount=$(env_get DOWNLOADS_MOUNT "$saved_download_mount")
    media_dir=${media_dir:-/srv/reelshelf/media}; download_dir=${download_dir:-/srv/reelshelf/downloads}
}
configure_transmission_mount_guard() {
    local download_mount download_dir dropin mount_unit
    systemctl cat transmission-daemon.service >/dev/null 2>&1 || return 0
    load_saved_paths
    dropin=/etc/systemd/system/transmission-daemon.service.d/reelshelf-mount.conf
    if [[ -z $download_mount || $download_mount == none ]]; then
        if [[ -f $dropin ]]; then
            rm -f -- "$dropin"
            rmdir --ignore-fail-on-non-empty -- "$(dirname "$dropin")" 2>/dev/null || true
            systemctl daemon-reload
        fi
        return 0
    fi
    mount_unit=$(systemd-escape --path --suffix=mount -- "$download_mount")
    install -d -m 0755 "$(dirname "$dropin")"
    {
        cat <<UNIT
# Managed by the ReelShelf installer. Transmission settings.json is not modified.
[Unit]
Description=Require ReelShelf mandatory download storage
RequiresMountsFor=$(unit_path "$download_dir")
BindsTo=$mount_unit
After=$mount_unit
StartLimitIntervalSec=0

[Service]
ExecStartPre=/usr/bin/mountpoint -q -- $(unit_path "$download_mount")
Restart=always
RestartSec=3
UNIT
    } > "$dropin"
    systemctl daemon-reload
}

save_paths() {
    install -d -m 0750 "$CONFIG"
    printf '%s\n' "$db_dir" "$backup_dir" "$media_dir" "$download_dir" "$db_mount" "$backup_mount" "$media_mount" "$download_mount" "$port" "$host" > "$work/installation"
    install -m 0600 "$work/installation" "$STATE_FILE"
    env_set DATABASE_PATH "$database" MEDIA_MOUNT "$media_mount" DOWNLOADS_MOUNT "$download_mount"
}
paths_action() {
    apt_missing python3 sqlite3 util-linux
    account_action
    show_storage
    load_saved_paths
    local current_db=$database current_media='' current_download='' probe dir inaccessible
    local previous_media=$media_dir previous_download=$download_dir
    if [[ -f $database ]]; then
        read_media_paths; current_media=$media_dir; current_download=$download_dir
        media_dir=${media_dir:-$previous_media}; download_dir=${download_dir:-$previous_download}
        say "Существующая SQLite: $database"
    else
        db_dir=$(path_input 'Каталог SQLite (локальный диск)' "$db_dir")
        database=$db_dir/$(basename -- "$current_db")
    fi
    backup_dir=$(path_input 'Каталог резервных копий' "$backup_dir")
    if [[ -n $current_media ]]; then say "Медиатека из SQLite: $current_media (смена через веб-интерфейс)."; media_dir=$(validate_path "$current_media")
    else media_dir=$(path_input 'Каталог медиатеки' "$media_dir"); fi
    if [[ -n $current_download ]]; then say "Загрузки из SQLite: $current_download (смена через веб-интерфейс)."; download_dir=$(validate_path "$current_download")
    else download_dir=$(path_input 'Каталог загрузок Transmission' "$download_dir"); fi
    local left right
    for left in "$media_dir" "$download_dir"; do
        for right in "$db_dir" "$backup_dir"; do
            [[ $left != "$right" && $left != "$right/"* && $right != "$left/"* ]] || { die 'Каталоги медиаданных и SQLite/копий пересекаются.'; return 1; }
        done
    done
    [[ $media_dir != "$download_dir" && $media_dir != "$download_dir/"* && $download_dir != "$media_dir/"* ]] || { die 'Медиатека и загрузки должны быть отдельными каталогами.'; return 1; }
    [[ $backup_dir != "$db_dir" && $db_dir != "$backup_dir/"* ]] || { die 'Выберите отдельный каталог бэкапов.'; return 1; }
    db_mount=$(mount_for "$db_dir" "$db_mount")
    backup_mount=$(mount_for "$backup_dir" "$backup_mount")
    media_mount=$(mount_for "$media_dir" "$media_mount")
    download_mount=$(mount_for "$download_dir" "$download_mount")
    probe=$db_dir; while [[ ! -e $probe ]]; do probe=$(dirname -- "$probe"); done
    case $(findmnt -n -o FSTYPE --target "$probe") in nfs*|cifs|smb*|fuse.sshfs) die 'SQLite должна храниться на локальной файловой системе.'; return 1 ;; esac
    confirm 'Проверить и подготовить выбранные каталоги?' || return 1
    prepare_dir "$db_dir" 0700
    prepare_dir "$backup_dir" 0700
    prepare_dir "$media_dir" 2770
    prepare_dir "$download_dir" 2770
    for dir in "$media_dir" "$download_dir"; do
        inaccessible=$(runuser -u "$ACCOUNT" -- find "$dir" -xdev \( -type d \( ! -readable -o ! -writable -o ! -executable \) -o -type f ! -readable \) -print -quit 2>/dev/null || true)
        [[ -z $inaccessible ]] || say "Недоступный объект: $inaccessible"
        if confirm "Исправить групповые права существующих файлов рекурсивно в $dir?"; then
            if ! find "$dir" -xdev -type d -exec chgrp "$ACCOUNT" -- {} + -exec chmod g+rwx,g+s -- {} + || ! find "$dir" -xdev -type f -exec chgrp "$ACCOUNT" -- {} + -exec chmod g+rw -- {} +; then
                permission_hint "$dir"; say 'Не все права удалось изменить.'
            fi
        fi
    done
    local file
    for file in "$database" "$database-wal" "$database-shm"; do
        if [[ -e $file ]] && ! runuser -u "$ACCOUNT" -- test -w "$file"; then
            confirm "Передать файл $file пользователю $ACCOUNT?" || return 1
            chown "$ACCOUNT:$ACCOUNT" -- "$file" && chmod 600 -- "$file"
        fi
    done
    if [[ $(stat -c %d "$media_dir") == $(stat -c %d "$download_dir") ]]; then say 'Медиатека и загрузки находятся на одной файловой системе.'; else say 'Медиатека и загрузки находятся на разных файловых системах: при импорте потребуется копирование.'; fi
    save_paths
    say 'Каталоги проверены и сохранены. Настройки новой базы будут заполнены после миграций.'
}

configure_action() {
    apt_missing python3
    local host port secure language token log_level trusted
    host=$(ask 'HTTP-адрес' "$(env_get HOST 0.0.0.0)")
    port=$(ask 'HTTP-порт' "$(env_get PORT 3000)")
    [[ $host == 127.0.0.1 || $host == 0.0.0.0 ]] || { die 'Выберите 127.0.0.1 или 0.0.0.0.'; return 1; }
    [[ $port =~ ^[0-9]{1,5}$ ]] && ((10#$port >= 1 && 10#$port <= 65535)) || { die 'Недопустимый порт.'; return 1; }
    secure=$(ask 'HTTPS через reverse proxy / secure cookies (true/false)' "$(env_get AUTH_SECURE_COOKIES false)")
    [[ $secure == true || $secure == false ]] || { die 'Выберите true или false.'; return 1; }
    trusted=$(ask 'Доверенные reverse proxy (IP/CIDR через запятую; пусто — прямое подключение)' "$(env_get TRUSTED_PROXIES '')")
    case $trusted in
        *$'\n'*|*$'\r'*|*$'\t'*) die 'Недопустимые управляющие символы в TRUSTED_PROXIES.'; return 1 ;;
    esac
    if [[ -n $trusted && ! $trusted =~ ^[0-9A-Fa-f.,:/\ -]+$ ]]; then die 'Укажите IP-адреса или CIDR через запятую.'; return 1; fi
    language=$(ask 'Язык TMDB' "$(env_get TMDB_LANGUAGE ru-RU)")
    [[ $language =~ ^[a-z]{2}-[A-Z]{2}$ ]] || { die 'Формат языка: ru-RU.'; return 1; }
    log_level=$(ask 'Уровень логирования (debug/info/warn/error/silent)' "$(env_get LOG_LEVEL info)")
    case $log_level in debug|info|warn|error|silent) ;; *) die 'Недопустимый уровень логирования.'; return 1 ;; esac
    env_set HOST "$host" PORT "$((10#$port))" AUTH_SECURE_COOKIES "$secure" TRUSTED_PROXIES "$trusted" TMDB_LANGUAGE "$language" LOG_LEVEL "$log_level"
    if [[ -z $(env_get TMDB_API_TOKEN) ]]; then
        token=$(secret 'TMDB API Read Access Token (Enter — пропустить)')
        [[ -z $token ]] || env_set TMDB_API_TOKEN "$token"
    elif confirm 'TMDB-токен уже настроен. Заменить его?'; then
        token=$(secret 'Новый TMDB-токен (Enter — отключить)')
        env_set TMDB_API_TOKEN "$token"
    fi
    say "Конфигурация сохранена: $ENV_FILE (0600)"
}

restart_after_configuration() {
    if systemctl is-active --quiet "$SERVICE" && confirm 'Перезапустить ReelShelf, чтобы применить конфигурацию?'; then
        systemctl restart "$SERVICE"
        local root; root=$(installed_root)
        read_database "$root"
        wait_health live
    fi
}
config_stage() { configure_action; restart_after_configuration; }
transmission_stage() { transmission_action; restart_after_configuration; }

transmission_action() {
    apt_missing python3 sqlite3 util-linux
    account_action
    load_saved_paths
    local mode url username password local_account settings candidate rpc_port
    local default_mode=existing
    if [[ -z $(env_get TRANSMISSION_URL) ]] && ! systemctl cat transmission-daemon.service >/dev/null 2>&1; then default_mode=local; fi
    mode=$(ask 'Transmission: local (установить/настроить), existing (подключить), check (проверить), skip (отключить)' "$default_mode")
    case $mode in
        check) python3 "$HELPER" rpc "$ENV_FILE"; return ;;
        skip)
            if confirm 'Отключить интеграцию ReelShelf с Transmission?'; then env_unset TRANSMISSION_URL TRANSMISSION_USERNAME TRANSMISSION_PASSWORD; fi
            return ;;
        existing)
            url=$(ask 'URL Transmission RPC' "$(env_get TRANSMISSION_URL http://127.0.0.1:9091/transmission/rpc)")
            username=$(ask 'Имя пользователя RPC (none — без авторизации)' "$(env_get TRANSMISSION_USERNAME reelshelf)")
            [[ $username != none ]] || username=''
            password=$(secret 'Пароль RPC (Enter — сохранить имеющийся)')
            if [[ -z $password ]]; then password=$(env_get TRANSMISSION_PASSWORD); fi
            if [[ -z $username ]]; then password=''; fi
            local_account=$(ask 'Системный пользователь локального демона (none — удалённый)' none)
            if [[ $local_account != none ]]; then
                id "$local_account" >/dev/null || { die 'Пользователь не существует.'; return 1; }
                usermod -aG "$ACCOUNT" "$local_account"
                if [[ -d $download_dir ]] && ! can_write "$local_account" "$download_dir"; then permission_hint "$download_dir"; die 'Transmission не может записывать в каталог загрузок.'; return 1; fi
                if [[ -d $download_dir ]] && ! can_hardlink "$local_account" "$download_dir"; then permission_hint "$download_dir"; die 'Transmission не может создавать жёсткие ссылки в каталоге загрузок.'; return 1; fi
                configure_transmission_mount_guard
                if confirm 'Перезапустить локальный transmission-daemon для применения группы?'; then systemctl restart transmission-daemon.service; fi
            fi
            ;;
        local)
            [[ -f $STATE_FILE && -d $download_dir ]] || { die 'Сначала выполните настройку каталогов.'; return 1; }
            check_required_mount "$download_mount" "$download_dir"
            apt_missing transmission-daemon
            confirm 'Настроить локальный Transmission? Существующие torrents сохраняются, конфигурация будет скопирована.' || return 1
            local_account=$(systemctl show transmission-daemon.service -p User --value)
            local_account=${local_account:-debian-transmission}
            id "$local_account" >/dev/null || { die 'Не удалось определить пользователя Transmission.'; return 1; }
            usermod -aG "$ACCOUNT" "$local_account"
            can_write "$local_account" "$download_dir" || { permission_hint "$download_dir"; die 'Transmission не может записывать в каталог загрузок.'; return 1; }
            can_hardlink "$local_account" "$download_dir" || { permission_hint "$download_dir"; die 'Transmission не может создавать жёсткие ссылки в каталоге загрузок.'; return 1; }
            settings=''
            for candidate in /etc/transmission-daemon/settings.json /var/lib/transmission-daemon/.config/transmission-daemon/settings.json /var/lib/transmission-daemon/info/settings.json; do
                if [[ -f $candidate ]]; then
                    say "Найден конфигурационный файл: $candidate -> $(readlink -f "$candidate")"
                    [[ -n $settings ]] || settings=$candidate
                fi
            done
            [[ -n $settings ]] || settings=/etc/transmission-daemon/settings.json
            settings=$(ask 'Активный settings.json (проверьте systemctl cat transmission-daemon)' "$settings")
            [[ -f $settings && $settings == /* ]] || { die 'Файл конфигурации не найден.'; return 1; }
            settings=$(readlink -f "$settings")
            rpc_port=$(ask 'RPC-порт Transmission' 9091)
            [[ $rpc_port =~ ^[0-9]{1,5}$ ]] && ((10#$rpc_port >= 1 && 10#$rpc_port <= 65535)) || { die 'Недопустимый порт RPC.'; return 1; }
            rpc_port=$((10#$rpc_port))
            username=$(ask 'Имя пользователя RPC' reelshelf)
            password=$(secret 'Новый пароль RPC')
            [[ -n $password ]] || { die 'Пароль RPC не может быть пустым.'; return 1; }
            systemctl stop transmission-daemon.service
            install -d -m 0700 "$CONFIG/transmission-backups"
            install -m 0600 "$settings" "$CONFIG/transmission-backups/settings-$(date -u +%Y%m%dT%H%M%SZ)-$$.json"
            if ! printf '%s\0' "$username" "$password" "$download_dir" "$rpc_port" | python3 -c '
import json, pathlib, sys
user, password, downloads, port, _ = sys.stdin.buffer.read().decode().split("\0")
path = pathlib.Path(sys.argv[1])
settings = json.loads(path.read_text())
updates = {"rpc-enabled": True, "rpc-port": int(port), "rpc-url": "/transmission/", "rpc-bind-address": "127.0.0.1", "rpc-whitelist-enabled": True, "rpc-whitelist": "127.0.0.1", "rpc-authentication-required": True, "rpc-username": user, "rpc-password": password, "download-dir": downloads, "umask": 2}
modern = "rpc_bind_address" in settings or "download_dir" in settings
config_dirs = (path.parent, pathlib.Path("/var/lib/transmission-daemon/info"),
               pathlib.Path("/var/lib/transmission-daemon/.config/transmission-daemon"))
saved_tasks = any(directory.is_dir() and any(entry.is_file() for entry in directory.iterdir())
                  for config_dir in config_dirs for directory in (config_dir / "torrents", config_dir / "resume"))
if not saved_tasks:
    updates["incomplete-dir-enabled"] = False
    for key in ("incomplete-dir-enabled", "incomplete_dir_enabled"):
        if key in settings:
            settings[key] = False
else:
    print("Сохранены прежние задачи Transmission. Настройка incomplete-каталога не изменена.", file=sys.stderr)
settings.update({(key.replace("-", "_") if modern else key): value for key, value in updates.items()})
path.write_text(json.dumps(settings, indent=4)+"\n")
' "$settings"; then
                systemctl start transmission-daemon.service || true
                die 'Не удалось обновить настройки Transmission.'; return 1
            fi
            configure_transmission_mount_guard
            systemctl enable --now transmission-daemon.service
            url=http://127.0.0.1:$rpc_port/transmission/rpc
            ;;
        *) die 'Неизвестный режим Transmission.'; return 1 ;;
    esac
    python3 - "$url" <<'PY'
import sys, urllib.parse
url = urllib.parse.urlsplit(sys.argv[1])
if url.scheme not in ('http', 'https') or not url.hostname or url.username is not None:
    raise SystemExit('Некорректный URL RPC.')
PY
    env_set TRANSMISSION_URL "$url" TRANSMISSION_USERNAME "$username" TRANSMISSION_PASSWORD "$password"
    if ! python3 "$HELPER" rpc "$ENV_FILE"; then say 'Проверьте RPC URL, имя и пароль. Конфигурация сохранена, можно повторить этап.'; return 1; fi
}

write_service() {
    local root=$1 unit=/etc/systemd/system/$SERVICE mount
    load_saved_paths
    {
        cat <<UNIT
[Unit]
Description=ReelShelf media library
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0
RequiresMountsFor=$(unit_path "$db_dir") $(unit_path "$backup_dir") $(unit_path "$media_dir") $(unit_path "$download_dir")

[Service]
Type=simple
User=$ACCOUNT
Group=$ACCOUNT
WorkingDirectory=$root
Environment=REELSHELF_ROOT=$root
EnvironmentFile=$ENV_FILE
UNIT
        for mount in "$db_mount" "$backup_mount" "$media_mount" "$download_mount"; do
            if [[ -n $mount && $mount != none ]]; then printf 'ExecStartPre=/usr/bin/mountpoint -q -- %s\n' "$(unit_path "$mount")"; fi
        done
        cat <<UNIT
ExecStart=$root/reelshelf serve
Restart=on-failure
RestartSec=3
TimeoutStopSec=130
UMask=0007
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
UNIT
    } > "$work/reelshelf.service"
    if [[ -f $unit ]] && ! cmp -s "$unit" "$work/reelshelf.service"; then
        confirm 'Обновить существующий systemd unit ReelShelf (с сохранением копии)?' || return 1
        install -m 0644 "$unit" "$CONFIG/reelshelf.service.previous"
    fi
    install -m 0644 "$work/reelshelf.service" "$unit"
    systemctl daemon-reload
}
initialize_paths() {
    load_saved_paths
    runuser -u "$ACCOUNT" -- python3 - "$database" "$media_dir" "$download_dir" <<'PY'
import sqlite3, sys
with sqlite3.connect(sys.argv[1]) as db:
    db.execute("""UPDATE app_settings SET media_path=coalesce(media_path, ?),
        downloads_path=coalesce(downloads_path, ?), revision=revision+1
        WHERE id=1 AND (media_path IS NULL OR downloads_path IS NULL)""", sys.argv[2:])
PY
}
start_service() {
    local root secret
    root=$(installed_root) || { die 'Приложение ещё не установлено.'; return 1; }
    read_database "$root"
    systemctl enable --now "$SERVICE"
    if ! wait_health live; then die 'Служба не прошла проверку API. Проверьте журнал.'; return 1; fi
    if ! python3 - "$port" <<'PY'
import sys, urllib.request
try:
    with urllib.request.urlopen(f'http://127.0.0.1:{sys.argv[1]}/api/health/ready', timeout=3) as r:
        print(r.read().decode())
except OSError:
    sys.exit(1)
PY
    then say 'API доступен, readiness ещё не готова. Проверьте настройки и монтирование.'; fi
    python3 "$HELPER" rpc "$ENV_FILE" || say 'Transmission недоступен. Повторите этап настройки RPC.'
    if secret=$(runuser -u "$ACCOUNT" -- env -i PATH=/usr/bin:/bin REELSHELF_ROOT="$root" DATABASE_PATH="$database" "$root/reelshelf" setup-secret 2>/dev/null); then
        say "Секрет первичной настройки: $secret"
        say 'Он действует до создания администратора. Если секрет утерян, выполните на сервере:'
        say "sudo runuser -u $ACCOUNT -- env REELSHELF_ROOT=$root DATABASE_PATH=$database $root/reelshelf setup-secret"
    fi
    say "ReelShelf: http://<IP-контейнера>:$port"
}

full_action() {
    ensure_build_tools
    account_action
    paths_action
    configure_action
    if confirm 'Настроить Transmission сейчас?'; then transmission_action; fi
    if confirm 'Собрать и развернуть ReelShelf?'; then
        local root
        root=$(installed_root || true)
        root=${root:-$INSTALL/current}
        local release_dir; release_dir=$(mktemp -d "$work/release.XXXXXX")
        build_release "$release_dir"
        write_service "$root"
        deploy_release "$release_dir"
        initialize_paths
        start_service
    fi
}
repair_action() {
    paths_action
    configure_transmission_mount_guard
    local root; root=$(installed_root) || { say 'Каталоги подготовлены. Для сборки выберите полную установку.'; return 0; }
    write_service "$root"
    initialize_paths
    systemctl restart "$SERVICE"
    start_service
}
backup_action() {
    apt_missing python3 sqlite3 util-linux
    local root; root=$(installed_root) || { die 'Приложение ещё не установлено.'; return 1; }
    read_database "$root"
    backup_database "$root"
}
diagnose_action() {
    say "Система: $PRETTY_NAME; $(uname -m); PID 1: $(ps -p 1 -o comm=)"
    set_tool_path
    local program dir root
    for program in git python3 sqlite3 cc go node npm pnpm transmission-daemon; do
        if command -v "$program" >/dev/null; then say "$program: $(command -v "$program")"; else say "$program: отсутствует"; fi
    done
    if command -v go >/dev/null; then go version || true; fi
    if command -v node >/dev/null; then node --version || true; fi
    if command -v git >/dev/null; then git --version || true; fi
    if command -v sqlite3 >/dev/null; then sqlite3 --version || true; fi
    if command -v npm >/dev/null; then npm --version || true; fi
    if command -v pnpm >/dev/null; then pnpm --version || true; fi
    show_mapping
    show_storage
    root=$(installed_root || true); say "Установка: ${root:-отсутствует}"
    if [[ -f $ENV_FILE ]] && command -v python3 >/dev/null && command -v sqlite3 >/dev/null; then
        if (load_saved_paths || exit 1; for dir in "$db_dir" "$backup_dir" "$media_dir" "$download_dir"; do
            if [[ -d $dir ]]; then
                stat -c '%A %U:%G (%u:%g) %n' "$dir" >&2
                if id "$ACCOUNT" >/dev/null 2>&1 && can_write "$ACCOUNT" "$dir"; then
                    if can_hardlink "$ACCOUNT" "$dir"; then say '  OK: запись и жёсткие ссылки доступны'; else say '  Ошибка: жёсткие ссылки недоступны'; permission_hint "$dir"; fi
                else say '  Ошибка доступа'; permission_hint "$dir"; fi
            else say "Отсутствует: $dir"; fi
        done
        local daemon_user
        daemon_user=$(systemctl show transmission-daemon.service -p User --value 2>/dev/null || true)
        if [[ -n $daemon_user ]] && id "$daemon_user" >/dev/null 2>&1; then
            if can_write "$daemon_user" "$download_dir"; then say "OK: $daemon_user может записывать в $download_dir"; else say "Ошибка: $daemon_user не может записывать в $download_dir"; fi
        fi); then :; else say 'Проверьте конфигурацию и обязательные точки монтирования.'; fi
        python3 "$HELPER" rpc "$ENV_FILE" || true
    fi
    systemctl status "$SERVICE" transmission-daemon.service --no-pager -n 5 || true
}

update_action() {
    # Release the installer lock before handing control to the updater.
    flock -u 9
    set +e
    bash "$SOURCE/update.sh"
    local result=$?
    set -e
    flock -n 9 || exit 1
    return "$result"
}
select_action() {
    case $1 in
        1|install) action=full_action ;;
        2|update) action=update_action ;;
        3|dependencies) action=ensure_build_tools ;;
        4|repository) action=repository_action ;;
        5|account) action=account_action ;;
        6|paths) action=paths_action ;;
        7|transmission) action=transmission_stage ;;
        8|config) action=config_stage ;;
        9|repair) action=repair_action ;;
        10|diagnose) action=diagnose_action ;;
        11|backup) action=backup_action ;;
        0|exit) action=exit ;;
        *) action='' ;;
    esac
}
if (($#)); then
    select_action "$1"
    [[ -n $action ]] || { die 'Неизвестный режим.'; exit 1; }
    [[ $action != exit ]] || exit 0
    "$action"
    exit 0
fi
while true; do
    say ''
    say 'ReelShelf — нативная установка Linux'
    say "Текущая установка: $(installed_root || echo отсутствует)"
    say ' 1. Полная установка / продолжить незавершённую'
    say ' 2. Обновить приложение'
    say ' 3. Проверить и установить зависимости'
    say ' 4. Обновить исходный репозиторий'
    say ' 5. Пользователь и группа'
    say ' 6. Каталоги, монтирование и права'
    say ' 7. Transmission'
    say ' 8. HTTP, TMDB и конфигурация'
    say ' 9. Проверить права и перезапустить службу'
    say '10. Диагностика'
    say '11. Резервная копия SQLite'
    say ' 0. Выход'
    selection=$(ask 'Выберите этап' 0) || exit 0
    select_action "$selection"
    [[ $action != exit ]] || exit 0
    if [[ -z $action ]]; then say 'Неизвестный пункт.'; continue; fi
    # Capture the result without using the action itself as a conditional.
    set +e
    (set -Eeuo pipefail; trap 'say "Этап прерван (строка $LINENO). Исправьте проблему и повторите этап."' ERR; "$action")
    result=$?
    set -e
    if ((result == 0)); then say 'Этап завершён.'; else say "Этап завершился с кодом $result. Другие этапы доступны."; fi
done
