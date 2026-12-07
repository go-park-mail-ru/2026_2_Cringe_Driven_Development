# Бонус: проверка sqlmap

## Условия

- Приложение: http://127.0.0.1:18083, одноразовые учебные данные.
- Действовавшие таймауты PostgreSQL: statement_timeout=800ms, lock_timeout=200ms.
- Прогоны: 2026-12-07, 17:36, `--batch --level=1 --risk=1`.
- sqlmap 1.10.12.23 (dev).

## Фактические команды

python3 sqlmap-dev/sqlmap.py -r db/hw3/sqlmap/notebooks.request --batch --level=1 --risk=1
python3 sqlmap-dev/sqlmap.py -r db/hw3/sqlmap/notebook-by-id.request --batch --level=1 --risk=1
python3 sqlmap-dev/sqlmap.py -r db/hw3/sqlmap/login.request --batch --level=1 --risk=1
python3 sqlmap-dev/sqlmap.py -r db/hw3/sqlmap/register.request --batch --level=1 --risk=1

Токен и id одноразового пользователя подставлялись в request-файлы
из переменных окружения и в репозиторий не коммитятся.

## Реально проверенные точки и поля

| Endpoint | Метод | Поле | Результат |
|---|---|---|---|
| /api/v1/notebooks | POST | name | not injectable |
| /api/v1/notebooks/{id} | GET | path id | not injectable |
| /api/v1/auth/login | POST | login | not injectable |
| /api/v1/auth/register | POST | login | not injectable |

Поля `password` (login, register) и `kind` (/cells) в SQL не передаются:
при login пароль проверяется bcrypt в Go, при register в SQL уходит хеш,
`kind` управляет содержимым S3. В этом прогоне sqlmap их не тестировал.

Во всех прогонах sqlmap получал HTTP 400/401/404/409 на часть payload'ов —
это штатная валидация приложения. Прерванных по таймауту проверок нет.

## Итог

В проверенных параметрах SQL-инъекции не обнаружены. Отсутствие находок
относится к выполненному прогону и не доказывает отсутствие всех возможных
уязвимостей.

## Asciinema

https://asciinema.org/a/mSyquJxyagD3s9uT
(копия: db/hw3/artifacts/sqlmap.cast)
