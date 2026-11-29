# tgbot

Telegram-бот для пользователей и админов antizapret: VPN-профили (WireGuard, Amnezia WireGuard,
OpenVPN), MTProto-прокси (telemt), списки доменов, DNS Guard, учётные записи, поддержка.
Пользователи и роли — в `users.json`, управление из бота: `/users_admin`.

## Справка `/help`

### Как строится

- Каждая команда регистрируется через `CommandRegistry.Command(CommandSpec{...})`
  (`internal/bot/command_registry.go`) с полями `Cmd`, `Args`, `Desc`, `Section`, `NeedAny`, `Hidden`.
  Порядок регистрации задаёт `internal/modules/register_all.go`.
- Справка показывает только доступные пользователю команды: без `NeedAny` — всем, иначе — при
  наличии хотя бы одной роли из списка. `Admin` включает все роли. Команды с `Hidden: true`
  (старые синонимы) в справку не попадают, но работают.
- `NeedAny` — это и видимость в справке, и проверка прав: `CommandRegistry.Command` сам добавляет
  проверку роли с ответом «Недостаточно прав. Нужна роль …». Отдельный `RequireRole` при
  регистрации команды не нужен.
- Разделы (`Section`) задаются только константами `sec…` из `internal/bot/help_sections.go`.
  Там же `helpGroups`: какие разделы входят в какую группу справки.
- Без `TELEMT_TOKEN` команды MTProto не регистрируются и в справке отсутствуют.
- При запуске бот задаёт меню команд Telegram (`setMyCommands`): `/start` и `/help`,
  для общего scope и личных чатов. Затем зарегистрированным пользователям задаётся
  персональное меню по их настройкам и текущим ролям. Права проверяются при
  выполнении. Ошибка обновления меню пишется в лог и не останавливает бота.

### Персональное меню Telegram

`/start` → «⚙️ Настроить меню» или `/menu` в личном чате открывает редактор.
`/start` всегда остаётся первым пунктом. Пользователь отмечает галочками разделы
или через «Команды →» выбирает отдельные команды. Изменения — черновик до
нажатия «Сохранить». `/cancel`, кнопка отмены или новая команда отменяют черновик.
«Сбросить настройки» восстанавливает исходное меню `/start`, `/help`.

Раздел добавляет ровно одну команду открытия, например `/section_mtproto` для
MTProto, `/section_wg` для WireGuard, `/section_dns` для доменов и DNS. Она
открывает тот же экран, что `/help mtproto`, `/help wg` или `/help dns`, с текущей
фильтрацией по ролям и кнопкой возврата. Команды раздела не добавляются в меню
автоматически. Отдельные команды можно выбрать независимо от выбора раздела.
Порядок задаётся справочником разделов и реестром команд; перестановки нет.

Выбор хранится в необязательном поле `menu` пользователя в `users.json`:

```json
"menu": {"commands": ["/mtproto", "/request_domain"], "groups": ["dns", "wg"]}
```

При отсутствии поля используется `/start`, `/help`; пустой сохранённый выбор
даёт только `/start`. Меню публикуется в `BotCommandScopeChat` для Telegram ID
пользователя. Фоновый обработчик сериализует обновления после сохранения настроек,
выдачи/снятия ролей, кнопок управления пользователем и запуска бота. Отключение
или удаление пользователя сокращает его меню до `/start`. Недоступные пункты
не публикуются, при возвращении роли ранее сохранённый выбор может восстановиться.
Сохранение нового выбора исключает уже недоступные пункты из настроек.
Периодическая сверка раз в минуту повторяет неудачные публикации и подхватывает
ручные изменения файла. Клиент Telegram может обновить кеш не мгновенно.
Настройки ограничены 100 пунктами Telegram вместе с `/start`; группы выбираются
по ключу раздела, поэтому новые доступные команды видны на экране раздела.

### Что видит пользователь

