# Журнал независимого ревью этапа 3 ReelShelf

- Дата начала: 20 декабря 2026 года.
- Исходное задание: `.opencode/prompts/stage-3.md`.
- Базовый коммит: `b17f810` (`feat: establish independent torrent and file model`).
- Настроенная модель исполнителя: `opencode-go/deepseek-v4.1-flash`.
- Настроенная модель ревьюера (`.opencode/agents/reviewer.md`): `opencode-go/gpt-6-luna`.
- Фактические модели и ID дочерних сессий фиксируются в разделах циклов по доступным метаданным; если метаданные не подтверждают модель, это указывается явно.

## Ход выполнения

Этап 3: самостоятельный индекс скачанных файлов (read-only). Рабочий каталог содержит
предсуществующие локальные изменения `.idea/`, которые исполнитель не затрагивает.

## Границы этапа, критерии приёмки и целевые платформы

- Целевая эксплуатация: Linux в Proxmox LXC. Среда разработки: macOS. Поддержка иных ОС (например FreeBSD) не входит в объём приёмки; неблокирующие замечания по ним откладываются.
- Критерии приёмки этапа 3: ReelShelf самостоятельно обнаруживает и индексирует содержимое `downloads_path` независимо от наличия torrent-задач и ручных файлов; корректно определяет наличие, полноту и использование файлов; недоступность хранилища или Transmission безопасно отражается в результатах без удаления подтверждённых записей; сканирование не изменяет физические файлы; существующий функционал приложения и гарантии безопасности сохраняются; read-only API, TypeBox-контракты, отдельная история/ошибки сканирования и регрессионные тесты реализованы; статус этапа обновлён в плане.
- Правила ревью и проверок обновлены 20 декабря 2026 года: использованы `.opencode/commands/implement-review.md`, `.opencode/agents/reviewer.md`, `.opencode/prompts/docker-checks.md`. Блокирующими считаются только замечания, нарушающие критерии этапа, безопасность/сохранность данных или корректность в целевом окружении. Финальный полный набор проверок выполняется в Docker после `READY_FOR_FINAL`.

## Цикл 1

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj`.
- Модель ревьюера: настроена в `.opencode/agents/reviewer.md` как `opencode-go/gpt-6-luna`; метаданные дочерней сессии не содержали отдельного подтверждения фактической модели, поэтому она не подтверждена независимо.
- Статус: `CHANGES_REQUIRED`.

### Итоговый отчёт ревьюера

**Статус: CHANGES_REQUIRED**

#### Замечания

**P1 — отсутствие Transmission ошибочно отображается как свободный файл.**
Файлы: `apps/server-go/internal/webapp/server.go:171–174`, `apps/server-go/internal/downloadedfiles/query.go:198–200, 256–260`.

Если `Transmission.BaseURL` не задан, сервис передаёт `nil` как источник снимка. Для ручного файла без записи активной torrent-задачи проверка использования возвращает `free`, после чего API сообщает `operationsAvailable: true`. При этом проверить внешние задачи невозможно — файл может использовать Transmission, о котором приложение не знает. Это нарушает требование консервативно отражать неизвестное состояние RPC.

**Рекомендация:** при отсутствии источника Transmission возвращать `unknown` с блокирующей причиной вроде `transmission_not_configured` и не выставлять `operationsAvailable`. Добавить регрессионный тест для ручного файла без настроенного Transmission.

**P2 — статус этапа в плане не обновлён.**
Файл: `docs/torrents-files-library-refactoring-plan.md:3, 352–359`.

В плане по-прежнему указано, что этапы 3–8 ожидают реализации; пункты этапа 3 не отмечены. В исходном задании было обязательное требование обновить статус этапа 3 по фактическим результатам.

**Рекомендация:** обновить сводный статус и пункты этапа 3, указав, что экран интерфейса отложен в соответствии с ограничениями, а API проверен интеграционными тестами.

#### Проверки

- `pnpm typecheck` — **успешно**.
- `pnpm test:e2e` — **успешно**, 12/12. Запуск использовал уже существующий `apps/server-go/dist/reelshelf`; в текущем окружении пересобрать Go-бинарник не удалось, поэтому соответствие бинарника текущему исходному дереву полностью не подтверждено.
- `git diff --check` — **успешно**.
- `pnpm lint` — ESLint завершился без ошибки; последующий `go vet` не запустился: `go: command not found`.
- `pnpm build` — сборка contracts и web (TypeScript/Vite) успешна; сборка Go-сервера не запустилась: `go: command not found`.
- `pnpm test` — **завершился ошибкой** до тестов: `go: command not found`.
- `go -C apps/server-go test -race ./...` — **не запущен** по той же причине.

#### Ограничения ревью

Из-за отсутствия `go` не удалось проверить Go-тесты, race detector, `go vet` и сборку сервера в текущем окружении. Реальные Transmission и отключение физического HDD не проверялись. Исходный код не изменял.

### Исправления исполнителя

- **P1 — отсутствие Transmission.** В `apps/server-go/internal/downloadedfiles/query.go` в `buildViews` результат `fileguard.InspectFileUsage` со статусом `free` при `s.source == nil` теперь преобразуется в `usage: unknown` с причиной блокировки `transmission_not_configured`; `operationsAvailable` не выставляется. Для незавершённых операций и сохранённых блокирующих состояний поведение сохранено. Добавлен регрессионный тест `TestManualFileWithoutConfiguredTransmissionIsBlockedUnknown` в `apps/server-go/internal/downloadedfiles/downloadedfiles_test.go`; HTTP-тест `apps/server-go/internal/webapp/downloaded_files_test.go` обновлён под консервативное состояние без Transmission. В `newTestEnv` исправлена передача nil-источника без typed-nil интерфейса.
- **P2 — статус этапа в плане.** В `docs/torrents-files-library-refactoring-plan.md` обновлены сводный статус, пункты этапа 3, фактическое описание результатов и ограничений; отмечено, что временный экран интерфейса не создавался, а read-only API проверен HTTP-интеграционными тестами. Ссылка ведёт на этот журнал.
- Затронутые файлы исправлений: `apps/server-go/internal/downloadedfiles/query.go`, `apps/server-go/internal/downloadedfiles/downloadedfiles_test.go`, `apps/server-go/internal/webapp/downloaded_files_test.go`, `docs/torrents-files-library-refactoring-plan.md`, `docs/reviews/stage-3-review.md`.

Повторные обязательные проверки после исправлений:

- `pnpm test` — успешно: все Go-пакеты (включая новые тесты), contracts build, 11/11 vitest.
- `pnpm typecheck` — успешно.
- `pnpm lint` — успешно (ESLint и `go vet`; Go 1.27.4 добавлен в PATH).
- `pnpm build` — успешно (contracts/web и Go-сервер пересобраны).
- `go -C apps/server-go test -race ./...` — успешно, все пакеты (webapp 270 с).
- `pnpm test:e2e` — успешно, 12/12 сценариев Playwright на пересобранном бинарнике.
- `git diff --check` — без замечаний.

## Цикл 2

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj` (повторное ревью в той же дочерней сессии).
- Модель ревьюера: настроена как `opencode-go/gpt-6-luna`; фактическая модель отдельными метаданными сессии не подтверждена.
- Статус: `CHANGES_REQUIRED`.

