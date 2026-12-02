# Сервисы Cellestial

BFF обращается к Identity и Workspace по HTTPS. Оба прикладных входа
требуют сертификат BFF и один действующий заголовок `X-BFF-Key`.
Workspace проверяет подпись и срок access JWT локально.
Workspace вызывает Environments для создания и удаления окружения и
управления сессией. Environments вызывает назначенный Python runtime-agent
по gRPC. Адрес агента определяется по данным Environments.


```mermaid
flowchart LR
    BFF -->|HTTPS mTLS| Identity
    BFF -->|HTTPS mTLS| Workspace
    BFF -->|HTTPS mTLS| OnlineConf
    Workspace -->|HTTPS mTLS| OnlineConf
    OnlineConf -->|gRPC access and sessions| Identity
    Workspace -->|gRPC users| Identity
    Identity -->|gRPC account cleanup| Workspace
    Workspace -->|gRPC| Environments
    Environments -->|gRPC mTLS| RuntimeAgent[Python runtime-agent]
```

| Процесс | Ответственность | Данные и секреты |
| --- | --- | --- |
| Identity | Регистрация, вход, 2FA, отзыв сессий, профили и удаление аккаунта | `identity.users`, операции удаления, Redis auth, ключи JWT и TOTP, S3 аватаров |
| Workspace | Блокноты, ячейки, ACL, комментарии, очередь и проекция результатов | Схема `workspace`, ключ подписания курсоров |
| Environments | Provisioning и удаление VPS, warm pool, leases, доступ к агенту | Схема `environments`, Selectel, SSH, runtime PKI |
| OnlineConf | Настройки и флаги, административный API | Схема `onlineconf`, снимки конфигурации в Redis |
| Runtime-agent | Kernel, журнал исполнения и файловые операции | SQLite journal, каталог рабочей сессии, сертификат конкретной VPS |

Блокнот, очередь и запись результатов остаются в одной транзакционной
границе Workspace. Ссылки на авторов и адресатов ACL хранят ID Identity.
Логины запрашиваются пакетами до 100 пользователей. SQL выполняется в
схеме владельца, без обращения к чужим таблицам из приложения.

`request_id` переходит из `X-Request-ID` в gRPC metadata. Создание сессии,
приём команды, provisioning и удаление аккаунта сохраняют корреляцию
для фоновой работы. Поля `request_id` в телах start и batch остаются
ключами идемпотентности этих операций.

## Локальный запуск и контракты

`make build-services` собирает `bin/identity`, `bin/workspace`,
`bin/environments`, `bin/onlineconf`, `bin/migrate` и `bin/identity-admin`.
Перед запуском примените миграции отдельной ролью владельца. Каждому
Go-процессу задаётся `DATABASE_URL` только с правами на его схему.
При запуске выполняется проверка версии схемы и прав роли.

| Настройка | Процессы и значение |
| --- | --- |
| `HTTP_ADDR` | Identity, Workspace и OnlineConf, по умолчанию `:8080` |
| `GRPC_ADDR` | Identity, Workspace, Environments и агент. Go по умолчанию `:9090`, агент `0.0.0.0:9090` |
| `ADMIN_ADDR` | Отдельный HTTP listener, Go по умолчанию `:9091`, агент `0.0.0.0:9091` |
| `TLS_CERT_FILE`, `TLS_KEY_FILE`, `TLS_CA_FILE` | Удостоверение текущего процесса и доверенный CA; Go-сервисы с исходящим gRPC используют также ClientAuth EKU |
| `BFF_API_KEY` | Identity, Workspace и OnlineConf |
| `IDENTITY_GRPC_ADDR` | Workspace и OnlineConf, внутренний адрес Identity |
| `ENVIRONMENTS_GRPC_ADDR` | Workspace, внутренний адрес Environments |
| `WORKSPACE_GRPC_ADDR` | Identity, по умолчанию `workspace:9090` |
| `WORKSPACE_CURSOR_KEY` | Workspace, минимум 32 байта, отдельный ключ курсоров |
| `WORKERS_PAUSED` | Все Go-сервисы, `false` по умолчанию. Значение `true` отключает фоновые доменные workers для проверки после переноса |
| `ACCESS_TOKEN_PRIVATE_KEY_FILE` | Identity, Ed25519 PKCS#8 PEM |
| `ACCESS_TOKEN_PUBLIC_KEY_FILE` | Identity и Workspace, Ed25519 SubjectPublicKeyInfo PEM |
| `TOTP_ENCRYPTION_KEY`, `REDIS_*`, `S3_AVATARS_*` | Identity |
| `RUNTIME_*`, `AGENT_GRPC_PORT` | Environments; агентский порт по умолчанию `9090` |
| `STATE_DIR`, `WORKSPACE_PATH`, `KERNEL_NETWORK`, `KERNEL_DNS`, `PYTHON_IMAGE` | Runtime-agent |

