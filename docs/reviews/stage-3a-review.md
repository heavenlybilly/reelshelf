# Журнал независимого ревью этапа 3A ReelShelf

- Дата начала: 20 декабря 2026 года.
- Исходное задание: `.opencode/prompts/stage-3a.md`.
- Базовый коммит: `b17f810` (`feat: establish independent torrent and file model`); поверх него в рабочем дереве находится принятая и не закоммиченная реализация этапа 3 (`docs/reviews/stage-3-review.md`, статус `APPROVED`).
- Настроенная модель исполнителя: `opencode-go/deepseek-v4.1-flash`.
- Настроенная модель ревьюера (`.opencode/agents/reviewer.md`): `opencode-go/gpt-6-luna`.
- Фактические модели и ID дочерних сессий фиксируются в разделах циклов по доступным метаданным; если метаданные не подтверждают модель, это указывается явно.

## Границы этапа, критерии приёмки и целевые платформы

- Этап: только 3A — очистка избыточной сложности, появившейся в этапе 3. Этапы 3B и 4 не начинаются; UI, существующие подсистемы вне этапа 3, реальные данные, production-база, Transmission и настройки IDE не затрагиваются.
- Целевая эксплуатация: Linux в Proxmox LXC. Среда разработки: macOS. Иные ОС (FreeBSD, Windows и др.) не входят в приёмку; для них новый scanner должен безопасно и понятно сообщать об отсутствии поддержки без обхода и без изменения индекса, без собственного сложного fallback-обхода.
- Критерии приёмки 3A:
  - Linux/macOS сохраняют все пользовательские и API-контракты принятого этапа 3 и применимые регрессии: запрет symlink и специальных файлов, подмена каталогов/файлов, идентичность тома, частичный обход и ошибки доступа, отмена, incomplete и `.part`, жёсткие ссылки, стабильные ID, комментарии и метаданные, read-only API с пагинацией и безопасными ошибками, отдельное расписание, SQL-миграции, отсутствие операций записи физических файлов и изменений API/БД.
  - Удалена подтверждённо ненужная целевой архитектуре сложность переносимого fallback-обхода нецелевых ОС; удалённые fallback-специфичные тесты заменены проверками целевых платформ, где инвариант актуален.
  - Измерениями или тестами подтверждено устранение только реального повторения одинаковых чтений SQLite, обходов staging и сопоставления путей/идентичностей из одного read-only снимка; долгоживущий кеш для будущих изменяющих операций не вводится, свежая проверка перед мутациями сохраняется, произвольные лимиты строк не добавляются.
  - Адресные тесты в Docker после изменений; полный обязательный набор и проверка production-образа — один раз после `READY_FOR_FINAL`; итоговый статус и отчёт — по фактическим результатам, без commit/push.
- Замечания за пределами критериев 3A и целевых платформ фиксируются отдельно и не расширяют реализацию.
- Правила ревью и проверок: `.opencode/commands/implement-review.md`, `.opencode/agents/reviewer.md`, `.opencode/prompts/docker-checks.md`. Все Go/frontend-проверки выполняются внутри Linux-контейнеров на свежих исходниках, без сети и без реальных данных/Transmission.

## Ход выполнения

### Базовая оценка и измерения до изменений

Базовая реализация — рабочее дерево поверх `b17f810` с принятым этапом 3. Перед изменениями собраны измерения в Docker-образе `reelshelf-checks:stage3a-local` (Linux arm64, Go 1.25, Node 24, `--network none`, непривилегированный `node`).

