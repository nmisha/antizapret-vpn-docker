# CrowdSec Web UI для local и world

Панель работает на `world` в основном стеке VPN. На каждом узле свой
CrowdSec, Local API (LAPI), база и firewall bouncer. Их локальные
Compose-проекты запускаются независимо. Панель не публикует порты хоста.
Вход через Caddy защищает Authelia. Внутреннюю авторизацию панели задаёт
`CROWDSEC_UI_AUTH_MODE` в корневом `docker-compose.override.yml`.

| Узел | Индекс | Учётная запись LAPI | API | Метрики |
|---|---|---|---|---|
| local (manager) | 0 | web-ui-local | http://lapi-local:8080 | http://lapi-local:6060/metrics |
| world | 1 | web-ui-world | http://lapi-world:8080 | http://lapi-world:6060/metrics |

В документации команды выполняются из корня проекта под root, если явно
не указан другой каталог. При первом запуске проще выбрать `local`,
затем проверить SSO в `hybrid`. Название режима `local` относится к способу
входа. Во всех режимах панель показывает оба узла.

## 1. Подготовить узлы

Обновите файлы проекта на двух узлах. На manager проверьте `docker node ls`
и метки `location`. Нужен один узел с меткой `world`. На нём создайте
каталог при первом развёртывании. Абсолютный путь проекта должен совпадать
с путём на manager, где Compose подставляет `$PWD`.

```sh
install -d -m 0700 -o 1000 -g 1000 config-mine/crowdsec-web-ui/data
```

Контейнер монтирует каталог в /app/data. В нём находятся config.yaml,
базы SQLite, история и ключи. Для резервной копии остановите панель и
сохраните весь каталог с правами. Если ранее использовали именованный
том, перенесите содержимое при остановленной панели до первого запуска.

При обновлении с прежними именами узлов сохраните существующие
`CONFIG_INSTANCES_0_ID` и `CONFIG_INSTANCES_1_ID` в рабочем override.
Идентификаторы связывают историю с источниками. Укажите фактические имена
и пароли уже зарегистрированных машин. При смене сетевых псевдонимов
переподключите контейнеры к общей сети по шагу 3 или сохраните прежние
URL для LAPI и метрик. Новые установки используют таблицу выше.

## 2. Проверить LAPI и зарегистрировать панель

На каждом узле сначала запустите существующий CrowdSec обычным способом.
Проверьте его состояние до подключения панели.

```sh
docker exec crowdsec cscli lapi status
docker exec crowdsec cscli machines list
docker exec crowdsec cscli bouncers list
```

Нужны работающий локальный агент и LAPI, который слушает в контейнере
на 0.0.0.0:8080, а для метрик — 0.0.0.0:6060. Привязку хоста
127.0.0.1:8943 сохраните. Открывать порты LAPI и метрик в интернет не нужно.

На каждом узле один раз зарегистрируйте отдельную машину для панели.
Подготовьте два разных пароля, например с помощью `openssl rand -hex 32`.
Сохраните их в менеджере паролей. Передайте пароль в интерактивном запросе.
Если нужная машина уже зарегистрирована и пароль известен, пропустите создание.

На local выполните

```sh
docker exec -it crowdsec cscli machines add web-ui-local -i -f /dev/null
```

На world выполните

```sh
docker exec -it crowdsec cscli machines add web-ui-world -i -f /dev/null
```

Сохраните `-f /dev/null`, чтобы cscli не заменил local_api_credentials.yaml
действующего агента. Повторите проверку `cscli machines list` на каждом узле.
Пароли этих машин используются во всех четырёх режимах. У администратора
панели и у клиента OIDC свои отдельные пароли. Ключ bouncer здесь не нужен.

## 3. Создать сеть и подключить контейнеры

На manager перед первым подключением запустите

```sh
sh sr_swarm_create_networks.sh
docker network inspect crowdsec
```

При наличии панели в итоговом Compose эту проверку также выполняет
`sr_swarm_start.sh`. Сеть `crowdsec` должна быть зашифрованной attachable
overlay с MTU 1400. Скрипт останавливается при несовместимых параметрах.
Проверьте MTU и передачу ESP между узлами. На worker сеть может появиться
в списке только после первого подключения.

Подключите уже работающие контейнеры. На local выполните

```sh
sh services-mine/crowdsec-web-ui/connect-node.sh local
```

На world выполните

```sh
sh services-mine/crowdsec-web-ui/connect-node.sh world
```

На каждом узле проверьте сохранение сети Compose и наличие псевдонима
общей сети из таблицы.

```sh
docker inspect crowdsec --format '{{json .NetworkSettings.Networks}}'
```

