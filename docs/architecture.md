# Архитектура

```
 Семейный чат ──► Telegram Bot API ◄── long polling ── ┌───────────── domovoy (Docker) ─────────────┐
                                                        │ internal/bot     команды, кнопки, доступ   │
                                                        │      │ SmartHome interface                 │
                                                        │ internal/aqara   подпись, токены, intents ─┼──► Aqara Open API
                                                        │      │                                     │    (open-*.aqara.com)
                                                        │ /data/aqara_token.json  (Docker-том)       │
                                                        └────────────────────────────────────────────┘
```

## Пакеты

| Пакет | Назначение |
|---|---|
| `cmd/domovoy` | Точка входа. Читает конфиг, собирает зависимости, разбирает CLI (`auth`, `version`), обрабатывает SIGTERM. |
| `internal/config` | Настройки из переменных окружения, их проверка. |
| `internal/aqara` | Клиент Aqara Open API v3. Ничего не знает о Telegram. |
| `internal/tuya` | Клиент Tuya Cloud Open API: подпись HMAC-SHA256, токен (simple mode), дома, устройства, спецификации DP. |
| `internal/ewelink` | Клиент eWeLink (CoolKit) API v2: OAuth2 (код → токен), обновление токена, дома, устройства, `params`. |
| `internal/connectlife` | Клиент ConnectLife (Hisense): вход по паролю Gigya → JWT → OAuth, подписанные запросы к шлюзу HijuConn. |
| `internal/home` | Интерфейс `Home` (устройства, показания) и адаптеры Aqara и Tuya. Команды `/devices`, `/status` работают через него. |
| `internal/bot` | Логика Telegram. От Aqara зависит только через интерфейс `SmartHome`, поэтому его можно тестировать с подменой. |

## Aqara Open API

Все вызовы идут через `POST {AQARA_API_URL}/v3.0/open/api` с телом `{"intent": "...", "data": {...}}`.

Заголовки: `Appid`, `Keyid`, `Nonce`, `Time` (мс), `Accesstoken`, `Sign`, где

```
Sign = md5( lower( "Accesstoken=…&Appid=…&Keyid=…&Nonce=…&Time=…" + AppKey ) )
```

Для `config.auth.*` часть `Accesstoken=…&` пропускается.

Используемые intents:

| Intent | Где |
|---|---|
| `config.auth.getAuthCode` / `getToken` / `refreshToken` | `auth.go` |
| `query.device.info` | `/devices` |
| `query.position.info`, `query.scene.listByPositionId` | `/scenes` |
| `config.scene.run` | кнопка сценария |
| `query.resource.value`, `query.resource.name`, `write.resource.device` | `/light`: состояние, имена каналов, переключение |

## Tuya Cloud API

Подпись: `sign = HMAC-SHA256(secret, client_id + access_token + t + nonce + stringToSign)`, где
`stringToSign = METHOD \n sha256(body) \n \n /path?отсортированный=query`. Токен (`grant_type=1`) живёт ~2 ч,
клиент берёт новый по истечении или при кодах 1010–1012.

| Endpoint | Для чего |
|---|---|
| `GET /v1.0/token?grant_type=1` | токен доступа |
| `GET /v1.0/homes/{home_id}` | название дома |
| `GET /v1.0/homes/{home_id}/devices` | устройства дома с текущими DP (`status`) |
| `GET /v1.0/iot-03/devices/{id}/specification` | единицы и `scale` DP (кэшируется) |

Значения целочисленных DP приходят без запятой: `value / 10^scale`. Коды, которые бот показывает в `/status`:
`va_temperature`/`temp_current`, `va_humidity`/`humidity_value`, `battery_percentage`, `power_total`/`cur_power`
(приводится к Вт), `forward_energy_total`/`add_ele` (кВт·ч).

## eWeLink API v2

Вход — OAuth 2.0: ссылка `c2ccdn.coolkit.cc/oauth/index.html?clientId&seq&authorization=base64(HMAC(appSecret, clientId_seq))&redirectUrl&state…`.
eWeLink возвращает браузер на `/ewelink/oauth?code&region&state`; бот сверяет `state` (HMAC от секрета приложения) и меняет код на токен.

