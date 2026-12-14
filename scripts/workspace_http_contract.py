"""Дополнения к HTTP-контракту для потоковых маршрутов Workspace."""

import json
from pathlib import Path


def schema_ref(name):
    return {"$ref": f"#/components/schemas/{name}"}


def response(description, schema=None, media="application/json", headers=()):
    value = {"description": description}
    if schema is not None:
        value["content"] = {media: {"schema": schema}}
    if headers:
        value["headers"] = {name: {"schema": {"type": "string"}} for name in headers}
    return value


def parameter(name, kind, schema, required=True):
    return {"name": name, "in": kind, "required": required, "schema": schema}


def body(schema, media="application/json"):
    return {"required": True, "content": {media: {"schema": schema}}}


def notebook_events_operation(schemas, file_event):
    """Опишите запрос подписки и JSON внутри поля SSE data."""
    identifier = {"type": "integer", "format": "int64", "minimum": 1}
    text = {"type": "string", "minLength": 1}
    cursor = {**text, "description": "Непрозрачная позиция после сообщения. Передаётся без изменений."}
    schemas["WorkspaceNotebookEventsRequest"] = {
        "type": "object",
        "additionalProperties": False,
        "properties": {
            "shareToken": {
                **schema_ref("PublicLinkToken"),
                "writeOnly": True,
                "description": "Токен действующей ссылки на блокнот из пути запроса. Значение исключается из логов.",
            },
            "socketId": {
                **text,
                "maxLength": 64,
                "pattern": "^[A-Za-z0-9._-]+$",
                "description": "Идентификатор уже зарегистрированной файловой подписки текущего runtime.",
            },
            "cursor": cursor,
        },
        "examples": [{}],
    }

    def event(kind, description, fields):
        properties = {
            "type": {"type": "string", "const": kind},
            "notebookId": identifier,
            "cursor": cursor,
            **fields,
        }
        return {
            "type": "object",
            "description": description,
            "additionalProperties": False,
            "required": list(properties),
            "properties": properties,
        }

    session = {"sessionId": {"type": "string", "format": "uuid"}}
    cell = {"cellId": text}
    message = {"oneOf": [
        event("cell.output.changed", "Изменился сохранённый результат ячейки.", cell),
        event("comments.changed", "Изменилась ветка комментариев. Добавление и удаление меняют счётчик.", cell),
        event("runtime.changed", "Изменилась сессия владельца, её очередь или исполнение.", session),
        event("files.changed", "Появились файловые события для указанной подписки.", {
            **session,
            "events": {"type": "array", "minItems": 1, "items": schema_ref(file_event)},
            "seq": {
                "type": "integer",
                "format": "int64",
                "minimum": 0,
                "description": "Позиция после просмотренной страницы файлового журнала. Элементы сохраняют собственный seq.",
            },
        }),
        event("slot.changed", "Изменился личный слот текущего пользователя.", {}),
        event("resync_required", "Нужно перечитать разрешённые снимки.", {
            "scopes": {
                "type": "array",
                "minItems": 1,
                "uniqueItems": True,
                "items": {"type": "string", "enum": ["document", "comments", "runtime", "files", "slot"]},
            },
        }),
    ]}

    stream = response("Поток событий блокнота.", {"type": "string"}, "text/event-stream", ("Cache-Control",))
    stream["headers"]["Cache-Control"]["schema"]["const"] = "no-store"
    stream["content"]["text/event-stream"].update({
        "x-sse-data-schema": message,
        "example": (
            'data: {"type":"resync_required","notebookId":42,"scopes":["document","comments"],'
            '"cursor":"position-a"}\n\n'
            'data: {"type":"cell.output.changed","notebookId":42,"cellId":"abc","cursor":"position-b"}\n\n'
            ": heartbeat\n\n"
        ),
    })
    error = schema_ref("Error")
    return {
        "operationId": "subscribeNotebookEvents",
        "summary": "Подписка на события блокнота",
        "description": (
            "BFF передаёт Accept: text/event-stream. Для первой подписки можно передать {}. "
            "Каждое уведомление содержит одну строку data: с JSON и завершается пустой строкой. "
            "Каждые 15 секунд без уведомлений Workspace отправляет комментарий SSE : heartbeat и пустую строку. "
            "При открытии без курсора или утрате истории приходит resync_required с доступными областями "
            "и курсором. При действующем курсоре возвращаются пропущенные уведомления, разрешённые "
            "текущими правами. Позиции журналов исполнения и файлов независимы. "
            "Владелец с доступом к файлам при потере указанной регистрации получает resync_required "
            "с областью files. При синхронизации files клиент повторяет подписку на открытые каталоги "
            "перед чтением их снимков. Посетитель только по действующей ссылке читает документ без комментариев. "
            "События runtime и файлов доступны владельцу runtime, слот относится к текущему пользователю "
            "и может измениться из другого блокнота. После полного отзыва доступа поток закрывается, "
            "а новый запрос без действующего доступа получает 404. При отмене HTTP-запроса "
            "Workspace освобождает ресурсы подписки."
        ),
        "tags": ["notebooks"],
        "security": [{"bearerAuth": []}],
        "parameters": [
            parameter("id", "path", identifier),
            parameter("X-BFF-Key", "header", text),
        ],
        "requestBody": body(schema_ref("WorkspaceNotebookEventsRequest")),
        "responses": {
            "200": stream,
            "400": response("Неверный ID блокнота или тело подписки", error),
            "401": response("Отсутствует или недействителен Bearer", error),
            "403": response("Ключ BFF не прошёл проверку", error),
            "404": response("Блокнот не найден или недоступен", error),
            "413": response("Тело подписки превышает 16 КиБ", error),
            "500": response("Не удалось открыть подписку", error),
            "503": response("Источник событий недоступен", error),
            "504": response("Истёк срок подготовки подписки", error),
        },
    }


