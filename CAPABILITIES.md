# gooddy-acp: подключаемые возможности

Как Google AI Mode получает инструменты, MCP, субагентов и доступ к данным
Coddy, где это настраивается и что включено сейчас.

Связанные файлы:

- `C:\Users\8083\.coddy\gooddy\modes.json` — что доступно в каждом режиме.
- `C:\Users\8083\.coddy\mcp.json` — глобальные MCP-серверы.
- `<workspace>\.coddy\mcp.json` — проектные MCP-серверы (если разрешены).
- `C:\Users\8083\.coddy\config.yaml` — провайдер `gooddy`, `permissions`, `modes`.
- `ENVIRONMENT.md` — переменные окружения (`GOODDY_TOOLSET`, таймауты и т.д.).

---

## Как это работает

1. На каждый запрос провайдер собирает список инструментов: встроенные + MCP +
   инструменты Coddy, затем фильтрует их по текущему режиму.
2. Список передаётся Google вложением `gooddy-tools.json`: id, описание,
   `inputSchema` и правила выбора инструмента.
3. Google возвращает блок `gooddy-tools` с одним вызовом. Провайдер проверяет
   аргументы по схеме, спрашивает разрешение у Coddy и выполняет вызов.
4. Результат уходит обратно вложением `gooddy-tool-results-<раунд>.json`.
   Цикл повторяется до финального текста или до `GOODDY_MAX_TOOL_ROUNDS`.
5. Если инструмент не разрешён режимом, Google получает ошибку
   `tool is not available in <mode> mode` и список доступных инструментов.

Важно: MCP и инструменты Coddy подключаются только при
`GOODDY_TOOLSET=full`. При `basic` работают только встроенные инструменты,
даже если в `modes.json` написано `mcp: true` или `tools: ["*"]`.

## Что включено сейчас

| Возможность | Значение | Комментарий |
|---|---|---|
| Набор инструментов | `GOODDY_TOOLSET=basic` | Только встроенные инструменты. |
| Режимы | `agent`, `plan`, `ask` | Переключаются в Coddy. |
| Конфиг режимов | `C:\Users\8083\.coddy\gooddy\modes.json` | Перечитывается на каждом ходу. |
| MCP | 3 сервера в `mcp.json`, все `disabled` | При `full` и разрешённом MCP не дадут ни одного инструмента, пока сервер не включить. |
| Проектные MCP | `GOODDY_ALLOW_PROJECT_MCP=false` | `<workspace>\.coddy\mcp.json` игнорируется. |
| Субагенты Coddy | `full` + режим `agent` | `coddy_agent:<имя>` для доверенных субагентов. |
| Планировщик Coddy | `GOODDY_CODDY_SCHEDULER=false` | Создавать и запускать задания по расписанию нельзя. |
| Разрешения | `permissions: ask` | Каждый вызов подтверждается в Coddy. |
| MCP-таймаут | `60000` мс | `GOODDY_MCP_TIMEOUT_MS`. |
| Лимит MCP-инструментов | `80` | `GOODDY_MAX_TOOLS`. |

---

## Headless-режим (без окна и видимых вкладок)

По умолчанию `GOODDY_HEADLESS=true`: провайдер запускает Chrome с
`--headless=new`, обычным User-Agent Chrome и окном 1280×900, а страницей
управляет по Chrome DevTools. Снаружи это фоновый процесс: нет окна, нет
видимой вкладки, нет переключения фокуса — работа идёт как через API.

- Внутри headless-браузера всё равно есть target/вкладка: странице AI Mode
  нужно где-то выполняться. «Без вкладок» здесь означает отсутствие видимого
  окна и вкладки в браузере пользователя.
- `GOODDY_HEADLESS=false` возвращает обычное окно. Это нужно один раз для
  первого входа в Google (в headless нет окна для логина) или для отладки.
- Для скорости отключены картинки (`--blink-settings=imagesEnabled=false`),
  удалённые шрифты, расширения, sync и фоновая сеть; видео, аудио и шрифты
  дополнительно блокируются через `Network.setBlockedURLs`.
