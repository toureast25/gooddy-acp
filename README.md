# gooddy-acp

ACP-провайдер для Coddy: даёт модель `gooddy/google-ai-mode`, которая отвечает
через настоящий Chrome и Google AI Mode, но ведёт себя как обычный агент — с
инструментами, режимами, разрешениями и MCP.

Запросы уходят в браузерную вкладку AI Mode, ответ возвращается в чат Coddy;
цикл «модель → инструмент → модель» выполняет сам провайдер, а не клиент.

## Что умеет

- ACP по stdio: `initialize`, `session/new`, `session/prompt`, `session/cancel`,
  `session/close`, `session/set_mode`, `session/set_config_option`.
- Режимы `agent` / `plan` / `ask`, согласование инструментов через
  `session/request_permission`.
- Инструменты: базовые (чтение и запись файлов, поиск, команды), память, план,
  вопрос, MCP (stdio и HTTP).
- Системный промпт Coddy, компакция контекста, ledger сообщений и восстановление
  ответа из Google без повторной отправки.
- Возврат к чату из истории: чат Coddy, открытый заново, подхватывает свой диалог
  Google AI Mode и пересобирает из него свой транскрипт. Обрезанный ответ
  заменяется целым, а сам пересчёт повторяется при каждом переоткрытии.
- Сжатие контекста Coddy: кнопка «Сжать сейчас» и `/compact` на сессии
  `gooddy/google-ai-mode` работают, потому что сам провайдер поднимает на
  `127.0.0.1` OpenAI-совместимый суммаризатор. Сводку пишет Google AI Mode по
  инструкции Coddy, а продолжение уходит в новый диалог Google AI Mode: старая
  привязка треда удаляется.
- Драйвер только `cdp`: Chrome запускается сам (headless по умолчанию) или
  используется уже открытый на DevTools-порту.

## Требования

- Windows x64/ARM64. Провайдер — один статический бинарник `dist\gooddy.exe`;
  Node.js для работы не нужен.
- Go 1.27 или новее — только для сборки из исходников. `install.cmd` скачивает
  портативный Go в `%LOCALAPPDATA%\gooddy-go`, если его нет на машине.
- Chrome или Chromium.
- Coddy с поддержкой ACP-провайдеров.

## Установка

```powershell
.\install.cmd
```

Установщик собирает `dist\gooddy.exe` (если Go уже есть или скачан), запускает
`gooddy.exe setup` и прописывает провайдера с моделью в `~/.coddy/config.yaml`.

Вручную:

```powershell
go build -o dist\gooddy.exe .\cmd\gooddy
.\dist\gooddy.exe setup
```

Подробности и параметры — в [INSTALL.md](INSTALL.md).

## Команды

| Команда | Что делает |
|---|---|
| `gooddy.exe setup` | зарегистрировать провайдера и модель в Coddy |
| `gooddy.exe doctor` | проверить бинарник, Chrome и DevTools-порт |
| `gooddy.exe inspect [вопрос]` | снять реальную структуру страницы ответа (диагностика разметки) |
| `gooddy.exe inspect --save` | обновить фикстуру `test/fixtures/google-aimode.html` |
| `gooddy.exe recover` | восстановить ответ из Google по ledger сообщений |
| `gooddy.exe summarizer [--port=N]` | поднять OpenAI-совместимый суммаризатор для сжатия контекста Coddy |
| `gooddy.exe runtime` | показать путь к бинарнику и версию Go |
| `gooddy.exe acp` | запустить ACP-сервер; так его запускает Coddy |

## Сжатие контекста

Coddy пропускает модель типа `acp` в цепочке суммаризаторов и требует
`compaction.model` с моделью другого провайдера. Поэтому `gooddy.exe setup`
прописывает в `config.yaml` провайдера `gooddy-local` (`type: openai`,
`api_base: http://127.0.0.1:47654/v1`) и `compaction.model:
gooddy-local/gooddy-ai-mode`.

- Кнопка «Сжать сейчас» и `/compact` отправляют Coddy-инструкцию сжатия в этот
  endpoint; `gooddy summarizer` передаёт её в Google AI Mode и возвращает
  сводку.
- Coddy начинает новую ACP-сессию и присылает сжатый транскрипт её первым
  промптом. Провайдер открывает новый диалог Google AI Mode, прикладывает
  транскрипт файлом `coddy-conversation.md`, а привязку старого треда удаляет.
- Команда `/compact` внутри ACP-сессии делает то же самое своими силами:
  просит сводку у Google по инструкции Coddy, переносит сводку и последние ходы
  в новый тред и сообщает об этом в чат.
- Если процесс агента не запущен (Coddy перезапущен, простой), endpoint держит
  отдельный процесс `gooddy.exe summarizer`; `gooddy.exe doctor` показывает,
  отвечает ли порт и задан ли `compaction.model`.

## Тесты

```powershell
npm test                                     # 251 тест на заглушках, без сети
go test ./...                                # Go-тесты, включая фикстуру разметки
$env:GOODDY_LIVE_TEST=1; npm run test:live   # настоящий обмен с Google AI Mode
node test/live-scenarios/run.js              # 6 живых агентных сценариев
```

Node.js 20+ нужен только для этих тестов. Живые тесты открывают Chrome и
расходуют лимит Google AI Mode, поэтому запускаются только явно.

## Документация

- [INSTALL.md](INSTALL.md) — установка, сборка Go-бинарника, живая проверка.
- [CAPABILITIES.md](CAPABILITIES.md) — режимы, инструменты, диагностика разметки.
- [ENVIRONMENT.md](ENVIRONMENT.md) — переменные окружения и их значения по умолчанию.

## Статус

Экспериментальный провайдер. Разметка Google AI Mode меняется, поэтому перед
обновлением стоит прогнать `go test ./...` и `npm test`: контрактный тест на
фикстуре реальной страницы показывает, какие селекторы перестали совпадать.