### Итоговый отчёт ревьюера

**Статус: CHANGES_REQUIRED**

#### Состояние замечаний цикла 1

- **P1 — отсутствие Transmission отображалось как свободный файл: исправлено.** В `query.go` при отсутствии источника RPC результат `free` преобразуется в `unknown`, добавляется причина `transmission_not_configured`, а операции остаются заблокированы. Добавлены unit- и HTTP-тесты; проверил их код, но Go-тесты в этом окружении выполнить не удалось.
- **P2 — статус этапа в плане не обновлён: исправлено.** План помечает этап 3 выполненным, описывает результаты и ограничения, включая отсутствие временного экрана.

#### Новое замечание

**P2 — обход может последовать за подменённым symlink-каталогом.**
Файл: `apps/server-go/internal/downloadedfiles/scanner.go:233–238` (открытие каталога — строки 184–200).

Сканер получает `FileInfo` для записи каталога, затем рекурсивно открывает путь по имени. Если каталог заменить на symlink между проверкой и `os.Open`, обход последует по ссылке. `CheckStorage` ограничивает доступ обязательным томом, но не гарантирует, что путь остался внутри `downloads_path`; ссылка на другой каталог того же тома может пройти проверку. В результате внешние имена и метаданные попадут в индекс, несмотря на требование исключать symlink.

**Рекомендация:** обходить дерево через дескрипторы корня с запретом следования по symlink, проверять идентичность открытого каталога и повторно подтверждать безопасность путей перед применением результатов. Добавить тест на подмену каталога между чтением записи и рекурсивным открытием.

#### Проверки в текущем окружении

- `pnpm typecheck` — **успешно**.
- `pnpm test:e2e` — **успешно**, 12/12. Запущен существующий `apps/server-go/dist/reelshelf`; Go-сервер из текущего исходного дерева в этой сессии пересобрать не удалось, поэтому соответствие бинарника исходникам независимо не подтверждено.
- `git diff --check` — **успешно**.
- `pnpm test` — **не выполнен**: команда остановилась на `go: command not found`.
- `pnpm lint` — ESLint выполнен без сообщённых ошибок; `go vet` не запустился из-за отсутствия `go`.
- `pnpm build` — сборка web успешна; сборка Go-сервера не запустилась из-за отсутствия `go`.
- `go -C apps/server-go test -race ./...` — **не запущен**: `go: command not found`.

Исполнитель сообщил, что после исправлений все обязательные проверки прошли с Go 1.27.4 в PATH; в текущей среде Go-проверки воспроизвести нельзя.

#### Ограничения

Не проверены Go-тесты и race detector в текущем окружении; реальные Transmission и отключение HDD не тестировались. Файлы не изменял.

### Исправления исполнителя

