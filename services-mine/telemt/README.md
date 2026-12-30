# telemt — MTProto proxy с секретом и лимитами на пользователя

После `sr_swarm_start.sh` автоматически выполняется `sr_swarm_check_telemt.sh`.
Его также можно запускать отдельно: `sh sr_swarm_check_telemt.sh` на manager,
где работает контейнер `https`. Проверка использует Docker DNS и TCP-порт
`telemt.antizapret:9091` из самого контейнера `https`, поэтому обнаруживает
недоступность overlay даже при успешном локальном healthcheck telemt.
Проверка охватывает только TCP-доступность порта API. Порт MTProto 8443 ожидает
PROXY v2 и регистрирует обычную TCP-пробу как ошибку заголовка.
Требуются `timeout` и `nc` в образе https (есть в текущем развёрнутом образе).
По умолчанию выполняются до 12 попыток с паузой 5 секунд и таймаутом пробы
5 секунд; число попыток задаёт `TELEMT_CHECK_ATTEMPTS`. При отсутствии telemt
проверка пропускается. При ошибке выводятся задачи Swarm и DNS-ответ, код выхода
равен 1; уже выполненный деплой не откатывается, сервисы не перезапускаются.
Это проверка транспортной доступности, а не авторизации MTProto. При изменении
имени или порта SNI-backend нужно соответственно обновить адрес в скрипте.