- Временный SQLite-драйвер в тестовом файле считал каждый `QueryContext`/`ExecContext` запроса `StatePage`: для 3 файлов — **30** SQL-запросов, для 12 файлов — **102** (6 базовых запросов страницы + 8 запросов на каждый файл: 4 запроса незавершённых операций и 4 запроса задач/связей/истории).
- `go -C apps/server-go test ./internal/downloadedfiles -run "^$" -bench "BenchmarkMeasure" -benchtime=5x -count=1`:
  - `BenchmarkMeasureMatchSnapshotFiles` (80 файлов, 20 торрентов × 4 файла): **90 647 408 нс/op**, 34 734 987 B/op, 411 646 allocs/op.
  - `BenchmarkMeasureStatePageSnapshot` (20 файлов, 5 торрентов × 4 файла, 200 файлов staging в двух корнях): **51 911 967 нс/op**, 8 275 030 B/op, 101 890 allocs/op.

### Реализованные изменения

1. **Удаление fallback-обхода нецелевых ОС.** Удалены `downloadedfiles/portable_walker.go`, `open_nonblock_unix.go`, `open_nonblock_other.go`, а также fallback-параметры надёжности идентичности в `scanner.go`/`reconcile.go` и поля `info`/`ancestors`/`devIno`, нужные только переносимому обходу. `walker_other.go` (`!linux && !darwin`) содержит явные заглушки и `scanningSupported() == false`; `scanFiles` сразу возвращает `errScanUnsupported`, а `Service.perform` фиксирует безопасный код `DOWNLOADS_SCAN_UNSUPPORTED` и понятное сообщение без обхода и без изменения `downloaded_files`. Целевой дескрипторный обход Linux/macOS, все защиты и API/БД-контракты сохранены.
2. **Индекс снимка в `scanner.matchSnapshotFiles`.** Один раз на снимок строится `snapshotFileIndex`: допустимые пути-кандидаты, их разрешённые пути (`EvalSymlinks`) и `dev:ino` обычных файлов; symlink-кандидаты исключаются. Для каждого найденного файла сопоставление выполняется по индексам путей/идентичностей с сохранением приоритета кандидатов и вида связи (`path`/`hardlink`), полноты и сортировки ссылок.
3. **Read-only снимок в `fileguard`.** Добавлен `UsageReader` и `usage_snapshot.go`: в пределах одного read-only запроса один раз читаются незавершённые операции, `torrent_tasks`/`torrent_file_links`/`torrent_task_files`/`download_jobs`, обходятся оба staging-корня `.reelshelf-torrents`, один раз берётся снимок Transmission и строятся индексы разрешённых путей и физических `dev:ino` кандидатов. `downloadedfiles.buildViews` использует один `UsageReader` на запрос. `InspectFileUsage` по-прежнему создаёт новый reader и читает свежие данные на каждый вызов; долгоживущего кеша нет. Порядок проверок (сначала файл/идентичность, затем незавершённые операции, затем БД/staging/владелец/RPC) и блокирующая семантика `unknown` сохранены.
4. **Тесты и документация.** Удалены fallback-специфичные тесты; добавлены целевые проверки `TestDirectorySwappedForFIFODoesNotBlockTargetWalk`, `TestSnapshotMatchingIndexUsesPathHardlinkAndRejectsSymlink`, `TestStatePageReadsSharedSnapshotQueriesOnce`, а также компилируемый для FreeBSD тест `walker_other_test.go` о безопасном отказе без изменения индекса. Обновлены план стабилизации, план разделения и `BACKLOG.md`. Затронутые файлы: `apps/server-go/internal/downloadedfiles/{scanner.go,walker_unix.go,walker_other.go,walker_other_test.go,stat_linux.go,stat_darwin.go,reconcile.go,service.go,query.go,downloadedfiles_test.go,measurement_test.go}`, `apps/server-go/internal/fileguard/{usage.go,usage_snapshot.go,identity_unix.go,identity_other.go}`, `docs/stage-3-cleanup-and-architecture-plan.md`, `docs/torrents-files-library-refactoring-plan.md`, `BACKLOG.md`, журнал.

### Адресные проверки исполнителя перед ревью

Образ `reelshelf-checks:stage3a-local` пересобран из текущих исходников, запуск с `--rm --init --network none` от пользователя `node`:

- `go -C apps/server-go test ./internal/downloadedfiles ./internal/fileguard ./internal/webapp -count=1` — **успешно**.
- `go -C apps/server-go test ./internal/downloadedfiles -run "TestStatePageReadsSharedSnapshotQueriesOnce|TestDirectorySwappedForFIFO|TestSnapshotMatchingIndex|TestRootContentChange" -count=1 -v` — **успешно**; `StatePage` выполнил 14 SQL-запросов для 3 и 12 файлов.
- `go -C apps/server-go test ./internal/downloadedfiles -run "^$" -bench "BenchmarkMeasure" -benchtime=5x -count=1` — `BenchmarkMeasureMatchSnapshotFiles` **1 253 950 нс/op**, 611 880 B/op, 5 885 allocs/op; `BenchmarkMeasureStatePageSnapshot` **2 038 725 нс/op**, 655 393 B/op, 7 776 allocs/op.
- Кросс-компиляция: `GOOS=freebsd GOARCH=amd64 go test -c ./internal/downloadedfiles`, `GOOS=windows GOARCH=amd64 go build ./internal/downloadedfiles`, `GOOS=darwin GOARCH=arm64 go build ./internal/downloadedfiles`, `GOOS=linux GOARCH=amd64 go build ./internal/downloadedfiles` — **успешно**.
- Полный обязательный набор, race detector и production-образ на этом этапе не запускались по правилам.

## Цикл 1

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6b491f14ffevPjdBxpD6M3hq4`.
- Модель ревьюера: настроена в `.opencode/agents/reviewer.md` как `opencode-go/gpt-6-luna`; фактические метаданные дочерней сессии отдельно модель не подтверждают.
- Статус: `READY_FOR_FINAL`.

### Итоговый отчёт ревьюера

**Статус: `READY_FOR_FINAL`**

Блокирующих замечаний по критериям этапа 3A не обнаружено. Целевой обход Linux/macOS, безопасный отказ на остальных ОС и повторное использование read-only данных не показали выявленных регрессий. Можно переходить к полному обязательному прогону и проверке production-образа.

#### Блокирующие замечания

Нет.

#### Отложенное замечание

- **P3 — устаревшая формулировка в документации.** `docs/stage-3-cleanup-and-architecture-plan.md:3` говорится, что реализация и проверки задач «пока не выполнялись», хотя ниже в том же документе уже описаны результаты 3A. Чтобы не вводить читателя в заблуждение, стоит обозначить эту фразу как историческое состояние на момент подготовки документа либо удалить. Это не препятствует приёмке.

#### Проверки

- Независимо запустил в Docker с `--network none`:
  `go -C apps/server-go test ./internal/downloadedfiles ./internal/fileguard ./internal/webapp -count=1` — **успешно**.
- `git diff --check` — **успешно**.
- Согласно предоставленным исполнителем результатам, адресные тесты, бенчмарки и кросс-компиляция пакетов для FreeBSD/Windows/Linux/macOS прошли успешно. Эти проверки отдельно не повторял.

#### Не запускалось и ограничения

Полный набор тестов, race detector, сборка приложения и production-образ не запускались — это предусмотрено порядком ревью до `READY_FOR_FINAL`. Проверки на работающем Proxmox LXC и с реальным Transmission также не проводились; они не являются обязательными для текущего финального Docker-прогона.

Изменения `.idea` и остальные локальные файлы, не относящиеся к 3A, в рамках этого ревью не оценивались.

#### Отложенные неблокирующие замечания

- P3 — устаревшая формулировка в `docs/stage-3-cleanup-and-architecture-plan.md:3` о том, что задачи ещё не выполнялись; исправляется отдельно как редакционное уточнение и не расширяет реализацию.

### Финальный полный прогон после `READY_FOR_FINAL`

Финальный полный прогон выполнен основным агентом в Docker-образе `reelshelf-checks:stage3a-final` (Linux arm64, пользователь `node`, `--rm --init --network none --shm-size=1g`), собранном из актуальных исходников с использованием `.dockerignore`. После прогона код приложения не изменялся; изменены только документация и журнал.

Версии инструментов в контейнере: Go `go1.25.14 linux/arm64`, Node `v24.24.0`, pnpm `11.25.0`.

Команда:

```bash
docker run --rm --init --network none --shm-size=1g reelshelf-checks:stage3a-final sh -ec '
  go version
  node --version
  pnpm --version
  pnpm test
  pnpm lint
  pnpm typecheck
  pnpm build
  go -C apps/server-go test -race ./...
  pnpm test:e2e
