# Локальная разработка backend

## Запуск и проверки

Для локального стека нужны Docker Engine 26 или новее с Compose v2 и Python 3.
Для Go-проверок нужны Go из `go.mod`, C-компилятор для `-race`, Make и
Node.js с npm для OpenAPI. Для тестов агента нужен Python 3.13.

1. Скопируйте `.env.example` в `.env` и заполните пять ключей по комментариям.
2. Выполните `make up`. Compose поднимает Identity, Workspace, Environments и
   OnlineConf, PostgreSQL, Redis и S3. При первом запуске он выпускает локальные
   сертификаты и пару ключей Ed25519 для access JWT, затем применяет миграции
   каждой схемы от её владельца. Identity получает оба ключа, Workspace получает
   публичный ключ. Сервисы работают от отдельных прикладных ролей.
3. Выполните `make health`, затем `make local-smoke`. Smoke регистрирует локальную
   учётную запись, входит, открывает блокнот и проверяет вывод `42` от настоящего
   Jupyter kernel. Для запуска ядра Environments создаёт локальный gRPC runtime-agent
   и использует Docker socket. Этот режим предназначен для локальной разработки.
4. `make logs` показывает логи, `make run` запускает стек в foreground.
   `make down` останавливает стек и убирает его запущенные агенты. База, Redis
   и S3 сохраняются в именованных томах. Остановите активные runtime-сессии
   перед `make down`. При остановке стека удаляются временные файлы и контейнеры
   окружений. Для продолжения работы после запуска создайте новую runtime-сессию.

| Сервис | HTTPS на loopback |
| --- | --- |
| Identity | `https://identity.internal.cellestial.ru:8081` |
| Workspace | `https://workspace.internal.cellestial.ru:8082` |
| OnlineConf | `https://onlineconf.internal.cellestial.ru:8085` |

HTTPS API требует ключ `X-BFF-Key` из `.env` и сертификат BFF из `.local/tls/bff`.
Для curl направьте DNS-имя на `127.0.0.1` через `--resolve` и передайте сертификат,
ключ и CA через `--cert`, `--key` и `--cacert`. Порты можно менять в `.env`.
Для отдельных процессов используйте [руководство](microservices.md), для переноса
данных из резервной копии — [инструкцию миграции](microservices-migration.md).

## OnlineConf

`make build-services` собирает `bin/onlineconf`, а `make services-check` запускает
тесты пакета OnlineConf с race detector. Для `make services-test` подготовьте
одноразовые PostgreSQL и Redis (`SERVICE_TEST_DATABASE_URL` и `REDIS_TEST_ADDR`)
и окружение агента через `make agent-setup`. В этой проверке отдельный процесс
OnlineConf обращается к Identity по mTLS. Запрос `GET /admin/keys` с действующей
сессией получает 403 до выдачи роли `onlineconf_admin` и 200 после выдачи.

1. Подготовьте PostgreSQL, Redis, S3 и TLS для отдельного Identity по
   [руководству](identity-grpc.md). Примените миграции от владельца схемы и
   выдайте app-роли Identity право `SELECT` на `identity.onlineconf_admins`.
   Запустите полный `go run ./cmd/identity`. Для проверки роли достаточно
   Identity и его хранилищ, продуктовый API и Workspace можно оставить выключенными.
2. Выпустите для OnlineConf клиентский сертификат с DNS SAN
   `onlineconf.internal.cellestial.ru` и EKU ClientAuth от CA, которому доверяет
   Identity. Сертификат сервера Identity должен содержать DNS SAN
   `identity.internal.cellestial.ru`. В отдельном терминале укажите пути к
   клиентским TLS-файлам. Подготовьте отдельную схему OnlineConf. Примените
   миграции с подключением владельца через `DATABASE_URL`:

   ```sh
   go run ./cmd/migrate --service onlineconf up
   ```

   Выдайте прикладной роли `USAGE` схемы `onlineconf`, права
   `SELECT, INSERT, UPDATE, DELETE` на `onlineconf.keys` и `SELECT` на
   `onlineconf.goose_db_version`. Используйте подключение этой роли при запуске:

   ```sh
   DATABASE_URL="$ONLINECONF_DATABASE_URL" \
     HTTP_ADDR=127.0.0.1:8085 ADMIN_ADDR=127.0.0.1:9095 IDENTITY_GRPC_ADDR=127.0.0.1:9090 \
     TLS_CERT_FILE=/path/to/onlineconf.crt TLS_KEY_FILE=/path/to/onlineconf.key \
     TLS_CA_FILE=/path/to/ca.crt BFF_API_KEY="$BFF_API_KEY" go run ./cmd/onlineconf
   ```

