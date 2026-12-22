# V47 — проверка готовности локальной установки

Цель этой итерации — довести исходную платформу для частных клиентов,
мастеров, бригад и компаний до приёмки. Новые корпоративные сценарии
внутренних заказов и B2B SaaS не добавляются. API, алгоритмы подбора
и PostgreSQL сохраняются без изменений относительно V46.

## Диагностика запущенного проекта

Из каталога, содержащего docker-compose.yml:

```powershell
docker compose -p platform-v47 up --build -d --wait --wait-timeout 180
docker compose -p platform-v47 ps -a
python scripts/check_local_install.py --project platform-v47
```

Команда диагностики использует Python 3.10+ без сторонних библиотек.
Укажите фактическое имя проекта из `docker compose ls`, если оно другое.
Она не запускает и не останавливает контейнеры, не меняет заявки,
не авторизуется, не выводит пароль и не считывает закрытые данные.

Проверки:

- Наличие и состояние db, redis, optimizer, worker, api, frontend,
  gateway, mailpit. Для сервисов с обязательным healthcheck требуется
  состояние healthy у каждой видимой реплики. Остановленный либо
  отсутствующий worker считается ошибкой, даже если главная страница
  открывается.
- Единственный опубликованный loopback-порт gateway из Compose.
  Проверка запрещает публикацию gateway на всех интерфейсах.
- Реальный HTML, JS и CSS production сборки через Nginx (в том числе
  обнаружение HTML-ответа вместо JS).
- /api/v1/health/live и /api/v1/health, демонстрационный режим, ответ
  401 на анонимный GET /me, JSON публичного каталога. API-ответы должны
  иметь no-store. Пустой каталог показывается как диагностическая
  информация, не как ошибка транспорта.
- При любой ошибке код завершения 1, при прохождении всех проверок 0.
  В режиме `--json` выводится машиночитаемый отчёт без данных заказов.
  Для проверки только HTTP существует `--base-url http://127.0.0.1:8080`
  (не подтверждает состояние worker и контейнеров).
- Для HTTPS/private deployment используется отдельный уже существующий
  `scripts/check_private_gateway.py`. V47-проверка ориентирована на
  локальный demo Compose, не на production.

Если worker не запущен или unhealthy, посмотрите его журнал:

```powershell
docker compose -p platform-v47 logs --tail 100 worker
docker compose -p platform-v47 logs --tail 100 optimizer redis
```

Если frontend или gateway не проходит проверку:

```powershell
docker compose -p platform-v47 logs --tail 100 gateway frontend api
```

Не запускайте `down -v` для решения обычной проблемы с контейнерами:
такая команда удаляет тома с данными.

## Исправление карточки заказа

Разделены клиентское предпочтение (`provider_preference`) и
фактически выбранный поставщик (`provider_kind`, `provider_name`).
Например, при предпочтении «Любой подходящий поставщик» и назначении
компании заказ теперь показывает «Мастер от компании» как тип
назначенного исполнителя, а её наименование — отдельно. Для заявки,
возвращённой в подбор, прежняя компания не отображается. Существующий
backend уже хранит и возвращает эти поля; изменений базы не требуется.
Для исторической записи без типа поставщика, но с именем мастера
добавлено честное состояние «Не указан».

Для предложения исполнителю текст срока ответа различается для мастера
и заказчика/администратора.

## Результаты текущей проверки

| Проверка | Результат |
|---|---|
| TypeScript + Vite | PASS |
| Vue component-smoke | PASS, 14 групп |
| Python unittest | PASS, 53 теста |
| Новые диагностические unit/integration тесты | PASS, 11 тестов |
| Диагностика реальных build-файлов Vite через локальный тестовый HTTP сервер, API имитирован | PASS, 6 проверок |
| CLI в среде без Docker | PASS, отказ с ненулевым кодом и понятной причиной |
| Полная приёмка Docker V47 | Не выполнена: Docker Engine отсутствует |

Python-тесты включают обработку разных форматов Compose JSON, отсутствующего
worker, нездоровой реплики, небезопасного порта, HTML вместо JS,
неисправной БД, нарушения изоляции анонимного запроса и HTTP redirect.
В тестах HTTP используется loopback fixture, а не работающая пользовательская
БД. Реальная сквозная приёмка backend V45 и браузерные тесты V46 описаны
в V45_ACCEPTANCE.md и V46_UI_ACCEPTANCE.md; в V47 они не повторены.
Новый diagnostic HTTP check подключён к core-api release suite, но сам
Docker suite и GitHub Actions ещё не исполнялись в текущей среде.

## Итоговая проверка без риска для существующих данных

После проверки обычного запуска на Windows полная автоматическая приёмка
выполняется на отдельных одноразовых Compose проектах:

```powershell
python -m pip install playwright
python -m playwright install chromium
python scripts/compose_release.py dependencies core-api --backup-roundtrip
python scripts/compose_release.py pages lifecycle interaction crew-browser media-browser
python scripts/compose_release.py recovery-browser session-binding organizations-browser providers-browser
python scripts/compose_release.py accounts security chat-api media
python scripts/compose_release.py providers mixed-schedule crew schedule-health routes gaps organizations crew-finance forecast
```

Эта команда создаёт собственные новые базы и удаляет только свои ресурсы.
Не запускайте отдельные smoke-скрипты против рабочей БД.

## Обновление с V46

Если нужно сохранить данные, используйте прежнее имя Compose-проекта,
настройки .env и соответствующие профили. Сделайте резервную копию по
V45_ACCEPTANCE.md, остановите старый проект без удаления томов,
распакуйте новую версию в новую папку и запустите её с прежним именем.
Новая схема БД не создаётся. Для отдельной чистой демонстрации используйте
новое имя platform-v47.

Карты Яндекса, промышленная платёжная интеграция, фактическое обучение
на истории заказов и production-развёртывание остаются отдельными этапами.