'
```

Результаты:

- `pnpm test` — успешно: все Go-пакеты (`downloadedfiles`, `downloads`, `fileguard`, `library`, `mediafiles`, `mediascan`, `storage`, `webapp`), contracts build, Vitest **11/11**.
- `pnpm lint` — успешно: ESLint и `go -C apps/server-go vet ./...`.
- `pnpm typecheck` — успешно (contracts, tsc, vue-tsc).
- `pnpm build` — успешно: frontend Vite и Go-бинарник `apps/server-go/dist/reelshelf` собраны внутри контейнера.
- `go -C apps/server-go test -race ./...` — успешно, все пакеты; `webapp` 274.151s.
- `pnpm test:e2e` — успешно, **12 passed (8.8s)** на Linux-бинарнике и frontend, собранных внутри контейнера; временная база Playwright, без реального Transmission.
- `git diff --check` на хосте — без замечаний.
- Production-образ собран командой `docker build -t reelshelf-runtime-check:local .` — **успешно** (`BUILD_EXIT=0`); приложение не запускалось и пользовательские тома не подключались.
- Примечание: хостовая обёртка `tee` завершилась ошибкой только на `test ${PIPESTATUS[0]} -eq 0` из-за zsh-синтаксиса уже после успешного выполнения контейнера; все последовательные команды `sh -ec` прошли, последняя вывела `12 passed`.

## Цикл 2

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6b491f14ffevPjdBxpD6M3hq4` (итоговое ревью в той же дочерней сессии).
- Модель ревьюера: настроена в `.opencode/agents/reviewer.md` как `opencode-go/gpt-6-luna`; фактические метаданные дочерней сессии отдельно модель не подтверждают.
- Статус: `APPROVED`.

### Итоговый отчёт ревьюера

**Статус: `APPROVED`.** По предоставленным результатам обязательные проверки прошли, блокирующих дефектов нет. Полный прогон повторно не запускал: сообщается, что после `READY_FOR_FINAL` код приложения не менялся.

#### Замечания цикла 1

- Блокирующих замечаний не было.
- **P3, `docs/stage-3-cleanup-and-architecture-plan.md:3` — исправлено.** Фраза теперь обозначает состояние на момент подготовки документа и ссылается на результаты 3A и журнал ревью.

#### Финальные проверки

Предоставленные результаты Docker-прогона для `reelshelf-checks:stage3a-final` (Linux arm64, Go 1.25.14, Node 24.24.0, pnpm 11.25.0, пользователь `node`, `--network none`):

- `pnpm test` — успешно; Vitest 11/11, Go-пакеты и сборка contracts прошли.
- `pnpm lint`, `pnpm typecheck`, `pnpm build` — успешно.
- `go -C apps/server-go test -race ./...` — успешно.
- `pnpm test:e2e` — 12 сценариев прошли.
- Production-образ `docker build -t reelshelf-runtime-check:local .` — собран успешно.
- `git diff --check` — без замечаний.

Сообщённая ошибка итоговой команды оболочки возникла после завершения контейнера в zsh-проверке `PIPESTATUS`. По предоставленным сведениям все последовательные команды внутри `sh -ec` завершились успешно; последний шаг E2E вывел `12 passed`.

#### Ограничения

Фактические проверки на Proxmox LXC и с реальным Transmission не проводились; это остаётся интеграционным ограничением, а не блокером приёмки 3A.

Для журнала следует добавить этот отчёт как следующий цикл и зафиксировать итоговый статус `APPROVED`.