[telemt](https://github.com/telemt/telemt) (Rust), fake-TLS. У каждого пользователя свой секрет и своя ссылка `tg://proxy`,
лимиты на пользователя: уникальные IP (устройства), TCP-соединения, срок, трафик, скорость.
Изменения применяются на лету, рестарт не нужен.

## Схема

```text
Telegram-клиент ──443, SNI=<ваш домен>──▶ https (local, caddy layer4)
                                            │ proxy-v2, overlay
                                            ▼
                             telemt (world), порт 8443 ──▶ серверы Telegram (выход с world)
   пробы без секрета / TLS-fetch ◀── https:444 (caddy, настоящий сертификат на домен, SNI_CERT_N)
```

- Домен указывает на local. Порт 443 на нём уже держит `https`, telemt наружу порты не публикует.
- PROXY protocol v2 передаёт telemt реальный IP клиента, без него `--ips` не работал бы (telemt видел бы только IP контейнера `https`).
- `tls_domain` = ваш домен (`TELEMT_DOMAIN`). Сертификат для него отдаёт caddy через `SNI_CERT_N`
  (тот же генератор, что для ocserv/vhost-доменов), поэтому пробы и эмуляция TLS видят обычный сайт —
  никаких файлов вручную в `config/https/...` копировать не нужно, всё из переменных окружения.

## Установка

Везде ниже `<домен>` — один и тот же домен (например `tp.example.com`), указывающий на local.

1. **local**: в `docker-compose.override.yml` у сервиса `https` — маршрут для реального трафика
   (номер `N` в `SNI_ROUTE_N` — следующий свободный, нумерация без пропусков) и сертификат для
   маскировки (номер в `SNI_CERT_N` — свой отдельный, тоже следующий свободный):

   ```yaml
   https:
     environment:
       - SNI_ROUTE_N=<домен>:telemt.antizapret:8443:proxy-v2
       - SNI_CERT_N=<домен>:/data/telemt
   ```

   `SNI_CERT_N` — тот же механизм, что использует ocserv для своего сертификата: caddy сам получает
   ACME-сертификат на `<домен>` и поднимает для него минимальный сайт (`respond 204`) на порту
   `PROXY_HTTPS_PORT` (по умолчанию 444) — это и есть `mask_host=https, mask_port=444` в конфиге telemt.
   `/data/telemt` — каталог экспорта файлов сертификата внутри `https`, telemt их не читает
   (сверяет TLS живым подключением), но каталог обязателен и должен быть уникальным.
2. **world**: собрать образ (нужен на той ноде, где запустится сервис; `build` в swarm не работает):

   ```sh
   docker compose build telemt          # локально на world-ноде
   # или собрать где угодно и docker push nmisha/antizapret-vpn-telemt:3.5.18
   ```

3. В `docker-compose.override.yml`:

   ```yaml
   telemt:
     extends:
       file: services-mine/telemt/docker-compose.yml
       service: telemt
     environment:
       - TELEMT_DOMAIN=<домен>
   ```

4. Деплой (`sr_swarm_start.sh`). При первом старте entrypoint сам создаёт `config-mine/telemt/config.toml`
   (случайный токен API, пользователь `admin`, домен из `TELEMT_DOMAIN`), выставляет владельца каталога
   и понижает права до uid 65532. Ручной `chown` не нужен.
5. На world-ноде запустить `telemt-users.sh link admin` в сетевом namespace контейнера (см. раздел API).

Для `TELEMT_ADMIN_USER` используйте имя без точек, например `team-admin`.
В версии `3.5.18` entrypoint вставляет имя в `[access.users]` без кавычек, поэтому
`team.admin` разбирается как вложенный ключ TOML и Telemt завершается с ошибкой.
Если файл уже создан, исправьте ключ в `config-mine/telemt/config.toml`, например
заключите `"team.admin"` в кавычки, сохранив значение секрета, и перезапустите сервис.
`TELEMT_ADMIN_USER` применяется только при создании файла.

Одиночный сервер (без world): `https` и telemt на одной машине, схема та же, порт 443 по-прежнему занят `https`.

## Пользователи

```sh
t=services-mine/telemt/telemt-users.sh
sudo $t add vasya --ips 2 --conns 30           # создать, выводит ссылку
sudo $t set vasya --ips 3 --expires 2026-12-31T23:59:59Z
sudo $t set vasya --ips none                   # вернуть значение по умолчанию
sudo $t list                                   # соединения/лимит, IP/лимит, трафик
sudo $t disable vasya                          # блокирует и рвёт активные сессии
sudo $t rotate vasya                           # новый секрет, старая ссылка перестаёт работать
sudo $t del vasya
```

Лимиты: `--ips --conns --expires --quota --up --down`; `none` снимает индивидуальный лимит. Скрипту нужен токен API:
он берётся из `TELEMT_TOKEN` или из `auth_header` в `config.toml` (файл читается root/uid 65532, поэтому `sudo`).
Можно передать текущий токен скрипту как `TELEMT_TOKEN`. Новый токен через `TELEMT_API_TOKEN` не задавайте без
обновления telemt-panel (см. «Управление из tgbot»).

## Про лимиты соединений

Один клиент Telegram держит несколько TCP-соединений, поэтому `--conns` — это не число устройств.

- **Устройства** — `--ips` (уникальные IP-источники). По умолчанию 2 (`user_max_unique_ips_global_each`).
- **`--conns`** — защита от флуда и раздачи ссылки; по умолчанию 40 (`user_max_tcp_conns_global_each`).
  Значения меньше ~8 на устройство приведут к обрывам.

Значения по умолчанию лежат в секции `[access]` конфига. Их можно править прямо в файле, telemt подхватит изменения сам (hot reload).

## Лимиты через Compose override

В `services.telemt.environment` файла `docker-compose.override.yml`:

```yaml
- TELEMT_MAX_TCP_CONNS=40
- TELEMT_MAX_UNIQUE_IPS=2
```

Это значения по умолчанию **на каждого пользователя**, а не на весь сервер.
Entrypoint при каждом запуске записывает их в `[access]` существующего или нового
`config.toml`: `user_max_tcp_conns_global_each` и `user_max_unique_ips_global_each`.
Пустая переменная сохраняет значение в файле; принимаются положительные целые числа.
Индивидуальные лимиты пользователей, заданные через API/панель, сохраняются
и имеют приоритет. Изменения общих значений через панель будут заменены значениями
Compose при следующем запуске, если переменные непустые.

TCP-соединения не равны устройствам: один клиент открывает несколько соединений.
IP также не равен устройству: несколько устройств за NAT имеют один адрес.
Режим учёта IP задаёт `user_max_unique_ips_mode` в TOML; шаблон использует `active_window`.
После обновления entrypoint необходимо пересобрать образ и применить стек.

## Диагностика в панели Telemt

Compose включает обе функции по умолчанию.

| Переменная | Параметр в `[server.api]` | Раздел панели | Версия образа с поддержкой |
|---|---|---|---|
| `TELEMT_RUNTIME_EDGE_ENABLED` | `runtime_edge_enabled` | Events | `3.5.17-3` |
| `TELEMT_MINIMAL_RUNTIME_ENABLED` | `minimal_runtime_enabled` | Data centers и ME | `3.5.17-4` |

При каждом запуске entrypoint записывает `true` или `false` в новый или существующий
`config.toml`. Пустое значение сохраняет настройку из файла. При первом запуске
без этих переменных действуют настройки шаблона.

## Простой соединений Middle Proxy

С версии образа `3.5.17-2` в `services.telemt.environment` доступны три параметра в секундах.
При запуске контейнера entrypoint записывает их в секцию `[timeouts]` файла `config.toml`.

| Переменная | Ключ TOML | Значение Compose |
|---|---|---:|
| `TELEMT_RELAY_IDLE_SOFT_SECS` | `relay_client_idle_soft_secs` | 600 |
| `TELEMT_RELAY_IDLE_HARD_SECS` | `relay_client_idle_hard_secs` | 3600 |
| `TELEMT_RELAY_IDLE_GRACE_SECS` | `relay_idle_grace_after_downstream_activity_secs` | 120 |

Через 10 минут без кадров от клиента Telemt отмечает простой. Через час он может закрыть
сессию. Недавние данные от сервера могут продлить её до 120 секунд с момента их получения.
TCP keepalive не сбрасывает этот счётчик. При нагрузке на conntrack Telemt может сократить сроки.

Пустое значение сохраняет настройку из TOML. Мягкий и жёсткий пороги должны быть
положительными, период grace может быть нулевым. Жёсткий порог должен быть не меньше
каждого из двух других значений. Новая установка использует `relay_idle_policy_v2_enabled = true`
и `client_keepalive = 15`. Для существующих файлов без этих ключей это также штатные значения Telemt 3.5.17.

## Журналы

Compose использует драйвер `json-file` с ротацией по 20 МБ и хранит до 15 файлов на контейнер.
Глубина истории зависит от интенсивности логирования. После изменения параметров ротации
нужно пересоздать задачу Telemt. Сборка образа не требуется.

## API

`http://telemt.antizapret:9091/v1/...` в docker-сети (заголовок `Authorization: <auth_header>`).
На localhost world-хоста API не опубликован. Для CLI на world-ноде из корня проекта:

```sh
cid=$(docker ps -q --filter label=com.docker.swarm.service.name=antizapret_telemt)
test -n "$cid" || { echo 'telemt container is not running on this node'; exit 1; }
pid=$(docker inspect --format '{{.State.Pid}}' "$cid")
sudo nsenter -t "$pid" -n bash services-mine/telemt/telemt-users.sh list
sudo nsenter -t "$pid" -n bash services-mine/telemt/telemt-users.sh link admin
```

Нужны `nsenter`, `bash`, `curl`, `jq` и `column` на world-хосте.
`nsenter -n` меняет только сеть; скрипт и config.toml читаются с хоста.
Порт наружу не публикуется. Документация:
<https://github.com/telemt/telemt/blob/main/docs/Architecture/API/API.md>.

## Управление из tgbot

tgbot ходит в тот же API по overlay (`telemt.antizapret:9091`) с **текущим** токеном telemt.
Возьмите `auth_header` на world-ноде и передайте его боту в `docker-compose.override.yml`:

```sh
sudo sed -n 's/^auth_header *= *"\(.*\)"/\1/p' config-mine/telemt/config.toml
```

```yaml
tgbot:
  environment:
    - TELEMT_TOKEN=<значение auth_header>
```

Без `TELEMT_TOKEN` раздел MTProto в боте выключен: команд `/mtproto` и `/mtproto_admin` нет в `/help`,
в логе бота при старте строка «MTProto: TELEMT_TOKEN не задан». После добавления токена бот нужно перезапустить
(Swarm пересоздаёт контейнер при смене environment сам).

Не задавайте новый токен через `TELEMT_API_TOKEN` у telemt: entrypoint перепишет `auth_header`, а telemt-panel
берёт токен только при первом создании своего конфига и дальше его не обновляет — панель потеряет доступ к API.
Если токен всё же меняется, обновите его во всех трёх местах и перезапустите сервисы:
`auth_header` в `config-mine/telemt/config.toml` (или `TELEMT_API_TOKEN`), `[telemt].auth_header` в
`config-mine/telemt-panel/config/config.toml` и `TELEMT_TOKEN` у tgbot.

Удаления прокси в боте нет: удаляйте в telemt-panel. Панель хранит по имени пользователя правило автосброса
квоты, историю трафика и IP, а также убирает его из WEB-профилей telemt; удаление в обход панели оставило бы
эти данные, и прокси, созданный позже с тем же именем, их унаследовал бы. Вместо удаления в боте есть «Disable».

- `/mtproto` (роль `MtprotoUserControl`): свои прокси — статистика, MTProto-ссылка с кнопкой «Подключить» и QR,
  WEB-ссылки и QR для уже разрешённых WEB-входов, выпуск нового общего секрета.
- `/mtproto_admin` (Admin), scope My/User/All: всё то же, плюс создание, лимиты (IP, соединения, срок,
  квота, скорость; `none` возвращает значение по умолчанию), включение/отключение, сброс квоты. Кнопка «WEB доступ» включает или отключает WEB-профиль на выбранном входе. Удаление — только в telemt-panel (см. выше).

Привязка к пользователю бота — префиксы имён (`mtproto_profiles` в `users.json`, как у `wg_profiles`/`ovpn_profiles`).
Править файл вручную не нужно: роль и префиксы задаются в боте через `/users_admin` → пользователь →
«Роли» / «MTProto», или командой `/prefix_add vasya mtproto Vasya`. В файле это выглядит так:

```json
{"telegram_id": 123, "name": "vasya", "roles": ["MtprotoUserControl"], "mtproto_profiles": ["Vasya"]}
```

Бот ничего не хранит у себя: список берётся из API telemt. Уже созданные пользователи telemt (`admin`,
заведённые через `telemt-users.sh`) остаются как есть и сразу видны в `/mtproto_admin` → All;
чтобы выдать такой прокси пользователю бота, добавьте ему префикс MTProto (см. выше).
Сравнение префиксов без учёта регистра. Новые имена бот создаёт в регистре, как введено (до 32 символов),
и не даёт создать имя, отличающееся от существующего только регистром.
Прокси с именем длиннее 40 символов в боте не показываются (лимит Telegram на callback data),
ими управляет `telemt-users.sh`.

## Вход Telemt WEB

После настройки listener и `web.vhosts` WEB-профили можно выдавать через бота:
`/mtproto` → свой прокси → «WEB доступ» → «Включить WEB»
для нужного входа. Используется тот же пользователь `[access.users]` и его текущий
секрет, новый пользователь не создаётся. При включении добавляется профиль с
`secret_mode = "dd"`. Уже существующие режимы и лимиты профилей сохраняются.
`WEB Link + QR` показывает все разрешённые точные домены; поддерживаются группы
`hosts` и `base_path`. Для wildcard-входов бот не придумывает конкретный hostname.
Пользователь с ролью `MtprotoUserControl` получает ссылки только для своих префиксов,
и может включать или отключать WEB для этих профилей. Admin управляет WEB-доступом
через `/mtproto_admin` в выбранном scope. Роль и доступ к профилю проверяются при
каждом действии, в том числе по старым кнопкам.

Бот читает `GET /v1/config` и меняет только `web.vhosts` через `PATCH /v1/config`
с `If-Match`, сохраняя остальные входы, decoy и поля профилей. Конфликт с правками
панели останавливает изменение; нужно обновить меню. Telemt применяет сохранённые
профили через hot reload. Бот не создаёт listener, DNS или сертификаты.
WEB-ссылка имеет вид `tg://webproxy?...`, её можно скопировать в поддерживающий
WEB клиент или импортировать через QR. Секрет восстанавливается из текущих нативных
ссылок API, без смены или хранения в боте. `New secret` меняет одновременно
MTProto- и WEB-ссылки; `Disable` отключает пользователя для обоих вариантов.

Укажите `TELEMT_WEB_DOMAIN=webproxy.example.com` в `environment` сервиса `https`
в рабочем Compose override и направьте DNS домена на ноду с Caddy. Генератор
создаёт SNI-маршрут с публичного TCP/443 на внутренний TLS-вход Caddy и
проксирует запросы на `telemt.antizapret:18080` без Authelia. Для этого домена
достаточно одной переменной, Caddy управляет сертификатом в обычном режиме.

В рабочем `config-mine/telemt/config.toml` на ноде Telemt добавьте слушатель
к существующим `[[server.listeners]]`:

```toml
[[server.listeners]]
ip = "0.0.0.0"
port = 18080
transport = "web"
proxy_protocol = false
web_client_ip_source = "x_forwarded_for"
web_trusted_proxy_cidrs = ["10.200.0.0/24"]
```

Используйте подсеть overlay вашего стека, если она отличается. Добавьте
пользователя `web-test` в существующий `[access.users]` с секретом из
`openssl rand -hex 16`. Добавьте настройку WEB, указав публичный IP Caddy:

```toml
[web]
enabled = true
carrier = "https"

[[web.vhosts]]
host = "webproxy.example.com"
public_addr = "203.0.113.10:443"

[web.vhosts.decoy]
mode = "static_directory"
directory = "/etc/telemt/web-decoy"

[[web.vhosts.profiles]]
user = "web-test"
secret_mode = "dd"
```

Поместите читаемый для UID 65532 `index.html` в `config-mine/telemt/web-decoy/`.
После применения Compose и перезапуска Telemt откройте HTTPS-адрес, чтобы
проверить сертификат, затем импортируйте `tg://webproxy?server=webproxy.example.com&secret=dd<секрет>`
в клиент с поддержкой WEB. Подробности в
[руководстве Telemt 3.5.17](https://github.com/telemt/telemt/blob/3.5.17/docs/WEB/WEB_PROXY.ru.md).

## Проверки

Для `3.5.18` локально проверены сборка образа, валидация Compose, тесты entrypoint,
запуск с read-only файловой системой, liveness healthcheck и открытие портов
MTProto `8443` и API `9091`. Опубликованный образ доступен для `linux/amd64`
и `linux/arm64`. Для проверки entrypoint передавайте актуальный образ явно.
Без аргумента скрипт использует `3.5.17-4`.

```sh
sh services-mine/telemt/test-entrypoint.sh nmisha/antizapret-vpn-telemt:3.5.18
```

Для 3.5.16 локально проверены сборка образа `3.5.16-1`, генерация конфига,
запуск с read-only и ограниченными capabilities, liveness healthcheck и API `/v1/users`.
С панелью `1.0.0-rc.3` проверены создание и валидация конфига, HTTP-ответ,
инициализация SQLite и повторный запуск с сохранёнными config/data. Оба Compose-файла валидны.
PROXY protocol между `https` и telemt,
получение сертификата для домена в caddy и подключение клиента требуют проверки на сервере: `docker logs`
сервиса telemt (строки про TLS-fetch и mask), `telemt-users.sh list`, подключение по ссылке.

## Спонсорский канал и подключение к Telegram

Спонсорский канал — способ продвигать публичный Telegram-канал среди пользователей
прокси. Это может быть свой канал или платное размещение чужого по договорённости
с владельцем. Само подключение `ad_tag` не даёт автоматических выплат от Telegram,
не подписывает пользователей на канал и не улучшает скорость, стабильность,
обход блокировок или поддержку звонков. Для личного прокси польза обычно невелика.

Для настройки:

1. В [@MTProxybot](https://t.me/MTProxybot) отправьте `/newproxy`, публичный IP
   входного сервера с Caddy и порт `443` (не внутренний порт telemt `8443`).
2. Отправьте боту базовый секрет выбранного пользователя из `[access.users]`:
   32 hex-символа, без префикса `ee` и домена Fake TLS.
3. Полученный тег добавьте в существующую секцию `[general]` файла
   `config-mine/telemt/config.toml` на узле с telemt; не дублируйте секцию:

   ```toml
   [general]
   use_middle_proxy = true
   ad_tag = "0123456789abcdef0123456789abcdef" # заменить тегом от бота
   ```

4. На Swarm manager выполните `docker service update --force antizapret_telemt`.
5. В боте: `/myproxies` → нужный прокси → `Set promotion` → публичная ссылка
   на канал. По документации telemt, обновление может занять около часа.

Приватные каналы не поддерживаются. Если пользователь уже подписан на канал,
спонсорское размещение ему не показывается. Для подключения оставьте свою
Fake TLS-ссылку: ссылку, выданную ботом, использовать не следует.
Реальные секреты и теги не добавляйте в публичные примеры конфигурации.

Разным пользователям можно задать разные теги; индивидуальные значения имеют
приоритет над общим `general.ad_tag`:

```toml
[access.user_ad_tags]
alice = "0123456789abcdef0123456789abcdef"
bob = "abcdef0123456789abcdef0123456789"
```

### Страница для обычного HTTPS

В Swarm override для сервиса `https` включён `SNI_CERT_STATIC_1=true` рядом
с `SNI_CERT_1`. Caddy отдаёт публичную статическую страницу из
`services/https/files/certificate-site/index.html` на внутреннем HTTPS-порту 444.
Входной SNI-маршрут по-прежнему ведёт в telemt: корректный секрет включает
MTProxy, обычный браузер попадает через masking на страницу Caddy.
Authelia для этой публичной страницы не используется.

При изменении страницы или генератора пересоберите и опубликуйте образ `https`
(для этой версии `nmisha/antizapret-vpn-https:6.7.9-5`), затем разверните стек
через `sr_swarm_start.sh`. Образ telemt и его конфиг менять не требуется.
После деплоя проверьте домен маскировки браузером и подключение Telegram.
Обычная страница не гарантирует нераспознаваемость прокси.

### Куда идёт трафик

telemt — программа на вашем сервере. Для передачи сообщений она подключается
к инфраструктуре Telegram, а не к собственным серверам разработчиков telemt.
Два транспортных режима:

- `use_middle_proxy = true`: telemt → Middle-End (ME) Telegram → дата-центры
  Telegram. ME — промежуточные серверы самого Telegram; этот режим нужен для
  спонсорских каналов.
- `use_middle_proxy = false`: telemt → дата-центры Telegram напрямую (Direct).

В этой схеме развёртывания входящий путь: клиент Telegram → ваш Caddy
(маршрутизация по SNI) → ваш telemt. При последней проверке использовался ME,
а исходящие соединения шли напрямую с узла telemt, без дополнительного SOCKS/VPN.
Если включён `me2dc_fallback`, при недоступности ME возможен переход на Direct.
Режим ME и способ выхода в сеть — разные настройки: отдельно можно настроить
upstream-прокси. Показ спонсорского канала в Direct-режиме не обеспечивается.

Источники: [FAQ telemt](https://github.com/telemt/telemt/blob/main/docs/FAQ.ru.md),
[ME и upstream](https://github.com/telemt/telemt/blob/main/docs/Advanced_settings/TUNING.ru.md).

## Swarm tmpfs and resource limits

Mount `/run/telemt` using `volumes: type: tmpfs`, limited to 4 MiB.
The short service-level `tmpfs:` syntax does not create a mount in stack deploy.
The panel similarly mounts `/tmp` with a 64 MiB limit. Do not assume tmpfs
permissions are 1777: Swarm can preserve 0755 root:root from the image directory.
The telemt entrypoint assigns `/run/telemt` to UID/GID 65532 before dropping
privileges, allowing runtime files to be written with a read-only root filesystem.
Rebuild and publish the telemt image after updating this entrypoint, then redeploy.

Deploy with the root `sr_swarm_start.sh`. After compose2swarm, it converts quoted
numeric size fields to integers required by the Swarm schema. This works around
the serializer without rebuilding the published xtrime/antizapret-vpn:6 converter
image. The old direct pipeline without size normalization is insufficient.
The script validates the stack and stops before deployment if any stage fails.

Memory limits remain 300 MiB for telemt and 256 MiB for the panel; CPU is uncapped.
Used tmpfs memory also counts toward the container limit. On 2026-09-21 the
current tasks peaked at approximately 28 and 22 MiB with no OOM events, so the
observed workload does not justify raising limits. Recheck docker stats and OOM
counters as load grows; these measurements are not a maximum-user capacity test.

## Публикация через GitHub Actions

Workflow [Build mine](../../.github/workflows/build-mine.yml) собирает Telemt,
tgbot, dns-guard и caddy-dav на amd64 и arm64. Push в `v6-mine` публикует
в Docker Hub только сервисы с изменениями в своих каталогах (кроме Markdown).
Тег берётся из Compose сервиса. Повышайте его перед выпуском, иначе текущий
тег будет перезаписан. Для публикации нужен секрет `DOCKER_TOKEN` с правом записи.
Pull request запускает только проверки. Изменения самого workflow запускают
проверки всех четырёх сервисов без публикации неизменённых образов.
В Actions → Build mine → Run workflow можно оставить `master`. Сборка берёт
код из `v6-mine` и фиксирует один коммит для всех архитектур и публикации.
Выберите сервис или `all`. Для отправки в Docker Hub включите `publish`.