| Команда | Ответ |
|---|---|
| `/start`, `/help` | одинаковое оглавление: группы кнопками с числом команд, независимо от количества ролей |
| кнопка группы | список группы в том же сообщении, кнопка «← Разделы» |
| `/help <группа>` | список группы без кнопок оглавления (`/help wg`) |
| `/help all` | весь список, частями по 3500 символов |

`/start` игнорирует параметр deep link и всегда показывает кнопки разделов. На экране группы внутри каждого
раздела сначала команды без аргументов (обычно меню «UI: …»), затем команды с аргументами, каждая часть
по алфавиту. В полном списке (`/help all`) команды внутри разделов идут по алфавиту.

Проверки: `HelpProblems` (вызывается при старте из `ValidateHelpCoverage`, пишет в лог, и в тесте
`internal/modules/help_test.go`) — раздел без группы и экран админа длиннее 4000 символов.

### Группы

| Ключ | Группа | Разделы | Команд у админа |
|---|---|---|---|
| `start` | Основное | Быстрый старт | 4 |
| `wg` | WireGuard | WireGuard, Админ: WireGuard | 12 |
| `awg` | Amnezia WireGuard | Amnezia WireGuard, Админ: Amnezia WireGuard | 12 |
| `ovpn` | OpenVPN | OpenVPN, Админ: OpenVPN | 13 |
| `mtproto` | MTProto | MTProto, Админ: MTProto | 2 |
| `dns` | Домены и DNS | Домены, DNS Guard, Сервисы, Админ: сервисы, Сеть | 13 |
| `accounts` | Аккаунты | Аккаунты, Админ: аккаунты | 7 |
| `users` | Админ: пользователи | Админ: пользователи и роли, Админ: сообщения | 15 |
| `bot` | Админ: бот | Админ: настройки и логи | 12 |

Всего зарегистрировано 97 команд, из них 7 скрытых синонимов; админ видит 90.

### Команды

Как их видит админ в группах; обычный пользователь видит подмножество по ролям.

#### Основное (`/help start`)

| Команда | Роли | Описание |
|---|---|---|
| `/start` | все | показать справку |
| `/help [раздел\|all]` | все | показать эту справку |
| `/roles [name]` | все | показать роли (свои; Admin может смотреть чужие) |
| `/support [сообщение]` | все | написать в поддержку (без аргумента откроет UI) |

#### WireGuard (`/help wg`)

*WireGuard*

| Команда | Роли | Описание |
|---|---|---|
| `/wg_profiles` | WgUserControl | UI: мои WireGuard профили |
| `/wg_stats` | WgStats | статистика WG (для своего пользователя) |
| `/wgstats` | WgStats | статистика WG (legacy alias) *(скрыта)* |

*Админ: WireGuard*

| Команда | Роли | Описание |
|---|---|---|
| `/wg_profiles_admin` | Admin | UI: WireGuard профили (admin) |
| `/wg_stats_admin` | Admin | статистика WG (admin) |
| `/wgstats_admin` | Admin | статистика WG (legacy alias) *(скрыта)* |
| `/wg_conf <profile_name_or_prefix>` | Admin | получить конфиг |
| `/wg_del <profile_name_or_prefix>` | Admin | удалить профиль |
| `/wg_disable <profile_name_or_prefix>` | Admin | выключить профиль |
| `/wg_enable <profile_name_or_prefix>` | Admin | включить профиль |
| `/wg_qr <profile_name_or_prefix>` | Admin | получить QR |
| `/wg_rename <old_name_or_prefix> <new_name>` | Admin | переименовать профиль |
| `/wg_reset_score <profile_name_or_prefix>` | Admin | сбросить risk score DNS Guard |
| `/wg_score <profile_name_or_prefix>` | Admin | получить risk score профиля |

#### Amnezia WireGuard (`/help awg`)

*Amnezia WireGuard*

| Команда | Роли | Описание |
|---|---|---|
| `/awg_profiles` | AwgUserControl | UI: мои Amnezia WireGuard профили |
| `/awg_stats` | AwgStats | статистика AWG по своим профилям |
| `/awgstats` | AwgStats | статистика AWG (legacy alias) *(скрыта)* |