- Если `GOODDY_CDP_PORT` занят видимым браузером, headless не подключается к
  нему и не открывает в нём вкладку: провайдер сообщит об ошибке и попросит
  освободить порт или сменить `GOODDY_CDP_PORT`.
- Проверка: процесс `chrome.exe` с профилем gooddy должен иметь
  `MainWindowHandle=0` и аргумент `--headless=new`.

```powershell
Get-CimInstance Win32_Process -Filter "Name='chrome.exe'" |
  Where-Object { $_.CommandLine -match 'gooddy\\chrome-profile' -and $_.CommandLine -notmatch '--type=' } |
  ForEach-Object {
    $p = Get-Process -Id $_.ProcessId
    "$($_.ProcessId) window=$($p.MainWindowHandle) headless=$($_.CommandLine -match '--headless=new')"
  }
```

---

## Среда выполнения: один Go-бинарник

Провайдер собран на Go и поставляется как `dist\gooddy.exe` — статический
бинарник около 5,5 МБ. Он не требует Node.js, V8 или внешнего рантайма:
`setup` прописывает в `providers[].acp.command` путь именно к этому файлу и
`args: ["acp"]`.

Собрать бинарник можно установщиком (`install.cmd`) или вручную:

```powershell
go build -o dist\gooddy.exe .\cmd\gooddy
.\dist\gooddy.exe setup
```

Для сборки нужен Go 1.27+; установщик скачивает портативный Go в
`%LOCALAPPDATA%\gooddy-go`, если его нет. Node.js 20+ остаётся только
зависимостью тестов и legacy-реализации в `src/` и `bin/`, которая сохранена
для сравнения поведения.

- Проверка бинарника: `.\dist\gooddy.exe version`.
- Проверка окружения: `.\dist\gooddy.exe doctor`.
- Диагностика разметки: `.\dist\gooddy.exe inspect "вопрос"`.
- Живые тесты: `$env:GOODDY_LIVE_TEST=1; npm run test:live` и
  `node test/live-scenarios/run.js`.

---
---

---

## Встроенные инструменты (`basic`)

Доступны без MCP. Имена и схемы — в `src/basic-tools.js`,
`src/memory-tools.js`, `src/plan-tools.js`, `src/question-tools.js`.

| Инструмент | По умолчанию в режимах | Что делает | Основные аргументы |
|---|---|---|---|
| `read` | agent, plan, ask | Читает текстовый файл нумерованными строками, с постраничным выводом. Бинарные файлы отклоняет. Понимает UTF-8/UTF-16 с BOM. | `path`, `offset`, `limit` |
| `glob` | agent, plan, ask | Ищет файлы по маске (`**/*.bsl`, `src/**/*.js`) и возвращает только пути. | `pattern`, `path`, `max_results` |
| `grep` | agent, plan, ask | Ищет содержимое по регулярному выражению JavaScript и возвращает `путь:строка: текст`. Один вызов заменяет много `read`. | `pattern`, `path`, `include`, `case_sensitive`, `max_results` |
| `print_tree` | agent, plan, ask | Показывает дерево одной папки до заданной глубины. Пропускает `.git`, `node_modules`, `vendor`, `dist` и т.п. | `path`, `depth`, `max_entries` |
| `write` | только agent | Создаёт файл или полностью перезаписывает его, создавая родительские папки. | `path`, `content` |
| `run_command` | только agent | Один shell-вызов: тесты, сборки, git, npm, копирование/удаление, скрипты. На Windows — Windows PowerShell 5.1, на других ОС — `/bin/sh -lc`. | `command`, `cwd`, `timeout_ms` |
| `memory` | только agent | Долговременная память Coddy: заметки о пользователе (`global`) и проекте (`project`). | `action`, `scope`, `path`, `query`, `content`, `mode` |
| `plan` | agent, plan | Читает и обновляет план Coddy текущей сессии. | `action`, `name`, `content` |
| `question` | agent, plan, ask | Задаёт пользователю вопрос с вариантами или свободным ответом. | `question`, `options`, `multiple`, `custom`, `questions` |