## Итог

- Окончательный статус: **APPROVED** (этап 3A принят).
- Количество циклов ревью: 2 (цикл 1 — `READY_FOR_FINAL`, цикл 2 — `APPROVED`).
- Финальный полный прогон обязательных проверок выполнен в Docker `reelshelf-checks:stage3a-final`: `pnpm test` (Go-пакеты, contracts, Vitest 11/11), `pnpm lint`, `pnpm typecheck`, `pnpm build`, `go -C apps/server-go test -race ./...` и `pnpm test:e2e` (12/12) успешны; production-образ `reelshelf-runtime-check:local` собран успешно; `git diff --check` на хосте чист.
- Удалённая сложность: `portable_walker.go`, `open_nonblock_unix.go`, `open_nonblock_other.go`, fallback-ветки идентичности/полноты и fallback-специфичные тесты, существовавшие только ради нецелевых ОС. Причины: целевые платформы — Linux и macOS с дескрипторным обходом; отдельный переносимый обход более 400 строк не нужен целевой архитектуре и усложнял гарантии. На нецелевых ОС новое сканирование безопасно завершается `DOWNLOADS_SCAN_UNSUPPORTED` без обхода и изменения индекса; пакет собирается под FreeBSD/Windows/Linux/macOS.
- Сохранённые контракты и регрессии: пользовательский/read-only API и пагинация, TypeBox-контракты, миграция `0020`, расписание, безопасные ошибки без путей, защита symlink/специальных файлов/подмен/тома/вложенных монтирований, отмена и восстановление, incomplete/`.part`, hardlink, стабильные ID, комментарии и метаданные, read-only характер сканирования.
- Устранённое дублирование: `matchSnapshotFiles` использует один индекс кандидатов снимка (пути/resolved/dev:ino); `UsageReader`/`usage_snapshot.go` переиспользует один неизменяемый read-only снимок SQLite, staging и Transmission в пределах запроса `buildViews`; `InspectFileUsage` сохраняет свежий отдельный расчёт для будущих мутаций, долгоживущего кеша нет. SQL-запросы `StatePage`: 30→14 для 3 файлов и 102→14 для 12 файлов; бенчмарки `matchSnapshotFiles` ~90,6→1,47 мс/op и `StatePage` ~51,9→2,02 мс/op.
- Удалённый fallback-тест заменён целевыми проверками FIFO-подмены, индексного сопоставления path/hardlink/symlink и тестом нецелевой платформы без изменения индекса.
- Ограничения: реальные Transmission, отключение физического HDD и Proxmox LXC проверяются на интеграционном этапе; runtime-поведение на нецелевых ОС не требуется, поскольку новое сканирование там явно не поддерживается; этапы 3B и 4 не начинались. Commit и push не выполнялись.


## Независимая заключительная проверка

- Статус: **APPROVED**.
- Адресные тесты `internal/downloadedfiles` и `internal/fileguard` повторно прошли в `reelshelf-checks:stage3a-final` (Linux arm64, Go 1.25.14). Проверено совпадение SHA-256 `usage_snapshot.go`, `scanner.go` и `query.go` с рабочим деревом.
- Повторные бенчмарки (5 итераций): `matchSnapshotFiles` — 957 675 нс/op, 611 880 B/op, 5 885 allocs/op; `StatePageSnapshot` — 1 616 525 нс/op, 655 435 B/op, 7 777 allocs/op. Тест числа SQL-запросов также прошёл.
- Обследованы удаление нецелевого fallback-обхода, сохранение дескрипторного обхода Linux/macOS, индексирование RPC-кандидатов, request-scoped `UsageReader` и сохранение свежего вызова перед будущими мутациями. Блокирующих замечаний не выявлено.
- Полный набор Docker-проверок не дублировался; его успешный результат описан выше. Положительные результаты адресных проверок и повторных измерений подтверждены независимо. Структурный рефакторинг остаётся этапом 3B.
