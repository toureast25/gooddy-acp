# gooddy-acp: переменные окружения

Все переменные провайдера `gooddy` живут в `providers[].acp.env` файла `config.yaml`.
Их видно и можно менять в Coddy: **Settings → Providers → gooddy → Environment**.

`gooddy.exe setup` записывает сюда весь список и, если Coddy запущен, сразу
перезагружает живой конфиг через `PUT /coddy/config`. Поэтому настройки
применяются без ручного перезапуска.

Приоритет значений: **реальное окружение процесса → `acp.env` из `config.yaml`
→ `config.json` → встроенное значение по умолчанию**. Пустое значение в `acp.env`
не перекрывает непустое значение из процесса.

Типы: `bool` — `1/true/yes/on` включает, всё остальное выключает;
`ms` — миллисекунды; `path` — путь (прямые и обратные слэши допустимы).

---

## Coddy и пути

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `CODDY_HOME` | `~/.coddy` | `C:\Users\8083\.coddy` | Корень данных Coddy. Отсюда читаются `config.yaml`, `mcp.json`, `memory/`, `sessions/`, `gooddy/modes.json`. |
| `GOODDY_CODDY_URL` | `http://127.0.0.1:<httpserver.port>` | `http://127.0.0.1:12345` | Базовый URL HTTP API Coddy. Нужен для поиска id сессии (план), чтения/записи плана и перезагрузки настроек. |
| `GOODDY_MODES_CONFIG` | `<CODDY_HOME>/gooddy/modes.json` | `C:/Users/8083/.coddy/gooddy/modes.json` | Файл с набором инструментов для каждого режима (`agent`, `plan`, `ask`). Перечитывается на каждом ходу. |

## Браузер

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_CDP_PORT` | `9222` | `9222` | Порт Chrome DevTools, если не задан `GOODDY_CDP_URL`. |
| `GOODDY_CDP_URL` | пусто | пусто | Полный адрес DevTools, например `http://127.0.0.1:9222`. Перекрывает порт. |
| `GOODDY_CHROME_PATH` | пусто (автопоиск) | пусто | Путь к `chrome.exe`/`msedge.exe`. Пусто — ищется установленный Chrome, затем Edge. |
| `GOODDY_CHROME_PROFILE` | пусто (временный профиль) | пусто | Постоянный профиль Chrome. Нужен, чтобы не входить в Google каждый раз. |
| `GOODDY_CHROME_TAKEOVER` | `false` | `false` | Разрешить закрыть и перезапустить Chrome, если его профиль уже занят другим процессом. |
| `GOODDY_HEADLESS` | `true` | `true` | Запускать Chrome без окна и видимых вкладок (`--headless=new`), управляя страницей по DevTools. `false` — обычное окно: нужно для первого входа в Google или для отладки. |
| `GOODDY_BLOCK_MEDIA` | `true` | `true` | Блокировать видео, аудио и удалённые шрифты в браузере, чтобы страница Google грузилась легче. Картинки отключены флагом `--blink-settings=imagesEnabled=false`. |
| `GOODDY_KEEP_CODDY_FOREGROUND` | `true` | `true` | После открытия общей вкладки возвращать окно Coddy на передний план. |
| `GOODDY_IDLE_CLOSE_MS` | `300000` (5 мин) | `300000` | Через сколько простоя закрывать браузер/вкладку. |

