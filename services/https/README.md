# Domain-based HTTPS services

`PROXY_SERVICE_N=name:external_port:internal_hostname:internal_port` keeps serving
applications on separate ports of `PROXY_DOMAIN`.

For applications on their own domains, configure consecutive variables starting
at 1 (an empty entry ends the list):

```yaml
environment:
  - PROXY_AUTHELIA_DOMAIN=auth.vpn.example.com
  - PROXY_VHOST_1=2FAuth:twof.auth.vpn.example.com:2fauth:8000
  # Append after your existing SNI_ROUTE_1 and SNI_ROUTE_2:
  - SNI_ROUTE_3=auth.vpn.example.com:127.0.0.1:444:proxy-v2
  - SNI_ROUTE_4=twof.auth.vpn.example.com:127.0.0.1:444:proxy-v2
```

Use the configured `PROXY_HTTPS_PORT` instead of `444` if it differs. Layer 4
passes TLS to the local Caddy HTTP server, which selects the site by hostname.
Public URLs use port 443. When SNI routing is enabled, the generator requires an
explicit local route for every virtual host. Without SNI routing, arrange external
443-to-`PROXY_HTTPS_PORT` forwarding, or use `PROXY_HTTPS_PORT=443`.

`PROXY_AUTHELIA_DOMAIN` replaces the legacy `PROXY_DOMAIN:9091` portal. Leave it
empty to keep that address. The portal has no `forward_auth`; all `PROXY_VHOST_N`
applications have the same Authelia check as port-based applications. Domain names
must be unique and different from `PROXY_DOMAIN` and `OCSERV_DOMAIN`.

Caddy manages domain certificates directly in `/data/caddy` using ACME HTTP-01;
DNS must point to the HTTPS server and TCP ports 80 and 443 must be reachable.
Unlike the legacy web/VPN certificate mechanism, new domain sites in `auto` mode
wait for successful certificate issuance and do not use a fallback certificate.
`PROXY_CERT_MODE=selfsigned` uses per-domain certificates in `/data/vhosts`.
If a domain is also listed in `SNI_CERT_N`, its exported certificate is reused
with the existing fallback/synchronization mechanism; no duplicate `respond 204`
site is emitted. Explicit HTTP redirects preserve the URI and use public port 443.

## Обязательная зависимость: Authelia

Все приложения, опубликованные через `PROXY_SERVICE_N` и `PROXY_VHOST_N`,
защищены `forward_auth` через `authelia:9091`, включая приложения на отдельных
портах. Authelia обязательна для доступа к этим приложениям. Если она недоступна,
доступ закрывается; автоматического обхода авторизации нет. Сам портал Authelia,
отдельные сертификатные сайты и TCP-маршруты `SNI_ROUTE_N` эту проверку не проходят.

Подключите [сервис Authelia](../../services-mine/authelia/README.md) в конфигурации
развёртывания и присоедините его к общей с `https` Docker-сети. Из контейнера
`https` имя `authelia` должно разрешаться, а HTTP-порт 9091 — быть доступен.
Настройте в Authelia пользователей, session cookies, адрес публичного портала
(`PROXY_AUTHELIA_DOMAIN` или `PROXY_DOMAIN:9091`) и правила доступа для защищаемых
доменов. Базовый `docker-compose.yml` сам сервис Authelia не подключает.

Генератор сообщает об этой зависимости, но не ждёт готовности Authelia и не
проверяет её доступность при запуске: в Swarm порядок старта не гарантирован.
После готовности Authelia запросы авторизации смогут выполняться без повторной
генерации Caddyfile. `depends_on` не заменяет готовность сервиса в Swarm.

## Как связаны SNI-маршруты, HTTPS-сайты и сертификаты

В контейнере `https` Caddy выполняет две задачи: маршрутизирует TCP/TLS по SNI
на внешнем порту 443 и обслуживает HTTPS-сайты на внутреннем порту
`PROXY_HTTPS_PORT` (по умолчанию 444). Это два этапа обработки одного соединения.

| Переменная | Что создаёт генератор |
| --- | --- |
| `SNI_ROUTE_N=domain:host:port:mode` | TCP-маршрут по имени SNI. Сам по себе не создаёт HTTPS-сайт и не запрашивает сертификат. |
| `PROXY_DOMAIN` + `PROXY_SERVICE_N=name:port:host:upstream_port` | HTTPS-сайт на основном домене и указанном порту, с проверкой Authelia и HTTP-проксированием к приложению. |
| `PROXY_VHOST_N=name:domain:host:upstream_port` | HTTPS-сайт отдельного домена на `PROXY_HTTPS_PORT`, с проверкой Authelia и HTTP-проксированием. |
| `TELEMT_WEB_DOMAIN=domain` | Отдельный HTTPS-вход Telemt WEB. Генерирует SNI-маршрут и сайт, который передаёт запросы на `telemt.antizapret:18080`. |
| `PROXY_AUTHELIA_DOMAIN` | Отдельный HTTPS-сайт портала Authelia без проверки `forward_auth` самого себя. |
| `SNI_CERT_N=domain:/output/directory` | Автоматизацию сертификата домена и экспорт файлов внутри контейнера `https`. Если сайта ещё нет, добавляется HTTPS-сайт с ответом 204. |
| `SNI_CERT_STATIC_N=true` | Вместо 204 отдаёт встроенную статическую страницу для соответствующего `SNI_CERT_N`. Применяется только к отдельному сертификатному сайту, без Authelia; существующие dashboard/vhost-сайты не меняет. По умолчанию `false`. |

