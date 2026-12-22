-- Optional reference catalog from V18 vocabulary, no accounts or prices.
BEGIN;
SET LOCAL search_path=marketplace,public;
INSERT INTO service_categories(code,name) VALUES
 ('general','Бытовые работы'),('plumbing','Сантехника'),
 ('electrical','Электрика'),('cleaning','Уборка')
ON CONFLICT(code) DO NOTHING;
INSERT INTO services(category_id,code,name,default_duration_minutes)
SELECT c.id,v.code,v.name,v.duration FROM (VALUES
 ('general','furniture_assembly','Сборка мебели',60),
 ('general','minor_repair','Мелкий бытовой ремонт',60),
 ('plumbing','leak_repair','Устранение протечки',60),
 ('plumbing','drain_clean','Прочистка слива',60),
 ('electrical','socket_repair','Ремонт розетки',60),
 ('electrical','lighting_install','Монтаж освещения',60),
 ('cleaning','apartment_clean','Уборка помещения',120),
 ('cleaning','deep_clean','Генеральная уборка',180)
) v(category,code,name,duration) JOIN service_categories c ON c.code=v.category
ON CONFLICT(code) DO NOTHING;
INSERT INTO competencies(category_id,code,name)
SELECT c.id,v.code,v.name FROM (VALUES
 ('general','assembly','Сборка мебели'),('general','mounting','Монтаж'),
 ('general','minor_repair','Мелкий ремонт'),('plumbing','leaks','Протечки'),
 ('plumbing','drain','Сливы'),('plumbing','fixtures','Сантехническое оборудование'),
 ('electrical','outlets','Розетки'),('electrical','lighting','Освещение'),
 ('electrical','wiring','Проводка'),('cleaning','kitchen_clean','Уборка кухни'),
 ('cleaning','bathroom_clean','Уборка санузла'),('cleaning','deep_clean','Генеральная уборка')
) v(category,code,name) JOIN service_categories c ON c.code=v.category
ON CONFLICT(code) DO NOTHING;
INSERT INTO service_competencies(service_id,competency_id)
SELECT s.id,c.id FROM (VALUES
 ('furniture_assembly','assembly'),('minor_repair','minor_repair'),('leak_repair','leaks'),
 ('drain_clean','drain'),('socket_repair','outlets'),('lighting_install','lighting'),
 ('apartment_clean','kitchen_clean'),('apartment_clean','bathroom_clean'),('deep_clean','deep_clean')
) v(service_code,competency_code) JOIN services s ON s.code=v.service_code JOIN competencies c ON c.code=v.competency_code
ON CONFLICT DO NOTHING;
COMMIT;