*Админ: Amnezia WireGuard*

| Команда | Роли | Описание |
|---|---|---|
| `/awg_profiles_admin` | Admin | UI: Amnezia WireGuard профили (admin) |
| `/awg_stats_admin` | Admin | статистика AWG (admin) |
| `/awgstats_admin` | Admin | статистика AWG (legacy alias) *(скрыта)* |
| `/awg_conf <profile_name_or_prefix>` | Admin | получить конфиг |
| `/awg_del <profile_name_or_prefix>` | Admin | удалить профиль |
| `/awg_disable <profile_name_or_prefix>` | Admin | выключить профиль |
| `/awg_enable <profile_name_or_prefix>` | Admin | включить профиль |
| `/awg_qr <profile_name_or_prefix>` | Admin | получить QR |
| `/awg_rename <old_name_or_prefix> <new_name>` | Admin | переименовать профиль |
| `/awg_reset_score <profile_name_or_prefix>` | Admin | сбросить risk score DNS Guard |
| `/awg_score <profile_name_or_prefix>` | Admin | получить risk score профиля |

#### OpenVPN (`/help ovpn`)

*OpenVPN*

| Команда | Роли | Описание |
|---|---|---|
| `/ovpn_profiles` | OvpnUserControl | UI: мои OpenVPN профили |
| `/ovpn_stats` | OvpnStats | статистика OpenVPN по своим профилям |
| `/ovpnstats` | OvpnStats | статистика OpenVPN (legacy alias) *(скрыта)* |

*Админ: OpenVPN*

| Команда | Роли | Описание |
|---|---|---|
| `/ovpn_profiles_admin` | Admin | UI: OpenVPN профили (admin) |
| `/ovpn_stats_admin` | Admin | статистика OpenVPN (admin) |
| `/ovpnstats_admin` | Admin | статистика OpenVPN (legacy alias) *(скрыта)* |
| `/ovpn_burn <profile_name_or_prefix>` | Admin | удалить уже отозванный сертификат |
| `/ovpn_conf <profile_name_or_prefix>` | Admin | получить конфиг профиля |
| `/ovpn_create <certificate_name>` | Admin | создать новый сертификат |
| `/ovpn_reset_score <profile_name_or_prefix>` | Admin | сбросить risk score DNS Guard |
| `/ovpn_restart <profile_name_or_prefix>` | Admin | перезапустить OpenVPN server |
| `/ovpn_restart_container <profile_name_or_prefix>` | Admin | перезапустить OpenVPN container |
| `/ovpn_revoke <profile_name_or_prefix>` | Admin | отозвать сертификат |
| `/ovpn_score <profile_name_or_prefix>` | Admin | получить risk score профиля |
| `/ovpn_stats_profile <profile_name_or_prefix>` | Admin | статистика по профилю |

#### MTProto (`/help mtproto`)

*MTProto*

| Команда | Роли | Описание |
|---|---|---|
| `/mtproto` | MtprotoUserControl | UI: мои MTProto прокси для Telegram |

*Админ: MTProto*

| Команда | Роли | Описание |
|---|---|---|
| `/mtproto_admin` | Admin | UI: MTProto прокси (admin) |