### Основной домен: почему нет PROXY_VHOST

```yaml
environment:
  - PROXY_DOMAIN=vpn.example.com
  - PROXY_SERVICE_1=Dashboard:444:dashboard.antizapret:80
  - SNI_ROUTE_1=vpn.example.com:127.0.0.1:444:proxy-v2
```

`PROXY_SERVICE_1` уже задан в базовом Compose сервиса `https` и наследуется
override-файлом. В сочетании с `PROXY_DOMAIN` он создаёт сайт
`vpn.example.com:444`. Поэтому дополнительный `PROXY_VHOST` для Dashboard
не нужен: `SNI_ROUTE_1` доставляет соединение к уже созданному сайту.

### Отдельный домен панели: нужны маршрут и сайт

```yaml
environment:
  - PROXY_VHOST_1=Telemt Panel:panel.example.com:telemt-panel:8080
  - SNI_ROUTE_1=panel.example.com:127.0.0.1:444:proxy-v2
```

Это самостоятельный пример: при добавлении в существующий конфиг используйте
следующий свободный номер каждой серии без пропусков. Номера `PROXY_VHOST_N`
и `SNI_ROUTE_N` не обязаны совпадать.

```text
Браузер --TLS--> Caddy:443 (SNI_ROUTE)
                     --> Caddy:444 (PROXY_VHOST, завершение TLS)
                     --> проверка Authelia
                     --HTTP--> telemt-panel:8080
```