Ограничения:

- `read` — до 2000 строк и ~400 КиБ за вызов.
- `glob` — до 2000 путей; символические ссылки не разворачиваются.
- `grep` — до 500 совпадений, файл до 2 МиБ, до 20 000 файлов, глубина 20.
- `print_tree` — глубина до 6, до 2000 строк.
- `run_command` — таймаут по умолчанию 120 с (`GOODDY_COMMAND_TIMEOUT_MS`),
  максимум 600 с; при завершении убивается всё дерево процессов.
- `memory` — до 2 МиБ на заметку, до 2000 файлов, до 200 результатов поиска.
- `plan` — только `*.plan.md` в папке планов сессии; до 512 КиБ.

### Память

Корни:

- `project` — `<workspace>\.coddy\memory` (по умолчанию).
- `global` — `<CODDY_HOME>\memory`.
- `all` — оба, только для `list` и `search`.

Действия: `list`, `search`, `read`, `save`, `mkdir`, `delete`.
`save` с `mode: "append"` дописывает, иначе заменяет заметку целиком.

Память проекта дополнительно приходит в контексте вложением
`coddy-project-context.md` (вместе с `AGENTS.md`, `AGENTS.override.md`,
`DESIGN.md`). Глобальная память в контекст не попадает — только через `memory`.

### Планы

`plan` работает с файлами Coddy:
`<CODDY_HOME>\sessions\<sessionId>\plans\*.plan.md`.

Действия: `list`, `read`, `write`, `append`, `delete`. Если Coddy не передал id
сессии, провайдер находит родительскую сессию через локальный HTTP API по
текущей папке. План также приходит в контексте (`coddy-plan-*.plan.md`) и в
`coddy-session-state.json`.

### Вопросы

Два пути:

- `elicitation/create` — если клиент объявил `clientCapabilities.elicitation.form`.
- `session/request_question` — иначе (наблюдаемый Coddy сейчас путь).

Таймаут — `GOODDY_QUESTION_TIMEOUT_MS` (300000 мс). Ответ пользователя
возвращается как результат инструмента. Если пользователь отказался —
`The user declined to answer.`

---

## Режимы

Режимы задают **две независимые** allow-листы:

- `tools` — встроенные и Coddy-инструменты (`read`, `coddy_agent:*`, ...).
- `mcp` — только MCP-инструменты.

Файл: `C:\Users\8083\.coddy\gooddy\modes.json`.

### Текущее содержимое

| Режим | `tools` | `mcp` |
|---|---|---|
| `agent` | `*` (все) | `true` (все) |
| `plan` | `read`, `glob`, `grep`, `print_tree`, `plan`, `question` | `false` |
| `ask` | `read`, `glob`, `grep`, `print_tree`, `question` | `false` |

То есть в `plan`/`ask` нет `write`, `run_command` и `memory`; в `ask` ещё и нет
`plan`. Это поведение по умолчанию, а не жёсткое ограничение — список можно
изменить.

### Схема

```json
{
  "modes": {
    "agent": { "tools": ["*"], "mcp": true },
    "plan": { "tools": ["read", "grep", "plan", "question"], "mcp": false },
    "ask": { "tools": ["read", "grep", "question"], "mcp": [] }
  }
}
```

Правила:

- `tools`: точный id, префикс с `*` (`coddy_agent:*`) или `*`.
  Регистрозависимо.
- `mcp: true` или `"*"` — все MCP.
- `mcp: false` или `[]` — ни одного.
- `mcp: ["1c-console__run_1c_code_ro", "v8help__*"]` — только перечисленные.
- Имя можно писать как `server__tool` или `mcp__server__tool` — совпадут оба.
- Если `mcp` не указан, он выводится из `tools`: `*` включает все MCP,
  имена с `__` включают только их, остальное — выключает.
- Режим можно записать и просто массивом: `"plan": ["read", "grep"]`.
- Неизвестный режим/битый JSON → берутся значения по умолчанию.
- Файл перечитывается на каждом ходу, перезапуск не нужен.

### Примеры

Разрешить `plan` читать память, но не писать файлы:

```json
"plan": {
  "tools": ["read", "glob", "grep", "print_tree", "memory", "plan", "question"],
  "mcp": false
}
```

Разрешить `agent` только один MCP-инструмент:

```json
"agent": {
  "tools": ["*"],
  "mcp": ["1c-console__run_1c_code_ro"]
}
```

Запретить `agent` любые MCP, оставив Coddy-инструменты:

```json
"agent": { "tools": ["*"], "mcp": false }
```

---

## Наборы инструментов

`GOODDY_TOOLSET`:

| Значение | Что даёт |
|---|---|
| `basic` (сейчас) | `read`, `glob`, `grep`, `print_tree`, `write`, `run_command`, `memory`, `plan`, `question` — и всё. |
| `full` | Всё из `basic` + MCP + инструменты Coddy API + `coddy_agent:<субагент>`. Планировщик всё равно выключен, пока не включён отдельно. |

Даже в `full` каждый режим получает только то, что разрешено его `tools`/`mcp`.
Discovery MCP и Coddy запускается, только если режим разрешает MCP или содержит
`*`/`coddy_*`.

---

## Инструменты Coddy (`full`)

### `coddy_agent:<имя>`

Немедленный запуск доверенного субагента Coddy в текущей папке.

- Имена берутся из `GET /coddy/subagents?cwd=...`; скрытые, недоверенные и
  требующие одобрения отфильтровываются.
- Аргументы: `body` (обязательно), `description` (заголовок).
- Запуск идёт через временное задание планировщика с датой `31 февраля`,
  сразу выполняется и удаляется. Постоянного задания не остаётся.
- Принудительно: `permission_mode=accept_edits`, `mode=agent`, `model=agent`,
  `cwd` текущей сессии.
- Ждёт завершения до `GOODDY_NATIVE_TASK_TIMEOUT_MS` (600000 мс), опрашивая
  статус раз в секунду.
- Возвращает JSON: `jobId`, `status`, `sessionId`, `answer`,
  `failedToolCalls`.

Субагенты не появляются в `basic` и не появляются в `plan`/`ask`, пока там не
будет разрешён шаблон `coddy_*`.

### `coddy_api:<METHOD>:<path>`

Прямые вызовы HTTP API Coddy, доступные только для чтения и управления
сессией:

- `GET /coddy/subagents`
- `/coddy/sessions/{id}/messages`, `tool-calls`, `background-tasks`,
  `activity`, `goal`, `plans`, `queue`, `compact`, `workspace`, `changes`
- вложенные сегменты этих путей

`id` подставляется автоматически из родительской сессии Coddy. Пример id:
`coddy_api:GET:/coddy/sessions/{id}/plans`.

Эти инструменты нужны, когда встроенных `read`/`grep`/`run_command`
недостаточно: получить состояние задачи, очередь, изменения workspace или
транскрипт другого агента.

### Планировщик Coddy

По умолчанию **выключен**. При `GOODDY_CODDY_SCHEDULER=false` модели не
показываются `GET/POST /coddy/scheduler/jobs`, запуск, пауза, отмена и удаление
заданий. Причина: задача должна выполняться в текущем диалоге, а не
превращаться в отложенную.

Включение (`GOODDY_CODDY_SCHEDULER=true`) добавляет:

- `coddy_api:GET:/coddy/scheduler/jobs`
- `coddy_api:POST:/coddy/scheduler/jobs`
- `coddy_api:GET|PUT|PATCH|DELETE:/coddy/scheduler/jobs/{job_id}`
- `POST .../{job_id}/run`, `cancel`, `pause`, `resume`
- `GET .../{job_id}/runs`

`coddy_agent:*` работает и без этого флага: он использует планировщик только
как транспорт и сразу удаляет временное задание.

---

## MCP

### Откуда берутся серверы

1. Глобальный файл `GOODDY_MCP_CONFIG` (`C:\Users\8083\.coddy\mcp.json`).
2. `<workspace>\.coddy\mcp.json` — только при
   `GOODDY_ALLOW_PROJECT_MCP=true` и только серверы, перечисленные в
   `<CODDY_HOME>\mcp-trust.json`:

   ```json
   { "workspaces": { "C:/work/project": [{ "server": "my-server" }] } }
   ```

