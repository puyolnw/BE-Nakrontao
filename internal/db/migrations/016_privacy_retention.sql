-- The privacy text now says how long each kind of record is kept, matching rag.Purge, and no longer
-- mentions the questionnaire, which is switched off. Texts edited by the shrine's staff are left alone.
UPDATE site_settings SET value = jsonb_build_object(
    'th', replace(value->>'th', 'แบบสอบถามวิจัยไม่เก็บชื่อหรือข้อมูลติดต่อ แต่ข้อความที่พิมพ์เองอาจมีข้อมูลส่วนตัว จึงควรหลีกเลี่ยง',
        E'\n\nระยะเวลาเก็บข้อมูล\n\nคำถามและคำตอบของผู้ช่วย AI เก็บ 180 วัน\n\nสถิติการเปิดหน้า การเปิดแผนที่ และการเปิดเส้นทาง เก็บ 180 วัน โดยไม่เก็บ IP จริง ใช้เพียงรหัสที่เปลี่ยนทุกวัน\n\nภาษาที่เลือกเก็บไว้ในเครื่องของผู้ใช้เท่านั้น ลบได้ด้วยการล้างข้อมูลเว็บไซต์ในเบราว์เซอร์'),
    'zh', replace(value->>'zh', '问卷不收集姓名或联系方式，但自由填写的内容可能含有个人信息，请避免填写。',
        E'\n\n数据保存期限\n\nAI助手的提问与回答：保存180天。\n\n页面浏览、地图和路线的使用统计：保存180天。不保存真实IP地址，仅使用每天更换的代码。\n\n所选语言仅保存在您的设备上，清除浏览器中的网站数据即可删除。'),
    'en', replace(value->>'en', 'The survey does not collect names or contact details, but free-text comments may still contain personal information, so please avoid them.',
        E'\n\nHow long data is kept\n\nAI assistant questions and answers: 180 days.\n\nStatistics on page views, map use and route use: 180 days. Real IP addresses are not stored, only a code that changes every day.\n\nYour language choice stays on your own device. Clear this site''s data in your browser to remove it.'))
WHERE key = 'privacy';