## Google AI Mode

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_GOOGLE_URL` | `https://www.google.com/aimode?udm=50&nfpr=1` | то же | Страница AI Mode. `nfpr=1` отключает автоподстановку поисковых запросов. |
| `GOODDY_GOOGLE_PROMPT_MAX_CHARS` | `8192` | `8192` | Максимум символов в поле ввода AI Mode. Превышение не ошибка: весь запрос уезжает вложением `coddy-request.md`, а в поле ввода остаётся короткий указатель на файл. Вложения в лимит не считаются. |
| `GOODDY_TIMEOUT_MS` | `240000` (4 мин) | `240000` | Сколько ждать полный ответ Google, прежде чем вернуть ошибку. |
| `GOODDY_POLL_INTERVAL_MS` | `500` | `500` | Интервал опроса страницы при ожидании ввода, ответа и загрузки файла. Внутри загрузки вложений и отправки используются более частые проверки по появлению элемента. |
| `GOODDY_ANSWER_SETTLE_MS` | `90000` | `90000` | Сколько текст ответа должен простоять без изменений, чтобы «тишина» сошла за конец ответа. Кнопку «Остановить» снимок в текущей вёрстке не видит вовсе, а законный ответ Google помечает сам (`data-complete` и панель ответа), поэтому тишина — крайний случай: она считается концом, только если ответ выглядит целым (нет открытого блока кода, строка не обрывается на двоеточии, запятой, скобке, тире). |
| `GOODDY_SIGN_IN_TIMEOUT_MS` | `300000` (5 мин) | `300000` | Сколько ждать входа в Google, если открылась страница логина. |
| `GOODDY_TAB_LOAD_TIMEOUT_MS` | `20000` (20 с) | `20000` | Сколько ждать перехода новой вкладки с `about:blank` на реальную страницу. Пустая страница даёт только текстовый разбор, поэтому первый снимок снимается уже после навигации. |
| `GOODDY_ATTACHMENT_UPLOAD` | `browser` | `browser` | Как загружать файлы: `browser` — через CDP в собственный input Google, без окон и диалогов (текст, который не удалось приложить, уходит прямо в запрос); `native` — поднимать окно Chrome и выбирать файл в диалоге Windows. Диалог требует видимого окна, поэтому сам по себе больше не вызывается. |
| `GOODDY_NATIVE_FILE_DIALOG_TIMEOUT_MS` | `40000` | `40000` | Ожидание нативного окна выбора файла при `GOODDY_ATTACHMENT_UPLOAD=native`. |
| `GOODDY_FORMAT` | `markdown` | `markdown` | Формат ответа: `markdown` (таблицы, код, ссылки) или `text`. Любое значение кроме `text` даёт markdown. |
| `GOODDY_HISTORY` | `attach` | `attach` | `attach` — прикладывать сжатую историю Coddy файлом `coddy-conversation.md`; `drop`/`0`/`off` — отправлять только сообщение пользователя. |
| `GOODDY_RESPONSE_HEADING` | пусто | пусто | Своё регулярное выражение для заголовка ответа, если Google поменял разметку. Пусто — встроенные шаблоны RU/EN. |

## MCP

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_MCP_CONFIG` | `<CODDY_HOME>/mcp.json` | `C:/Users/8083/.coddy/mcp.json` | Глобальный файл MCP-серверов. |
| `GOODDY_ALLOW_PROJECT_MCP` | `false` | `false` | Разрешить дополнительно `<workspace>/.coddy/mcp.json`. Проектные серверы берутся только из доверенных глобальных. |
| `GOODDY_MCP_TIMEOUT_MS` | `60000` | `60000` | Таймаут запуска сервера, `tools/list` и `tools/call`. |
| `GOODDY_MAX_TOOLS` | `80` | `80` | Максимум MCP-инструментов, которые провайдер покажет модели (суммарно по серверам). |

## Инструменты и режимы

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_TOOLSET` | `basic` | `basic` | `basic` — `read`, `glob`, `grep`, `print_tree`, `write`, `run_command`, `memory`, `plan`, `question`. `full` — плюс MCP, инструменты сессий Coddy и немедленный `coddy_agent`. Режимы всё равно фильтруют список через `GOODDY_MODES_CONFIG`. |
| `GOODDY_CODDY_SCHEDULER` | `false` | `false` | Разрешить модели создавать и запускать задания в планировщике Coddy. По умолчанию выключено: задачи идут напрямую, а не через планировщик. |
| `GOODDY_COMMAND_TIMEOUT_MS` | `120000` | `120000` | Таймаут `run_command` по умолчанию. Сам вызов может задать свой, но не больше 600000. |
| `GOODDY_MAX_TOOL_ROUNDS` | `30` | `30` | Сколько циклов «модель → инструмент → модель» разрешено на один запрос. |
| `GOODDY_NATIVE_TASK_TIMEOUT_MS` | `600000` (10 мин) | `600000` | Таймаут делегированных задач Coddy (`coddy_agent`, фоновые задачи). |
| `GOODDY_QUESTION_TIMEOUT_MS` | `300000` (5 мин) | `300000` | Сколько ждать ответа пользователя на инструмент `question`. |