3. Серверы, которые Coddy сам передал в `session/new` (`mcpServers`).
   Они добавляются последними и перекрывают одноимённые.

Сервер с `"disabled": true` пропускается.

### Формат

stdio-сервер:

```json
{
  "mcpServers": {
    "my-server": {
      "command": "C:/Program Files/nodejs/node.exe",
      "args": ["C:/tools/my-mcp.js"],
      "env": { "TOKEN": "..." },
      "cwd": "C:/tools"
    }
  }
}
```

HTTP-сервер:

```json
{
  "mcpServers": {
    "remote": {
      "url": "http://127.0.0.1:3000/mcp",
      "headers": { "Authorization": "Bearer ..." }
    }
  }
}
```

`env` и `headers` можно задавать объектом или массивом `{ "name": ..., "value": ... }`.
Для stdio окружение процесса наследуется и дополняется `env`.

### Имена и фильтрация

Инструмент получает id `mcp__<server>__<tool>`, например
`mcp__1c-console__run_1c_code_ro`. В `modes.json` можно писать коротко:
`1c-console__run_1c_code_ro` или `1c-console__*`.

Порядок: сервер должен быть включён → `GOODDY_TOOLSET=full` → режим должен
разрешать MCP (`mcp: true` или список) → имя должно совпадать с шаблоном.

### Текущие серверы

| Сервер | Тип | Состояние | Инструменты появятся, если... |
|---|---|---|---|
| `1c-console` | stdio (Python) | `disabled` | убрать `disabled`, включить `full`, разрешить `1c-console__*` |
| `gemini-notebook-mcp` | stdio | `disabled` | убрать `disabled`, включить `full`, разрешить `gemini-notebook-mcp__*` |
| `v8help` | stdio (Python) | `disabled` | убрать `disabled`, включить `full`, разрешить `v8help__*` |

Пока все три выключены, при `full` список MCP будет пустым. Это ожидаемо.

---

## Разрешения и безопасность

- Каждый вызов проходит через `session/request_permission`. Внутри провайдера
  нет автоматического разрешения.
- Coddy решает по своему `permissions`: `ask` (сейчас) — спрашивать,
  `allow`/bypass — разрешать без вопроса.
- Отклонённый вызов возвращается Google как `Tool call was rejected by the user.`
- Аргументы проверяются по `inputSchema`; неизвестные поля при
  `additionalProperties: false` отклоняются.
- `plan`/`ask` не дают `write`, `run_command` и MCP по умолчанию. Описание
  режима в Coddy говорит «without tool execution», но фактически чтение
  (`read`, `grep`, `glob`, `print_tree`) там работает.
- `coddy_agent:*` всегда запускается с `accept_edits`, поэтому не стоит
  разрешать его там, где нужен построчный контроль.
- `run_command` и `write` работают в пределах рабочей папки, но не являются
  песочницей: команда может обращаться к абсолютным путям.

---

## Команды и контекст

Команды пользователя (не инструменты модели):

- `/sessions` — список сохранённых привязок Coddy ↔ Google.
- `/compact` — сжать диалог по инструкции Coddy и продолжить в новом
  Google-треде (если `GOODDY_COMPACT_ENABLED=true`): сводку пишет Google,
  в новый тред уходят сводка и последние ходы, привязка старого треда удаляется.

Сжатие по кнопке «Сжать сейчас» из веб-интерфейса Coddy идёт мимо агента:
Coddy пропускает ACP-модель в цепочке суммаризаторов, поэтому провайдер
поднимает на `127.0.0.1:47654` (порт задаёт `GOODDY_SUMMARIZER_PORT`)
OpenAI-совместимый endpoint (`/v1/models`, `/v1/chat/completions`), а
`gooddy setup` прописывает провайдера `gooddy-local` и
`compaction.model: gooddy-local/gooddy-ai-mode`. Сжатый транскрипт Coddy
присылает первым промптом новой ACP-сессии: провайдер открывает новый тред
Google AI Mode, прикладывает `coddy-conversation.md` и сообщает в чат
«Контекст сжат; продолжение перенесено в новый диалог Google AI Mode.».