| Endpoint | Для чего |
|---|---|
| `POST /v2/user/oauth/token` | код → токены (заголовок `Authorization: Sign base64(HMAC(appSecret, body))`) |
| `POST /v2/user/refresh` | новая пара токенов по `rt` |
| `GET /v2/family` | дома |
| `GET /v2/device/thing?num=0` | устройства с `params` (`switch`, `switches`, температура…) |
| `POST /v2/device/thing/status` | изменить `params` устройства |

## ConnectLife

Вход: `accounts.eu1.gigya.com/accounts.login` (email, пароль) → `accounts.getJWT` → `oauth.hijuconn.com/oauth/authorize`
(код) → `/oauth/token` (токены в памяти, после рестарта — новый вход). Запросы к `clife-eu-gateway.hijuconn.com`
содержат `accessToken`, ключи приложения, `randStr`, `timeStamp` и `sign` = base64(RSA-PKCS1v15(sha256(отсортированные
`k=v&…` + суффикс))). Устройства — `GET /clife-svc/pu/get_device_status_list`, команды — `POST /device/pu/property/set`
(`t_power`, `t_temp`, `t_work_mode`), комнатная температура — `f_temp_in`.

Облако часто отвечает «офлайн» (`code 5: Device offline`) и подтверждает команды, которые устройство не выполнило.
Поэтому адаптер перечитывает список (до 3 раз с паузой 3 с), а `SetSwitch` делает одну попытку: отправка и проверка
состояния через 15 с. Ошибки `home.ErrOffline` и `home.ErrNotConfirmed` (`home.Unreachable`) значат «повторить позже».

Повторы делает бот (`internal/bot/retry.go`): раз в минуту в течение часа, в фоне. В сообщении пульта —
«⏳ … не отвечает (попытка N)» и кнопка «✖ Отменить: …» (`hx:<jobID>`, доступна всем чатам дома).
Итог — ✅, «⚠️ так и не ответил за час», «✖ … отменил(а)» или ошибка. Задания живут в памяти: перезапуск бота их сбрасывает.

## Кондиционер (настройка из `/light`)

`home.Climater` (`Climates`, `SetClimate`) реализуют `home.ConnectLife` и `home.Composite`. Режимы Hisense
(`t_work_mode`, по плагину Connectlife-LLC): `0` вентилятор, `1` тепло, `2` холод, `3` осушение, `4` авто;
уставка `t_temp` 16–32 °C (диапазон сплит-систем типа 009 из описания устройства в том же плагине), шаг 1°.

Связь с кондиционером плохая, поэтому управление — «настроить, потом отправить»: кнопка кондиционера в пульте
(`home.Switch.Settings`) заменяет пульт в том же сообщении на панель настройки. Питание, режим и температура
меняются только в сообщении (без запросов к облаку); «✅ Отправить» шлёт всё одной командой (`t_power`, `t_work_mode`,
`t_temp`), которая проверяется через 15 с и повторяется раз в минуту в течение часа (`runJob`, кнопка отмены).
«✏️ N °C» просит ввести температуру ответом на сообщение (ForceReply; ожидающие ответа запросы — в памяти).

Черновик хранится в callback data, поэтому переживает перезапуск бота: `ac:<homeID>|<ref>|<draft>|<op>`, где
`ref` — первые 4 байта sha256 от ID устройства (ID ConnectLife — 44 символа, лимит callback data — 64 байта; так же
устроен `hs:` пульта), `draft` — `<питание 0/1><режим c/h/d/f/a><уставка>`, например `1h32`. Блок «Сейчас: …» при
правке черновика берётся из текста сообщения, а не из облака.

## Несколько домов

У каждого дома ID (`aqara`, `tuya-<home_id>`) и название. Чат может иметь доступ к нескольким домам;
тогда `/devices` и `/status` сначала показывают кнопки выбора дома (`home:<cmd>:<homeID>`).
Один дом может обслуживаться несколькими облаками: `home.Composite` объединяет, например, Tuya (датчики, счётчик),
eWeLink (реле) и ConnectLife (кондиционер) в доме «Викендица» — устройства, показания и выключатели складываются.
Если одно облако не отвечает, остальные части дома продолжают работать, а в `/devices` появляется строка «⚠️ <облако>».

