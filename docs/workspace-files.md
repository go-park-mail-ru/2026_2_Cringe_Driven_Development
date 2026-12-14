# Файлы временного workspace

Владелец готовой runtime-сессии работает с временным дисковым `/workspace`.
Restart kernel сохраняет файлы и workspace generation. Stop и idle cleanup закрывают
подписки и передачи, удаляют пользовательское дерево и staging. Перезапуск процесса
агента сохраняет файловые checkpoint и запускает kernel с прежними файлами.
Незавершённые исполнения при таком восстановлении получают UNKNOWN.

## Подготовка хоста

Infra #161 создаёт ext4 размером 5 ГиБ на системном диске VPS и проверяет запас
не менее 4 ГиБ на системной ФС. Размер ext4 включает её метаданные. Агент получает
`WORKSPACE_PATH=/srv/cellestial/workspace`. Корень принадлежит root. Внутри находятся
`data` с владельцем runtime-agent, группой 65532 и режимом 2770, а также `staging`
с владельцем runtime-agent и режимом 0700. Процессу агента требуется основная
или дополнительная группа 65532 для проверки каталога и публикации загрузок.
В текущей роли из infra PR #165 для учётной записи указана только дополнительная
группа docker.
Kernel наследует umask 0002, загруженные файлы при commit получают группу data. Kernel с UID/GID 65532 видит только
writable bind mount `data` как `/workspace`. Rootfs остаётся read-only.

Оба дерева используют одну файловую систему. Поэтому Python и незавершённые загрузки
исчерпывают общую жёсткую квоту. Агент проверяет mount, принадлежность каталогов той же
ФС, доступ и приватность staging. Systemd preflight infra проверяет ext4 backing file.
Для локального запуска без WORKSPACE_PATH сохраняется tmpfs, файловый API недоступен.

Настройки подготовки хоста и прокси описаны в задаче infra #161.

## Контракты браузера и Workspace

