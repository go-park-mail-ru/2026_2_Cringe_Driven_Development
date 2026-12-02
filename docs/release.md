# Выпуск, выкатка и откат backend

Опубликованный immutable GitHub Release означает «выпуск подготовлен».
Успешный production Deployment означает «выпуск выкачен и прошёл проверки».
CI и CD имеют отдельные Actions runs; успешный CI не подтверждает состояние VPS.
Production Compose/Vault/SSH принадлежат infra, доставка уведомлений —
`.github/services/webhook-alerts` (.github#59). Прямой отправки Telegram из backend нет.

## Подготовка репозитория

В Settings → General → Releases включить **Enable release immutability** до первого
выпуска. Администратор может выполнить:

```sh
gh api -X PUT repos/Cringe-Driven-Development-Team/backend/immutable-releases
gh api repos/Cringe-Driven-Development-Team/backend/immutable-releases
```

Для этих endpoints нужны Administration write/read; `GITHUB_TOKEN` CI их не имеет.
CI проверяет `immutable: true` у опубликованного выпуска; при отсутствии этого
признака не запускает CD. Уже опубликованный mutable Release автоматически не
заменяется. Нельзя считать локальные тесты подтверждением настройки репозитория.

GHCR package `ghcr.io/cringe-driven-development-team/backend` должен быть Public
и привязан к backend. CI проверяет настройки package и анонимный pull точного
`linux/amd64` digest с пустым Docker config. Публикация требует `packages: write`,
Release — `contents: write`; CD/Ansible GHCR credentials не получают.

## Автоматическая подготовка выпуска

### Микросервисы и manifest v2

Job Service checks запускается из CI для PR, push в `main` и ручной проверки.
Матрица собирает четыре образа из одного SHA, проверяет их упаковку и OCI labels.
Отдельный job проверяет воспроизводимость OpenAPI и Protobuf и прогоняет HTTP/gRPC
smoke с тестовым mTLS, PostgreSQL и Redis. Compose job проверяет локальную
инициализацию, вход, блокнот и выполнение Python в Jupyter kernel.

Каждый образ содержит запускаемый сервис и `migrate`. Образ Identity также
содержит `identity-admin`. В Environments входят provisioning tools,
wheel агента с checksum и оба systemd unit-файла. Локально на исходниках
четырёх сервисов упаковку можно проверить так:

```bash
for service in identity workspace environments onlineconf; do
  docker build -f build/services.Dockerfile --target "$service" -t "cellestial-$service:local" .
  bash scripts/check-service-image.sh "$service" "cellestial-$service:local"
done
```

После trusted push в `main` публикация v2 ждёт Service checks, lint, unit/integration
tests, контракты и проверку реального Python kernel. Для каждого сервиса
используется отдельный GHCR package `cellestial-identity`, `cellestial-workspace`,
`cellestial-environments` или `cellestial-onlineconf`. При первом выпуске GHCR может создать их как
закрытые. В настройках каждого package привяжите его к репозиторию backend,
разрешите workflow запись и установите Public, затем повторите CI.
Путь выпуска проверяет анонимный pull по digest с пустым Docker config.

Тег выпуска остаётся `release-<полный backend SHA>`. Для образов создаются теги
`sha-<полный backend SHA>`. При повторном CI доступный тег используется как есть,
а образ проверяется по digest, исходному SHA и OCI labels. Версии runtime-agent и
kernel проверяются по конфигурации образа Environments. Идентичность протокола
строится из дерева файлов Protobuf и серверных контрактов OpenAPI.
Релиз v2 содержит:

- `release.json` с `format_version: 2`, `source_sha`, `ci_url`,
  `protocol_revision` и картой `services`. Для каждого сервиса указаны digest-ref,
  исходный SHA, платформа, image ID, версия схемы, имя, размер и SHA-256 архива.
  Environments дополнительно фиксирует версию агента и kernel digest-ref.
- `identity-image.tar.gz`, `workspace-image.tar.gz`, `environments-image.tar.gz` и
  `onlineconf-image.tar.gz`. В выпусках до backend#177 архива OnlineConf нет; такой
  выпуск принимается для операций, где OnlineConf не выбран.
  Перед загрузкой каждого архива CI сверяет image ID после `docker save` и
  `docker load`.
- `SHA256SUMS` для архивов и точных байтов manifest.

CI сериализует выпуск одного SHA. Draft получает manifest первым. Повтор
скачивает загруженные файлы и добавляет только отсутствующие. Восстановленный
архив должен совпасть с метаданными draft. Перед публикацией все файлы
скачиваются обратно и проверяются, затем CI подтверждает immutability выпуска.
Для первого переключения полный выпуск v2 явно выбирает оператор в CD.

Для проверки и загрузки сохранённых образов:

```sh
gh release download <tag> -R Cringe-Driven-Development-Team/backend
sha256sum -c SHA256SUMS
for service in identity workspace environments onlineconf; do
  docker load -i "$service-image.tar.gz"
done
```

Храните immutable release assets и digest из текущего production inventory,
подтверждённых целей отката и работающих runtime-VPS. В эту проверку входят
версии агентского артефакта и Python kernel. Перед очисткой кандидатов сверяйте
ссылки по manifest, истории Deployment и инвентарю runtime-VPS.

## Самостоятельный CD и повторное применение infra

В Actions запустите **CD** на ветке `main`. Поле `release_tag` принимает точный
тег опубликованного выпуска. Если поле пустое, CD выбирает подходящий выпуск
по истории `origin/main` внутри очереди `backend-production`. CD проверяет
manifest v2, контрольные суммы и digest образов до доступа к VPS. В Summary
записываются выбранный выпуск и ревизия `infra/main`.

### CD и Rollback микросервисов

CD принимает manifest v2 и параметр
`services`. Значение `all` выбирает полный комплект. Для выборочной
выкладки укажи имена через запятую, например `identity,workspace`.
Соседние сервисы остаются на наблюдаемых digest. Выборочный выпуск проходит
preflight при совпадении ревизии HTTP/gRPC контрактов с соседями. Если ревизия
поменялась, требуется полный набор.

Первое переключение запускают через CD с `first_cutover=true` и
`services=all` после подготовки резервной копии и проверки runtime-VPS
по инфраструктурному runbook. Откат первой миграции возвращает данные и
запуск монолита по этому runbook. Штатный Rollback выбирает более ранний
подтверждённый набор или версию выбранных сервисов. Если требуется понизить
версию схемы, восстановление выполняется по runbook.

Для согласованного первого запуска без старых записей выберите
`services=all` и `clean_start=true`, оставив `first_cutover=false`.
Используйте выпуск с поддержкой миграций от владельца заранее созданной схемы.
Ansible создаст три схемы в отдельной PostgreSQL базе на VPS2 и использует
отдельный индекс Redis. Для запуска требуются подтверждённый `cutover.json`
и проверенные копии PostgreSQL и Redis. После проверки первого запуска
повторите полный CD с обоими выключенными флагами, чтобы включить воркеры.
Подготовка и возврат описаны в [инфраструктурном runbook](https://github.com/Cringe-Driven-Development-Team/infra/blob/main/RUNBOOK.md#первый-запуск-с-пустыми-таблицами).

Для CD и Rollback действует одна очередь `backend-production`. Перед
переключением проверяются доступность выбранных digest, их OCI provenance и
соответствие набора фактическому состоянию VPS. Каждая попытка сохраняет
`deployment-result.json` в отдельный GitHub artifact и после его загрузки
обновляет Deployment. В Summary указаны выбранные и наблюдавшиеся версии,
проверки каждого сервиса и ссылки на сравнение SHA.

#### Первая установка OnlineConf

OnlineConf добавлен после перехода на микросервисы. Первый CD с ним выбирает
`services=all`: сервис, которого нет в последнем подтверждённом inventory, ставится
без cutover, если он выбран; иначе CD отклоняется как неполный inventory. Сверка
VPS2 не считает расхождением отсутствие ещё не устанавливавшегося OnlineConf.
Rollback выбирает только уже выкаченные сервисы. Пакет
`ghcr.io/cringe-driven-development-team/cellestial-onlineconf` после первой
публикации должен стать публичным и связанным с репозиторием: иначе CI выпуска
остановится на `verify_public_package`.

#### Сверка VPS2 после прерванной операции

Если `observed` в отчёте последней операции пуст или неполон (например, run отменили
во время Switch backend), следующий обычный CD сам сверяет VPS2. После проверки
целевого Release и до миграций, переключения и перезапуска шаг **Reconcile VPS2 after
an interrupted operation** под той же очередью `backend-production` запускает
`scripts/release/reconcile.yml` только для чтения. Для `identity`, `workspace` и
`environments` он читает работающий контейнер (digest, image ID, метки исходников) и
версию миграции Goose схемы. Если на VPS2 идёт `deploy.py` (занят `deploy.lock`),
сверка не выполняется.

Каждый сервис подтверждается, только если контейнер совпал с версией `before` или
`desired` прерванной операции и версия схемы равна её `migration_version`. Из
подтверждённых совпадений собирается полный `before` новой операции; сервисы могут
оказаться на разных выпусках. Затем действуют обычные проверки направления,
совместимости, digest и readiness. Отсутствующий контейнер, неизвестный образ,
неоднозначная версия, расхождение схемы или недоступные сведения останавливают CD до
изменений на VPS2 и до создания Deployment; в Summary указаны сервис и расхождение.
`observed` не подменяется целевыми значениями, история Deployments не переписывается,
`first_cutover` и `clean_start` для этого не нужны. При полном `observed` сверки нет.
Rollback по-прежнему требует полного подтверждённого состояния.

### Как найти текущий подтверждённый Release

Открыть backend → Environments → production → последний **успешный Deployment**.
Перейти по его log URL в CD/Rollback run и прочитать Summary: target SHA,
`release-<SHA>`, image digest и infra SHA. Этот tag указать в CD для повторной выкатки.
Последний по дате опубликованный Release и текущий HEAD не подтверждают выкатку.
История GitHub также не утверждает текущее состояние VPS после потери доступа.

## Rollback и обязательные проверки

Actions → **Rollback** → **Run workflow** на `main`. Необязательное поле `sha` —
полный SHA ранее успешно выкаченной версии. Без поля: после успешного последнего
запуска выбирается предыдущий успешный другой digest; после failure/error — последний
успешный. Неизвестное или незавершённое последнее состояние запрещает автоматический
выбор; явная цель тоже требует успешного подтверждения и однозначного digest.

Цель должна иметь опубликованный immutable Release с тем же digest. Старые записи
CI #102 остаются свидетельствами истории, но не заменяют отсутствующий Release.
Импорт старых выпусков не выполняется. Откат не пересобирает образ и не откатывает БД.
CD, повторная выкатка и Rollback используют одну группу `backend-production`,
не отменяют выполняющуюся операцию; выбор цели происходит внутри этой группы.

Сохраняются `PRODUCTION_ENABLED=true`, environment `production`, доверенные workflow
на `main`, SSH host-key verification и удаление временных SSH/Vault файлов.
Deployment получает `in_progress`. Для успешной выкладки и отката Ansible
должен завершиться с кодом 0. Для каждого выбранного сервиса должны совпасть
запрошенный и наблюдаемый digest, а проверки `image` и `ready` должны пройти.
Summary показывает образ и готовность. История допускает дополнительное поле
`smoke` в старых артефактах. Ошибка регистрации статуса видна отдельно.

Для работы CD при недоступном BFF требуется ревизия infra с контрактом
[infra#215](https://github.com/Cringe-Driven-Development-Team/infra/issues/215)
для обоих playbook. При интеграции закрепи её полный SHA в `cd.yml`.

## Webhook-контракт и интеграционная проверка

Payload сохраняет `action`, `image_ref`, `run`, `notification.run_attempt`,
`notification.base_sha`, `notification.report_url`; добавлены `release_tag`, `infra_sha`.
CD: workflow `cd.yml`, event `workflow_dispatch`, job `deploy`; Rollback сохраняет
`rollback.yml`, `workflow_dispatch`, job `rollback / deploy`. Имена шагов
`Switch backend` и `Health check` сохраняются. Target SHA независим от dispatch HEAD.

Распознавание самостоятельного CD принадлежит
[consumer webhook](https://github.com/Cringe-Driven-Development-Team/.github/tree/main/services/webhook-alerts)
(.github#59). Consumer должен разрешать источник `cd.yml` и job `deploy`, сохраняя
проверки ветки, репозитория, workflow ID, попытки и доказательств выполнения.
Общий fixture `backend-cd-contract.json` проверяет CD с HEAD, отличным от target.
Для интеграционной приёмки нужен выкаченный consumer с этой поддержкой.
Telegram sender не меняется.

Локально: `make release-check`, `actionlint .github/workflows/{ci,cd,rollback}.yml`,
`make check`, `make docker-build`. Consumer проверяется `bun test` в
`services/webhook-alerts` без сетевой отправки уведомлений. На интеграционной приёмке
приложить ссылки на настоящий CI run, Release и отдельный CD run; проверить повтор
текущего Release с изменением infra при том же digest и всю цепочку Deployment → webhook.
Пробный production Rollback ради локальной приёмки не требуется.

Course-sync независим от CD, управляется `COURSE_SYNC_ENABLED=true` и повторяется
по `ci_run_id` без повторной выкатки.