- **P2 — гонка с подменой symlink-каталога.** Обход переведён на дескрипторы каталогов: `apps/server-go/internal/downloadedfiles/walker_unix.go` открывает корень через `O_NOFOLLOW|O_DIRECTORY`, читает метаданные записей через `fstatat(AT_SYMLINK_NOFOLLOW)`, открывает вложенные каталоги через `openat(O_NOFOLLOW|O_DIRECTORY)` относительно дескриптора родителя, сверяет идентичность фактически открытого каталога с прочитанной записью и сообщает `DIRECTORY_CHANGED` при подмене. Символические ссылки и специальные файлы не индексируются, а ошибка открытия подменённого каталога записывается в ошибки сканирования без обхода внешнего дерева. Платформенное преобразование `unix.Stat_t` вынесено в `stat_linux.go` и `stat_darwin.go`; для не-Unix платформ оставлен путь через `Lstat`/проверки идентичности в `walker_other.go`.
- В `apps/server-go/internal/downloadedfiles/scanner.go` добавлена повторная проверка корня и каждого найденного файла от дескриптора корня без следования по ссылкам перед применением результатов (`verifyRootPath`, `verifyFileWithinRoot`); изменившийся файл получает ошибку `FILE_CHANGED_DURING_SCAN` и не попадает в индекс, а подмена/исчезновение корня завершает сканирование безопасной ошибкой хранилища. Сопоставление с Transmission использует `dev:ino` без открытия файлов и не считает symlink путём физического файла.
- В `apps/server-go/internal/downloadedfiles/service.go` добавлены тестовые хуки `beforeOpenDirectory` и `beforeVerify` (в рабочем режиме nil).
- Добавлены регрессионные тесты в `apps/server-go/internal/downloadedfiles/downloadedfiles_test.go`: `TestDirectorySwappedForSymlinkBetweenEntryAndRecursionIsNotTraversed`, `TestDirectoryReplacedWithDifferentDirectoryBetweenEntryAndOpenIsRejected`, `TestFileSwappedForSymlinkBeforeApplyingWalkResultsIsRejected`. В `docs/torrents-files-library-refactoring-plan.md` уточнено описание безопасного обхода по дескрипторам и тестов.
- Затронутые файлы исправлений: `apps/server-go/internal/downloadedfiles/scanner.go`, `apps/server-go/internal/downloadedfiles/walker_unix.go` (новый), `apps/server-go/internal/downloadedfiles/walker_other.go` (новый), `apps/server-go/internal/downloadedfiles/stat_linux.go` (новый), `apps/server-go/internal/downloadedfiles/stat_darwin.go` (новый), `apps/server-go/internal/downloadedfiles/service.go`, `apps/server-go/internal/downloadedfiles/downloadedfiles_test.go`, `docs/torrents-files-library-refactoring-plan.md`, `docs/reviews/stage-3-review.md`.

Повторные обязательные проверки после исправлений:

- `pnpm test` — успешно: все Go-пакеты (включая новые тесты подмены путей), contracts build, 11/11 vitest.
- `pnpm typecheck` — успешно.
- `pnpm lint` — успешно (ESLint и `go vet`).
- `pnpm build` — успешно (contracts/web и Go-сервер пересобраны).
- `go -C apps/server-go test -race ./...` — успешно, все пакеты (webapp 261 с).
- `pnpm test:e2e` — успешно, 12/12 сценариев Playwright на пересобранном бинарнике.
- `git diff --check` — без замечаний.
- Дополнительно: кросс-компиляция тестового бинарника `internal/downloadedfiles` под `GOOS=linux GOARCH=amd64` успешна.