def relay_paths(source):
    """Добавьте wire-схемы и маршруты BFF, обслуживаемые потоковым HTTP delivery."""
    schemas = source["components"]["schemas"]
    folder = Path("spec/workspace/v1")
    command = json.loads((folder / "commands.schema.json").read_text())
    messages = json.loads((folder / "messages.schema.json").read_text())
    names = {name: "WorkspaceFile" + name.capitalize() for name in messages["$defs"]}

    def import_schema(value):
        if isinstance(value, list):
            return [import_schema(item) for item in value]
        if not isinstance(value, dict):
            return value
        if value.get("$ref", "").startswith("#/$defs/"):
            return schema_ref(names[value["$ref"].rsplit("/", 1)[-1]])
        return {key: import_schema(item) for key, item in value.items() if key not in ("$id", "$schema")}

    for name, schema in messages["$defs"].items():
        schemas[names[name]] = import_schema(schema)
    schemas["WorkspaceFileCommand"] = import_schema(command)
    schemas["WorkspaceFileCommandResult"] = import_schema(messages["oneOf"][0])
    schemas["WorkspaceFileErrorEnvelope"] = {
        "type": "object", "properties": {"error": schema_ref(names["error"])},
        "required": ["error"], "additionalProperties": False,
    }
    error = schema_ref("Error")
    file_error = {"oneOf": [error, schema_ref("WorkspaceFileErrorEnvelope")]}

    def operation(operation_id, summary, responses, params=(), request=None):
        key = parameter("X-BFF-Key", "header", {"type": "string"})
        session_id = parameter("id", "path", {"type": "string", "format": "uuid"})
        item = {
            "operationId": operation_id, "summary": summary, "tags": ["WorkspaceFiles"],
            "security": [{"bearerAuth": []}], "parameters": [session_id, key, *params],
            "responses": {
                "400": response("Неверный запрос", file_error),
                "401": response("Нужна действующая пользовательская сессия", error),
                "403": response("Ключ BFF не прошёл проверку", error),
                "404": response("Runtime-сессия или ресурс не найдены", file_error),
                "409": response("Конфликт состояния", file_error),
                "410": response("Рабочая директория закрыта", file_error),
                "429": response("Достигнут лимит запросов", file_error),
                "500": response("Внутренняя ошибка сервиса", error),
                "503": response("Runtime или зависимый сервис недоступны", file_error),
                "504": response("Истёк срок ожидания зависимого сервиса", error),
                **responses,
            },
        }
        if request is not None:
            item["requestBody"] = request
        return item

    source["tags"].append({"name": "WorkspaceFiles", "description": "Файловый HTTP API между BFF и Workspace."})
    socket = parameter("X-Workspace-Socket", "header", {"type": "string", "minLength": 1, "maxLength": 64})
    transfer = parameter("transfer_id", "path", {"type": "string", "format": "uuid"})
    after = parameter("after", "query", {"type": "integer", "format": "int64", "minimum": 0, "default": 0}, False)
    offset = parameter("offset", "query", {"type": "integer", "format": "int64", "minimum": 0, "maximum": 3 * 1024**3})
    binary = {"type": "string", "format": "binary"}
    events = {"type": "object", "additionalProperties": False, "required": ["events", "seq"], "properties": {
        "events": {"type": "array", "items": schema_ref(names["event"])},
        "seq": {"type": "integer", "format": "int64", "minimum": 0},
    }}
    ready = {"type": "object", "required": ["workspace_generation", "ready"], "additionalProperties": False, "properties": {
        "workspace_generation": {"type": "string", "format": "uuid"}, "ready": {"type": "boolean"},
    }}
    download_headers = ("Accept-Ranges", "ETag", "Content-Length", "Content-Disposition")
    export_success = response(
        "Файл одной согласованной сохранённой версии блокнота",
        binary, "application/x-ipynb+json",
        ("ETag", "Content-Digest", "Content-Disposition", "Content-Length", "Cache-Control"),
    )
    export_success["content"]["application/pdf"] = {"schema": binary}
    export_success["headers"]["ETag"]["description"] = "Ревизия блокнота. Возвращается только для IPYNB."
    export_success["headers"]["Content-Digest"]["description"] = "SHA-256 фактического тела ответа."
    export_success["headers"]["Content-Disposition"]["description"] = (
        "Вложение с серверным именем файла и расширением формата. Поддерживаются имена в UTF-8."
    )
    export_format = parameter(
        "format", "query",
        {"type": "string", "enum": ["ipynb", "pdf"], "default": "ipynb"},
        required=False,
    )
    export_format["example"] = "ipynb"
    export_format["description"] = "Пустое, повторное или неизвестное значение даёт 400."
    prefix = "/runtime-sessions/{id}/workspace/"
    return {
        "/notebooks/{id}/events": {"post": notebook_events_operation(schemas, names["event"])},
        "/notebooks/{id}/export": {"get": {
            "operationId": "exportNotebook",
            "summary": "Скачивание сохранённого блокнота как IPYNB или PDF",
            "description": (
                "Экспорт включает сохранённые результаты и доступен после остановки окружения. "
                "Скачать файл могут владелец, viewer и commenter с персональным доступом. "
                "Одна публичная ссылка не даёт доступа к этому маршруту."
            ),
            "tags": ["notebooks"],
            "security": [{"bearerAuth": []}, {}],
            "parameters": [
                parameter("id", "path", {"type": "integer", "format": "int64", "minimum": 1}),
                parameter("X-BFF-Key", "header", {"type": "string"}),
                export_format,
            ],
            "responses": {
                "200": export_success,
                "400": response("Неверный ID блокнота или параметр format", schema_ref("Error")),
                "401": response("Переданный Bearer недействителен", schema_ref("Error")),
                "403": response("Ключ BFF не прошёл проверку", schema_ref("Error")),
                "404": response("Блокнот не найден или недоступен", schema_ref("Error")),
                "413": response(
                    "Превышен лимит размера: IPYNB 128 МиБ, для PDF вход 16 МиБ или выход 32 МиБ",
                    schema_ref("Error"),
                ),
                "429": response("Достигнут лимит одновременных передач", schema_ref("Error")),
                "500": response("Не удалось подготовить файл", schema_ref("Error")),
                "503": response("Конвертер недоступен или слот PDF занят (dependency_unavailable)", schema_ref("Error")),
                "504": response("Истёк срок подготовки PDF (deadline_exceeded)", schema_ref("Error")),
            },
        }},
        prefix + "check": {"get": operation("checkWorkspace", "Проверка готовности файловой директории", {
            "200": response("Директория готова", ready),
        })},
        prefix + "command": {"post": operation("workspaceCommand", "Выполнение файловой команды", {
            "200": response("Результат или прикладная ошибка команды", schema_ref("WorkspaceFileCommandResult")),
            "400": response("Неверная команда или идентификатор сокета", file_error),
            "413": response("Команда превышает 64 КиБ"),
            "429": response("Достигнут лимит файловых соединений", file_error),
        }, (socket,), body(schema_ref("WorkspaceFileCommand")))},
        prefix + "events": {"get": operation("pollWorkspaceEvents", "Чтение файловых событий с ожиданием до 15 секунд", {
            "200": response("События после переданного номера", events),
            "409": response("Подписку нужно восстановить", file_error),
        }, (socket, after))},
        prefix + "socket": {"delete": operation("closeWorkspaceSocket", "Закрытие файловой подписки", {
            "204": response("Подписка закрыта"),
        }, (socket,))},
        prefix + "transfers/{transfer_id}/chunks": {"post": operation("uploadWorkspaceChunk", "Загрузка порции файла до 1 МиБ", {
            "200": response("Состояние передачи", schema_ref(names["transfer"])),
            "409": response("Конфликт передачи", file_error),
            "413": response("Порция превышает 1 МиБ"),
        }, (transfer, offset), body(binary, "application/octet-stream"))},
        prefix + "transfers/{transfer_id}/download": {"get": operation("downloadWorkspaceTransfer", "Потоковое скачивание файла до 3 ГиБ", {
            "200": response("Содержимое файла", binary, "application/octet-stream", download_headers),
            "206": response("Запрошенный диапазон файла", binary, "application/octet-stream", (*download_headers, "Content-Range")),
            "409": response("Файл или передача изменились", file_error),
            "416": response("Диапазон недоступен", headers=("Content-Range",)),
        }, (transfer, parameter("Range", "header", {"type": "string"}, False), parameter("If-Range", "header", {"type": "string"}, False)))},
    }