3. HTTP API OnlineConf работает по mTLS: принимает клиентские сертификаты с DNS SAN
   `bff.internal.cellestial.ru` и `workspace.internal.cellestial.ru` от того же CA.
   Готовность — `GET http://127.0.0.1:9095/readyz` (БД и Redis доступны), метрики —
   `/metrics` там же. В production это `HTTP_ADDR=:8080` и `ADMIN_ADDR=:9091`.
   Проверьте `GET https://127.0.0.1:8085/health` с клиентским сертификатом BFF.
   Настройте одинаковый непустой `BFF_API_KEY` у OnlineConf и вызывающего BFF.
   Для локального запроса передайте его в `X-BFF-Key`. Получите
   пользовательский access token через Identity и передайте его в
   `Authorization: Bearer …` на `GET https://127.0.0.1:8085/admin/access`.
   Без правильного ключа ответ `403 s2s_forbidden`. С правильным ключом
   без действующей сессии ответ `401 unauthorized`, без роли `403 forbidden`,
   с ролью `204`. Ошибки доступа возвращаются в JSON.
   BFF добавляет ключ на сервере и хранит его вне браузера.
   При недоступном Identity административный запрос с токеном получает `503`.

С теми же заголовками проверьте `GET /admin/keys` и CRUD по [контракту](../spec/onlineconf/openapi.json).
Публичный BFF направляет `/api/v1/onlineconf/admin/...` в `/admin/...`.
Чтобы проверить сохранность данных, создайте ключ, перезапустите OnlineConf
с тем же подключением к БД и прочитайте карточку. Identity должен разрешать
сертификату OnlineConf и проверку роли, и обращения к каталогу пользователей.

Для продуктового чтения OnlineConf использует общий снимок в Redis.
Все экземпляры OnlineConf должны получать одинаковые `REDIS_HOST`,
`REDIS_PORT`, `REDIS_PASSWORD` и `REDIS_DB`. При запуске вне Compose задайте
доступный с хоста адрес Redis. Фоновый worker перечитывает PostgreSQL при
старте, после создания, изменения или удаления ключа и каждые 15 секунд.
Ответ об успешной административной записи опирается на COMMIT PostgreSQL.
Если Redis недоступен после записи, очередная сверка подхватит изменение.
Снимок доступен для продуктового чтения не дольше 60 секунд с последней
успешной проверки PostgreSQL.

Для проверки кеша запустите `go test -race ./internal/app/onlineconf -count=1`
с `SERVICE_TEST_DATABASE_URL` и `REDIS_TEST_ADDR`, указывающими на одноразовые
PostgreSQL и Redis.

OnlineConf вычисляет состояние флага для ID пользователя по сохранённой записи.
Выключенный флаг всегда даёт `false`. Для включённого флага сначала применяется
персональное исключение, затем персональное включение. Для остальных ID флаг
включён, если bucket меньше `rollout_percent`. Bucket — остаток от деления
на 100 первых восьми байт SHA-256, прочитанных как беззнаковое число в порядке
big-endian. На вход хеша подаются полное имя флага, байт `0x00` и десятичный ID.
При увеличении процента уже включённые пользователи сохраняют доступ.
Проверки правил без БД и HTTP запускаются командой
`go test ./internal/app/onlineconf -run 'TestFlag'`.

