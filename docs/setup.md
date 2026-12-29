# Настройка

Нужно три вещи: токен Telegram-бота, ключи приложения Aqara и токен доступа к аккаунту Aqara Home.

## 1. Telegram

1. В [@BotFather](https://t.me/BotFather) уже создан `@domovoy_alert_bot`. Токен (`/token`) записать в `TELEGRAM_BOT_TOKEN`.
2. Добавить бота в семейный чат.
3. Режим приватности (`/setprivacy`) можно оставить включённым: бот получает команды (`/devices`) и нажатия кнопок, обычные сообщения ему не нужны.
4. Запустить бота с пустым `TELEGRAM_ALLOWED_CHAT_IDS` и отправить в чате `/chatid`.
5. Вписать полученный ID (у групп он отрицательный) в `TELEGRAM_ALLOWED_CHAT_IDS` и перезапустить бота.

Можно указать несколько ID через запятую, например семейный чат и личный чат администратора.

### Доступ по запросу

Чтобы не вписывать каждого нового человека в `.env`, укажите свой личный чат в `TELEGRAM_ADMIN_CHAT_ID`
(ID из `/chatid`, отправленной боту в личку). Тогда:

1. Незнакомый человек пишет боту `/start` (или любое сообщение) либо бота добавляют в новую группу.
2. Вам в личку приходит «🔔 Запрос доступа» с именем, @username и ID чата и кнопками **✅ Разрешить / ❌ Отклонить**.
3. Человек получает ответ, когда вы нажмёте кнопку. Повторные сообщения до решения не создают новых запросов.
   После отказа запросы от этого чата больше не приходят.

Решения сохраняются в `DATA_DIR/access.json` и переживают перезапуск. `/access` (только у администратора)
показывает одобренные чаты с кнопками отзыва доступа. Чаты из `TELEGRAM_ALLOWED_CHAT_IDS` так отозвать нельзя.

Алерты о протечке по-прежнему уходят только в `TELEGRAM_ALERT_CHAT_IDS` (по умолчанию в `TELEGRAM_ALLOWED_CHAT_IDS`).

## 2. Aqara Developer

1. Войти на [developer.aqara.com](https://developer.aqara.com) и создать проект (**Project Management → Create**).
2. В проекте открыть **App ID / App Key / Key ID** и переписать их в `AQARA_APP_ID`, `AQARA_APP_KEY`, `AQARA_KEY_ID`.
3. Выбрать в `AQARA_API_URL` сервер того региона, в котором зарегистрирован аккаунт **Aqara Home** (в приложении: Профиль → Настройки → Регион). Список серверов есть в `.env.example`.
4. В `AQARA_ACCOUNT` записать **логин, под которым вы зарегистрированы на developer.aqara.com**.
   Бесплатный (unpaid) разработчик может авторизовать только собственный аккаунт (ошибка `2046`).
   Если устройства привязаны к другому аккаунту Aqara Home, поделитесь домом с аккаунтом разработчика:
   в приложении Aqara Home выберите дом → Участники → Пригласить.

> Для неподтверждённого (individual) проекта у Aqara есть лимиты на число вызовов API. Подробности смотрите в консоли разработчика.

## 2a. Tuya (необязательно)

Нужно, если часть домов живёт в приложении **Tuya Smart** или **Smart Life**.

1. Зарегистрироваться на [platform.tuya.com](https://platform.tuya.com) (подойдёт индивидуальный разработчик).
2. **Cloud → Project Management → Create Cloud Project**: Industry *Smart Home*, Development Method *Smart Home*,
   дата-центр — тот, где живёт аккаунт приложения (для аккаунтов с кодом страны +7 это **Central Europe**).
   API-сервисы по умолчанию (IoT Core, Authorization, Smart Home Basic Service) оставить.
3. В проекте: **Devices → Link App Account → Add App Account → Tuya App Account Authorization**.
   Отсканировать QR-код в приложении («Я» → значок сканера), подтвердить. Затем **в браузере**
   появится окно выбора способа привязки — выбрать *Automatic Link* и нажать **OK**: без этого шага аккаунт не привяжется.
4. **Overview** → Access ID и Access Secret → в `TUYA_ACCESS_ID`, `TUYA_ACCESS_SECRET`; в `TUYA_API_URL` — endpoint дата-центра.
5. `home_id` нужных домов → `TUYA_HOME_IDS`. Узнать их можно в API Explorer консоли
   (*Smart Home Basic Service → Query Home List*, по UID пользователя из списка привязанных аккаунтов).
6. `domovoy check` покажет дома Tuya, устройства и текущие показания.

Бесплатный тариф IoT Core (Trial) нужно периодически продлевать в консоли, иначе API отключится.

Каждый дом получает свой ID: `aqara` и `tuya-<home_id>`. Чаты из `TELEGRAM_ALLOWED_CHAT_IDS` видят только дом Aqara;
новые чаты администратор при одобрении запроса привязывает к одному дому или ко всем; чат администратора видит все дома.

## 2b. eWeLink / Sonoff (необязательно)

1. Войти на [dev.ewelink.cc](https://dev.ewelink.cc) аккаунтом приложения eWeLink, подать заявку
   *Individual developers* (My center) и дождаться одобрения.
2. **Console → Create**: тип OAuth2.0, Redirect URL — `https://<PUBLIC_DOMAIN>/ewelink/oauth`.
   Новое приложение может появиться в списке не сразу; повторное создание упирается в лимит («max limit»).
3. App ID, App Secret, Redirect URL → `EWELINK_APP_ID`, `EWELINK_APP_SECRET`, `EWELINK_REDIRECT_URL`;
   `EWELINK_API_URL` — сервер региона аккаунта (`eu-apia` для Европы и стран СНГ).
4. Задеплоить бота (нужен работающий `/ewelink/oauth` за Caddy), затем
   `docker compose run --rm bot ewelink auth` — открыть ссылку, войти в eWeLink.
   Бот обменяет код на токен сам и покажет «eWeLink подключён». Код живёт недолго, поэтому обмен идёт на сервере.
5. `docker compose run --rm bot check` покажет дома и устройства eWeLink.
6. `EWELINK_FAMILY` — название дома в приложении eWeLink. Если тот же дом уже есть в боте через Tuya,
   задайте `EWELINK_HOME=tuya-<home_id>`: устройства обоих облаков будут в одном доме (`/devices`, `/status`, `/control`).

Токен действует 30 дней и обновляется автоматически (refresh token — 60 дней).
Приложение на dev.ewelink.cc действует год — продлите его в консоли.

## 2c. ConnectLife / Hisense (необязательно)

Публичного API у ConnectLife нет; бот повторяет запросы мобильного приложения
(по открытой библиотеке [oyvindwe/connectlife](https://github.com/oyvindwe/connectlife)). Hisense может изменить API без предупреждения.

1. `CONNECTLIFE_USERNAME`, `CONNECTLIFE_PASSWORD` — логин и пароль приложения ConnectLife.
   Пароль хранится только в `.env` (права 600, в git не попадает); сменили пароль в приложении — смените и здесь.
2. `CONNECTLIFE_HOME` — дом бота, в котором стоит кондиционер.
3. `domovoy check` покажет устройства ConnectLife.

Ошибка «accept the updated terms» — откройте приложение ConnectLife и примите новые условия.
Облако ConnectLife ненадёжно: бот перечитывает состояние, пока устройство числится офлайн, каждую команду
проверяет через 15 с, а если кондиционер не ответил — повторяет раз в минуту в течение часа (с кнопкой отмены).
Если облако постоянно отвечает «Device offline», кондиционер не подключён к Wi-Fi: перезапустите его
(автомат на минуту) и проверьте сигнал 2,4 ГГц.

## 2d. ESP32 / кондиционеры Bergen (Haier) (необязательно)

Для плат ESP32-C3 с прошивкой из `firmware/esp-ac/` (управление по UART без облака и без статичного IP дома):

1. Сгенерируйте токен дома (`openssl rand -hex 24`) и задайте `ESP_HOMES=id:Название:токен` в `.env` (например `ESP_HOMES=apt:Квартира:<токен>`). Несколько домов указываются через запятую; если `id` совпадает с уже существующим домом бота, устройства объединятся с ним.
2. Задеплойте бота: Caddy автоматически проксирует `wss://<PUBLIC_DOMAIN>/esp/ws` в контейнер бота.
3. Прошейте ESP32-C3 SuperMini через PlatformIO (`firmware/esp-ac/README.md`), подключитесь к её точке доступа `Domovoy-AC-XXXX` и укажите Wi-Fi, `wss://<PUBLIC_DOMAIN>/esp/ws`, токен дома и имя устройства.
4. Плата сама зарегистрируется по заводскому MAC-адресу и появится в `/devices`, `/status`, `/control` и `/schedule`. Список известных устройств сохраняется в `DATA_DIR/esp_devices.json`; `domovoy check` показывает их наряду с облачными домами.

## 2e. Расписание

`/schedule` — ежедневные сценарии для кондиционеров, реле и розеток. Время сценария — местное время дома:
задайте `HOME_TIMEZONES=tuya-<home_id>=Europe/Belgrade` (через запятую для нескольких домов); остальные дома
используют `TZ` контейнера. Сценарии хранятся в `DATA_DIR/scenarios.json`.

## 2f. Электричество

Счётчик с накопительным показанием (Tuya `forward_energy_total`/`add_ele`) записывается раз в 5 минут в
`DATA_DIR/energy-<home>.csv`. Нужны `ENERGY_HOME`, `ENERGY_METER` (имя устройства) и `ENERGY_BILLING_POWER_KW`
(«обрачунска снага» из счёта). Часовой пояс — из `HOME_TIMEZONES`. Истории до включения нет.

Средняя суточная температура: `TEMP_SENSORS="Улица=датчик на улице,Кухня=кухня"` — подпись и имя термометра
того же дома (как в `/devices`), через запятую, в порядке показа. Показания пишутся вместе со счётчиком в
`DATA_DIR/temperature-<home>.csv` (строки `unix,подпись,°C`). Среднее за день можно внести вручную строкой
`2026-12-01,Улица,-4.9` в тот же файл (и перезапустить бота) — оно главнее посчитанного.

Погода: `WEATHER_LAT` и `WEATHER_LON` — координаты дома (только в `.env`, в репозиторий не класть). Бот берёт
почасовую погоду с [Open-Meteo](https://open-meteo.com) (бесплатно, без ключа; координаты уходят в этот сервис):
при старте — за последние 92 дня, дальше раз в 3 часа. Файл — `DATA_DIR/weather-<home>.csv`.

Тариф — гарантированное снабжение EPS (`internal/energy/tariff.go`): цены зон, сборы и налоги взяты из счёта
и прайса EPS; при изменении цен их нужно обновить в коде. Скидка 5–7 % за своевременную оплату не учитывается.

## 3. Авторизация Aqara

Бот работает от имени аккаунта Aqara Home через токен OAuth. Получить его нужно один раз:

```bash
make auth-request              # docker compose run --rm bot auth request
# на AQARA_ACCOUNT придёт код
make auth-exchange CODE=123456 # docker compose run --rm bot auth exchange 123456
```

Токен сохраняется в Docker-том `bot-data` (`/data/aqara_token.json`). Токен действует 1 год, бот сам обновляет его через `refreshToken` за сутки до истечения.

Без Docker то же самое делается так: `go run ./cmd/domovoy auth request` (с переменными из `.env`).

## 4. Проверка

Посмотреть, что видит бот (дома, сценарии, устройства):

```bash
docker compose run --rm bot check   # или: go run ./cmd/domovoy check
# значение атрибутов устройства (DID из check), например датчика протечки:
docker compose run --rm bot read <DID> 3.1.85 8.0.9001
```

Затем отправить в семейном чате `/devices`. Должен прийти список устройств.

| Симптом | Причина |
|---|---|
| «Этот чат не авторизован» | ID чата не указан в `TELEGRAM_ALLOWED_CHAT_IDS`, а `TELEGRAM_ADMIN_CHAT_ID` не задан |
| «Бот не авторизован в Aqara» | не выполнен шаг 3 |
| `code 2046: Unpaid developer can only authorize their own account` | `AQARA_ACCOUNT` ≠ логин на developer.aqara.com |
| `code 106` на `auth request` | приложение создано на сервере другого региона, чем `AQARA_API_URL` |
| В логах `code 108…` / ошибка подписи | неверный `AQARA_KEY_ID` / `AQARA_APP_KEY` |
| Пустой список устройств | выбран сервер `AQARA_API_URL` не того региона |