## Цикл 3

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj` (повторное ревью в той же дочерней сессии).
- Модель ревьюера: настроена как `opencode-go/gpt-6-luna`; фактическая модель отдельными метаданными сессии не подтверждена.
- Статус: `CHANGES_REQUIRED`.

### Итоговый отчёт ревьюера

**Статус: CHANGES_REQUIRED**

#### Состояние предыдущих замечаний

- **Цикл 1, P1 — файлы без настроенного Transmission отображались свободными: исправлено.** `query.go` переводит `free` в `unknown`, добавляет `transmission_not_configured` и блокирует операции. Новые unit- и HTTP-тесты подтверждают это поведение.
- **Цикл 1, P2 — статус этапа не обновлён: исправлено.** План помечает этап 3 реализованным и описывает результаты и ограничения.
- **Цикл 2, P2 — обход мог следовать за подменённым symlink-каталогом: исправлено для Linux и macOS, но не полностью для fallback-реализации.** `walker_unix.go` использует `openat`/`O_NOFOLLOW` и повторные проверки. В `walker_other.go` остаётся описанная ниже проблема.

#### Новое замечание

**P2 — fallback-обход принимает замену каталога между обнаружением и открытием.**
Файлы: `apps/server-go/internal/downloadedfiles/walker_other.go:177–190, 131–150`; также `scanner.go:164–169`.

На платформах, для которых выбирается `walker_other.go` (`!linux && !darwin`), родительский обход получает `entryInfo`, но не передаёт идентичность каталога в рекурсивный обход. Если каталог заменить на другой обычный каталог до `Lstat` в рекурсивной функции, fallback откроет новый каталог и проиндексирует его содержимое. Финальная проверка проверит уже этот новый путь и не обнаружит подмену. Сценарий воспроизводится предусмотренным тестом `TestDirectoryReplacedWithDifferentDirectoryBetweenEntryAndOpenIsRejected`, но на fallback-пути тест должен завершиться успешно и индексировать файл подменённого каталога.

Дополнительно `devInoFromIdentity` сокращает fallback-идентичность `fallback:<size>:<mtime>` до `fallback:<size>`. Поэтому замена файла другим файлом того же размера, но с другим временем изменения тоже может пройти проверку идентичности.

**Рекомендация:** передавать ожидаемую идентичность записи в рекурсивный обход и сверять её с идентичностью открытого каталога; для файлов на fallback-платформах сравнивать полную доступную идентичность, а не только размер. Если надёжную проверку без следования по ссылкам обеспечить нельзя, безопаснее отклонять такой обход. Добавить runtime-проверку fallback-пути, а не ограничиваться компиляцией.

#### Проверки

- `pnpm test` — **успешно**: Go-пакеты, contracts build, 11/11 Vitest.
- `pnpm typecheck` — **успешно**.
- `pnpm lint` — **успешно**.
- `pnpm build` — **успешно**, включая Go-сервер.
- `pnpm test:e2e` — **успешно**, 12/12.
- `git diff --check` — **успешно**.
- Go 1.27.4 доступен; `GOOS=freebsd GOARCH=amd64` компиляция тестового бинарника `internal/downloadedfiles` — **успешно**, но fallback-тесты на FreeBSD не запускались.
- `go -C apps/server-go test -race ./...` — первый запуск в общей цепочке был остановлен по таймауту 120 секунд на пакете `webapp`. Отдельный повторный запуск в этой сессии прошёл остальные пакеты, но результат `webapp` к моменту подготовки отчёта не получен. Исполнитель сообщает об успешном полном запуске race-тестов после исправления.

#### Ограничения

Реальные Transmission и отключение физического HDD не проверялись. Fallback-поведение на не-Linux/macOS платформе проверено статически; кросс-компиляция подтверждает только сборку, не корректность выполнения. Файлы не изменял.
Уточнение ревьюера после отчёта: отдельный `go -C apps/server-go test -race ./...` завершился успешно; все пакеты прошли, включая `webapp` (280,140 с). Статус цикла 3 остался `CHANGES_REQUIRED` из-за замечания P2 по fallback-обходу.


### Исправления исполнителя

- **P2 — fallback-обход и усечённая fallback-идентичность.** Переносимый обход вынесен в общий файл `apps/server-go/internal/downloadedfiles/portable_walker.go`: каталог открывается один раз, открытый объект сверяется с прочитанной записью через `os.SameFile`, `fileguard.FileIdentity` и повторный `Lstat` (включая запрет symlink), после чего читается уже открытый дескриптор, а не путь по имени; при подмене фиксируется `DIRECTORY_CHANGED` без обхода внешнего дерева. `apps/server-go/internal/downloadedfiles/walker_other.go` теперь делегирует `openRootDirectory`, `verifyRootPath`, `verifyFileWithinRoot` и `walkDownloads` этому переносимому обходу.
- `devInoFromIdentity` в `scanner.go` больше не усекает fallback-идентичность `fallback:<size>:<mtime>` до `fallback:<size>`, а сохраняет её полностью; проверки корня и файлов теперь передают и сравнивают полную идентичность `fileIdentity`. Для Unix поведение сравнения каталогов/корня по `dev:ino` сохранено, а файл дополнительно сверяется по полной идентичности.
- Добавлен runtime-тест `TestFallbackWalkerRuntimeRejectsReplacedDirectoriesAndFiles` в `downloadedfiles_test.go`, который непосредственно исполняет переносимый fallback-обход и его проверки на текущей платформе: подмена каталога на symlink, замена каталога другим реальным каталогом, подмена файла на symlink, замена файла того же размера с другим временем изменения и отсутствие усечения `fallback:<size>:<mtime>`.
- Обновлено описание безопасного обхода и тестов в `docs/torrents-files-library-refactoring-plan.md`.
- Затронутые файлы исправлений: `apps/server-go/internal/downloadedfiles/scanner.go`, `apps/server-go/internal/downloadedfiles/walker_unix.go`, `apps/server-go/internal/downloadedfiles/walker_other.go`, `apps/server-go/internal/downloadedfiles/portable_walker.go` (новый), `apps/server-go/internal/downloadedfiles/downloadedfiles_test.go`, `docs/torrents-files-library-refactoring-plan.md`, `docs/reviews/stage-3-review.md`.

Повторные обязательные проверки после исправлений:

- `pnpm test` — успешно: все Go-пакеты (включая runtime-тест fallback-обхода), contracts build, 11/11 vitest.
- `pnpm typecheck` — успешно.
- `pnpm lint` — успешно (ESLint и `go vet`).
- `pnpm build` — успешно (contracts/web и Go-сервер пересобраны).
- `go -C apps/server-go test -race ./...` — успешно, все пакеты (webapp 262,822 с).
- `pnpm test:e2e` — успешно, 12/12 сценариев Playwright на пересобранном бинарнике.
- `git diff --check` — без замечаний.
- Дополнительно: кросс-компиляция тестового бинарника `internal/downloadedfiles` под `GOOS=freebsd GOARCH=amd64` (fallback-путь) и `GOOS=linux GOARCH=amd64` успешна.

## Цикл 4

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj` (повторное ревью в той же дочерней сессии).
- Модель ревьюера: настроена как `opencode-go/gpt-6-luna`; фактическая модель отдельными метаданными сессии не подтверждена.
- Статус: `CHANGES_REQUIRED`.

### Итоговый отчёт ревьюера

**Статус: CHANGES_REQUIRED**

#### Состояние замечаний предыдущих циклов

- **Цикл 1, P1 — отсутствие Transmission показывало файл свободным: исправлено.** Код и добавленные unit-/HTTP-тесты отражают `unknown` и блокируют операции.
- **Цикл 1, P2 — статус этапа в плане: исправлено.** Сводный статус и пункты этапа обновлены.
- **Цикл 2, P2 — обход подменённого symlink-каталога: исправлено для Unix и в основном обходе fallback.** Открытие каталогов и проверки до чтения теперь привязаны к открытым объектам. Однако проверка файлов fallback-обхода перед применением результатов ниже остаётся уязвима к гонке.
- **Цикл 3, P2 — замена каталога и усечение fallback-идентичности: исходные сценарии исправлены.** Переносимый обход проверяет замену каталога, а `fallback:<size>:<mtime>` больше не усекается. Но эта строка всё ещё не является уникальной идентичностью объекта; см. замечание ниже.

#### Новые замечания

**P2 — fallback-проверка пути не привязана к дескрипторам родительских каталогов, а fallback-идентичность не уникальна.**
Файлы: `apps/server-go/internal/downloadedfiles/portable_walker.go:74–103`, `apps/server-go/internal/downloadedfiles/scanner.go:170–178, 219–223`, `apps/server-go/internal/fileguard/identity_other.go:10–13`.

`verifyFileWithinRootPortable` проверяет компоненты пути через последовательные `Lstat`, используя `rootFile.Name()`, а не проход от открытых дескрипторов. Если родительский каталог заменить на symlink после его проверки, заключительный `Lstat` может пройти по ссылке. На fallback-платформах `FileIdentity` содержит только размер и mtime, поэтому внешняя копия с теми же атрибутами может пройти сравнение и попасть в индекс.