Администратор может проверить сохранённый флаг запросом
`GET /admin/keys/workspace.notebook_run_all/evaluate?user_id=42` с теми же
`X-BFF-Key` и Bearer-токеном, что и для остальных административных запросов.
Ответ `{"enabled":false,"reason":"excluded"}` означает, что пользователь в
списке исключений. Причины `disabled`, `included` и `rollout` означают общий
выключатель, персональное включение и решение по проценту раскатки.
Для сравнения с продуктом запросите `GET /api/v1/onlineconf/me` с сессией
пользователя 42 и сравните `enabled` с `notebook_run_all` на том же снимке.
Если свежий снимок недоступен, проверка возвращает `503 onlineconf_unavailable`.

Администратор повышает процент вручную по ступеням `0 → 10 → 25 → 50 → 100%`.
Первый шаг доступен сразу. Для следующих нужно 60 секунд непрерывной работы
на текущем включённом проценте. Снижение и выключение доступны сразу.
Повторное включение начинает выдержку заново. Карточка флага сообщает
следующий процент и время через `rollout_policy`. После ответа
`409 rollout_step_not_allowed` перечитайте карточку. Отсчёт хранится
в PostgreSQL и переживает перезапуск сервиса.

Назначение роли `onlineconf_admin` выполняет оператор БД Identity. В `psql`
установите переменную `user_id` в ID нужного пользователя и выполните:

```sql
INSERT INTO identity.onlineconf_admins (user_id)
VALUES (:'user_id') ON CONFLICT DO NOTHING;
```

Для отзыва выполните
`DELETE FROM identity.onlineconf_admins WHERE user_id = :'user_id';`.
Изменение действует на следующий запрос с тем же токеном.

## Логи

- Go пишет access log и добавляет `request_id` из контекста. Вызовы Go к агенту
  передают `X-Request-ID`. Агент проверяет заголовок или генерирует собственный ID.
- `LOG_LEVEL=debug` включает сводки `storage.operation` в Go. PostgreSQL,
  Redis и S3 инструментированы на границе драйвера. Агент пишет access log и SQLite-сводки в JSON. Для SQLite задайте
  `LOG_LEVEL=debug` в окружении агента. Поля содержат тип хранилища, операцию, длительность и исход.
- Логи не включают SQL, аргументы, токены, ключи объектов и тела запросов.
  Для фоновых операций используйте существующие идентификаторы сессии или lease,
  если HTTP-контекст уже завершён.

## Harness AI-агента

Запускайте клиент в корне checkout с `go.mod`. Используйте gopls MCP для Go
и Serena для `runtime-agent/`. Проверяйте callers перед изменением портов,
а после правок запускайте диагностику и профильные тесты. Для Pyright
используйте интерпретатор из `runtime-agent/.venv`.

## Генерация тестовых моков

`bash scripts/generate-mocks.sh` вызывает закреплённую в `go.mod` версию mockgen.
После изменения портов повторите генерацию и проверьте воспроизводимость diff.

## Генерация JSON-кодеков

Адаптер runtime-сессий в PostgreSQL использует easyjson для чтения и записи
`sessionRecord` и `executionRecord`. HTTP-адаптер блокнотов использует easyjson
для успешных ответов с содержимым блокнота по ID и по общей ссылке.
Структуры для генерации помечены `//easyjson:json`. После изменения полей
или добавления файла с помеченным типом в один из этих пакетов
выполните `make generate-easyjson`
или общую цель `make generate`. Make запускает закреплённый в `go.mod`
генератор через `go tool` и обновляет `records_easyjson.go` и `content_json_easyjson.go`.
Общая цель сначала обновляет Go-типы из OpenAPI, затем JSON-кодеки.
`make contract-check` сверяет сгенерированные файлы с повторной генерацией.

Тест `TestRecordJSONCompatibility` сравнивает формат с `encoding/json`
и проверяет чтение записей, записанных обоими кодеками. Команда для замеров
сериализации и десериализации одной записи активной Python-сессии

```bash
go test ./internal/runtimesession/adapters/postgres -run '^$' -bench '^BenchmarkSessionRecordJSON$' -benchmem
```

## Redis для авторизации

[Сессии, ключи и восстановление Redis](redis-sessions.md).

