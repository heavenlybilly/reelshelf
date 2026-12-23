# HTTP API ReelShelf после разделения загрузок и медиатеки

Актуальная реализация маршрутов находится в `apps/server-go/internal/webapp` и контрактах `packages/contracts/src`. Для управления используются ID экземпляров torrent-задач, файлов, фильмов и операций. Hash используется для идентификации torrent и RPC-сверки.

## Авторизация и настройки

| Метод и путь | Назначение |
|---|---|
| `GET /api/auth/status` | Состояние первоначальной настройки, сессии и CSRF-токен |
| `POST /api/auth/setup`, `POST /api/auth/login`, `POST /api/auth/logout` | Первичная регистрация, вход и выход |
| `GET /api/health/live`, `GET /api/health/ready`, `GET /api/health` | Liveness, готовность хранилищ и совместимая проверка API/SQLite |
| `GET /api/settings` | Настройки корней, интервалов, ревизии и состояние томов |
| `PUT /api/settings/media-path`, `PUT /api/settings/downloads-path` | Смена корня с ожидаемой ревизией |
| `PUT /api/settings/downloads-scan-interval` | Интервал сканирования загрузок с ожидаемой ревизией |

Защищённые маршруты требуют cookie действующей сессии. Изменяющие запросы, включая POST-предпросмотры, передают `X-CSRF-Token` и проходят проверку происхождения запроса. При `CSRF_INVALID` фронтенд обновляет состояние сессии без автоматического повтора изменяющего запроса. Ошибки имеют форму `{ "error": { "code": "...", "message": "...", "requestId": "..." } }`.

## Независимые torrent-задачи

| Метод и путь | Назначение |
|---|---|
| `GET /api/torrents` | Список собственных задач и признак `configured` |
| `POST /api/torrents/preview` | Multipart с полем `torrent`, разбор метаинформации |
| `POST /api/torrents` | Multipart с `torrent`, `infoHash`, `selectedFileIndices` (JSON-массив), необязательным `comment` и `autoRemoveAfterComplete` |
| `GET /api/torrents/{id}/files` | Список файлов задачи, выбранность, размер и полнота |
| `PATCH /api/torrents/{id}` | `revision`, `comment`, `autoRemoveAfterComplete` |
| `POST /api/torrents/{id}/control` | `revision`, `action` (`start`, `stop`, `verify`, `reannounce`) |
| `GET /api/torrents/{id}/remove-preview` | Перечень файлов, ревизия и токен удаления |
| `POST /api/torrents/{id}/remove` | `revision`, `mode` (`keep_files`, `delete_files`), `token` из предпросмотра |

Для новой задачи создаётся принадлежащий ей каталог. Автоудаление использует серверный сценарий `keep_files` после подтверждения полноты всех выбранных файлов. При остановке/удалении подтвердить фактическое состояние позволяет свежий снимок RPC. Ошибка или неизвестный результат оставляет данные защищёнными. Старые пути `/api/downloads` и его подмаршруты возвращают `410 DOWNLOAD_API_RETIRED` авторизованным клиентам с требованием обновить страницу.

## Скачанные файлы

| Метод и путь | Назначение |
|---|---|
| `GET /api/downloaded-files` | Индекс, состояние сканирования и параметры `query`, `fileType`, `completeness`, `sort`, `limit`, `offset` |
| `GET /api/downloaded-files/{id}` | Сведения о файле, доступность, использование и причина блокировки |
| `POST /api/downloaded-files/scan` | Запуск фонового сканирования (`202`, `scanId`) |
| `GET /api/downloaded-files/trash` | Корзина скачанных файлов |
| `POST /api/downloaded-files/{id}/rename-preview`, `POST /api/downloaded-files/{id}/rename` | Предпросмотр переименования и подтверждённая операция с `name` |
| `POST /api/downloaded-files/{id}/trash-preview`, `POST /api/downloaded-files/{id}/trash` | Предпросмотр и перемещение в корзину |
| `POST /api/downloaded-files/{id}/restore-preview`, `POST /api/downloaded-files/{id}/restore` | Предпросмотр и восстановление |
| `POST /api/downloaded-files/{id}/delete-preview`, `POST /api/downloaded-files/{id}/delete` | Предпросмотр и окончательное удаление из корзины |