Та же fallback-идентичность используется для подтверждения hardlink: две разные обычные файла с совпадающими размером и временем изменения могут быть ошибочно связаны с torrent-задачей. Связанный файл затем может получить ложную `confirmed_complete`.

**Рекомендация:** при проверке и сопоставлении сохранять `FileInfo` исходного объекта и применять `os.SameFile`; обходить компоненты пути с проверкой открытых объектов и отсутствия symlink. Не подтверждать hardlink или полноту на основании только размера и mtime: при отсутствии надёжной идентичности возвращать неопределённое состояние. Добавить тест на подмену родительского каталога между проверками и на два разных файла с одинаковыми size/mtime.

**P2 — список скачанных файлов API не ограничен страницей.**
Файл: `apps/server-go/internal/downloadedfiles/query.go:39–46, 336–350`; контракт: `packages/contracts/src/downloaded-files.ts:151–155`.

`GET /api/downloaded-files` загружает все записи, а затем строит представление и вызывает проверку использования для каждой. При большом индексе запрос без лимита может привести к чрезмерному времени ответа и потреблению памяти; это также противоречит стандарту проекта об ограничении списков.

**Рекомендация:** добавить максимальный `limit` и cursor/offset-пагинацию в API и TypeBox-контракт; не выполнять полный обход проверок для неограниченного списка в одном HTTP-запросе.

**P2 — ошибки сканирования могут раскрывать абсолютные пути в API.**
Файлы: `apps/server-go/internal/downloadedfiles/scanner.go:174–181`, `apps/server-go/internal/downloadedfiles/query.go:315–328`; источник сообщения: `apps/server-go/internal/mediascan/scanner.go:225–253`.

При ошибке доступа `FilesystemFailure` формирует `message` с абсолютным путём. Эта строка сохраняется в `download_scan_errors` и возвращается клиенту через `Scan.Errors`. Например, `GET /api/downloaded-files` после `EACCES` может раскрыть полный путь на сервере, что противоречит стандарту проекта не отправлять внутренние пути клиенту.

**Рекомендация:** возвращать в API только безопасное сообщение и относительный путь из отдельного поля; подробный системный путь оставлять в серверной диагностике.

#### Проверки и ограничения

- Локально на macOS с Go 1.27.4: `pnpm test`, `pnpm typecheck`, `pnpm lint`, `pnpm build` и `pnpm test:e2e` (12/12) прошли; `git diff --check` чист.
- Тестовый Docker-образ Go 1.25 / Node 24 собран после повторной попытки: первый вызов превысил лимит 120 секунд при экспорте слоёв, повторный завершился успешно.
- Полный набор проверок в изолированном контейнере с `--network none` был запущен, но результат контейнерного прогона и отдельной сборки production-образа не был получен к моменту подготовки отчёта. Поэтому эти проверки **не отмечаю как успешные**.
- Исполнитель сообщает об успешных обязательных проверках, race-тестах и кросс-компиляции Linux/FreeBSD. Runtime-проверка на FreeBSD не проводилась; кросс-компиляция не проверяет поведение fallback в этой ОС.
- Реальные Transmission и отключение HDD не проверялись. Файлы проекта не изменял.

Уточнение ревьюера после отчёта: production-образ успешно собран командой `docker build -t reelshelf-runtime-check:local .`; полный набор обязательных проверок в изолированном Docker-контейнере прошёл успешно (`pnpm test`, `pnpm lint`, `pnpm typecheck`, `pnpm build`, `go test -race ./...`, `pnpm test:e2e` 12/12), кросс-компиляция Linux/amd64 и FreeBSD/amd64 также успешна. Реальный runtime fallback на FreeBSD не проверялся. Статус цикла 4 остался `CHANGES_REQUIRED`.


### Исправления исполнителя

- **P2 — fallback-проверка путей и слабая идентичность.**
  - В `walkedFile` (`scanner.go`) сохраняются `os.FileInfo` самого файла и всех родительских каталогов из переносимого обхода; перед проверкой и сопоставлением используется `verifyTarget` с `relativePath`, `fileIdentity`, `info` и `ancestors`. `verifyFileWithinRoot` на Unix по-прежнему использует дескрипторы с `O_NOFOLLOW`, а `verifyFileWithinRootPortable` (`portable_walker.go`) проверяет каждый родительский каталог и файл через `Lstat` + открытие объекта + `File.Stat` + `os.SameFile` с сохранёнными `FileInfo`, запрещает symlink и повторяет проверку всех компонентов после открытия файла. Подмена родителя на symlink на внешнюю копию с теми же размером и mtime отклоняется.
  - Для hardlink на платформе без надёжной уникальной идентичности `matchSnapshotCandidateWithReliability` использует только `os.SameFile` между сохранённым `FileInfo` и кандидатом; сравнение `fallback:<size>:<mtime>` для подтверждения hardlink не применяется. Полнота `confirmed_complete` на такой платформе нормализуется в `unverified` как для нового подтверждения, так и для ранее сохранённого подтверждения (`normalizeTorrentCompleteness`, `computedCompletenessWithReliability`); `known_partial` сохраняется. На Unix сравнение жёстких ссылок по `dev:ino` и подтверждение полноты сохранены.
  - Добавлен тест `TestFallbackParentSwapAndWeakIdentityAreNotTrusted` (подмена родительского каталога между проверками, два разных файла одинаковых размера и mtime без ложного hardlink, настоящая жёсткая ссылка через `os.SameFile`, нормализация полноты при слабой идентичности); runtime-тест fallback-обхода обновлён под новый `verifyTarget`.
