-- Opening hours, fees and contacts were single Thai strings, so Chinese and English pages showed Thai.
-- They become translated fields like every other text; the Thai wording is kept as it was.
ALTER TABLE places
    ALTER COLUMN open_hours DROP DEFAULT, ALTER COLUMN fee DROP DEFAULT, ALTER COLUMN contact DROP DEFAULT;
ALTER TABLE places
    ALTER COLUMN open_hours TYPE jsonb USING jsonb_build_object('th', open_hours),
    ALTER COLUMN fee TYPE jsonb USING jsonb_build_object('th', fee),
    ALTER COLUMN contact TYPE jsonb USING jsonb_build_object('th', contact);
ALTER TABLE places
    ALTER COLUMN open_hours SET DEFAULT '{}', ALTER COLUMN fee SET DEFAULT '{}', ALTER COLUMN contact SET DEFAULT '{}';

ALTER TABLE events ALTER COLUMN contact DROP DEFAULT;
ALTER TABLE events ALTER COLUMN contact TYPE jsonb USING jsonb_build_object('th', contact);
ALTER TABLE events ALTER COLUMN contact SET DEFAULT '{}';

ALTER TABLE shops ALTER COLUMN contact DROP DEFAULT;
ALTER TABLE shops ALTER COLUMN contact TYPE jsonb USING jsonb_build_object('th', contact);
ALTER TABLE shops ALTER COLUMN contact SET DEFAULT '{}';

-- Translations of the wording in use today. Names of people are romanised, not translated.
CREATE TEMP TABLE detail_words (th text PRIMARY KEY, zh text NOT NULL, en text NOT NULL) ON COMMIT DROP;
INSERT INTO detail_words VALUES
    ('ตลอดวัน', '全天', 'All day'),
    ('รอการตรวจสอบ', '待核实', 'To be confirmed'),
    ('ช่วงจัดงานตลาดวัฒนธรรมและเทศกาลประจำปี', '文化市集及年度节庆期间', 'During the culture market and the annual festival'),
    ('เข้าชมฟรี', '免费参观', 'Free entry'),
    ('ติดต่อสอบถาม / จำหน่ายในงานตลาดวัฒนธรรม', '请咨询 / 文化市集期间有售', 'Please enquire / sold at the culture market'),
    ('คณะกรรมการศาลเจ้าพ่อศรีนครเตา บ้านเมืองเตา', '孟涛村西那空涛神祠委员会', 'Chao Pho Si Nakhon Tao Shrine Committee, Ban Mueang Tao'),
    ('จ้ำและคณะกรรมการศาลเจ้าพ่อศรีนครเตา', 'Cham（大祭司）与西那空涛神祠委员会', 'The Cham (ritual leader) and the Chao Pho Si Nakhon Tao Shrine Committee'),
    ('เครือข่ายผู้ประกอบการวัฒนธรรมบ้านเมืองเตา', '孟涛村文化创业者网络', 'Ban Mueang Tao Cultural Entrepreneurs Network'),
    ('ติดต่อเครือข่ายผู้ประกอบการวัฒนธรรมบ้านเมืองเตา', '请联系孟涛村文化创业者网络', 'Contact the Ban Mueang Tao Cultural Entrepreneurs Network'),
    ('นางแหวน ประทุมทอง (ผู้ดูแลพิธีกรรม)', 'Waen Prathumthong（仪式负责人）', 'Waen Prathumthong (ritual keeper)'),
    ('นางแหวน ประทุมทอง', 'Waen Prathumthong', 'Waen Prathumthong'),
    ('จ้ำโน่ นายสุรเดช บุราณรมย์', 'Cham No（大祭司）Suradet Buranrom', 'Cham No (ritual leader), Suradet Buranrom'),
    ('นางสว่าง วงค์สมศักดิ์', 'Sawang Wongsomsak', 'Sawang Wongsomsak'),
    ('นางแต๋ว ไชยสงคราม', 'Taew Chaiyasongkhram', 'Taew Chaiyasongkhram'),
    ('นางละเอียด ภาบับภา', 'Laiat Phabappha', 'Laiat Phabappha'),
    ('นางสาวปริศนา อุปสร', 'Pritsana Uppasorn', 'Pritsana Uppasorn'),
    ('นางอุ่น จันทร์เหลือง', 'Un Chanlueang', 'Un Chanlueang'),
    ('นางกอง หลักด่าน', 'Kong Lakdan', 'Kong Lakdan'),
    ('นางบุญมา บุราณรมย์', 'Boonma Buranrom', 'Boonma Buranrom');

UPDATE places p SET open_hours = p.open_hours || jsonb_build_object('zh', w.zh, 'en', w.en) FROM detail_words w WHERE w.th = btrim(p.open_hours->>'th');
UPDATE places p SET fee = p.fee || jsonb_build_object('zh', w.zh, 'en', w.en) FROM detail_words w WHERE w.th = btrim(p.fee->>'th');
UPDATE places p SET contact = p.contact || jsonb_build_object('zh', w.zh, 'en', w.en) FROM detail_words w WHERE w.th = btrim(p.contact->>'th');
UPDATE events e SET contact = e.contact || jsonb_build_object('zh', w.zh, 'en', w.en) FROM detail_words w WHERE w.th = btrim(e.contact->>'th');
UPDATE shops s SET contact = s.contact || jsonb_build_object('zh', w.zh, 'en', w.en) FROM detail_words w WHERE w.th = btrim(s.contact->>'th');
-- Clock times read the same in every language.
UPDATE places SET open_hours = open_hours || jsonb_build_object('zh', open_hours->>'th', 'en', open_hours->>'th')
WHERE open_hours->>'th' ~ '^[0-9:. –-]+$';

-- The hours of each seller, inside the sellers list.
UPDATE shops s SET sellers = (
    SELECT jsonb_agg(x.v || jsonb_build_object('hours',
        jsonb_build_object('th', coalesce(x.v->>'hours', ''))
        || CASE WHEN w.th IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('zh', w.zh, 'en', w.en) END) ORDER BY x.n)
    FROM jsonb_array_elements(s.sellers) WITH ORDINALITY AS x(v, n)
    LEFT JOIN detail_words w ON w.th = btrim(x.v->>'hours'))
WHERE jsonb_array_length(s.sellers) > 0;
