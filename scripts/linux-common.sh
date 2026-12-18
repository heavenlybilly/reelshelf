# Shared functions for the native installer and updater. Source from Bash.
CONFIG=/etc/reelshelf
ENV_FILE=$CONFIG/reelshelf.env
STATE_FILE=$CONFIG/installation
INSTALL=/opt/reelshelf
TOOLS=/opt/reelshelf-tools
SERVICE=reelshelf.service
ACCOUNT=reelshelf
HELPER=$SOURCE/scripts/linux-config.py

say() { printf '%s\n' "$*" >&2; }
die() { say "Ошибка: $*"; return 1; }
ask() {
    local answer
    read -r -p "$1 [$2]: " answer || return 1
    printf '%s' "${answer:-$2}"
}
confirm() {
    local answer
    read -r -p "$1 [y/N]: " answer || return 1
    answer=${answer,,}
    [[ $answer == y || $answer == yes || $answer == д || $answer == да ]]
}
secret() {
    local answer
    read -r -s -p "$1: " answer || return 1
    say ''
    printf '%s' "$answer"
}
require_linux() {
    [[ $(uname -s) == Linux && $EUID == 0 ]] || { die 'Запустите от root внутри Linux-контейнера.'; return 1; }
    [[ $(ps -p 1 -o comm=) == systemd ]] || { die 'Требуется systemd как PID 1.'; return 1; }
    # shellcheck source=/dev/null
    . /etc/os-release
    [[ ${ID:-} == debian || ${ID:-} == ubuntu ]] || { die 'Поддерживаются Debian и Ubuntu.'; return 1; }
    case $(uname -m) in
        x86_64) go_arch=amd64; node_arch=x64 ;;
        aarch64) go_arch=arm64; node_arch=arm64 ;;
        *) die 'Поддерживаются Linux amd64 и arm64.'; return 1 ;;
    esac
    [[ -f $SOURCE/apps/server-go/go.mod && -f $HELPER ]] || { die 'Запустите из полного клона репозитория.'; return 1; }
}
lock_installation() {
    exec 9>/run/lock/reelshelf-install.lock
    flock -n 9 || { die 'Другой установщик или обновление уже запущены.'; return 1; }
}
apt_missing() {
    local package
    local missing=()
    for package in "$@"; do
        case $package in
            git|python3|sqlite3) if command -v "$package" >/dev/null; then continue; fi ;;
            xz-utils) if command -v xz >/dev/null; then continue; fi ;;
        esac
        if ! dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -qx 'install ok installed'; then missing+=("$package"); fi
    done
    if ((${#missing[@]})); then
        say "Отсутствуют пакеты: ${missing[*]}"
        confirm 'Установить через apt?' || { die 'Установите пакеты и повторите этап.'; return 1; }
        apt-get update && apt-get install -y --no-install-recommends "${missing[@]}"
    fi
}
ensure_system_tools() {
    apt_missing git ca-certificates python3 sqlite3 build-essential xz-utils util-linux
}
set_tool_path() {
    export PATH="$TOOLS/pnpm/bin:$TOOLS/pnpm/node_modules/.bin:$TOOLS/node/bin:$TOOLS/go/bin:/usr/local/go/bin:$PATH"
}
fetch() {
    python3 - "$1" "$2" <<'PY'
import shutil, sys, urllib.request
with urllib.request.urlopen(sys.argv[1], timeout=60) as source, open(sys.argv[2], "wb") as target:
    shutil.copyfileobj(source, target)
PY
}
ensure_build_tools() {
    ensure_system_tools
    set_tool_path
    local required_go required_pnpm version node_file go_file go_sha temp
    required_go=$(awk '$1 == "go" { print $2; exit }' "$SOURCE/apps/server-go/go.mod")
    required_pnpm=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["packageManager"].split("@",1)[1])' "$SOURCE/package.json")
    install -d -m 0755 "$TOOLS"
    if ! command -v go >/dev/null || ! go version | awk -v need="$required_go" '{sub(/^go/, "", $3); split($3,a,"."); split(need,b,"."); exit !(a[1]>b[1] || (a[1]==b[1] && (a[2]>b[2] || (a[2]==b[2] && a[3]>=b[3]))))}'; then
        confirm "Установить совместимый Go (>= $required_go) в $TOOLS?" || return 1
        temp=$(mktemp -d "$work/go.XXXXXX")
        fetch 'https://go.dev/dl/?mode=json' "$temp/releases.json"
        read -r go_file go_sha < <(python3 - "$temp/releases.json" "$go_arch" <<'PY'
import json, sys
entry = next(f for r in json.load(open(sys.argv[1])) if r['stable'] for f in r['files'] if f['os']=='linux' and f['arch']==sys.argv[2] and f['kind']=='archive')
print(entry['filename'], entry['sha256'])
PY
)
        fetch "https://go.dev/dl/$go_file" "$temp/$go_file"
        printf '%s  %s\n' "$go_sha" "$temp/$go_file" | sha256sum -c -
        tar -xzf "$temp/$go_file" -C "$temp"
        version=${go_file%%.linux-*}
        local destination=$TOOLS/$version
        if [[ ! -d $destination ]]; then mv "$temp/go" "$destination"; fi
        ln -sfn "$destination" "$TOOLS/go"
        hash -r
    fi
    if ! command -v node >/dev/null || ! command -v npm >/dev/null || [[ $(node --version) != v24.* ]]; then
        confirm "Установить Node.js 24 и npm в $TOOLS?" || return 1
        temp=$(mktemp -d "$work/node.XXXXXX")
        fetch https://nodejs.org/dist/index.json "$temp/releases.json"
        version=$(python3 -c 'import json,sys; print(next(r["version"] for r in json.load(open(sys.argv[1])) if r["version"].startswith("v24.")))' "$temp/releases.json")
        node_file=node-$version-linux-$node_arch.tar.xz
        fetch "https://nodejs.org/dist/$version/$node_file" "$temp/$node_file"
        fetch "https://nodejs.org/dist/$version/SHASUMS256.txt" "$temp/SHASUMS256.txt"
        (cd "$temp"; awk -v file="$node_file" '$2 == file { print }' SHASUMS256.txt | sha256sum -c -)
        tar -xJf "$temp/$node_file" -C "$temp"
        local destination=$TOOLS/${node_file%.tar.xz}
        if [[ ! -d $destination ]]; then mv "$temp/${node_file%.tar.xz}" "$destination"; fi
        ln -sfn "$destination" "$TOOLS/node"
        hash -r
    fi
    if ! command -v pnpm >/dev/null || [[ $(pnpm --version) != "$required_pnpm" ]]; then
        confirm "Установить pnpm $required_pnpm?" || return 1
        npm install --prefix "$TOOLS/pnpm-$required_pnpm" --no-audit --no-fund "pnpm@$required_pnpm"
        ln -sfn "$TOOLS/pnpm-$required_pnpm" "$TOOLS/pnpm"
        hash -r
    fi
    say "Go: $(go version)"
    say "Node: $(node --version); npm: $(npm --version); pnpm: $(pnpm --version)"
}

build_release() {
    local destination=$1 build_dir
    build_dir=$(mktemp -d "$work/build.XXXXXX")
    cp "$SOURCE"/{package.json,pnpm-lock.yaml,pnpm-workspace.yaml,tsconfig.base.json} "$build_dir/"
    tar -C "$SOURCE" --exclude=node_modules --exclude=dist --exclude=.env --exclude=.git -cf - apps/web apps/server-go packages/contracts | tar -C "$build_dir" -xf -
    (cd "$build_dir"; pnpm --filter @reelshelf/web... install --frozen-lockfile; pnpm --filter @reelshelf/web... build)
    mkdir -p "$destination/apps/web" "$destination/apps/server-go"
    CGO_ENABLED=1 go -C "$build_dir/apps/server-go" build -trimpath -o "$destination/reelshelf" ./cmd/reelshelf
    cp -a "$build_dir/apps/web/dist" "$destination/apps/web/"
    cp -a "$build_dir/apps/server-go/migrations" "$destination/apps/server-go/"
    chown -R root:root "$destination"
    chmod 0755 "$destination" "$destination/reelshelf"
}

env_get() { python3 "$HELPER" get "$ENV_FILE" "$@"; }
env_set() { install -d -o root -g root -m 0750 "$CONFIG"; printf '%s\0' "$@" | python3 "$HELPER" set "$ENV_FILE"; }
env_unset() { python3 "$HELPER" unset "$ENV_FILE" "$@"; }
installed_root() {
    local configured
    configured=$(systemctl show "$SERVICE" -p WorkingDirectory --value 2>/dev/null || true)
    if [[ ( $configured == "$INSTALL" || $configured == "$INSTALL/current" ) && -x $configured/reelshelf ]]; then printf '%s' "$configured"
    elif [[ -x $INSTALL/current/reelshelf ]]; then printf '%s' "$INSTALL/current"
    elif [[ -x $INSTALL/reelshelf ]]; then printf '%s' "$INSTALL"
    else return 1
    fi
}
read_database() {
    local root=$1
    local fallback=/var/lib/reelshelf/reelshelf.sqlite state=()
    if [[ -f $STATE_FILE ]]; then
        mapfile -t state < "$STATE_FILE"
        if ((${#state[@]} == 10)); then fallback=${state[0]}/reelshelf.sqlite; fi
    fi
    database=$(env_get DATABASE_PATH "$fallback")
    if [[ $database != /* && $root == "$INSTALL/current" ]]; then
        die 'Для установки через current укажите абсолютный DATABASE_PATH в /etc/reelshelf/reelshelf.env.'; return 1
    fi
    [[ $database == /* ]] || database=$root/$database
    database=$(realpath -m -- "$database")
    db_dir=$(dirname -- "$database")
    backup_dir=$db_dir/backups
    db_mount=none; backup_mount=none
    if ((${#state[@]} == 10)); then
        if [[ ${state[0]} != "$db_dir" ]]; then die 'DATABASE_PATH не совпадает с сохранённым каталогом установки.'; return 1; fi
        backup_dir=${state[1]}; db_mount=${state[4]}; backup_mount=${state[5]}
    fi
    port=$(env_get PORT 3000)
    host=$(env_get HOST 127.0.0.1)
}
check_required_mount() {
    local mount=$1 path=$2
    [[ -z $mount || $mount == none ]] && return 0
    if ! mountpoint -q -- "$mount" || [[ $path != "$mount" && $path != "$mount/"* ]]; then
        say "Точка $mount отсутствует или не содержит $path. Подключите том в LXC/Proxmox и повторите."
        return 1
    fi
}
check_database_mounts() {
    check_required_mount "$db_mount" "$db_dir" && check_required_mount "$backup_mount" "$backup_dir"
}
check_media_mounts() {
    local mount path key column
    for key in MEDIA_MOUNT DOWNLOADS_MOUNT; do
        mount=$(env_get "$key" none)
        [[ -n $mount && $mount != none ]] || continue
        if ! mountpoint -q -- "$mount"; then die "Не смонтирован $mount."; return 1; fi
        if [[ -f $database ]] && [[ $(sqlite3 -readonly "$database" "SELECT count(*) FROM sqlite_master WHERE name='app_settings' AND type='table';") == 1 ]]; then
            case $key in MEDIA_MOUNT) column=media_path ;; DOWNLOADS_MOUNT) column=downloads_path ;; esac
            path=$(sqlite3 -readonly "$database" "SELECT coalesce($column, '') FROM app_settings WHERE id=1;")
            if [[ -n $path ]]; then check_required_mount "$mount" "$path" || return 1; fi
        fi
    done
}
backup_database() {
    local root=$1 target
    check_database_mounts || return 1
    [[ -f $database ]] || { say 'База ещё не создана.'; return 0; }
    if [[ ! -d $backup_dir ]]; then install -d -m 0700 -o "$ACCOUNT" -g "$ACCOUNT" "$backup_dir"; fi
    target=$backup_dir/reelshelf-$(date -u +%Y%m%dT%H%M%SZ)-$$.sqlite
    runuser -u "$ACCOUNT" -- env -i PATH=/usr/bin:/bin REELSHELF_ROOT="$root" DATABASE_PATH="$database" BACKUP_PATH="$target" "$root/reelshelf" backup
}
wait_health() {
    local endpoint=${1:-live} attempt
    for ((attempt=0; attempt<30; attempt++)); do
        if systemctl is-active --quiet "$SERVICE" && python3 - "$port" "$endpoint" <<'PY'
import sys, urllib.request
try:
    with urllib.request.urlopen(f'http://127.0.0.1:{sys.argv[1]}/api/health/{sys.argv[2]}', timeout=2) as r:
        sys.exit(0 if r.status == 200 else 1)
except (OSError, ValueError):
    sys.exit(1)
PY
        then return 0; fi
        sleep 1
    done
    journalctl -u "$SERVICE" -n 30 --no-pager >&2 || true
    return 1
}
unit_path() {
    local value=$1
    value=${value//\\/\\\\}; value=${value//\"/\\\"}; value=${value//%/%%}; value=${value//\$/\$\$}
    printf '"%s"' "$value"
}

# Install or replace the application files. The caller has built the new release
# and holds the common lock. Keep database and environment outside the release.
deploy_release() {
    local new=$1 root old_root='' release stage artifact was_active=false swap_ok=true service_state
    local artifacts=(reelshelf apps/web/dist apps/server-go/migrations) moved=()
    root=$(installed_root || true)
    [[ -z $root ]] || old_root=$(readlink -f "$root")
    read_database "${root:-$INSTALL/current}"
    check_database_mounts
    if [[ -n $root && ! -f $database ]]; then
        confirm "Существующая база $database не найдена. Создать новую?" || { die 'Проверьте DATABASE_PATH и монтирование.'; return 1; }
    fi
    check_media_mounts
    install -d -m 0755 "$INSTALL" "$INSTALL/releases"
    if [[ $root == "$INSTALL" ]]; then
        stage=$(mktemp -d "$INSTALL/releases/manual-update-XXXXXX")
        chmod 0755 "$stage"
        mkdir -p "$stage/new" "$stage/old/apps/web" "$stage/old/apps/server-go"
        cp -a "$new/." "$stage/new/"
        release=$stage/new
    else
        release=$(mktemp -d "$INSTALL/releases/release-$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX")
        cp -a "$new/." "$release/"
        chmod 0755 "$release"
    fi
    if systemctl cat "$SERVICE" >/dev/null 2>&1; then
        service_state=$(systemctl show "$SERVICE" -p ActiveState --value)
        case $service_state in active|activating|reloading) was_active=true ;; esac
        systemctl stop "$SERVICE"
    fi
    if [[ -f $database ]]; then
        if ! backup_database "${old_root:-$release}"; then
            if $was_active; then systemctl start "$SERVICE" || true; fi
            die 'Резервное копирование не удалось; обновление отменено.'; return 1
        fi
    fi
    if ! runuser -u "$ACCOUNT" -- env -i PATH=/usr/bin:/bin REELSHELF_ROOT="$release" DATABASE_PATH="$database" "$release/reelshelf" migrate; then
        if $was_active; then systemctl start "$SERVICE" || true; fi
        die 'Миграция завершилась ошибкой; сохраните резервную копию и изучите журнал.'; return 1
    fi
    if [[ $root == "$INSTALL" ]]; then
        for artifact in "${artifacts[@]}"; do
            if ! mv -T -- "$INSTALL/$artifact" "$stage/old/$artifact"; then swap_ok=false; break; fi
            moved+=("$artifact")
            if ! mv -T -- "$stage/new/$artifact" "$INSTALL/$artifact"; then swap_ok=false; break; fi
        done
        if ! $swap_ok; then
            for artifact in "${moved[@]}"; do
                rm -rf -- "$INSTALL/$artifact"
                mv -T -- "$stage/old/$artifact" "$INSTALL/$artifact" || { die "Не удалось восстановить $artifact из $stage/old."; return 1; }
            done
            if $was_active; then systemctl start "$SERVICE" || true; fi
            die 'Замена файлов не выполнена; предыдущие файлы восстановлены.'; return 1
        fi
        say "Предыдущий комплект файлов: $stage/old"
    else
        ln -sfn "$release" "$INSTALL/.current-new"
        mv -Tf "$INSTALL/.current-new" "$INSTALL/current"
        [[ -z $old_root ]] || say "Предыдущий релиз: $old_root"
    fi
}
