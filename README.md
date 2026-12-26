# Backend Colab

![Главная страница Cellestial со списком блокнотов](.github/assets/cellestial-home.png)

Backend проекта «Colab» (Cellestial) команды «Cringe Driven Development»: Go API и агент исполнения Python.

[![Сервис cellestial.ru](https://img.shields.io/badge/cellestial.ru-7A5AF8?style=for-the-badge&logo=googlechrome&logoColor=white)](https://cellestial.ru)
[![Доска задач](https://img.shields.io/badge/Доска_задач-1F6FEB?style=for-the-badge&logo=github&logoColor=white)](https://github.com/orgs/Cringe-Driven-Development-Team/projects/1)
[![Макеты в Figma](https://img.shields.io/badge/Макеты-F24E1E?style=for-the-badge&logo=figma&logoColor=white)](https://www.figma.com/design/7iaVDGiwzQk2vZIB5ogVlq/Colab)
[![Документация](https://img.shields.io/badge/Документация-5C73E7?style=for-the-badge&logo=vitepress&logoColor=white)](https://docs.cellestial.ru/documentation/)
[![Фронтенд](https://img.shields.io/badge/Фронтенд-3178C6?style=for-the-badge&logo=typescript&logoColor=white)](https://github.com/Cringe-Driven-Development-Team/frontend)

## Навигация

- 🚀 Начало работы
  - [Запуск Go API](docs/local-development.md#запуск-и-проверки)
  - [Проверки перед PR](docs/local-development.md#проверки-перед-pr)
- 📚 Документация
  - [Локальная разработка](docs/local-development.md)
  - [Контракт API (OpenAPI)](docs/openapi.md)
  - [Окружения и исполнение Python](docs/runtime-sessions.md)
  - [Метрики backend для Prometheus](docs/monitoring.md)
  - [CI и выкатка](docs/release.md)
  - [Архитектура проекта](https://docs.cellestial.ru/documentation/architecture/)
- 🛠 Разработка
  - [Go API](internal/)
  - [Агент Python](runtime-agent/README.md)
  - [Миграции БД](migrations/)
  - <a id="как-работать-с-задачами"></a>[Правила работы с задачами](docs/local-development.md#как-работать-с-задачами)
  - [Инструкции для агентов](AGENTS.md)

## Команда

<table>
  <thead>
    <tr>
      <th>🎨 Frontend + Design</th>
      <th>⚙️ DevOps</th>
      <th colspan="2">🗄️ Backend</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td align="center">
        <a href="https://github.com/ManInTheCoat"><img src=".github/assets/team/ManInTheCoat.png" width="80" height="80" alt="Аватар: Ерофей Гаранин"></a><br>
        <a href="https://github.com/ManInTheCoat">Ерофей Гаранин</a>
      </td>
      <td align="center">
        <a href="https://github.com/iRedTea"><img src=".github/assets/team/iRedTea.png" width="80" height="80" alt="Аватар: Денис Истратов"></a><br>
        <a href="https://github.com/iRedTea">Денис Истратов</a>
      </td>
      <td align="center">
        <a href="https://github.com/GrayMouse9"><img src=".github/assets/team/GrayMouse9.png" width="80" height="80" alt="Аватар: Дарья Шпакова"></a><br>
        <a href="https://github.com/GrayMouse9">Дарья Шпакова</a>
      </td>
      <td align="center">
        <a href="https://github.com/MrDuckVC"><img src=".github/assets/team/MrDuckVC.png" width="80" height="80" alt="Аватар: Валентин Кунев"></a><br>
        <a href="https://github.com/MrDuckVC">Валентин Кунев</a>
      </td>
    </tr>
  </tbody>
</table>

### Менторы

<table>
  <thead>
    <tr>
      <th>💻 Frontend</th>
      <th>🗄️ Backend</th>
      <th>🎨 UX</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td align="center">
        <a href="https://github.com/YarikMix"><img src=".github/assets/team/YarikMix.png" width="80" height="80" alt="Аватар: Ярослав Михалёв"></a><br>
        <a href="https://github.com/YarikMix">Ярослав Михалёв</a>
      </td>
      <td align="center">
        <a href="https://github.com/blackHATred"><img src=".github/assets/team/blackHATred.png" width="80" height="80" alt="Аватар: Александр Батовкин"></a><br>
        <a href="https://github.com/blackHATred">Александр Батовкин</a>
      </td>
      <td align="center">
        <a href="https://t.me/dewon_d"><img src=".github/assets/team/dewon_d.png" width="80" height="80" alt="Аватар: Дарья Ченцова"></a><br>
        <a href="https://t.me/dewon_d">Дарья Ченцова</a>
      </td>
    </tr>
  </tbody>
</table>

<img src=".github/assets/footer-wave.svg" width="100%" alt="">

## Внешний MCP

Workspace обслуживает инструменты блокнота по MCP Streamable HTTP. BFF публикует endpoint `https://cellestial.ru/mcp`.
Для одного экземпляра Workspace настраивается один публичный OAuth-клиент.
При подключении пользователь подтверждает доступ к своим блокнотам и
блокнотам, которыми с ним явно поделились. Разрешение действует 30 дней.
У пользователя может быть несколько действующих разрешений для одного клиента.
Посмотреть и отозвать их можно в профиле в разделе «Доступ внешних приложений».

В своих блокнотах через MCP можно читать и менять исходники существующих
ячеек, запускать код и читать результаты.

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