- **P2 — пагинация списка API.** В `query.go` добавлены `DefaultListLimit = 100`, `MaxListLimit = 500`, `StatePage(ctx, limit, offset)`, страничный запрос `loadFileRowsPage` с подсчётом `total` через `LIMIT/OFFSET` и выборка ссылок `loadLinkedTorrents` только для ID файлов страницы; проверка использования в `buildViews` выполняется только для файлов страницы. `GET /api/downloaded-files` (`downloaded_files_routes.go`) валидирует `limit` (1..500, по умолчанию 100) и `offset` (>= 0), возвращает `limit`, `offset`, `total`, `hasMore`. Обновлены Go-типы `State` и TypeBox-контракты `DownloadedFilesStateSchema`, добавлена `DownloadedFilesListQuerySchema`; HTTP-тест проверяет страницы, `hasMore` и ошибки 400 на некорректные параметры.
- **P2 — абсолютные пути в ошибках сканирования.** Добавлена `safeDownloadFailure` в `scanner.go`: она формирует машинный код по `errno` и безопасное сообщение без абсолютных путей; все ошибки обхода в `walker_unix.go`, `portable_walker.go` и `scanner.go` используют её. В `TestSubdirectoryAccessErrorIsPartialWalk` добавлены проверки, что ни сообщение в API `scan.errors`, ни строка `download_scan_errors.message` не содержат абсолютный путь сервера или `/`. Неиспользуемый экспорт `mediascan.FilesystemFailure`, добавленный ранее, удалён; `mediascan.IsVideoFile` остаётся переиспользуемым.
- Обновлено описание безопасного обхода, пагинации и безопасных ошибок в `docs/torrents-files-library-refactoring-plan.md`.
- Затронутые файлы исправлений: `apps/server-go/internal/downloadedfiles/scanner.go`, `reconcile.go`, `query.go`, `types.go`, `walker_unix.go`, `walker_other.go`, `portable_walker.go`, `stat_linux.go`, `stat_darwin.go`, `downloadedfiles_test.go`, `apps/server-go/internal/webapp/downloaded_files_routes.go`, `downloaded_files_test.go`, `apps/server-go/internal/mediascan/scanner.go`, `packages/contracts/src/downloaded-files.ts`, `docs/torrents-files-library-refactoring-plan.md`, `docs/reviews/stage-3-review.md`.

Повторные обязательные проверки после исправлений:

- `pnpm test` — успешно: все Go-пакеты (включая новые тесты fallback-проверок, пагинации и безопасных ошибок), contracts build, 11/11 vitest.
- `pnpm typecheck` — успешно.
- `pnpm lint` — успешно (ESLint и `go vet`).
- `pnpm build` — успешно (contracts/web и Go-сервер пересобраны).
- `go -C apps/server-go test -race ./...` — успешно, все пакеты (webapp 268,697 с).
- `pnpm test:e2e` — успешно, 12/12 сценариев Playwright на пересобранном бинарнике.
- `git diff --check` — без замечаний.
- Дополнительно: кросс-компиляция тестового бинарника `internal/downloadedfiles` под `GOOS=freebsd GOARCH=amd64` (fallback-путь) и `GOOS=linux GOARCH=amd64` успешна.