Что провайдер прикладывает к запросу:

| Вложение | Когда | Зачем |
|---|---|---|
| `gooddy-tools.json` | каждый ход | Список разрешённых инструментов, схемы и правила выбора. |
| `gooddy-tool-results-<n>.json` | после вызова | Результаты, ошибки и аргументы. |
| `coddy-project-context.md` | если есть файлы | `AGENTS.md`, `AGENTS.override.md`, `DESIGN.md`, память проекта. |
| `coddy-plan-*.plan.md` | если есть планы | Актуальные планы сессии. |
| `coddy-session-state.json` | если есть goal/todo/планы | Цель, todo и имена планов. |
| `coddy-conversation.md` | `GOODDY_HISTORY=attach` | Сжатая история Coddy. |
| `coddy-request.md` | запрос длиннее `GOODDY_GOOGLE_PROMPT_MAX_CHARS` | Весь текст запроса целиком; в поле ввода остаётся короткий указатель на файл. |
| `coddy-compacted-context.md` | при сжатии | Перенос контекста в новый диалог (сводка и последние ходы). |
| `coddy-compaction-instruction.md` | при `/compact` | Инструкция сжатия Coddy для суммаризатора. |

---

## Проверка и диагностика

1. Включить `GOODDY_DEBUG=true`.
2. Отправить запрос и посмотреть
   `C:\Users\8083\.coddy\gooddy\acp-debug.jsonl`:
   - событие `tools` — фактический список id и режим;
   - событие `tool_call` — что вызвано и с какими аргументами.
3. `C:\Users\8083\.coddy\gooddy\session-debug.log` — параметры `session/new` и
   `session/load`, включая переданные `mcpServers`.

Быстрая проверка конфигурации режимов:

```powershell
node -e "const {readModeConfig}=require('./src/mode-tools'); console.log(JSON.stringify(readModeConfig(process.env.GOODDY_MODES_CONFIG || 'C:/Users/8083/.coddy/gooddy/modes.json'), null, 2))"
```

## Типовые изменения

- **Дать Google MCP**: `GOODDY_TOOLSET=full`, включить нужный сервер в
  `mcp.json`, в `modes.json` для `agent` оставить `mcp: true` или перечислить
  инструменты.
- **Запретить MCP в agent**: `"agent": { "tools": ["*"], "mcp": false }`.
- **Добавить memory в plan**: дописать `"memory"` в `tools` режима `plan`.
- **Убрать планировщик**: `GOODDY_CODDY_SCHEDULER=false` (уже так).
- **Ограничить plan одним MCP-инструментом**: `"plan": { "tools": [...],
  "mcp": ["1c-console__run_1c_code_ro"] }`.

---

## Диагностика разметки Google

Когда Google меняет страницу, структурный разбор ответа падает на текстовый
запасной путь. Понять, что именно изменилось, помогает команда:

```powershell
.\dist\gooddy.exe inspect
.\dist\gooddy.exe inspect "Ответь одним словом: ОК"
```

Она задаёт вопрос в AI Mode и печатает JSON: сам ответ, `strategyUsed`, URL и
структуру страницы — все `[data-subtree]`, заголовки ответа, элементы
`[data-ignore-copy]` и цепочку родителей футера вместе с их атрибутами. По
этому отчёту видно, какой селектор положить в `primary.heading` /
`primary.container` (через `GOODDY_SELECTORS` или `google.selectors`), вместо
догадок.

Снимок, сделанный до появления ответа, всегда отдаёт `text-fallback` — это
нормальное состояние «ещё думает», а не сломанный разбор. Поэтому
предупреждение о деградации печатается только когда на странице уже есть
заголовок ответа.
- **Запретить субагентов**: не давать режиму шаблон `coddy_*`; при `tools: ["*"]`
  они приходят автоматически, поэтому для запрета нужен явный список без `*`.
