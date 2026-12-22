# Безопасный переход от Platform V18

Этот пакет не изменяет существующую V18. Не выполнять SQL DROP/ALTER по
старой БД. Сначала резервная копия, проверка её восстановления на отдельной
БД, затем проект миграции. Сохранить соответствия старых и новых идентификаторов.

## Что уже работает в V18

V18 использует accounts(role client/executor/admin), orders(client_id,
executor_id), work_shifts, work_teams/work_team_members, dispatch_offers,
worker_competencies, catalog_services, order_settlements, payout_requests,
support, notifications, chat, фотографии, сессии и реестр миграций.
Бригада до сих пор организационная; диспетчер назначает отдельных мастеров.
Новая схема меняет представление назначения и не совместима с текущими
SQL-запросами Go без изменений.

## Карта переноса

| V18 | Целевая схема |
|---|---|
| accounts | accounts + account_credentials; client_profiles/master_profiles или platform_roles на основании старой роли |
| sessions, account_tokens | переавторизация пользователей при cutover предпочтительнее; перенос только ещё допустимых токенов, если совместимы формат digest и сроки |
| work_teams, work_team_members, work_team_invites | organizations(kind independent_team), organization_members, teams, team_members, organization_invites; owner из owner_id |
| accounts(role executor), location, online | master_profiles, providers(kind solo), master_locations, master_availability |
| worker_competencies, account.skill | справочники competencies/master_competencies; не выдавать подтверждение без старого подтверждённого источника |
| catalog_services, commerce_settings | service_categories, services, provider_services, provider_tariffs, commission_rules; снимок комиссии в order_quotes |
| orders | orders + order_requirements; client_id, адрес, интервалы, длительность и статус |
| orders.executor_id, dispatch_offers | assignments с solo provider для прежнего мастера, assignment_workers, предложения; не превращать личные заказы в корпоративные только из-за членства |
| work_shifts / planned_start | work_shifts и resource_bookings после проверки пересечений и временных буферов |
| order_creation_requests / order_events | новые таблицы запросов и истории, ключи для дедупликации |
| dispatch_plans / признаки dispatch_offers | dispatch_runs/candidates, с указанием исходной версии алгоритма; не переносить просроченные черновики как действующие |
| order_settlements / payout_requests | фактически сохранённые снимки начислений и запросов выплат; старый демо-учёт не превращать в подтверждённые операции банка |
| order_reviews | order_reviews с соответствующим назначением |
| order_chat_messages | order_threads на конкретное назначение, thread_participants, chat_messages |
| order_photos (bytea) | загрузить в частное хранилище, сравнить SHA-256 и размер, затем order_attachments |
| support_tickets/messages, notifications | отображение идентификаторов и перенос авторов/участников |
| workspace_records для зон | provider_coverage_zones только при известных реальных полигонах; текстовые записи сохраняются отдельно до ручной проверки |
| auth_rate_windows, account_audit | новые auth_rate_windows и audit_log; устаревшие rate buckets можно не переносить |

### Что нельзя угадывать

Исторические orders могли не иметь client_id, окна, координат, суммы или
ценовой ревизии. Такие заказы не всегда проходят новые NOT NULL/CHECK.
Не подставлять произвольных клиентов, времени или цены. Выделить staging
с причинами несовместимости, восстановить данные из надёжного старого
источника, а неразрешимые записи сохранить в доступном только для чтения
историческом архиве. Сроки и суммы старых платежей не реконструировать
на основании предположений.

## Рекомендуемый порядок

1. Скопировать БД V18 на изолированный стенд. Снять число строк, суммы
   исторических расчётов, связи идентификаторов и контрольные выборки.
2. Создать целевую схему через SQL 01–04 в отдельной БД. Сохранить таблицу
   соответствий в staging. Если сохраняются прежние bigint ID, применять
   OVERRIDING SYSTEM VALUE и правильно настроить identity sequences.
3. Переносить справочники → аккаунты/организации → поставщиков → заказы и
   котировки → назначения и участников → финансы, отзывы, сообщения.
   Проблемы целостности и конфликты расписания записывать в отчёт, а не
   отключать CONSTRAINT, чтобы просто завершился импорт.
4. Реализовать Go repositories и DTO; адаптировать middleware и маршруты
   компаний/бригад. В Python заменить ключ кандидата executor_id на
   provider_id + допустимый набор master_id; оптимизация остаётся
   ответственна за совместимость и расписание фактических мастеров.
5. Проверить реальные PostgreSQL/PostGIS, интеграцию Vue, роль организации,
   изоляцию, переоткрытие и отмену заказа, конкурентные назначения, миграцию
   файлов/сумм. Сверить количества и финансовые агрегаты со старой БД.
6. В короткое окно обслуживания остановить запись в V18, выполнить финальный
   перенос и направить API на целевую БД. Не запускать одновременно
   две системы записи без отдельно спроектированного dual-write.
7. Сохранить старый том неизменным и подготовить план возврата на V18.
   Если после cutover были новые записи, простой откат на старый том
   их потеряет: сначала предусмотрите экспорт новых операций или
   согласованное окно отката без записи.

## Что реализовывать в приложении следующим

- Организации, membership и права кабинета.
- Поставщики, каталог и тарифы, актуальные зоны.
- Одно ядро назначения с provider_id, assignment_workers и resource_bookings.
- Перенос предложений/истории, интеграция Go ↔ Python.
- Кабинеты бригады/компании и управление сотрудниками.
- Заключительные нагрузочные и интеграционные проверки.

Не требуется переписывать весь стек. Требуется изменить модель и SQL
репозитории, сохранив привычные страницы и постепенный проверяемый переход.