## Сжатие контекста

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_COMPACT_ENABLED` | `true` | `true` | Включает команду `/compact` и сжатие истории вообще. |
| `GOODDY_COMPACT_AUTO` | `true` | `true` | Автоматически сжимать диалог при достижении порога. |
| `GOODDY_CONTEXT_WINDOW_TOKENS` | `64000` | `64000` | Оценка размера контекста Google для расчёта порога. Само значение в Google не отправляется. |
| `GOODDY_COMPACT_THRESHOLD_PERCENT` | `70` | `70` | Процент окна, после которого запускается автосжатие (0–100). |
| `GOODDY_COMPACT_KEEP_RECENT_TURNS` | `2` | `2` | Сколько последних ходов сохранять дословно в передаваемом контексте. |
| `GOODDY_HANDOFF_NEW_THREAD` | `false` | `false` | Переносить сжатый диалог в новый тред Google AI Mode (`1`/`true`) или продолжать текущий (по умолчанию). При `false` сжатая стенограмма уходит вложением `coddy-conversation.md` в открытый диалог, привязка к треду не меняется. |

## Суммаризатор для кнопки «Сжать сейчас»

Coddy пропускает ACP-модель в цепочке суммаризаторов, поэтому сводку пишет
loopback-endpoint самого провайдера. `gooddy setup` прописывает его в
`config.yaml` как провайдера `gooddy-local` и `compaction.model`.

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_SUMMARIZER_PORT` | `47654` | `47654` | Порт endpoint на `127.0.0.1`; должен совпадать с `api_base` провайдера `gooddy-local` в `config.yaml`. |
| `GOODDY_SUMMARIZER_TOKEN` | `gooddy-local` | `gooddy-local` | Ключ, который endpoint ждёт в `Authorization: Bearer`; должен совпадать с `api_key` провайдера `gooddy-local`. |
| `GOODDY_SUMMARIZER_TIMEOUT_MS` | `300000` | `300000` | Сколько ждать сводку от Google AI Mode. |
| `GOODDY_SUPERSEDE_WINDOW_MIN` | `30` | `30` | Окно, в котором привязка старого Google-треда после сжатия считается замещаемой и удаляется. |

## Диагностика

| Переменная | По умолчанию | Сейчас | Описание |
|---|---|---|---|
| `GOODDY_DEBUG` | `false` | `false` | Подробные логи и дампы: `<CODDY_HOME>/gooddy/acp-debug.jsonl`, `session-debug.log`; включает дамп каталога инструментов. |

---

## Служебные переменные (не показываются в Settings)

Эти значения читаются, но в список `acp.env` не пишутся: они либо приходят от
Coddy, либо содержат секреты.

| Переменная | Описание |
|---|---|
| `GOODDY_CONFIG` | Путь к JSON-файлу конфигурации вместо `config.yaml`. |
| `GOODDY_CODDY_TOKEN` | Bearer-токен HTTP API Coddy. Если пусто, берётся `CODDY_HTTP_TOKEN` или `httpserver.auth_token` из `config.yaml`. |
| `CODDY_HTTP_TOKEN` | Альтернативный источник токена Coddy. |
| `CODDY_HTTP_PORT` | Порт Coddy API, если он не задан в `httpserver.port`. |
| `CODDY_SESSION_ID` | Передаётся Coddy, если сессия известна. Обычно пусто — id определяется через API. |

## Пример для `config.yaml`

```yaml
providers:
  - name: gooddy
    type: acp
    acp:
      command: "C:/Users/8083/Desktop/gooddy-acp/dist/gooddy.exe"
      args:
        - "acp"
      env:
        # CODDY_HOME не задаётся: агент наследует его от Coddy, а без переменной
        # сам берёт <профиль>/.coddy. Здесь только собственные ручки.
        GOODDY_MAX_TOOL_ROUNDS: "30"
        GOODDY_CODDY_URL: "http://127.0.0.1:12345"
        GOODDY_TOOLSET: "basic"
        GOODDY_CODDY_SCHEDULER: "false"
        GOODDY_MODES_CONFIG: "C:/Users/8083/.coddy/gooddy/modes.json"
```

Полный список пишется автоматически командой:

```powershell
.\dist\gooddy.exe setup
```
