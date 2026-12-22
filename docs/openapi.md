# Контракт API: OpenAPI в Git

Общую OpenAPI редактируют в [`spec/openapi.json`](../spec/openapi.json).
Контракт сервиса OnlineConf редактируют в [`spec/onlineconf/openapi.json`](../spec/onlineconf/openapi.json).
Оба исходника используют OpenAPI 3.1 в JSON. Контракты и сгенерированный Go-код
обновляют в одном PR backend.
Во frontend команда `bun run contract:fetch [ветка]` скачивает сервисные спецификации
по SHA выбранной ветки backend (по умолчанию `main`):

- [`spec/identity/openapi.json`](../spec/identity/openapi.json)
- [`spec/workspace/openapi.json`](../spec/workspace/openapi.json)
- [`spec/onlineconf/openapi.json`](../spec/onlineconf/openapi.json)

После успешного скачивания команда записывает SHA в `spec/contract-source.json`
во frontend. Копии обновляют через эту команду.
[Скрипт frontend](https://github.com/Cringe-Driven-Development-Team/frontend/blob/main/scripts/openapi/backend.ts)

## Контракты внешнего MCP (#210)

- [Workspace OpenAPI](../spec/workspace/openapi.json) описывает закрытые операции BFF для одной плашки согласия, списка и отзыва выдач. Пути начинаются с `/api/v1/mcp/`.
- [Публичный MCP и OAuth](../spec/workspace/mcp/openapi.json) описывает `/mcp`, браузерный `/oauth/authorize`, обмен кода и метаданные.
- [Каталог инструментов](../spec/workspace/mcp/tools.json) задаёт ответ `tools/list` с входными и выходными JSON-схемами. Схемы результата включают ошибки инструмента.

Workspace проверяет действующие права аккаунта на каждый блокнот.
Браузерное согласие и настройки подключений описаны в задаче
[frontend #383](https://github.com/Cringe-Driven-Development-Team/frontend/issues/383).

## Контракт тарифа и использования для BFF

Workspace обслуживает `GET /api/v1/billing/usage` и `GET /api/v1/billing/usage/sessions`.
Оба ответа принадлежат авторизованному владельцу и помечены `Cache-Control: no-store`.
Frontend берёт определения и примеры из сервисной спецификации Workspace.
[frontend#352](https://github.com/Cringe-Driven-Development-Team/frontend/issues/352)

- Сводка и график передают секунды и UTC. `period_end` — следующий момент
  обновления квоты. `resource_profile` описывает flavor следующего запуска,
  `environment` — фактические ресурсы и место на диске. `null` означает отсутствие данных.
- Для «Назад» и «Далее» храните стек курсоров и используйте `total` для подписи
  диапазона. Первая страница фиксирует снимок. PostgreSQL выбирает страницу
  по времени запуска и ID сессии, а `total` включает весь снимок. В истории `duration_seconds`
  показывает время с запуска, а `billable_seconds_in_period` — долю расхода
  в периоде. Для ссылки на блокнот проверяйте `notebook_accessible`.
- Блокнот обновляет сводку при открытии и смене состояния, затем каждые 15 секунд
  в `READY` и `RECONNECTING`. `remaining_seconds <= 600` при положительном
  остатке включает предупреждение. При нуле, `409 runtime_quota_exhausted` или
  причине runtime `quota_exhausted` показывается исчерпание.

## Подписки и оплата (#200)

[OpenAPI Workspace](../spec/workspace/openapi.json) описывает каталог, условия
покупки, создание и чтение платежа, подписку и отмену автопродления.
Покупка без настроенного магазина возвращает `503 dependency_unavailable`;
чтение подписки и квоты работает. Для оплаты используем redirect по [frontend #353](https://github.com/Cringe-Driven-Development-Team/frontend/issues/353);
данные для подтверждения и состояния результата — из [макетов Release](https://github.com/Cringe-Driven-Development-Team/figma/issues/24#issuecomment-7466332796).

- Перед оплатой BFF показывает условия из `quote`. Если
  `estimated_next_charge_at` равен `null`, автосписание не обещаем; иначе
  дата предварительная. `auto_renew` требует явного согласия. При смене Lite ↔ Pro
  показать полную цену нового тарифа и предупредить, что остаток часов
  (`forfeited_seconds`) и время до `replaces_period_end` у `replaces_plan` сгорят.
- Один `Idempotency-Key` на попытку сохраняется и при сетевом сбое. Одно
  предложение нельзя использовать для второго списания. При
  `billing_quote_stale` BFF запрашивает новые условия и повторяет подтверждение;
  при `billing_payment_in_progress` читает `latest_payment_id` из подписки.
- При `pending` без URL и после возврата BFF проверяет сохранённый ID
  платежа (или `latest_payment_id`). При `failed` или `canceled` новая
  попытка использует новое предложение и ключ. При `verification_required`
  исход неизвестен: не предлагать новую оплату, направить в поддержку.
  Пока идёт сверка, сервер блокирует второе списание. После `succeeded`
  перезагружаются подписка, сводка и первая страница истории. Тариф и период
  едины с [учётом расхода #199](https://github.com/Cringe-Driven-Development-Team/backend/issues/199);
  фактические ресурсы и остаток возвращает `/billing/usage`.
- Уведомления ЮKassa — отдельная граница, не BFF API. Сервер сверяет ID,
  сумму, валюту и связь с намерением через API ЮKassa. Повтор и фоновая сверка
  используют то же намерение; после истечения окна идемпотентности создание
  не повторяется вслепую. Платёж становится `succeeded` атомарно с активацией
  периода. Return URL задаёт сервер, реквизиты и ссылки не журналируются.
- «Перейти на Free» отключает будущие списания, но не сокращает оплаченный
  доступ. До первого захвата воркером продление снимается без отправки в ЮKassa.
  После захвата BFF проверяет платёж и перечитывает
  `paid_until`; подтверждённое продление не включает автосписание обратно.
  `next_charge_at` показывается только для назначенного автосписания.

Новый платный период начинается в момент применения подтверждённого платежа.
Он длится календарный месяц по UTC; если такого числа в следующем месяце нет,
используется его последний день. До подтверждения продления после окончания
платного периода действует Free. При отказе нет повторного автосписания.
Смена Lite ↔ Pro доступна и при отключённом автопродлении. Только подтверждённая
оплата завершает старый период и заменяет его автопродление настройкой новой
покупки. Купить текущий тариф повторно нельзя (`billing_plan_unavailable`).
После отмены Free начинается в `paid_until`; отдельного действия
«Возобновить» нет. [Настройка ЮKassa и тесты](local-development.md#оплата-подписок).

## Команды

Нужен Node.js ≥ 22.12 с npm. Сеть требуется только для первой установки Redocly.

```bash
make contract-tools   # npm ci в spec/: Redocly CLI закреплённой версии
make contract-lint    # проверка структуры, ссылок, примеров и default
make generate         # contract-lint и генерация Go для общего API и OnlineConf
make contract-check   # сверка файлов api.gen.go и кодеков easyjson с повторной генерацией
make contract-check-services # проверка сервисных спецификаций и владения маршрутами
```

`make check` и CI (job `contract`) запускают `make contract-check` на каждом PR и push в `main`.
Сгенерированный `api.gen.go` руками не правится; контракт и код обновляются в одном PR.

## Проверка Redocly

`spec/redocly.yaml` расширяет `recommended-strict`: любая находка — ошибка с ненулевым кодом.
Отключены только `info-license` и `no-empty-servers` (базовый URL `/api/v1` задают BFF и Go);
неиспользуемый ответ `Conflict` из исходного снимка — предупреждение.
Примеры запросов, ответов и параметров сверяются со схемами без лишних полей.
Redocly сам не проверяет `default`, поэтому плагин `spec/plugins/defaults.js` перед
проверкой добавляет `default` в `examples` схемы, и его проверяет `no-invalid-schema-examples`.
Ignore-файл Redocly не используется.

## Правила изменения контракта

- Общие схемы — в `components`, ссылки через `$ref`. Рядом с `$ref` допустимы только
  `summary` и `description`; реальные заголовки ответа описываются в Response Object.
- Политика дополнительных полей явная: `additionalProperties: false` для закрытых
  объектов, `true` — только для открытых payload (события, nbformat outputs).
- Используй только подмножество OpenAPI, которое поддерживает генератор frontend
  ([frontend-packages#63](https://github.com/Cringe-Driven-Development-Team/frontend-packages/issues/63)).
  Новое неподдерживаемое ограничение сначала согласуй с генератором; молча ослаблять
  схемы, чтобы обойти проверку или генерацию, нельзя.
- Каждый пример и `default` соответствуют схеме: required, format, pattern и границы.
- Breaking changes не запрещены автоматически; для ревью можно запустить
  [oasdiff](https://github.com/oasdiff/oasdiff) по старой и новой версии файла.

Для агентов подключены официальные skills Redocly: `.agents/skills/redocly-cli` и
`.agents/skills/redocly-lint-rules` (Claude Code видит их через `.claude/skills`).

## Генерация Go

`internal/transport/http/api/cfg.yaml` генерирует strict server, модели и встроенную
спецификацию только для операций из `output-options.include-operation-ids`:
авторизация и TOTP 2FA ([описание](two-factor-authentication.md)), профиль,
блокноты с шэрингом, клонированием и [четырьмя операциями комментариев](cell-comments.md),
подсказки пользователей и runtime-сессии ([описание](runtime-sessions.md)).
Точный список находится в `cfg.yaml`; новую операцию добавляй туда вместе с реализацией.

При изменении HTTP API OnlineConf правь [сервисную спецификацию](../spec/onlineconf/openapi.json)
и запускай `make onlineconf-http`. Модели также обновляются через `make generate`
и `make contract-generate-services`. Цели `make contract-check` и
`make contract-check-services` проверяют спецификацию Redocly и сверяют модели
с повторной генерацией. Генератор выбирает операции по
`include-operation-ids` в [конфиге OnlineConf](../internal/app/onlineconf/api/cfg.yaml)
и обновляет `internal/app/onlineconf/api/api.gen.go`.

`middleware.Validator` проверяет запросы по встроенной спецификации; загрузка аватара
валидируется без буферизации multipart-тела.

## Контракт BFF

Контракт описывает единственный серверный API для BFF: токены в JSON, Bearer для данных
и logout. Пути указаны относительно `/api/v1`. Обязательный заголовок `X-BFF-Key` описан у
всех операций; проверка в middleware предшествует Bearer и валидации. Отказ — `403 s2s_forbidden`.
Cookie-auth и браузерных параметров в контракте нет.

## Поиск и страницы блокнотов

`GET /api/v1/notebooks` возвращает объект
`{ items, next_cursor, matched_count, total_count }`. `items` содержит
`NotebookSummary`, включая `preview_code`, `has_active_session`,
[признак общего блокнота `is_shared`](notebook-sharing.md#список-блокнотов) и
[счётчик комментариев `comments_count`](cell-comments.md#счётчики).

```bash
curl --get "$API_URL/api/v1/notebooks" \
  -H "X-BFF-Key: $BFF_API_KEY" -H "Authorization: Bearer $ACCESS_TOKEN" \
  --data-urlencode 'search=note' --data-urlencode 'limit=24'
# Продолжение: передайте next_cursor из предыдущего ответа без изменений.
curl --get "$API_URL/api/v1/notebooks" \
  -H "X-BFF-Key: $BFF_API_KEY" -H "Authorization: Bearer $ACCESS_TOKEN" \
  --data-urlencode 'search=note' --data-urlencode 'limit=24' \
  --data-urlencode "cursor=$NEXT_CURSOR"
```

`search` ищет буквальную подстроку имени без учёта регистра, обрезая пробелы по
краям; `%`, `_` и `\` не являются шаблонами. Без поиска или с пробельным поиском
выбирается весь доступный список. `limit` по умолчанию 24, допустимы 1–100.
`access=owned` оставляет собственные блокноты, `access=shared_with_me` — доступные
по приглашению; фильтр сочетается с `search`. `matched_count` считает совпадения
с учётом `search` и `access`, `total_count` — весь доступный список;
оба значения не зависят от текущей страницы. При отсутствии совпадений `items: []`.
`next_cursor: null` означает конец списка, в том числе для полной последней страницы.

Порядок — `updated_at DESC, id DESC`. Курсор привязан к пользователю, `access` и точной строке
поиска после обрезки пробелов, включая регистр; `limit` между страницами можно менять.
Явно пустые `limit`/`cursor`/`access`, неизвестный `access`, неверный размер страницы,
повреждённый или выданный для другого пользователя, поиска или `access` курсор дают `400 validation_error`.

Внутри ответа счётчики и карточки читаются из одного снимка PostgreSQL. Между
запросами снимок не удерживается: изменение метаданных может переместить блокнот
через границу курсора. Обход без пропусков и дублей гарантирован для неизменного
списка. Для актуального начала списка нужен новый запрос без курсора. Возврат
во вкладку сам по себе не требует перестройки уже загруженных карточек — это
согласованное поведение клиента в frontend#95.