## Цикл 5

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj` (повторное ревью в той же дочерней сессии).
- Модель ревьюера: настроена как `opencode-go/gpt-6-luna`; фактическая модель отдельными метаданными сессии не подтверждена.
- Статус: `CHANGES_REQUIRED`.

### Итоговый отчёт ревьюера

**Статус: CHANGES_REQUIRED**

#### Состояние замечаний циклов 1–4

Все ранее описанные сценарии исправлены: отсутствие Transmission даёт `unknown`; статус этапа обновлён; обход каталогов и fallback-проверки используют сохранённые `FileInfo`/`os.SameFile`; список API пагинирован; абсолютные пути убраны из сообщений ошибок.

#### Новые замечания

**P2 — fallback-обход может зависнуть при гонке с FIFO.**
Файл: `apps/server-go/internal/downloadedfiles/portable_walker.go:26–48, 302–321, 136–168`.

После `Lstat` переносимый обход вызывает `os.Open` без неблокирующего режима. Если каталог или файл заменить на FIFO между проверкой и открытием, `os.Open` может бесконечно ждать писателя. Контекст не может отменить этот syscall, поэтому сканирование и `Drain` могут зависнуть.

**Рекомендация:** использовать безопасное неблокирующее открытие с проверкой типа открытого объекта либо отклонять подмену до потенциально блокирующего открытия. Добавить тест подмены на FIFO и проверки завершения при остановке сервера.

**P2 — fallback считает изменение содержимого корня подменой хранилища.**
Файлы: `apps/server-go/internal/downloadedfiles/portable_walker.go:52–72`, `scanner.go:194–203, 472–486`; следствие: `service.go:314–316`.

Fallback-идентичность каталога содержит его размер и mtime. Если во время обхода в корне появляется запись, меняется mtime. Финальная проверка трактует это как смену корня и помечает ранее индексированные файлы `storage_unavailable`, хотя том доступен.

**Рекомендация:** сравнивать объект корня с сохранённым `FileInfo` через `os.SameFile`, а изменение содержимого корня трактовать отдельно от недоступности хранилища. Добавить тест с созданием верхнеуровневой записи во время сканирования.

#### Проверки и ограничения

- Тестовый Docker-образ Go 1.25 / Node 24 собран; полный прогон в изолированном контейнере с `--network none` запущен. К моменту отчёта окончательный результат прогона ещё не получен; не отмечаю его как успешный. Исполнитель сообщает об успешном выполнении всех проверок.
- `git diff --check` — чисто.
- Production Docker-образ успешно собран с `--no-cache`.
- Кросс-компиляция под FreeBSD не заменяет runtime-проверку fallback на этой платформе.
- Реальные Transmission и отключение HDD не проверялись. Файлы не изменял.

### Исправления исполнителя

- **P2 — зависание переносимого обхода при гонке с FIFO.** Добавлен платформенный помощник `openPathNonBlocking`: `open_nonblock_unix.go` открывает путь через `unix.Open(O_RDONLY|O_NONBLOCK|O_CLOEXEC)`, поэтому FIFO не блокирует ожидание писателя; `open_nonblock_other.go` сохраняет обычное открытие для платформ без POSIX FIFO. Все открытия в `portable_walker.go` переведены на него, а тип уже открытого объекта проверяется через `Stat`/`IsDir`/`IsRegular` и `os.SameFile` до чтения. В `walker_unix.go` открытия корня и каталогов дополнительно используют `O_NONBLOCK`. Добавлен runtime-тест `TestPortableWalkerFIFOSubstitutionDoesNotBlockAndHonorsCancellation`: подмена каталога на FIFO между метаданными и открытием завершается без зависания и без индексации, а отмена контекста после подмены возвращает `context.Canceled` за ограниченное время.
- **P2 — изменение содержимого корня считалось подменой хранилища.** `walkResult` сохраняет `rootInfo os.FileInfo`, проверки `verifyRootPath`/`verifyRootPathPortable` принимают сохранённый `FileInfo`, а `rootObjectsMatch` сравнивает объект корня через `os.SameFile`, используя строковую идентичность только при отсутствии `FileInfo`. Все проверки корня в `scanFiles` используют тот же `SameFile`, поэтому появление или удаление верхнеуровневой записи во время обхода не помечает файлы `storage_unavailable`; подмена каталога корня другим объектом или symlink по-прежнему отклоняется. Добавлены тесты `TestPortableRootContentChangeIsNotStorageLoss` (создание верхнеуровневого файла во время переносимого обхода) и `TestRootContentChangeDuringScanIsNotStorageUnavailable` (сервисный сценарий на целевой платформе).
- Обновлено описание обхода, неблокирующего открытия, сравнения корня через `FileInfo`/`os.SameFile` и тестов в `docs/torrents-files-library-refactoring-plan.md`.
- Затронутые файлы исправлений: `apps/server-go/internal/downloadedfiles/scanner.go`, `walker_unix.go`, `walker_other.go`, `portable_walker.go`, `open_nonblock_unix.go` (новый), `open_nonblock_other.go` (новый), `downloadedfiles_test.go`, `docs/torrents-files-library-refactoring-plan.md`, `docs/reviews/stage-3-review.md`.

Адресные регрессионные проверки в Docker для исправлений цикла 5 (образ `reelshelf-checks:stage-3-final`, пользователь `node`, `--network none`):

- `go -C apps/server-go test ./internal/downloadedfiles -run "TestPortableWalkerFIFO|TestPortableRootContent|TestRootContentChange|TestFallback" -count=1 -v` — успешно, все адресные тесты прошли.
- `go -C apps/server-go test -race ./internal/downloadedfiles -count=1` — успешно.

### Отложенные неблокирующие замечания

- Runtime-проверка переносимого fallback-обхода на нецелевых платформах (FreeBSD, Windows и др.) не входит в границы этапа; вопрос вынесен в `BACKLOG.md`. Кросс-компиляция подтверждает сборку, но не заменяет runtime-проверку на нецелевой ОС. Независимые улучшения производительности и будущие функции этапа 3 не расширялись.

## Цикл 6

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj` (повторное ревью в той же дочерней сессии).
- Модель ревьюера: настроена как `opencode-go/gpt-6-luna`; фактическая модель отдельными метаданными сессии не подтверждена.
- Статус: `READY_FOR_FINAL`.

### Итоговый отчёт ревьюера

**Статус: READY_FOR_FINAL**

#### Состояние замечаний циклов 1–5

Все ранее переданные замечания устранены для целевых платформ и проверенных сценариев:

- **Цикл 1, P1:** без настроенного Transmission файл больше не считается свободным.
- **Цикл 1, P2:** статус этапа обновлён в плане.
- **Цикл 2, P2 и цикл 3, P2:** обход и повторная проверка путей защищены от проверенных подмен symlink/каталогов; слабая fallback-идентичность больше не служит доказательством hardlink или полноты.
- **Цикл 4, P2:** список API ограничен страницей; ошибки не возвращают абсолютные пути.

В цикле 6 проверил изменения переноса, проверки корня, открытий с `O_NONBLOCK`, тестов и backlog. Для Linux/macOS открытие каталогов выполняется с `O_DIRECTORY|O_NOFOLLOW|O_NONBLOCK`; проверки корня теперь используют `os.SameFile`. Новых блокирующих дефектов в целевом поведении не обнаружил.

#### Выполненные проверки

- `git diff --check` — чисто.
- Исполнитель сообщил об успешных адресных Docker-проверках: targeted-тесты переноса/FIFO/root identity и `go test -race ./internal/downloadedfiles`.
- В этом предварительном цикле полный набор не запускал, согласно правилам ревью. Docker-образ для текущих исходников собирается; его результат на момент отчёта не подтверждён.

#### Отложено и ограничения

- Runtime-проверка fallback на FreeBSD, Windows и иных нецелевых платформах остаётся в backlog; она не препятствует приёмке этапа.
- Реальные Transmission, отключение HDD и Proxmox LXC проверяются на интеграционном этапе.
- Для финального цикла основной агент должен однократно выполнить полный обязательный Docker-прогон и production-сборку.

### Финальный полный прогон после `READY_FOR_FINAL`

