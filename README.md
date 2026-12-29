# Domovoy Alert Bot 🏠

Telegram-бот для управления умным домом **Aqara** из семейного чата.
Все участники разрешённого чата могут смотреть статус устройств и запускать сценарии.

> «Домовой» — дух-хранитель дома в славянской мифологии.

[![CI](../../actions/workflows/ci.yml/badge.svg)](../../actions/workflows/ci.yml)

## Возможности

- **Алерты в чат**: протечка воды (мгновенно через Aqara Message Push, с резервным опросом), низкий заряд батареи
- `/control` — пульт: кнопки включения и выключения реле, розеток и кранов (Aqara и eWeLink/Sonoff), панель обновляется на месте; кнопка кондиционера (⚙️) открывает настройку — питание, режим, температура (±1° или ввод числом) — и отправляет всё одной командой с проверкой и повторами
- **Несколько домов и облаков**: Aqara, Tuya (Tuya Smart / Smart Life), eWeLink (Sonoff), ConnectLife (кондиционеры Hisense) и локальные платы ESP32 (кондиционеры Bergen / Haier по UART через WebSocket) в одном боте; один дом может объединять несколько источников, у каждого дома свои чаты
- `/energy` — электричество: расход по ВТ/НТ и оценка счёта EPS (зоны 🟢/🔵/🔴, сборы, акциз, НДС) за сегодня, вчера, неделю, месяц, прошлый месяц; прогноз на месяц; средняя температура на улице и в доме и погода (Open-Meteo), в «Неделе» — по дням; 1-го числа — отчёт с почасовым CSV и CSV по дням (кВт·ч и температура)
- `/schedule` — расписание: ежедневные сценарии («в 0:00 включить обогрев 30 °C», «в 7:55 выключить»), создаются и редактируются кнопками; выполнение с проверкой и повторами в течение часа
- `/status` — показания датчиков: температура, влажность, заряд, мощность, счётчик электроэнергии (Tuya) и сервисные показатели кондиционеров ESP32 (теплообменники, улица, компрессор)
- `/devices` — список устройств дома и их online/offline-статус
- `/scenes` — сценарии Aqara Home с кнопками запуска
- `/chatid` — ID текущего чата (для настройки доступа)
- Доступ только из чатов в белом списке (`TELEGRAM_ALLOWED_CHAT_IDS`)
- Доступ по запросу: новый пользователь пишет боту, администратору приходит запрос с кнопками «✅ <дом> / ❌»; `/access` — список и отзыв доступа
- Автоматическое обновление токена Aqara
- Запуск в Docker: distroless-образ размером несколько МБ, процесс не от root

Планы — в [docs/roadmap.md](docs/roadmap.md).

## Стек

| | |
|---|---|
| Язык | Go 1.27 ([telegram-bot-api](https://github.com/go-telegram-bot-api/telegram-bot-api), [gorilla/websocket](https://github.com/gorilla/websocket)), прошивка ESP32-C3 (C++ / PlatformIO) |
| Умный дом | [Aqara Open API v3](https://developer.aqara.com) |
| Деплой | Docker Compose на VPS (Hetzner), Caddy (автоматический HTTPS) |
| CI | GitHub Actions: vet, gofmt, тесты, сборка образа |

## Быстрый старт

```bash
cp .env.example .env          # заполнить ключи Telegram и Aqara
make docker-up                # собрать и запустить
make auth-request             # Aqara пришлёт код на AQARA_ACCOUNT
make auth-exchange CODE=XXXX  # сохранить токен
```

Подробно: [docs/setup.md](docs/setup.md) · деплой на VPS: [docs/deployment.md](docs/deployment.md)

## Структура проекта

```
cmd/domovoy/         точка входа и CLI (run / auth / version)
internal/config/     загрузка настроек из переменных окружения
internal/aqara/      клиент Aqara Open API: подпись запросов, токены, устройства, сценарии
internal/bot/        Telegram-бот: команды, кнопки, проверка доступа
internal/alert/      алерты: правила, дедупликация push + опроса
internal/esp/        WebSocket-хаб для локальных плат ESP32
firmware/esp-ac/     прошивка PlatformIO для ESP32-C3 SuperMini (Bergen / Haier UART)
docs/                документация
```

Как это устроено: [docs/architecture.md](docs/architecture.md).

## Разработка

```bash
make test   # тесты
make lint   # go vet + gofmt
make run    # локальный запуск с .env
```

История изменений: [CHANGELOG.md](CHANGELOG.md).

## Лицензия

[MIT](LICENSE)