Публичный контракт браузера задаёт [таблица маршрутов BFF](https://github.com/Cringe-Driven-Development-Team/frontend/blob/main/apps/bff/src/router/index.ts),
из которой TypeScript выводит `BffPaths`. Правила работы с контрактом описаны
в [документации frontend](https://github.com/Cringe-Driven-Development-Team/frontend/blob/main/docs/api-contract.md).

Вызовы BFF к Go описаны в [OpenAPI Workspace](../spec/workspace/openapi.json).
Генератор Workspace использует [схемы команд](../spec/workspace/v1/commands.schema.json)
и [схемы событий и ответов](../spec/workspace/v1/messages.schema.json).

## Внутренние команды и подписки

Workspace проверяет владельца и состояние READY при выполнении команд и передаче
файлов. Агент проверяет назначенную сессию и готовность kernel.

Generation файлов равна UUID runtime-сессии и отличается от поколения kernel.
Для мутаций и создания передач требуется отдельный UUID `operation_id`.
Ответ команды содержит `type=response`, исходный `request_id` и `result` либо
`error`. Неизвестные поля и параметры другой команды отклоняются.

Поддерживаются list, subscribe, unsubscribe, mkdir, rename, delete, upload_begin,
upload_status, upload_commit, download_begin, transfer_status и transfer_cancel.
Workspace принимает JSON-команды до 64 КиБ. BFF читает события через
`GET /runtime-sessions/{id}/workspace/events` с ожиданием до 15 секунд и курсором
`after`. Заголовок `X-Workspace-Socket` связывает запросы с файловой подпиской.
Завершение workspace закрывает подписки и делает их generation недоступной.

Поток событий блокнота может читать уже зарегистрированную файловую подписку по
`socketId`. `files.changed` содержит события открытых каталогов, квоты и передач,
включая скачивание. Внешний `seq` — позиция после просмотренной страницы, поэтому
он может быть больше `seq` последнего подходящего события. При `resync_required`
с областью `files` клиент повторяет `subscribe` для открытых каталогов, затем
перечитывает их. Повтор с тем же сокетом не создаёт второе наблюдение.
Закрытие SSE освобождает читателя журнала. Регистрацией сокета управляет файловый клиент.

На агенте допускаются две активные передачи, 64 подписанных каталога на подписку
и 256 уникальных каталогов на runtime.

## Дерево и события

Пути относительно data, корень обозначается пустой строкой. Абсолютные пути,
пустые компоненты, `.` и `..`, NUL, невалидный UTF-8, компоненты больше 255 байт
и пути больше 4095 байт отклоняются. Linux openat2 использует RESOLVE_BENEATH,
RESOLVE_NO_SYMLINKS и RESOLVE_NO_XDEV. Симлинки видны как entries с действиями
rename/delete самой ссылки. FIFO, socket и device видны как unsupported.

List читает непосредственных детей, default limit 100, диапазон 1–500. Папки идут
первыми, внутри группы сравниваются UTF-8 байты имени. Ответ может содержать меньше
limit entries для ограничения размера JSON. Курсор HMAC подписан токеном текущей
сессии и связан с generation, путём, revision и последним sort key. Revision
учитывает inode каталога и версии непосредственных детей. При изменении между
страницами возвращается resync_required. При удалении или замене самого каталога возвращается directory_invalidated,
клиент закрывает ветку и перечитывает родителя. Размер папок рекурсивно не вычисляется.

Subscribe сначала устанавливает inotify watches, затем возвращает revision каждого
каталога и seq перед snapshot. Данные страниц клиент запрашивает через list.
События после snapshot seq применяются поверх списка. Каждый list также возвращает
seq, снятый до его чтения. При гонке с записью допустимо повторное применение уже
отражённого entry, его version позволяет это распознать.

События содержат generation и монотонный seq. Created/updated несут entry,
removed несёт путь. Перемещения и неоднозначные изменения могут выражаться через
created/removed или directory_invalidated. Переименование самой наблюдаемой папки
инвалидирует её подписки и подписки потомков. Клиент перечитывает затронутую ветку.
Burst объединяется за 150 мс. Очередь изменившихся имён и журнал ограничены.

Журнал хранит до 4096 событий и 4 МиБ. Одна страница replay содержит до 256 событий
и 512 КиБ. Seq резервируется диапазонами на диске. После перезапуска процесса разрыв
диапазона требует resync. Потеря регистрации подписки возвращает
`resync_required`, после чего подписку нужно восстановить. Переполнение inotify,
потеря курсора или переполнение журнала также требуют resync. При недоступности watches агент раз в две секунды
инвалидирует только подписанные каталоги с synchronization=degraded.

Клиент отбрасывает события уже применённого seq, проверяет generation и сверяет
entry version. Revision является непрозрачным токеном равенства. Сравнивать строки
revision по величине нельзя. Ответ мутации подтверждается по operation_id и
resulting_seq, последующие события продолжают обновлять каталог. Один результат
может присутствовать в ответе команды и в событии watcher.

Mkdir создаёт один каталог. Rename работает в одном родителе и не перезаписывает
назначение. Rename/delete требуют version. Перед действием запись переносится
в приватный staging атомарным no-replace rename и проверяется по удерживаемому inode.
При подмене новый объект восстанавливается без перезаписи. Неоднозначный исход
возвращает operation_outcome_unknown и требует resync. Recursive delete допускается
только при recursive=true. Частичное удаление требует перечитывания и не означает
откат. В SQLite до действия записываются operation_id и fingerprint параметров.
Известный повтор возвращает сохранённый результат, другое тело даёт conflict.
Неизвестный исход после сбоя повторно не выполняется. История ограничена 4096
операциями за жизнь workspace, после достижения лимита новые операции получают
rate_limited. Завершение workspace удаляет файловые records.

## Upload и download

Upload_begin принимает полный относительный path, size_bytes и optional SHA-256.
Максимум равен 3221225472 байтам. Пустой файл допустим. Ответ содержит transfer_id,
chunk_bytes, credit_bytes, offset и generation. BFF отправляет части до 1 МиБ
через `POST /runtime-sessions/{id}/workspace/transfers/{transfer_id}/chunks`.
Тело запроса содержит байты файла в `application/octet-stream`, параметр `offset`
задаёт смещение. Ответ возвращает состояние передачи с подтверждённым смещением.

Агент подтверждает часть после fdatasync staging и согласованного FULL SQLite
checkpoint offset/length/digest. Повтор подтверждённой части сверяется по SHA-256.
Пропуск смещения и отличающиеся данные отклоняются. После сбоя хвост сверх
checkpoint обрезается, SHA-256 подтверждённой части восстанавливается потоковым чтением.
После commit bytes и SHA-256 проверены, тот же inode переносится
в data через no-replace rename. Второй полной копии файла нет.

При ENOSPC/quota write обрывается с quota_exceeded. Начальная проверка места
не резервирует его у Python. Cancel удаляет staging и фиксирует очистку.
TTL неактивной передачи равен 30 минутам, очистка проверяется раз в две секунды.
Stop очищает staging и metadata. Закрытие подписки сохраняет загрузку для возобновления.

Download_begin возвращает состояние передачи с идентификатором, размером и версией.
`GET /runtime-sessions/{id}/workspace/transfers/{transfer_id}/download` отдаёт
`application/octet-stream` с Content-Disposition, Content-Length, ETag и Accept-Ranges. Поддерживаются один Range и If-Range, offsets больше 2 ГиБ,
206 и 416. Несовпадающий If-Range приводит к полному ответу. Файл открывается
без перехода по ссылкам, regular file descriptor удерживается до завершения.
Изменение size/mtime/ctime/version прерывает поток с file_changed и событием ошибки.
Отмена браузерного запроса и transfer_cancel доходят до чтения агента.

Агент и Go передают данные порциями с учётом скорости чтения получателя.
Активность обновляется после передачи байтов и пользовательских мутаций.
Подписка, чтение событий и list её не обновляют.

## Внутренний транспорт и проверки

BFF вызывает HTTP API Workspace под `/api/v1`. Workspace обращается к Environments
по gRPC с mTLS. Environments передаёт команды и потоки агенту. Контракт RPC
описан в [files.proto](../proto/cellestial/files/v1/files.proto).

Request ID проходит BFF → Go → agent и SQLite instrumentation. Пути, содержимое
и credentials не попадают в метрики. Приватный `/workspace/metrics` агента отдаёт
Prometheus counters для bytes, ошибок, операций, длительности, очистки и gauges
подписок и очереди событий. Его сбор согласуется с #119.

Проверки выполняются через make check-fast, make check, make docker-build,
make agent-lint agent-test agent-build. Для отдельной
реальной проверки 3 ГиБ запустить из runtime-agent
`CELL_TEST_LARGE=1 .venv/bin/python -m pytest -q tests/test_workspace_large.py`.
Тест сверяет SHA-256 upload/commit/download и идентичность staging/data inode.
На стенде дополнительно проверить общую ext4 квоту 5 ГиБ с прямой записью Python,
несколько вкладок, медленного consumer, native download через browser/Caddy/BFF,
отзыв сессии, новый и прогретый runtime, kernel restart и stop cleanup.

Docker integration с дисковым workspace дополнительно включает
`tests/test_workspace_docker.py`. Он требует пустой одноразовый mount в
TEST_WORKSPACE_PATH и общую группу агента/kernel. При запуске агента внутри
Docker test runner TEST_WORKSPACE_VOLUME позволяет подключить kernel к data subpath
того же временного volume, сохраняя staging закрытым. Такая проверка подтверждает
права, запись из Python, чтение upload, сохранение после restart и stop cleanup.
Жёсткую квоту ext4 проверяют на disposable VPS, подготовленной infra #161.

При обновлении Workspace файловые SSE-события доступны у агента, который
подтверждает фильтрацию по сокету. Старые окружения продолжают работать через
прежний файловый HTTP API. Новый runtime запускается с обновлённым агентом.