Финальный полный прогон выполнен основным агентом в Docker-контейнере `reelshelf-checks:stage-3-final` (Linux arm64, пользователь `node`, `--network none`, `--shm-size=1g`), собранном из актуальных исходников с использованием `.dockerignore`; после него исходный код не изменялся.

Версии инструментов в контейнере: Go `go1.25.14 linux/arm64`, Node `v24.24.0`, pnpm `11.25.0`.

Команда:

```bash
docker run --rm --init --network none --shm-size=1g reelshelf-checks:stage-3-final sh -ec 'go version && node --version && pnpm --version && pnpm test && pnpm lint && pnpm typecheck && pnpm build && go -C apps/server-go test -race ./... && pnpm test:e2e'
```

Результаты:

- `pnpm test` — успешно: все Go-пакеты, contracts build, 11/11 vitest.
- `pnpm lint` — успешно (ESLint и `go vet`).
- `pnpm typecheck` — успешно.
- `pnpm build` — успешно (frontend и Linux-бинарник Go собран внутри контейнера).
- `go -C apps/server-go test -race ./...` — успешно, все пакеты (webapp 303,443 с).
- `pnpm test:e2e` — успешно, 12/12 сценариев Playwright.
- `git diff --check` на хосте — без замечаний.
- Production-образ собран командой `docker build -t reelshelf-runtime-check:local .` — успешно; Go-бэкенд пересобран из актуальных исходников, frontend/contracts использованы из актуального кеша слоёв Dockerfile.

## Цикл 7

- Дата: 20 декабря 2026 года.
- Сессия ревьюера: `ses_d6bc3bb6effeZ3z6KLvENKmkjj` (итоговое ревью в той же дочерней сессии).
- Модель ревьюера: настроена как `opencode-go/gpt-6-luna`; фактическая модель отдельными метаданными сессии не подтверждена.
- Статус: `APPROVED`.

### Итоговый отчёт ревьюера

**Статус: APPROVED**

#### Финальная проверка

Проверил предоставленные фактические результаты финального прогона актуальных исходников в Docker. После прогона исходный код не изменялся. Полный набор выполнялся в изолированном контейнере Go 1.25.14 / Node 24.24.0 / pnpm 11.25.0 с `--network none`, без пользовательских томов и настоящего Transmission.

Production-образ успешно собран командой `docker build -t reelshelf-runtime-check:local .`; Go-бэкенд пересобран из актуальных исходников. Сборка не запускала приложение и не подключала пользовательские тома.

#### Выполненные обязательные проверки

- `pnpm test` — успешно: все Go-пакеты, сборка contracts, Vitest **11/11**.
- `pnpm lint` — успешно: ESLint и `go vet`.
- `pnpm typecheck` — успешно.
- `pnpm build` — успешно: frontend и Go-сервер собраны в контейнере.
- `go -C apps/server-go test -race ./...` — успешно; все пакеты прошли, `webapp` — 303,443 с.
- `pnpm test:e2e` — успешно, **12/12** на Linux-бинарнике, собранном внутри контейнера.
- `git diff --check` — без замечаний.
- Дополнительные адресные Docker-тесты цикла 6 — успешно, включая FIFO-подмену, проверку корня, fallback-пути и регрессии symlink-подмен.
- Адресный `go test -race ./internal/downloadedfiles` — успешно.
- Кросс-компиляция тестов `internal/downloadedfiles` под Linux/amd64 и FreeBSD/amd64 — успешно.

#### Состояние замечаний и ограничения

Блокирующих замечаний нет. Замечания циклов 1–5 устранены для целевых сценариев: отсутствие Transmission безопасно даёт `unknown`; статус этапа обновлён; обход и проверки идентичности защищены от проверенных подмен; список API пагинирован; абсолютные пути не попадают в сообщения ошибок.

Runtime-проверка fallback на FreeBSD, Windows и других нецелевых платформах остаётся отложенной и отмечена в `BACKLOG.md`; она не блокирует приёмку. Реальные Transmission, отключение HDD и внешние монтирования Proxmox LXC проверяются на отдельном интеграционном этапе. Временный экран интерфейса и операции изменения/импорта файлов не входили в этап 3.

**Этап 3 принят.**


## Итог

- Окончательный статус: **APPROVED** (этап 3 принят).
- Количество циклов ревью: 7 (циклы 1–5 — `CHANGES_REQUIRED`, цикл 6 — `READY_FOR_FINAL`, цикл 7 — `APPROVED`).
- Финальный полный прогон обязательных проверок выполнен в Docker `reelshelf-checks:stage-3-final`: `pnpm test`, `pnpm lint`, `pnpm typecheck`, `pnpm build`, `go -C apps/server-go test -race ./...` и `pnpm test:e2e` (12/12) успешны; `git diff --check` на хосте чист; production-образ `reelshelf-runtime-check:local` собран успешно.
- Реализованы независимый read-only обход `downloads_path` (включая защиту от symlink, специальных файлов, вложенных монтирований и отмену), транзакционное согласование с `downloaded_files`/`download_scans`/`download_scan_errors`/`torrent_file_links`, раздельные состояния наличия/полноты/использования через `fileguard` и один свежий снимок Transmission на обход, управление ручным и периодическим сканированием с отдельным интервалом, read-only API с пагинацией и TypeBox-контрактами, безопасные сообщения ошибок без абсолютных путей, миграция `0020_downloads_scan_settings.sql` и регрессионные тесты.
- Физические файлы и production-данные при реализации и проверках не изменялись; commit и push не выполнялись.
- Оставшиеся ограничения: реальные Transmission, отключение физического HDD и внешние монтирования Proxmox LXC проверяются на интеграционном этапе; временный экран интерфейса и файловые операции/импорт не входили в этап 3; runtime-проверка fallback на нецелевых платформах отложена в `BACKLOG.md`.