Сертификат получает и продлевает Caddy через ACME (по умолчанию Let's Encrypt).
Панели достаточно HTTP на внутреннем порту 8080; этот порт не требуется
публиковать на хосте. `proxy-v2` передаёт исходный адрес клиента между
обработчиками и не означает завершение TLS на этапе SNI-маршрутизации.

В образе `nmisha/antizapret-vpn-https:6.12.4-1` Caddy Layer4 ждёт до 10 секунд
для выбора маршрута на TCP-порту 443 (`matching_timeout 10s`). Значение общее
для всех SNI-маршрутов. Оно не ограничивает время простоя установленных соединений.

### Telemt: SNI-маршрут ведёт в другой контейнер

```yaml
environment:
  - SNI_ROUTE_1=proxy.example.com:telemt:8443:proxy-v2
  - SNI_CERT_1=proxy.example.com:/data/telemt
```

Здесь входящий поток передаётся telemt, а не HTTPS-сайту панели. Для конфигурации
telemt с `mask_host = "https"` и `mask_port = 444` нужен сайт маскировки этого
домена на Caddy:444. Его создаёт `SNI_CERT_1`; Caddy автоматически получает
сертификат. Пока сертификат не выпущен, генератор и entrypoint используют
самоподписанный fallback.

`/data/telemt` — **выходной каталог внутри `https`**, не путь для ручной установки
сертификата и не каталог конфигурации telemt. `entrypoint.sh` копирует туда
сертификат и ключ из хранилища Caddy, отслеживает обновления и перезагружает
Caddy. В текущей схеме telemt эти файлы не читает: он подключается к `https:444`
с соответствующим SNI для TLS-маскировки. Автоматический выпуск действует при
`PROXY_CERT_MODE=auto`; режим `selfsigned` не запрашивает сертификаты ACME.

Если Caddy ещё не получил сертификат отдельного `PROXY_VHOST`, TLS может
завершаться ошибкой до обращения к приложению. Проверяйте DNS, доступность
HTTP-01 на порту 80 и ошибки ACME в логах `https`, включая ограничения CA.

Реализация: [files/init.sh](files/init.sh) генерирует маршруты и сайты;
[files/entrypoint.sh](files/entrypoint.sh) синхронизирует экспорт сертификатов.

## Authelia and 2FAuth migration

The local `config-docker-swarm` and `config-mine` directories are ignored by Git.
Copy their updated configuration separately to the deployment nodes; `git pull`
does not transfer these files.

1. Add the HTTPS variables above to the effective Compose override. Remove
   `PROXY_SERVICE_14=2FAuth:10443:2fauth:8000` and published ports `9091:9091`
   and `10443:10443`. Existing `PROXY_SERVICE_1` through `PROXY_SERVICE_13` stay.
2. In `config-mine/authelia/config/configuration.yml`, keep the session cookie
   domain `vpn.example.com`, set `authelia_url: https://auth.vpn.example.com`, and keep
   `default_redirection_url: https://m.vpn.example.com`. Add
   `twof.auth.vpn.example.com` to the existing `one_factor` rule for `admins` and
   `vpn_users`; keep the default deny policy. For the shared account setup below,
   also allow `twofauth_shared` on the 2FAuth domain only.
3. Set `services.2fauth.environment.APP_URL` to
   `https://twof.auth.vpn.example.com`. Preserve the existing `APP_KEY` and data.
4. Configure the Dashboard link:

   ```yaml
   - DASHBOARD_SERVICE_11=2FAuth:443:2fauth:8000
   - DASHBOARD_SERVICE_URL_11=https://twof.auth.vpn.example.com
   - DASHBOARD_SERVICE_MODE_11=external
   - DASHBOARD_SERVICE_12=Authelia:443:authelia:9091
   - DASHBOARD_SERVICE_URL_12=https://auth.vpn.example.com
   - DASHBOARD_SERVICE_MODE_12=external
   ```

   `DASHBOARD_SERVICE_URL_N` overrides the external HTTPS link. Without it,
   Dashboard uses its current host and the service port. Internal Docker links
   retain their existing behavior.

   `DASHBOARD_SERVICE_MODE_N=external` renders a link opening in a new browser
   tab and creates no iframe. This mode always uses the external URL, including
   when Dashboard is accessed by its internal hostname. The default `iframe`
   mode keeps existing embedded tabs. Authelia and 2FAuth use external mode.

5. Build and distribute new HTTPS and Dashboard images before applying the
   configuration. For Swarm, publish both images under new tags and update the
   effective Compose image references: `docker stack deploy` does not build
   images. Copy the updated Authelia configuration to the node hosting Authelia,
   then deploy through the project's normal Swarm workflow and restart Authelia
   if its bind-mounted configuration change did not recreate its task.
6. Check certificates, login at `https://auth.vpn.example.com`, the redirect back to
   2FAuth, access to existing `m.vpn.example.com` services, the Dashboard link and
   ocserv connectivity. Old portal/2FAuth ports are removed, not redirected.

## Shared identity for a virtual host

Optional variables with the same index as `PROXY_VHOST_N` map an authenticated
Authelia group to one application account:

```yaml
- PROXY_VHOST_SHARED_GROUP_1=twofauth_shared
- PROXY_VHOST_SHARED_USER_1=chatgpt
```

Set both variables or leave both empty. Group names accept letters, digits,
underscores and hyphens. Account names additionally accept spaces, `@` and `.`.
The account name must match the existing 2FAuth `name` field.

The generated `route` removes untrusted `Remote-*` and `Remote_*` request headers,
calls Authelia, then matches a complete comma-separated group name. Members get
the configured `Remote-User`; their `Remote-Email` and `Remote-Name` are removed
so the shared account retains its own profile. Other authorized users keep their
personal identity. Other sites are unaffected. Authelia access rules still decide
who may access the site; group mapping never grants access on its own.

The local Swarm override enables `reverse-proxy-guard` for 2FAuth and connects
only Caddy and 2FAuth to `twofauth-auth` (`10.43.42.0/24`). 2FAuth leaves the
shared default network and trusts only the dedicated network's range. Confirm
the subnet does not overlap networks on deployment nodes. Caddy retains its
default network for access to Authelia and other services. 2FAuth has no published
ports; Docker administrators remain trusted because they can attach containers
to networks. See [Authelia setup](../../services-mine/authelia/README.md).

## Local generator checks

```sh
python -m unittest discover -s services/https/tests -v
```

The tests mount current scripts into the existing HTTPS image and run Caddy
validation with no container network, published ports or persistent data.
Set `HTTPS_TEST_IMAGE` to use a different image containing the same Caddy modules.

## Container lifecycle

Startup and liveness use the upstream Docktinel integration. Startup generates
and validates the Caddyfile before Caddy starts. The health endpoint is bound to
`127.0.0.1:2018/healthz`; it does not depend on Authelia or remote services.

A supervised job synchronizes ocserv, web and all `SNI_CERT_N` exports every
10 seconds. Certificate/key pairs are validated with the upstream certificate
cache. Failed reloads and interrupted publications are retried on the next run.
Self-signed fallback certificates are renewed when less than a day remains.
SNI routing, virtual hosts, shared identities and certificate-only pages remain
available with the existing environment variables.

The Compose image is `nmisha/antizapret-vpn-https:6.12.3-2`. Build and publish the
modified image before deployment; the registry tag alone does not include local
changes.