Пульт `/light` работает для дома Aqara (`light.go`, имена каналов Aqara) и для домов, реализующих `home.Switcher`
(`light_home.go`, callback `hs:<homeID>|<switchID>`; у составного дома ID выключателя — `<часть>:<id>`).
Значение для eWeLink пишется в том же типе, что пришёл от устройства: `"on"/"off"` или `true/false` (кран SWV).
Сценарии и алерты о протечке пока только для Aqara.

## Доступ

Проверка идёт по **ID чата**, а не пользователя. Любой участник семейного чата может управлять домом, а из чужих чатов бот откажет. Исключение — `/chatid`, он нужен для настройки.

Разрешённые чаты складываются из трёх источников: `TELEGRAM_ALLOWED_CHAT_IDS`, сам `TELEGRAM_ADMIN_CHAT_ID`
и чаты, одобренные администратором (`internal/bot/access.go`, файл `DATA_DIR/access.json`, запись через tmp + rename).

```
незнакомый чат ──/start──▶ бот ──🔔 запрос [✅|❌]──▶ личка админа
        ▲                                            │ callback acc:ok:<chatID>:<homeID|*>, acc:no:<chatID>
        └──────────── «доступ открыт / отклонён» ◀───┘ (проверка: нажато в чате админа)
```

Ожидающие запросы хранятся в памяти и не дублируются. Отказы сохраняются, чтобы один и тот же чат не засыпал админа запросами.

## Решения

- **Long polling, а не webhook:** не нужны домен, TLS и открытые порты на VPS.
- **Токен в файле на томе:** это единственное состояние бота. Отдельная БД не нужна.
- **Минимум зависимостей:** HTTP-клиент Aqara написан на `net/http`, логи пишутся через `log/slog`.

## Пульт `/light`

Поддерживаемые модели и их ресурсы on/off заданы в `switchChannels` в файле `internal/bot/light.go`:

| Модель | Ресурсы | Значения |
|---|---|---|
| `lumi.relay.c2acn01` (реле, 2 канала) | `4.1.85`, `4.2.85` | `0` — выкл, `1` — вкл |
| `lumi.plug.maeu01` (розетка EU) | `4.1.85` | `0` / `1` |

Чтобы добавить модель, посмотрите её ресурсы через `query.resource.info` (`{"model": "..."}`) и допишите их в `switchChannels`.

При нажатии кнопки бот сначала читает текущее состояние канала, потом записывает противоположное и перерисовывает панель прямо в том же сообщении (`editMessageText`), а не присылает новое. Подписи кнопок берутся из названия устройства и названия канала. Автоматические названия вроде «переключатель 1» заменяются номером канала.

## Алерты

```
 датчик ─► шлюз M2 ─► облако Aqara ──HTTP push──► Caddy :443 ─► bot :8080 /aqara/push/<secret>
                                                                         │
                                         резервный опрос (5 мин) ──► alert.Watcher ──► Telegram
```

- `aqara.PushHandler` принимает сообщения `resource_report` и **на любой запрос отвечает `{"code":0}`**, в том числе на проверку «Verify» из консоли. Если доля ошибок превысит 5% за 5 минут, Aqara приостановит push.
- `alert.Watcher` запоминает последнее значение каждого отслеживаемого ресурса. Если одно и то же изменение пришло и через push, и через опрос, уведомление уходит один раз.
- При старте (и при появлении новых датчиков) бот вызывает `config.resource.subscribe` для отслеживаемых ресурсов: в режиме консоли **User-defined subscription** push без подписки не приходит. В режиме «All receiving» Aqara отвечает отказом, это нормально.
- Если протечка уже активна при старте бота, алерт тоже отправляется.
- Аутентификация push — секретный сегмент пути (`PUSH_SECRET`). Заголовок `token`, то есть access token аккаунта, сверяется с текущим токеном, но при расхождении сообщение не отбрасывается: гонка при обновлении токена не должна стоить пропущенной протечки.

Правила (`alert.DefaultRules`):

| Ресурс | Модели | Значения |
|---|---|---|
| `3.1.85` — протечка | `lumi.flood.agl02` и др. датчики протечки | `1` — протечка, `0` — сухо (тоже уведомление) |
| `8.0.9001` — низкий заряд | любые | `1` — низкий |
