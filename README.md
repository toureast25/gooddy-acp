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
- Драйвер только `cdp`: Chrome запускается сам (headless по умолчанию) или
  используется уже открытый на DevTools-порту.

## Требования

- Node.js 20 или новее. Портативный runtime скачивается по требованию
  (`gooddy-acp runtime`), если подходящего Node на машине нет.
- Chrome или Chromium.
- Coddy с поддержкой ACP-провайдеров.

## Установка

```powershell
.\install.cmd
```

Или вручную, если Node уже стоит:

```powershell
node bin\gooddy-acp.js setup
```

`setup` прописывает провайдера и модель в `~/.coddy/config.yaml`, создаёт файлы
режимов и промптов и перезагружает живой конфиг Coddy. Подробности — в
[INSTALL.md](INSTALL.md).

## Команды

| Команда | Что делает |
|---|---|
| `gooddy-acp setup` | зарегистрировать провайдера и модель в Coddy |
| `gooddy-acp doctor` | проверить Chrome и DevTools-порт |
| `gooddy-acp inspect [вопрос]` | снять реальную структуру страницы ответа (диагностика разметки) |
| `gooddy-acp inspect --save` | обновить фикстуру `test/fixtures/google-aimode.html` |
| `gooddy-acp recover` | восстановить ответ из Google по ledger сообщений |
| `gooddy-acp runtime` | скачать портативный Node (запасной рантайм) |
| `gooddy-acp acp` | запустить ACP-сервер; так его запускает Coddy |

## Тесты

```powershell
npm test                                     # 251 тест на заглушках, без сети
$env:GOODDY_LIVE_TEST=1; npm run test:live   # настоящий обмен с Google AI Mode
```

Живой тест открывает Chrome, задаёт два вопроса и проверяет, что второе сообщение
продолжается в той же вкладке. Без `GOODDY_LIVE_TEST=1` он пропускается.

## Документация

- [INSTALL.md](INSTALL.md) — установка, варианты Node, живая проверка.
- [CAPABILITIES.md](CAPABILITIES.md) — режимы, инструменты, диагностика разметки.
- [ENVIRONMENT.md](ENVIRONMENT.md) — переменные окружения и их значения по умолчанию.

## Статус

Экспериментальный провайдер. Разметка Google AI Mode меняется, поэтому перед
обновлением стоит прогнать `npm test`: контрактный тест на фикстуре реальной
страницы показывает, какие селекторы перестали совпадать.
