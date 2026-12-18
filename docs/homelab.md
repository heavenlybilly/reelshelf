# Docker-окружение ReelShelf для разработки

Для постоянной установки в Linux используйте [интерактивный установщик](./linux-install.md).

## Подготовка

Скопируйте `.env.example` в `.env`, задайте уникальный длинный
`TRANSMISSION_PASSWORD` и укажите UID/GID пользователя, которому принадлежат
медиакаталоги:

```sh
id
mkdir -p data/media data/downloads data/backups data/watch
sudo chown -R 1000:1000 data
chmod -R u+rwX,g+rwX,o-rwx data
docker compose config
docker compose up --build -d
docker compose ps
```

Замените `1000:1000` значениями `PUID:PGID` из `.env`. ReelShelf и
Transmission используют одну пару UID/GID и одинаковые пути `/data/downloads`
и `/data/media`. Не публикуйте порт Transmission наружу.

Внутри `data/downloads` каталог `incomplete` используется Transmission для
частичных данных. `complete` является совместимым значением стандартного
`download-dir`, но загрузки ReelShelf туда не попадают: для каждой создаётся
`Title (Year)` и защищённый маркер `.reelshelf-download`. При завершении
ReelShelf удаляет исходный каталог только после проверки hash в этом маркере.

## Reverse proxy

Порт приложения привязан к `127.0.0.1:3000`. Проксируйте его через HTTPS и
установите `AUTH_SECURE_COOKIES=true`. Минимальный фрагмент Caddy:

```caddyfile
reelshelf.example.net {
  reverse_proxy 127.0.0.1:3000
}
```

## Обновление

```sh
task backup
git pull --ff-only
docker compose build --pull reelshelf
docker compose up -d
docker compose ps
```

Миграции выполняются до открытия HTTP-порта. Не удаляйте каталог `data` и том
`transmission-config` при обновлении. При неуспешном запуске изучите
`docker compose logs --tail=200 reelshelf` и восстановите предыдущий образ или
базу.

## Резервное копирование и восстановление

`task backup` создаёт согласованный снимок через SQLite VACUUM INTO и проверяет
`integrity_check`. Копии появляются в `data/backups`. Медиафайлы в копию базы
не входят — резервируйте `data/media` отдельно средствами файловой системы.
Конфигурация Transmission находится в именованном томе и также копируется
отдельно.

Восстановление выполняется только при остановленном приложении:

```sh
task restore BACKUP_FILE=data/backups/reelshelf-2026-11-22T12-00-00Z.sqlite
```

После запуска проверьте `docker compose ps`, откройте библиотеку и выполните
сканирование. Команда отклоняет повреждённую копию до замены рабочей базы.

## Ограничения первой версии

- Один администратор и один корень медиатеки.
- Только фильмы; сериалы и автоматический поиск релизов не поддерживаются.
- SQLite должна находиться на локальном диске, не на NFS/SMB.
- VPN-контейнер для Transmission не включён в стандартный Compose.
- Свободное место до запуска загрузки заранее не резервируется.
- Резервная копия SQLite не содержит видео и конфигурацию Transmission.