DNS SAN сервисов имеют вид `identity.internal.cellestial.ru`,
`workspace.internal.cellestial.ru`, `environments.internal.cellestial.ru`,
`onlineconf.internal.cellestial.ru`, `bff.internal.cellestial.ru` и `probe.internal.cellestial.ru`. Python-агент
использует имя `agent.<UUID VPS>.internal.cellestial.ru`. Идентичность
прогретой VPS остаётся идентичностью её записи в пуле после назначения.

Новый вход агента запускается через `cellestial-runtime-agent-grpc` или
`python -m runtime_agent.rpc.main`. Для установки через Ansible артефакт
должен включать `cellestial-agent-grpc.service`. Установка service unit,
раскладка TLS-файлов, настройка сети и переключение production относятся
к [infra#163](https://github.com/Cringe-Driven-Development-Team/infra/issues/163).

На admin listener каждого процесса доступны `/livez` и `/readyz`. Go-сервисы
отдают там же `/metrics`, а runtime-agent публикует метрики на отдельном
HTTPS-входе с собственным CA. Проверка готовности Workspace включает оба
gRPC сервиса. Сбой индивидуального VPS не снимает готовность Environments
целиком. Параметры подключения описаны в [контракте мониторинга](monitoring.md).
При запуске на одном хосте назначьте процессам разные адреса listeners
и укажите их в переменных адресов зависимостей. Тестовый стенд сам
назначает свободные локальные порты и выпускает тестовые сертификаты.

Контракты для BFF находятся в [Identity](../spec/identity/openapi.json),
[Workspace](../spec/workspace/openapi.json) и [OnlineConf](../spec/onlineconf/openapi.json). Раздельные версии Protobuf
находятся в [proto/cellestial](../proto/cellestial/). Команды
`make contract-generate-services contract-check-services` обновляют и
проверяют HTTP API. `make proto-generate proto-check` используют версии,
зафиксированные в `tools/proto/versions.lock`. Для Python-генерации задайте
`PROTO_PYTHON` с зависимостями из `tools/proto/requirements.txt`.

`make services-test` запускает четыре процесса через mTLS на одноразовых
PostgreSQL и Redis. Тестовый режим использует имитацию облака и kernel,
при этом gRPC вход, SQLite journal и состояние Go обрабатывает рабочий
код. Для полного скачивания 3 ГиБ передайте
`MICROSERVICES_LARGE_FILES=1`, для загрузки 3 ГиБ чанками по 1 МиБ
с повтором первого чанка передайте `MICROSERVICES_LARGE_UPLOAD=1`.
Для импорта и экспорта 128 МиБ передайте `MICROSERVICES_LARGE_NOTEBOOK=1`.
Для прогона через реальный Docker/Jupyter
используйте `RUN_DOCKER_TESTS=1 pytest -m docker` из окружения агента с
образом из текущего исходника. `TEST_KERNEL_IMAGE` задаёт отдельный тег.

HTTP-вход Workspace возвращает безопасные коды ошибок зависимостей.
Внутренний сбой даёт `500 internal`, недоступность — `503`, истёкший
deadline — `504`. Исходный текст RPC в ответ не попадает. Чтение
готовности файлового окружения может повториться после `Unavailable`
с исходным `request_id`. Файловые записи автоматически не повторяются.

Штатный локальный запуск — `make up`. Настройка Compose, порты и сценарий
с настоящим Python описаны в [локальной разработке](local-development.md).

## Удаление аккаунта

`identity-admin delete <user_id> <operation_uuid>` принимает долговечное
намерение. Повтор используйте с тем же operation UUID. `identity-admin
status <operation_uuid>` возвращает этап. Нужен отдельный сертификат
`identity-admin.internal.cellestial.ru`, адрес `IDENTITY_GRPC_ADDR` и
обычный набор переменных TLS. Identity отзывает сессии, Workspace закрывает
новые записи и дожидается очистки VPS. После удаления ссылок в Workspace
Identity удаляет аватар и профиль.

### Подготовка HTTPS-входа метрик на runtime-VPS

Environments с OpenStack включает подготовку входа, когда заданы обе переменные
`RUNTIME_MONITORING_SCRAPER_IP` и `RUNTIME_MONITORING_CLIENT_CA_FILE`. Первая
содержит приватный IPv4 VPS4, вторая указывает на смонтированный в Environments
публичный `client-ca.pem` центра, выдавшего клиентский сертификат Prometheus.
Приватный ключ Prometheus остаётся у scraper.

При подготовке новой VPS, в том числе для warm pool, Environments выпускает
отдельную серверную пару через действующий runtime CA с расширением
`ServerAuth` и DNS SAN `runtime-metrics.internal.cellestial.ru`. Backend
передаёт параметры в `runtime_monitoring` для Ansible. Роль infra настраивает
HTTPS на приватном порту `9443` и доступ с VPS4. Уже подготовленные машины
получают настройку при повторной подготовке или замене. [Контракт мониторинга](monitoring.md)