Предпросмотр отдельной файловой операции возвращает `id`, `operation`, `sourcePath`, `targetPath`, `expectedVersion`, `fileIdentity`, `rootIdentity`. Подтверждение передаёт `expectedVersion`, `fileIdentity`, `rootIdentity` (и имя для переименования). Сервер повторно сверяет физический объект, версию и состояние использования.

Список файлов имеет `limit` по умолчанию 100, максимум 500. Подтверждённо отсутствующие при успешном полном сканировании записи исключены из списка и его `total`, однако сохраняются в SQLite и доступны по ID для диагностики и повторного обнаружения. Частичное сканирование и недоступный корень не подтверждают исчезновение. Типы файлов: `video`, `other`, `directory`. Полнота: `confirmed_complete`, `known_partial`, `unverified`. Готовность к действию зависит также от `availability`, `usage` и серверных ограничений.

## Импорт и история

| Метод и путь | Назначение |
|---|---|
| `GET /api/file-imports/tmdb/search?query=...&year=...` | Поиск кандидатов TMDB с необязательным годом |
| `GET /api/file-imports/tmdb/{id}` | Сведения кандидата по TMDB ID |
| `GET /api/file-imports/movies?query=...&year=...` | Поиск существующей карточки медиатеки |
| `POST /api/downloaded-files/{id}/import-preview` | Предпросмотр импорта для выбранной карточки |
| `POST /api/downloaded-files/{id}/import` | Подтверждённая постановка в очередь (`202`, ID импорта) |
| `GET /api/file-imports`, `GET /api/file-imports/{id}` | Очередь, состояние, прогресс и результат отдельной операции |
| `GET /api/file-imports/attempts/{id}` | Журнал попыток импорта |
| `POST /api/file-imports/{id}/retry` | Повтор восстановления по прежнему ID (`202`) |
| `GET /api/operations` | Общая история и диагностика архивных загрузок |

Выбор фильма для предпросмотра:

```json
{ "mode": "existing", "movieId": 42 }
```

```json
{ "mode": "manual", "originalTitle": "The Matrix", "releaseYear": 1999 }
```

```json
{ "mode": "tmdb", "tmdbId": 603 }
```

Ручной режим может включать `imdbId`. Режим TMDB допускает корректировку `originalTitle` и `releaseYear`. Предпросмотр возвращает источник (включая его версию и идентичность), выбранный фильм, действие создания/привязки, целевой путь, токен и `requiresCompletenessConfirmation`. Запрос импорта включает `selection`, `token` этого предпросмотра и `confirmCompleteness`. Для непроверенной полноты требуется `true`. Повтор восстановления разрешён для частичного результата или `recovery_required`.

Пакетный интерфейс использует эти же одиночные операции последовательно, до 20 элементов в выборе. Принятый импорт сохраняется в серверной очереди. Закрытие формы не означает отмену уже принятых операций.

## Медиатека

| Метод и путь | Назначение |
|---|---|
| `GET /api/library`, `POST /api/library/scan` | Список медиатеки и фоновое сканирование |
| `PUT /api/library/files/{id}/movie` | Редактирование карточки файла |
| `POST /api/library/files/{id}/rename/preview`, `PUT /api/library/files/{id}/rename` | Предпросмотр и переименование файла медиатеки |
| `DELETE /api/library/files/{id}`, `GET /api/library/trash` | Перемещение в корзину медиатеки и её чтение |
| `POST /api/library/trash/{id}/restore`, `DELETE /api/library/trash/{id}` | Восстановление и окончательное удаление |
| `POST /api/library/movies/{id}/tmdb/search`, `PUT /api/library/movies/{id}/tmdb/match` | Повторный поиск и подтверждение TMDB |

Файловые операции используют актуальные проверки каталогов и связей. Импорт из загрузок осуществляется только через `/api/downloaded-files/{id}/import`.

Пользовательские страницы: `/` (библиотека), `/downloads` (загрузки), `/downloaded-files` (скачанные файлы), `/history` (история), `/settings` (настройки). Сохранённая ссылка `/downloads/legacy` перенаправляется на `/downloads`. `/setup` и `/login` доступны для настройки и входа.
