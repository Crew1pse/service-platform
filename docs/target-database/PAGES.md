# БД по разделам сайта

Сопоставление с 37 маршрутами V18 и планируемыми кабинетами.
Это **проект целевой схемы**, а не утверждение, что V18 уже использует её.

## Клиент — 7 разделов

| Раздел | Основные таблицы |
|---|---|
| Главная | orders, order_events, order_quotes, notifications |
| Каталог услуг | service_categories, services, provider_services, provider_tariffs, provider_regions, order_reviews |
| Оформление заказа | orders, client_addresses, order_requirements, order_quotes, order_creation_requests, dispatch_jobs, outbox_events |
| Мои заказы | orders, assignments, assignment_workers, order_events, order_attachments, order_threads, order_reviews |
| Профиль | accounts, client_profiles, client_addresses, account_credentials, sessions |
| Поддержка | support_tickets, ticket_participants, support_messages |
| Уведомления | notifications |

## Мастер — 10 разделов

| Раздел | Основные таблицы |
|---|---|
| Доступные заявки | dispatch_offers, providers, orders (ограниченная проекция) |
| Активные заказы | assignments, assignment_workers, resource_bookings, order_events, work_progress_reports, order_threads, chat_messages |
| Расписание | work_shifts, resource_bookings |
| Доходы | order_settlements, ledger_accounts, ledger_transfers (для solo; внутренний учёт зарплаты отдельно) |
| История заказов | assignment_workers, assignments, orders, order_reviews |
| Выплаты | payout_requests, ledger_accounts, ledger_transfers (самостоятельный исполнитель) |
| Бригада | organizations, organization_members, teams, team_members, organization_invites |
| Поддержка | support_tickets, support_messages, ticket_participants |
| Уведомления | notifications |
| Профиль | accounts, master_profiles, master_competencies, master_locations, master_availability, provider_services |

## Администратор платформы — 20 разделов

| Раздел | Основные таблицы |
|---|---|
| Диспетчерская | orders, dispatch_jobs, dispatch_runs, dispatch_offers, assignments, assignment_workers |
| Планировщик | work_shifts, resource_bookings, assignments |
| Живая карта | regions, master_locations, master_availability, orders, provider_coverage_zones |
| Аналитика | orders, order_events, assignments, order_settlements, dispatch_runs |
| Исполнители | master_profiles, master_competencies, providers, organizations, teams |
| Услуги | service_categories, services, competencies, service_competencies |
| Алгоритмы | matching_models, dispatch_runs, dispatch_candidates |
| Журнал решений | dispatch_runs, dispatch_candidates, dispatch_offers, audit_log |
| Эксперимент | dispatch_runs, dispatch_candidates (без автоматического применения экспериментального результата) |
| Обращения и споры | support_tickets, ticket_participants, support_messages |
| Уведомления | notifications |
| Зоны покрытия | regions, provider_regions, provider_coverage_zones |
| Тарифы | provider_tariffs, provider_services |
| Цена по описанию | services, service_competencies, provider_tariffs, order_quotes (только при создании фактической котировки) |
| Комиссии | commission_rules, order_quotes, order_settlements |
| Финансовый учёт | payments, payment_events, refunds, order_settlements, ledger_accounts, ledger_transfers |
| Выплаты | payout_requests, ledger_accounts, ledger_transfers |
| Роли и доступ | accounts, platform_roles, organization_members, account_tokens, audit_log |
| Профиль | accounts, account_credentials, sessions |
| Интеграции | live health сервисов, outbox_events и dispatch_jobs для диагностики; состояние внешних сервисов не подменять статической записью |

## Планируемый кабинет самостоятельной бригады

| Раздел | Таблицы |
|---|---|
| Профиль, область работы | organizations, teams, providers, provider_regions, provider_coverage_zones |
| Состав и приглашения | organization_members, team_members, organization_invites, master_profiles |
| Услуги и тарифы | provider_services, provider_tariffs, services, service_competencies |
| Заказы и распределение внутри бригады | dispatch_offers, assignments, assignment_workers, resource_bookings |
| Расписание | work_shifts, resource_bookings |
| Отзывы и показатели | order_reviews, orders, assignments |
| Доходы и выплаты | order_settlements, payout_requests, ledger_accounts, ledger_transfers |

## Планируемый кабинет компании

| Раздел | Таблицы |
|---|---|
| Главная компании | organizations, providers, orders через assignments, dispatch_offers, order_settlements |
| Сотрудники / права | organization_members, organization_invites, master_profiles, master_competencies |
| Управление бригадами | teams, team_members, providers |
| Диспетчерская компании | dispatch_offers, assignments, assignment_workers, resource_bookings, orders |
| График по сотрудникам | work_shifts, resource_bookings |
| Услуги, тарифы, покрытие | provider_services, provider_tariffs, provider_regions, provider_coverage_zones |
| Отчёты | assignments, order_events, order_reviews, order_settlements, dispatch_runs |
| Финансы (владелец/бухгалтер) | order_settlements, payout_requests, ledger_accounts, ledger_transfers |
| Поддержка / уведомления | support_tickets, ticket_participants, support_messages, notifications |
| Настройки и аудит | organizations, organization_members, audit_log |

Публичная витрина читает только активные каталог и публичные данные
providers, агрегированные отзывы. Контакты, рабочие координаты, адрес
конкретного заказа, переписка и внутренние финансовые сведения не входят
в публичные ответы. Для ожидающего предложения возвращать минимум
необходимых данных (район, категория, окно, примерная стоимость).