В карточке прокси `MTProto Link + QR` выдаёт обычную ссылку, а `WEB Link + QR` —
ссылки `tg://webproxy`, кнопку «Подключить» и QR для всех разрешённых WEB-доменов. Пользователь с ролью
`MtprotoUserControl` включает и отключает WEB для своих профилей через «WEB доступ»,
отдельно по каждому настроенному входу. Admin управляет профилями в выбранном scope.
Права пользователя и admin scope проверяются так же,
как для MTProto. Секрет и лимиты общие: `New secret` меняет оба вида ссылок,
`Disable` отключает оба транспорта. WEB listener и домен предварительно настраиваются
на сервере; подробности в [telemt README](../telemt/README.md#вход-telemt-web).

В списках, карточках и подписях QR у обычных пользователей доменные имена
сокращаются до первого сегмента (`tpw.example.org` → `tpw. ...`); одинаковые сокращения
в списке различаются номерами. Admin видит полные имена. Полные адреса остаются
в ссылках, QR и callback data: сокращение меняет только отображение.

В карточке выбранного прокси → `Limits` можно задать размер квоты и «Период квоты»:
`daily`, `weekly`, `monthly` (календарные границы по UTC; telemt 3.5.16).
Сначала задайте положительную квоту. `none` для периода отключает автосброс,
сохраняя квоту и расход; `none` для размера квоты удаляет и квоту, и период.
Изменение размера квоты сохраняет период и не обнуляет расход.

При заданной квоте карточка профиля и меню лимитов показывают расход / размер
квоты, остаток и дату следующего сброса (UTC), если она доступна. Данные берутся
из telemt `/v1/stats/users/quota`, отдельно от общего трафика. Ошибка получения
статистики не блокирует карточку: вместо расхода показывается «недоступен».

«Сбросить расход квоты» в карточке или меню лимитов обнуляет счётчик только
выбранного пользователя telemt, сохраняя размер квоты и период автосброса.
Общий трафик в карточке — отдельный счётчик, он при этом не обнуляется.
Это действие доступно администратору в выбранной области доступа; другие
прокси того же пользователя бота и остальные пользователи telemt не затрагиваются.

#### Домены и DNS (`/help dns`)

*Домены*

| Команда | Роли | Описание |
|---|---|---|
| `/export` | DomainManager | экспортировать все домены |
| `/list` | DomainEditor | показать домены в твоей секции |
| `/add <domain>` | DomainEditor | добавить домен в твою секцию |
| `/del <domain>` | DomainEditor | удалить домен из твоей секции |

*DNS Guard*

| Команда | Роли | Описание |
|---|---|---|
| `/guard_notify_off` | все | отключить DNS Guard уведомления |
| `/guard_notify_on` | все | включить DNS Guard уведомления |
| `/guard_notify_status` | все | показать статус DNS Guard уведомлений |
| `/guard_notme_notify_off` | Admin | отключить admin-уведомления DNS Guard по другим пользователям |
| `/guard_notme_notify_on` | Admin | включить admin-уведомления DNS Guard по другим пользователям |

*Сервисы*

| Команда | Роли | Описание |
|---|---|---|
| `/agh_update_lists` | DomainEditor, ServiceManager | обновить списки AdGuard Home (filters) |
| `/sr_agh_update_lists` | DomainEditor, ServiceManager | legacy alias *(скрыта)* |

*Админ: сервисы*

| Команда | Роли | Описание |
|---|---|---|
| `/agh_last_update` | Admin | дата и время последнего обновления списков AdGuard Home |

Обновление списков выполняется синхронно на стороне AdGuard Home и при большом
числе источников может занимать несколько минут. `AGH_TIMEOUT_SECONDS` задаёт
время ожидания ответа ботом (по умолчанию 900 секунд на каждый запрос: блок-листы
и whitelist). Таймаут не отменяет обновление в AdGuard Home; перед повторным
запуском проверьте `/agh_last_update`.

*Сеть*

| Команда | Роли | Описание |
|---|---|---|
| `/net_get_iperf3` | NetUser | готовые iperf3 команды для near/far node |
| `/net_dns_resolve [domain]` | NetUser | DNS resolve через заданный DNS-сервер |

#### Аккаунты (`/help accounts`)

*Аккаунты*

| Команда | Роли | Описание |
|---|---|---|
| `/accounts` | AiUser | UI: получить учётные записи |

*Админ: аккаунты*

| Команда | Роли | Описание |
|---|---|---|
| `/acc_list` | Admin | список учётных записей |
| `/accounts_admin` | Admin | UI: управление учётными записями |
| `/acc_add <name> <login> <password>` | Admin | добавить/обновить учётную запись |
| `/acc_del <name>` | Admin | удалить учётную запись |
| `/acc_rename <old_name> <new_name>` | Admin | переименовать учётную запись |
| `/acc_set <name> <login> <password>` | Admin | обновить логин/пароль учётной записи |

#### Админ: пользователи (`/help users`)

*Админ: пользователи и роли*

| Команда | Роли | Описание |
|---|---|---|
| `/roles_catalog` | Admin | все роли с описанием |
| `/users` | Admin | список пользователей и ролей |
| `/users_admin` | Admin | UI: пользователи бота, роли, префиксы профилей, заявки |
| `/grant <name> <role>` | Admin | выдать роль пользователю |
| `/prefix_add <name> <wg\|ovpn\|mtproto> <prefix>` | Admin | добавить префикс профилей пользователю |
| `/prefix_del <name> <wg\|ovpn\|mtproto> <prefix>` | Admin | убрать префикс профилей у пользователя |
| `/rename <old_name> <new_name>` | Admin | переименовать пользователя |
| `/revoke <name> <role>` | Admin | снять роль с пользователя |
| `/user_add <name> <tg_id>` | Admin | добавить пользователя |
| `/user_del <name>` | Admin | удалить пользователя |
| `/user_disable <name>` | Admin | отключить пользователя от бота и уведомлений |
| `/user_enable <name>` | Admin | снова включить пользователя |

*Админ: сообщения*

| Команда | Роли | Описание |
|---|---|---|
| `/adminmsg` | Admin | UI: написать пользователю |
| `/broadcast <text>` | Admin | отправить всем (без аргумента откроет UI) |
| `/message <name> <text>` | Admin | написать пользователю (без UI) |

#### Админ: бот (`/help bot`)

| Команда | Роли | Описание |
|---|---|---|
| `/bot_off` | Admin | выключить ответы бота |
| `/bot_on` | Admin | включить ответы бота |
| `/log` | Admin | показать последние строки лога |
| `/log_clear` | Admin | очистить лог |
| `/log_cmd_off` | Admin | выключить логирование команд |
| `/log_cmd_on` | Admin | включить логирование команд |
| `/log_errors_off` | Admin | выключить логирование ошибок |
| `/log_errors_on` | Admin | включить логирование ошибок |
| `/log_off` | Admin | выключить логирование (оба) |
| `/log_on` | Admin | включить логирование (оба) |
| `/settings` | Admin | настройки бота (логирование, отключение ответов) |
| `/log_tail <N>` | Admin | настроить сколько строк показывает /log |


### Заявки пользователей на домены

Все зарегистрированные активные пользователи могут отправлять заявки независимо
от ролей прямого редактирования доменов и AdGuard:

| Команда | Действие |
|---|---|
| `/request_domain` | Меню «Через FAR» / «Разрешить домен» |
| `/request_far [domain]` | Запросить маршрутизацию домена через FAR |
| `/request_allow [domain]` | Запросить обычное DNS-исключение AdGuard |
| `/domain_requests` | Открытые заявки, только Admin |

Заявки доступны в личных сообщениях. Без аргумента бот запрашивает домен отдельным
сообщением, принимает ссылки, убирает схему/порт/путь и преобразует IDN в punycode
так же, как `/agh_allow`. `/cancel` и кнопка отмены закрывают ввод.
Повторная открытая заявка одного пользователя на тот же домен и действие не
создаётся. У пользователя может быть не более пяти открытых заявок.

Все активные Admin получают карточку с четырьмя действиями: «Принять», «Отклонить»,
«Принять+ответить», «Отклонить+ответить». В вариантах с ответом бот сначала
запрашивает текст до 2000 символов; отмена не меняет заявку. Решение повторно
проверяет роль Admin и состояние заявки. Первое завершённое решение окончательное:
остальные карточки закрываются, повторное нажатие показывает сохранённый результат.
Пользователь получает результат и ответ в личном чате только при выборе действия
«+ответить». Обычные «Принять» и «Отклонить» меняют заявку без нового сообщения
заявителю; администратор получает подтверждение в любом случае. При ошибке
доставки ответа решение сохраняется, администратор получает предупреждение.

При принятии FAR-заявки домен добавляется в секцию с текущим именем пользователя
в `DOMAINS_WORLD_FILE`, а если переменная не задана — в `DOMAINS_FILE`.
Файл должен быть смонтирован из конфигурации FAR/world-ноды. Применение маршрута
зависит от обычного механизма обновления списков; принятие заявки не обещает
мгновенное переключение и не перезапускает сервисы. В текущем compose оба пути
указывают на `/custom/include-hosts-custom.txt`, бот размещён на world.
При принятии заявки AdGuard используется существующий механизм обычного
исключения `@@||domain^` в секции Telegram ID заявителя. Прямые роли редакторов
заявителю не выдаются. Отклонение не меняет DNS и маршруты.

Состояние, решения и адреса карточек сохраняются в `domain_requests.json` рядом
с `users.json` (в стандартном compose — `/data/domain_requests.json`), поэтому
перезапуск не теряет заявки и старые кнопки. `/domain_requests` показывает первые
20 открытых заявок; после обработки откройте список снова. Если выполнение
принятия прервалось или его результат не подтверждён, заявка остаётся в состоянии
`applying`: повторное принятие идемпотентно, отклонение блокируется, чтобы не
сообщить отказ после потенциально выполненного изменения. Используется один
экземпляр бота, как в текущем `replicas: 1`. Удалённого или отключённого пользователя
нельзя одобрить; его ещё не выполнявшуюся заявку можно отклонить.

### AdGuard DNS filtering exceptions

Grant `AdGuardAllowEditor` with `/grant vasya AdGuardAllowEditor`. Admin includes this permission.

| Command | Action |
|---|---|
| `/agh_allow [domain]` | Allow a domain and its subdomains for all DNS clients |
| `/agh_unallow [domain] [owner or all]` | Remove your exception; Admin can select an owner by name or Telegram ID, or use `all` |
| `/agh_allowlist` | List your exceptions |
| `/agh_allowlist all` | List all sections and owner IDs (Admin only) |

Commands work in private messages. Omitting the domain starts an input dialog with `/cancel` and a cancel button. Removal requires confirmation. `/agh_unallow example.com vasya` removes one owner's exception; numeric IDs also support users deleted from the bot. `/agh_unallow example.com all` removes the same domain from every bot-managed section, including your own, in one API write. Without an owner argument only your exception is removed. Other domains and rules outside the bot block remain unchanged.

Rules use `@@||example.com^`, without `$dnsrewrite` or `$important`. Unicode domains are converted to punycode. Both add and removal accept URLs: `https://Example.com:443/path?query#fragment` becomes `example.com`, using the same host normalization as `/add`. Wildcards, multiline input and arbitrary rule syntax are rejected. Saving is verified by re-reading the rules. No immediate `filtering/check_host` probe is made: it may observe older filtering state and does not represent every client context. Device DNS caches are not cleared.

Custom rules contain a `! BEGIN TGBOT ALLOWLIST` / `! END TGBOT ALLOWLIST` block with `! BEGIN USER <telegram_id> name=<name>` / `! END USER <telegram_id>` sections. Telegram ID identifies the owner; the name is a display label updated on the next addition. Ownership tracks authorship, not DNS client scope. Duplicate domains can belong to multiple owners. Revoking a role or disabling a user does not remove existing exceptions.

Uses `AGH_HOST`, `AGH_PORT`, `AGH_LOGIN`, `AGH_PASSWORD` and optional `AGH_SCHEME`. Interactive API requests time out after 20 seconds. Before each write, the complete previous rules array is backed up to `agh-user-rules-backup.json` beside `USERS_FILE`; this directory must be writable (normally `/data`).

Bot writes are serialized, rules are re-read before writing, and the result is verified even after HTTP errors. Malformed managed blocks stop writes. AdGuard replaces the complete rules array, so simultaneous manual saves in its web UI can still cause a race. Run one bot replica. No AdGuard restart or filter refresh is needed.
