# Установка gooddy-acp

## Вариант 1: установщик (рекомендуется)

Провайдер — один статический Go-бинарник `dist\gooddy.exe`. Node.js для работы
не нужен: `install.cmd` собирает бинарник из исходников и запускает его
`setup`.

```powershell
.\install.cmd
```

Что делает установщик:

1. Ищет Go в `PATH` или в `%LOCALAPPDATA%\gooddy-go\go\bin\go.exe`.
2. Если Go нет, скачивает официальный архив `go1.27.4.windows-*.zip` с
   go.dev, распаковывает его в `%LOCALAPPDATA%\gooddy-go` и использует
   оттуда.
3. Собирает `dist\gooddy.exe` командой
   `go build -o dist\gooddy.exe .\cmd\gooddy`.
4. Запускает `dist\gooddy.exe setup` — прописывает провайдера и модель в
   `~/.coddy/config.yaml`. Остальные аргументы установщика передаются
   `setup` (например, `.\install.cmd -config=C:\path\config.yaml`).

Параметры:

- `-GoVersion 1.27.4` — версия Go для скачивания.
- `-GoZip C:\path\go.zip` — использовать локальный архив Go.
- `-GoExe C:\Go\bin\go.exe` — конкретный `go.exe`.
- `-Force` — пересобрать и не использовать старый `dist\gooddy.exe`.

## Вариант 2: вручную

Если Go 1.27+ уже установлен:

```powershell
go build -o dist\gooddy.exe .\cmd\gooddy
.\dist\gooddy.exe setup
```

`setup` пишет в `providers[].acp.command` путь к собранному бинарнику и
`args: ["acp"]`, создаёт `~/.coddy/gooddy/modes.json` и
`~/.coddy/gooddy/prompts.json`, если их ещё нет. Coddy перечитывает
`config.yaml` сам; если провайдер не появился, перезапустите Coddy.

## Проверка

```powershell
.\dist\gooddy.exe version
.\dist\gooddy.exe doctor
```

`doctor` проверяет бинарник, Chrome, профиль и DevTools-порт. Для живой
проверки:

```powershell
.\dist\gooddy.exe inspect "Ответь ровно одним словом: OK"
```

Команда откроет Chrome (или использует уже запущенный на DevTools-порту) и
покажет, как размечается ответ. Для диагностики разметки можно сохранить
фикстуру: `.\dist\gooddy.exe inspect --save`.

## Размер

`dist\gooddy.exe` — около 5,5 МБ; внешний рантайм не требуется, потому что
Go-бинарник статический. Node.js остаётся только зависимостью тестов и
legacy-реализации в `src/` и `bin/`.

## Тесты

```powershell
npm test
go test ./...
$env:GOODDY_LIVE_TEST=1; npm run test:live
node test/live-scenarios/run.js
```

- `npm test` — контрактные тесты на заглушках (Node-путь и совместимость
  промптов).
- `go test ./...` — Go-тесты, включая разбор реальной фикстуры разметки.
- `test:live` и `test/live-scenarios` — настоящие запросы к Google AI Mode.
  Они открывают Chrome и расходуют лимит аккаунта, поэтому запускаются только
  явно.

## Если Google отвечает «Не удается дать ответ»

Это отказ Google на конкретный запрос, а не сбой провайдера. Формулируйте
вопрос целиком: предмет, контекст и желаемый формат. Если Google сообщает
«Вы достигли лимита на использование режима ИИ», подождите указанное время и
повторите живой тест — код и установка при этом не меняются.