Повторный вызов с правильным именем безопасен. При отсутствии сети
работающий CrowdSec останется доступен локально. Создайте сеть и повторите
подключение. Добавьте вызов в Ansible после пересоздания контейнера.
Для смены псевдонима сначала отключите только общую сеть командой
`docker network disconnect crowdsec crowdsec`, затем повторите подключение.
На это время панель потеряет связь с этим узлом.

Альтернативный вариант при гарантированном наличии сети — скопировать
[node.override.yml](node.override.yml) в /root/crowdsec на каждом узле,
задать в его .env `CS_NODE=local` или `CS_NODE=world` и всегда запускать
из этого каталога с двумя файлами.

```sh
docker compose -f docker-compose.yml -f node.override.yml config --quiet
docker compose -f docker-compose.yml -f node.override.yml up -d --no-deps crowdsec
```

Этот вариант заменяет connect-node.sh. Он может пересоздать контейнер.
Без внешней сети Compose с этим override не сможет создать CrowdSec.
Для автономного запуска оставьте только `-f docker-compose.yml`.
В основной стек VPN файл node.override.yml не включайте.

## 4. Подключить панель и Caddy

На manager объедините [override.example.yml](override.example.yml)
с корневым `docker-compose.override.yml`. Сохраните остальные сервисы,
сети, маршруты и configs. Перенесите сервис, сеть crowdsec, cs-ui-auth,
подключение https, обе переменные маршрута и раздел configs с
`cs-ui-bootstrap-v1`. При использовании собственного override проверьте
наличие каждого из этих разделов. Ограничьте права на файл командой
`chmod 600 docker-compose.override.yml`. Значения видны в docker service
inspect и полном выводе docker compose config. Не публикуйте их и не
добавляйте рабочий override в Git.

1. Замените PASSWORD_LOCAL и PASSWORD_WORLD паролями из шага 2.
2. Выберите режим по шагу 5. Для первого запуска local или hybrid замените
   ADMIN_PASSWORD отдельным паролем с заглавной и строчной латинскими
   буквами и цифрой, от 8 до 1024 символов. Используйте длинный случайный
   пароль. В значениях Compose экранируйте буквальный доллар как `$$`.
3. Настройте DNS домена панели на входной Caddy. Замените
   crowdsec.example.com в обоих маршрутах. Используйте свободные номера.
   Caddy обращается к crowdsec-web-ui:3000 через отдельную сеть cs-ui-auth.
4. В `config-mine/authelia/config/configuration.yml` на local перед общими
   правилами в access_control.rules добавьте ограничение для администраторов.
   Домен должен входить в область cookie Authelia.

```yaml
- domain: crowdsec.example.com
  subject: "group:admins"
  policy: two_factor
- domain: crowdsec.example.com
  policy: deny
```

Если нужны другие роли, разрешите их группы в Authelia перед deny.
Ограничения Caddy и проверка прав внутри панели применяются независимо.
Caddy с forward_auth остаётся перед панелью во всех режимах.
Если выбрали OIDC, добавьте также настройки шага 6. Проверьте конфигурацию
Authelia и примените её до публикации панели. После проверки при обновлении
файла через bind mount на manager выполните

```sh
docker service update --force antizapret_authelia
docker service logs --tail 30 antizapret_authelia
```

## 5. Выбрать режим

| CROWDSEC_UI_AUTH_MODE | Вход в панель | Первый запуск на пустой базе |
|---|---|---|
| local (по умолчанию) | Логин и пароль панели | Автоматическое создание администратора |
| hybrid | Логин и пароль или кнопка OIDC | Автоматическое создание локального администратора |
| oidc | Парольный вход выключен, доступен OIDC | Первым войдите через группу администраторов |
| disabled | Проверка пользователей внутри панели отключена | Учётная запись не создаётся |

Пример для первого запуска с локальным администратором. Добавьте строки
к существующему списку environment сервиса crowdsec-web-ui вместе с
четырьмя параметрами LAPI. Замените значение пароля до запуска.

```yaml
- CROWDSEC_UI_AUTH_MODE=local
- CROWDSEC_UI_ADMIN_USERNAME=admin
- CROWDSEC_UI_ADMIN_PASSWORD=ADMIN_PASSWORD
- CONFIG_UI_READ_ONLY=true
```


[bootstrap.mjs](bootstrap.mjs) управляет разделом auth целиком. Не задавайте
параллельно CONFIG_AUTH или отдельные параметры auth в YAML. Для привязки
по имени используйте штатную переменную из раздела 6.1.
Скрипт пользуется штатным обработчиком POST /api/auth/setup до открытия
HTTP-порта. При неизвестном режиме, ошибке настройки или неподходящем
первом пароле запуск прерывается. Записи в базе не удаляются.