После проверки лимита попыток вход с неизвестным логином выполняет
bcrypt-сравнение с фиктивным хешем той же стоимости, что и новые хеши паролей.
Для неизвестного логина и неверного пароля API возвращает одинаковую ошибку.

## S3 для аватаров и приватных файлов

Локально `s3-init` настраивает бакет и публичное чтение аватаров. Go использует
`S3_AVATARS_BUCKET`, `S3_AVATARS_PUBLIC_URL` и настройки `AWS_*`.
Production S3/CDN настраивает infra. [Загрузка аватара](user-profile.md#загрузка-аватара).

SeaweedFS также создаёт приватный бакет `S3_PRIVATE_FILES_BUCKET`.
У него должно быть отдельное имя. Для проверки с настройками Compose по умолчанию
из корня backend запустите:

```sh
docker compose up -d s3 s3-init
docker compose wait s3-init
AWS_REGION=us-east-1 AWS_ACCESS_KEY_ID=devkey AWS_SECRET_ACCESS_KEY=devsecret \
  AWS_ENDPOINT_URL_S3=http://127.0.0.1:8333 \
  S3_PRIVATE_FILES_BUCKET=cellestial-private-files-local S3_PRIVATE_FILES_SMOKE=1 \
  go test ./internal/storage/s3client -run '^TestPrivateFilesS3$' -count=1 -v
```

Подставьте значения своего Compose, если меняли порт, бакет или ключи.
Проверка загружает JPEG и текстовый файл через подписанный PUT, сверяет размер
через HEAD и скачивает оригиналы через подписанный GET. Ссылки действуют две минуты.
Тест проверяет заголовок `Content-Disposition: attachment`, отказ 403 для
анонимного GET и отдельное JPEG-превью с длинной стороной 512 пикселей.
Тест печатает ключи объектов под `smoke/private-files/`. Их можно убрать ключом
оператора.

После выкладки backend и правил CSP/CORS из [infra#195](https://github.com/Cringe-Driven-Development-Team/infra/pull/195)
проверьте PUT со страницы `https://cellestial.ru` по свежей ссылке, выданной Go.
Отправляйте запрос с `credentials: "omit"` и `Content-Type: application/octet-stream`.
В инструментах браузера проверьте, что preflight разрешает PUT и этот заголовок,
загрузка возвращает 2xx, а origin ссылки — `https://cellestial-private-files-0.s3.ru-7.storage.selcloud.ru`.
Для отчёта запишите origin и статусы ответов.

## Агент исполнения Python

`make agent-setup agent-lint agent-test agent-build` проверяет код и собирает пакет.
`make agent-images agent-integration` требует Docker и проверяет запуск kernel.
`make agent-test-jupyter` проверяет транспорт Jupyter отдельно.
[Сессии и исполнение](runtime-sessions.md) · [Подготовка VPS](runtime-provisioning.md).

## Проверки перед PR

- `make check` проверяет release-скрипты, форматирование, vet, зависимости,
  сборку, race-тесты, линтер и OpenAPI. `make docker-build` собирает локальные сервисные образы.
- `make test` формирует `coverage.out`. Порог 60% сравнивается до округления.
  Сгенерированные Go-файлы, миграции и фикстура старой схемы исключены из метрики.
  Отчёт можно открыть через `go tool cover -func=coverage.out`.
- CI предоставляет PostgreSQL и Redis. Для локальных интеграционных тестов
  задайте `TEST_POSTGRES_DSN`, `RUNTIME_TEST_DATABASE_URL`, `REDIS_TEST_ADDR`
  на выделенных тестовых сервисах. Сценарий восстановления Redis также требует
  `REDIS_RECOVERY_TESTS=1` и доступный `redis-cli`.
- Для изменений агента выполните его проверки и приложите их результаты.

## Как работать с задачами

Рабочая ветка — `api-N` в репозитории backend. Правила ревью, задачи и доска
описаны в [CONTRIBUTING команды](https://github.com/Cringe-Driven-Development-Team/.github/blob/main/CONTRIBUTING.md).
Правила именования и открытия PR указаны в [AGENTS.md](../AGENTS.md#git-и-задачи).

## Типы коммитов

`feat` добавляет функциональность, `fix` исправляет поведение, `refactor`
упрощает реализацию, `style` меняет форматирование, `test` добавляет проверки,
`docs` меняет документацию, `chore` меняет сборку, конфигурацию или зависимости.

## Код и документация

Сверяйте руководство с кодом и контрактом в том же изменении. Общие границы
компонентов ведите в командном docs. Локальные команды и runbooks ведите здесь.

## Файлы runtime

Для файлового интерфейса нужен дисковый WORKSPACE_PATH из infra #161. Подготовка
каталогов, контракт и дополнительные проверки описаны в
[руководстве workspace](workspace-files.md).

### Продуктовые настройки OnlineConf

BFF вызывает `GET /api/v1/onlineconf/me` с `X-BFF-Key` и пользовательским
`Authorization: Bearer …`. Workspace самостоятельно вызывает тот же метод с
`X-Workspace-Key` и Bearer текущего запроса. Для Workspace задайте
`ONLINECONF_URL` (внутренний базовый URL OnlineConf, в production
`https://onlineconf.internal.cellestial.ru:8080`; Workspace подключается по mTLS
со своим сертификатом) и один и тот же
`ONLINECONF_WORKSPACE_KEY` в Workspace и OnlineConf. Используйте отдельный
сервисный секрет и защищённый внутренний канал между сервисами. Identity
проверяет действительность сессии по gRPC. Доступ к административным
методам по-прежнему требует ключа BFF и роли `onlineconf_admin`.

Серверный клиент читает `GET /api/v1/onlineconf/scope` с Bearer текущей сессии.
OnlineConf определяет скоуп по DNS SAN проверенного сертификата. Identity
читает `identity.*` со своим сертификатом. Workspace и BFF дополнительно
передают свои сервисные ключи и получают `workspace.*` и `bff.*` соответственно.
BFF вызывает `GET /api/v1/onlineconf/frontend` с тем же удостоверением и
передаёт браузеру словари `flags` и `configs` из этого ответа. В обоих
представлениях имена полные, флаги вычислены для подтверждённого пользователя,
а конфиги сохраняют JSON-типы, включая `null`. Списки пользователей и правила
раскатки доступны через административный API.

В Go используйте `productconfig.NewScopeReader`, `Scope.Flag` и
`productconfig.Config`. Для Identity передайте пустые имя и значение
сервисного заголовка и настройте mTLS с сертификатом Identity. Workspace
читает Run All по имени из своего скоупа, а лимит ячеек получает из
предметного метода `/api/v1/onlineconf/me`. Проверки выполнения операций
Workspace и 2FA остаются на сервере. При раздельной выкладке обновите
OnlineConf перед Workspace. При откате OnlineConf до версии без `/scope`
сначала откатите Workspace.

Для создания JSON-конфига `POST /admin/keys` принимает начальное `value`.
Для пустой строки передайте `value: ""`, для `null` поле можно опустить.
Ключ и значение сохраняются одной операцией.

Настройки читаются из одного свежего Redis-снимка OnlineConf. Снижение
`bff.notebook_max_cells` ограничивает новые вставки, сохраняя существующие
ячейки. Допустимы целые от 1 до 100, значение по умолчанию — 100. Флаг `workspace.notebook_run_all` управляет приёмом новых пакетов.
При недоступности снимка или OnlineConf эти операции возвращают
`503 onlineconf_unavailable`. Для проверки измените оба ключа в админке,
опросите продуктовый метод под той же сессией и повторите операции Workspace.
Новые значения должны появиться в течение 60 секунд.

## Оплата подписок

Миграция Workspace создаёт таблицы предложений, платежей и автопродления.
Подтверждённая покупка записывает период в уже используемую учётом квоты
таблицу прав. Без настроек ЮKassa Workspace запускается как обычно, но
не принимает новые платежи.

- Для тестового магазина задайте Workspace `YOOKASSA_SHOP_ID`,
  `YOOKASSA_SECRET_KEY` и фиксированный HTTPS `YOOKASSA_RETURN_URL` страницы BFF.
  По умолчанию `YOOKASSA_TEST=true`: ответы другого режима не меняют подписку.
  При переключении магазина завершите сверку его незакрытых намерений:
  настройки другого магазина или режима эти намерения не обрабатывают.
- `YOOKASSA_RECURRING=true` включайте только после подключения автоплатежей
  для магазина и согласования способа получения согласия с фронтендом.
  Конфигурация чека и фискализации ещё не согласована; запросы не передают
  объект `receipt`. Перед включением боевого магазина нужно обеспечить
  согласованный способ формирования чека.
- `YOOKASSA_WEBHOOK_ADDR` опционально открывает отдельный loopback listener.
  Для уведомлений `payment.succeeded` и `payment.canceled` проксируйте
  HTTPS `POST /webhooks/yookassa` на этот listener. Он не использует ключ BFF
  и не активирует тариф по телу уведомления. Даже без listener обработчик
  периодически сверяет известные платежи через API.
- Если создание осталось неопределённым и ID ЮKassa неизвестен, worker
  повторяет тот же запрос менее 23 часов. Затем API показывает
  `verification_required`. Не повторяйте создание: неизвестный исход
  блокирует новую оплату до сверки.

### Сверка неопределённого платежа

Оператор сверяет намерение по `metadata.intent_id` в нужном магазине и режиме.
Если платёж найден, повторно доставьте уведомление (или передайте идентификаторы
на внутренний listener в `object.id` и `object.metadata.intent_id`). Сервис
сам читает платёж из ЮKassa, проверяет привязку и ставит его на сверку. Это
работает и без исходного уведомления.

Если ЮKassa **подтвердила отсутствие списания и невозможность его позднего
проведения**, оператор может завершить сверку транзакцией ниже. Одного
отсутствия платежа в списке недостаточно. В `psql` задайте переменные
`owner_id` и `intent_id`, полученные из записи намерения.

```sql
BEGIN;
SELECT user_id FROM workspace.user_guards WHERE user_id = :'owner_id'::bigint FOR UPDATE;
WITH released AS (
    UPDATE workspace.billing_payments
    SET status = 'failed', confirmation_url = NULL
    WHERE owner_id = :'owner_id'::bigint AND id = :'intent_id'::uuid
      AND status = 'pending' AND provider_id IS NULL
      AND first_attempt <= clock_timestamp() - interval '23 hours'
    RETURNING owner_id, kind
), stopped AS (
    UPDATE workspace.billing_renewals r SET status = 'failed', method_id = ''
    FROM released p
    WHERE r.owner_id = p.owner_id AND p.kind = 'renewal' AND r.status = 'processing'
)
SELECT count(*) AS released_payments FROM released;
COMMIT;
```

При `released_payments = 1` владелец может сделать новую покупку. Ноль означает,
что запись уже изменилась или ещё не подлежит ручному завершению.

```bash
go test ./internal/billing/...
RUNTIME_TEST_DATABASE_URL='<одноразовая PostgreSQL>' go test \
  ./internal/runtimesession/adapters/postgres -run 'TestSubscriptionTransitions|TestBilling'
```

Первый набор включает HTTP-заглушку ЮKassa; второй проверяет PostgreSQL,
повторы, отмену и квоту. Для живой оплаты нужны отдельные данные тестового
магазина, а для проверки браузерного возврата — BFF.

## Внешний MCP

Workspace обслуживает инструменты блокнота по MCP Streamable HTTP. BFF публикует endpoint `https://cellestial.ru/mcp`.
Для одного экземпляра Workspace настраивается один публичный OAuth-клиент.
При подключении пользователь подтверждает доступ к своим блокнотам и
блокнотам, которыми с ним явно поделились. Разрешение действует 30 дней.
У пользователя может быть несколько действующих разрешений для одного клиента.
Посмотреть и отозвать их можно в профиле в разделе «Доступ внешних приложений».

В своих блокнотах через MCP можно читать и менять исходники существующих
ячеек, запускать код и читать результаты.

### Подключение Codex

Для подключения к `cellestial.ru` добавьте в конфигурацию Codex:

```toml
mcp_oauth_callback_port = 38766

[mcp_servers.cellestial]
url = "https://cellestial.ru/mcp"

[mcp_servers.cellestial.oauth]
client_id = "codex-cellestial"
callback_url = "http://127.0.0.1:38766/callback"
```

Выполните вход и подтвердите доступ в браузере:

```bash
codex mcp login cellestial --scopes notebooks:access
```

### Настройка Workspace

Workspace включает маршруты MCP, когда заданы все настройки:

| Настройка | Значение |
|---|---|
| `MCP_PUBLIC_ORIGIN` | HTTPS origin Cellestial без пути, query и завершающего слеша |
| `MCP_CLIENT_ID` | Статический идентификатор публичного клиента |
| `MCP_CLIENT_NAME` | Имя клиента для формы согласия |
| `MCP_REDIRECT_URI` | Точный loopback callback, например `http://127.0.0.1:38766/callback` |

Перед запуском примените очередную миграцию Workspace штатной
командой migrate. С нулевым набором настроек существующий Workspace
запускается без MCP.

На публичном origin BFF проксирует четыре пути на Workspace mTLS listener:
`/mcp`, `/oauth/token`, `/.well-known/oauth-protected-resource/mcp` и
`/.well-known/oauth-authorization-server`. Передавайте Authorization
MCP-клиента, Content-Type, Origin и MCP-Protocol-Version; исключайте
браузерные cookies, JWT приложения и подмену канонического origin.
Сохраняйте статусы ответа и заголовки `WWW-Authenticate` и `Allow`.
MCP ограничивает сериализованный JSON-RPC ID 1024 байтами, POST — 8 МиБ,
ответ — 2 МиБ.

BFF обслуживает `GET /oauth/authorize`, переводит браузер через
действующий вход и связывает ID согласия с браузером. BFF запрашивает preview до показа согласия. Форма подтверждает доступ
к личным и явно расшаренным блокнотам и защищает POST от CSRF. Все запросы BFF ниже идут
с его сертификатом и `X-BFF-Key`. Для операций со стороны пользователя
BFF передаёт текущий Identity access JWT в Authorization.

| Закрытая операция Workspace | JSON на входе | Успех |
|---|---|---|
| POST `/api/v1/mcp/consents` | OAuth query как map из имён в массивы значений, например `{"client_id":["codex-cellestial"],…}`. Identity JWT не требуется | 200 и `{"id":"…"}` |
| POST `/api/v1/mcp/consents/{id}/preview` | `{}` | 200 с `client_name`, `expires_at` |
| POST `/api/v1/mcp/consents/{id}/decision` | `{"approve":true}` или `{"approve":false}` | 200 и `{"redirect_uri":"…"}` |
| GET `/api/v1/mcp/grants` | — | 200 и массив с `id`, `client_name`, `expires_at` |
| DELETE `/api/v1/mcp/grants/{id}` | — | 204 |

OAuth использует scope `notebooks:access`. Токен действует 30 дней, в
списке видны действующие токены. После истечения срока или отзыва
`/mcp` возвращает 401 с `error="invalid_token"` в `WWW-Authenticate`.
После применения миграции `00011_mcp_account_grants.sql` владельцы прежних
выдач подтверждают доступ заново.
Ошибки логики закрытых операций имеют вид `{"error":"…"}`. Действуют
`invalid_request` и `invalid_scope` для 400, `access_denied` для 403,
`not_found` для 404. Ошибки S2S и Identity используют общий формат
Workspace. BFF перенаправляет браузер по полученному redirect_uri при
подтверждении или отказе. Не логируйте URL с OAuth state и кодом.

Для флага Run All Workspace передаёт подтверждённый ID через
`X-Workspace-Actor` во внутренний OnlineConf scope. OnlineConf принимает
этот формат только с Workspace mTLS и его сервисным ключом, без
Authorization. Токен MCP остаётся на границе Workspace.