- **local и hybrid.** CROWDSEC_UI_ADMIN_USERNAME и CROWDSEC_UI_ADMIN_PASSWORD
  используются только для пустой базы. После первого входа можно убрать
  пароль из рабочего override. При повторном запуске пароль и имя
  существующего пользователя не меняются. Для смены пароля используйте Profile.
- **oidc и hybrid.** Настройте клиента по шагу 6. В hybrid всегда доступен
  выбор способа входа. В oidc автоматическим перенаправлением управляет
  CROWDSEC_UI_OIDC_AUTO_LOGIN. Отключение парольного входа само по себе
  не отзывает существующие сеансы или ранее добавленные passkeys.
- **disabled.** Любой клиент с сетевым доступом к порту 3000 сможет работать
  без входа. Это включает участников общей сети crowdsec в обход Caddy.
  Используйте только в доверенной изолированной среде. Оставьте просмотр
  без изменений данных и не публикуйте порт на хосте.

Отдельно действует `CONFIG_UI_READ_ONLY`. По умолчанию включён просмотр
даже для администраторов. Для управления решениями после проверки доступа
добавьте `- CONFIG_UI_READ_ONLY=false` в environment панели. Для возврата
поставьте true. У машин LAPI при этом сохраняются собственные полномочия.

## 6. Подключить OIDC для hybrid или oidc

Этот шаг можно пропустить при local и disabled. Одной настройки forward_auth
недостаточно. В Authelia должен работать [провайдер OIDC](https://www.authelia.com/configuration/identity-providers/openid-connect/provider/)
с HMAC-секретом и ключом подписи JWKS. Проверьте доступность issuer и
его /.well-known/openid-configuration с world по HTTPS и доверие к сертификату.
В список identity_providers.oidc.clients добавьте [конфиденциальный клиент](https://www.authelia.com/configuration/identity-providers/openid-connect/clients/).
Пример требует замены домена и хеша секрета.

```yaml
- client_id: crowdsec-web-ui
  client_name: CrowdSec Web UI
  client_secret: 'REPLACE_WITH_AUTHELIA_SECRET_DIGEST'
  public: false
  authorization_policy: two_factor
  redirect_uris:
    - https://crowdsec.example.com/api/auth/oidc/callback
  scopes: [openid, profile, email, groups]
  grant_types: [authorization_code]
  response_types: [code]
  token_endpoint_auth_method: client_secret_post
```

Создайте пару исходного секрета и его хеша средствами Authelia, например
`authelia crypto hash generate pbkdf2 --variant sha512 --random` внутри
контейнера Authelia. Сохраните хеш в конфигурации провайдера, а исходный
секрет передайте панели. Используйте точный публичный адрес возврата.

| Переменная в override | Значение |
|---|---|
| CROWDSEC_UI_OIDC_ISSUER | HTTPS issuer Authelia без пути discovery |
| CROWDSEC_UI_OIDC_CLIENT_ID | crowdsec-web-ui |
| CROWDSEC_UI_OIDC_CLIENT_SECRET | Исходный секрет клиента |
| CROWDSEC_UI_OIDC_ADMIN_GROUP | admins или ваша группа администраторов |
| CROWDSEC_UI_OIDC_OPERATOR_GROUP | Необязательно. Разрешено снимать отдельные блокировки |
| CROWDSEC_UI_OIDC_VIEWER_GROUP | Необязательно. Только просмотр |
| CROWDSEC_UI_OIDC_AUTO_LOGIN | true или false, перенаправление только в oidc |

Для каждой роли укажите одну уникальную группу без префикса group:.
Панель запрашивает openid, profile, email, groups. Проверьте передачу
groups в ID token или UserInfo. Без совпадения групп вход запрещён.
Для первого входа используйте администратора. Проверьте вход в чистой
сессии браузера и отсутствие циклического перенаправления на callback.

### 6.1. Привязать существующего пользователя к Authelia по имени

По умолчанию `CONFIG_AUTH_OIDC_AUTO_LINK_USERNAME=false`. Включайте
[автопривязку](https://github.com/TheDuffman85/crowdsec-web-ui/blob/2026.12.13/CONFIGURATION.md#linking-local-and-sso-sign-in)
только на время миграции, если имена в Authelia контролирует администратор.
При совпадении имени панель не запрашивает локальный пароль. Настройка
действует на всех подходящих пользователей панели.
Если пользователи сами выбирают логин, используйте ручную привязку
через Settings → Profile → Single sign-on → Link SSO identity.

1. При выключенной автопривязке создайте локальную учётную запись в режиме
   `local` или `hybrid`. Войдите по паролю и проверьте, что логин совпадает
   с полем `preferred_username`, которое передаёт Authelia. Если это первый
   запуск, задайте нужный логин в CROWDSEC_UI_ADMIN_USERNAME до создания базы.
2. Настройте OIDC и разрешённые группы. В рабочем override измените две
   строки в environment панели и примените стек по шагу 7.

   ```yaml
   - CROWDSEC_UI_AUTH_MODE=hybrid
   - CONFIG_AUTH_OIDC_AUTO_LINK_USERNAME=true
   ```

3. В отдельной сессии войдите через Authelia. В Settings → Users проверьте
   метку Linked by username (unverified) и права. При входе через SSO роль
   задают группы Authelia, при входе по паролю сохраняется локальная роль.
4. Верните параметр в `false` и повторите шаг 7. Существующие связи
   сохраняются. После проверки можно перейти в `oidc`. Автопривязка
   поддерживается и в этом режиме.

Учётные записи, созданные при включённой автопривязке, ранее отвязанные,
отключённые или уже привязанные, не подходят для автоматической привязки.
При наличии отдельной активной SSO-записи панель может объединить её с
локальной. Перед миграцией сохраните резервную копию данных.

## 7. Запустить и проверить

На manager из корня проекта проверьте список сервисов. Скрипт обновляет
весь стек с --prune. Убедитесь, что все прежние сервисы присутствуют.

```sh
docker compose --env-file compose.swarm.env config --quiet
docker compose --env-file compose.swarm.env config --services
sh sr_swarm_start.sh
docker service ps antizapret_crowdsec-web-ui
docker service logs --tail 30 antizapret_crowdsec-web-ui
```

Проверьте, что анонимный HTTPS-запрос к /api/health/lapi перехватывается
Authelia. Само приложение открывает этот путь без входа. После авторизации
проверьте оба подключения там же, время синхронизации, Alerts и Metrics
для каждого узла. При потере LAPI могут отображаться кешированные данные.
Проверьте `cscli machines list` и `cscli bouncers list` на каждом узле.
Перед изменением блокировки проверьте область действия All instances.

## 8. Сменить режим без потери данных

Меняйте environment в рабочем override и повторяйте шаг 7. Перед изменением
сохраните данные, проверьте доступ к manager и оставьте открытым SSH.
Проверяйте новый способ входа в отдельной сессии.

| Переход | Порядок действий |
|---|---|
| local → hybrid → oidc | Настройте клиента OIDC, включите hybrid, проверьте оба входа и права группы admins. Затем включите oidc. |
| hybrid → local | Проверьте локальный вход администратора. Включите local. Секрет клиента OIDC можно убрать. |
| oidc → hybrid | При наличии локального администратора снова доступен его старый пароль. Если первым был пользователь OIDC, войдите через SSO и добавьте локального администратора в Settings → Users. Для этого временно разрешите изменения. |
| oidc → local | Возможен при наличии активного локального администратора с паролем. Иначе при заполненной базе запуск остановится. Вернитесь в hybrid и создайте администратора через SSO. |
| disabled → local или hybrid | На пустой базе задайте начальный пароль. На существующей действуют прежние пользователи и ограничения. |
| Любой → disabled | Сначала ограничьте сетевой доступ к контейнеру. Существующие учётные записи сохраняются. |

Если провайдер недоступен, локальный пароль панели не отменяет внешнюю
проверку forward_auth. Восстановите доступ к Authelia. Если локальной
учётной записи нет, смена переменной пароля не создаст её поверх
существующей базы. Не удаляйте state.db для переключения режима.

## Проверка и обновление

Из каталога панели запустите `python3 check.py` с локальным Docker.
Тест использует временные данные и отключённую сеть. Проверяются Compose,
режимы входа, отклонение неверных параметров, сохранение пароля и оба
источника. Реальные LAPI и обмен кодом OIDC проверяются отдельно при внедрении.

Инициализация зависит от экспортов controller и server закреплённого
[образа панели](https://github.com/TheDuffman85/crowdsec-web-ui/tree/2026.12.13).
При смене версии повторите тест. При изменении bootstrap.mjs увеличьте
суффикс cs-ui-bootstrap-v1 в сервисе и обоих примерах override, поскольку
Docker configs в Swarm неизменяемы.

Для удаления панели уберите её секции из override и обновите стек.
Отключите общую сеть на узлах выбранным способом и отзовите только
учётные записи панели. Сохраните данные и настройки локальных агентов.
