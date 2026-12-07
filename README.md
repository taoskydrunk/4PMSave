# 4PMSave

เว็บแอปส่วนตัวสำหรับติดตาม #hashtag หรือคำค้นบน TikTok และ Facebook ระบบจะ sync โพสต์วิดีโอและรูปที่เป็น public เก็บไว้ในฐานข้อมูลตามรอบเวลา ค้นและเรียงตามวันที่ได้ทันที แล้วบันทึกลงเครื่องพร้อมสถานะว่าชิ้นไหนโหลดแล้ว

แผนทั้งหมดดูใน [docs/plan.md](docs/plan.md)

## หลักการทำงาน

```
ติดตาม (#tag / คำค้น) ──scheduler / ปุ่ม Sync──▶ scraper ──▶ PostgreSQL ◀── หน้าค้นหา / คลัง
                                                (TikTok, Facebook: Chrome บนเครื่อง / Apify เป็นตัวสำรอง)
```

- หน้าค้นหาอ่านจากฐานข้อมูลเท่านั้น จึงตอบทันทีและไม่เสียเครดิต
- ถ้าค้นคำที่ยังไม่ได้ติดตาม จะมีปุ่ม "ติดตาม + sync ตอนนี้"
- Sync ทำทีละรายการ และเว้นช่วงแบบสุ่มเมื่อเป็นแพลตฟอร์มเดียวกัน เพื่อลดโอกาสโดนบล็อก รอบถัดไปจะสุ่มคลาดเคลื่อน ±10%
- Scheduler อยู่ในแอป ทำงานเฉพาะตอนแอปเปิดอยู่ และเมื่อเปิดแอปจะ sync รายการที่เลยเวลาไปแล้วทันที
- รูปปกถูกเก็บลงเครื่องตอน sync เพราะลิงก์ของแพลตฟอร์มหมดอายุ
- ป้าย "ใหม่" คือโพสต์ที่เจอครั้งแรกภายใน 24 ชม.

## ติดตั้งบน Mac

```sh
brew install go yt-dlp gallery-dl
brew install --cask docker google-chrome   # ถ้ายังไม่มี
cp .env.example .env
make run            # = docker compose up -d --wait แล้ว go run ./cmd/4pmsave
```

เปิด <http://127.0.0.1:8080> แล้วไปที่แท็บ **ติดตาม**

- **ฐานข้อมูล:** PostgreSQL 17 ผ่าน `docker-compose.yml` (เปิดเฉพาะ `127.0.0.1:5432`, ข้อมูลอยู่ใน volume `pgdata`) ส่วนตัวแอปรันบน Mac ตรงๆ เพราะต้องเปิด Chrome และใช้ IP บ้าน
- **ย้ายข้อมูลจาก v0.0.2 (SQLite):** `make import-sqlite` ครั้งเดียว รันซ้ำได้ไม่ซ้ำข้อมูล
- **TikTok (`TIKTOK_SOURCE=browser`, ค่าเริ่มต้น):** เปิด Chrome แบบซ่อนหน้าต่างแล้วอ่านข้อมูลจาก tiktok.com เอง ฟรีและไม่ต้องใช้ token
  - ต้องใช้ IP บ้าน ถ้ารันบน cloud จะโดนบล็อก
  - ถ้าเจอ captcha: ตั้ง `BROWSER_HEADLESS=false` ใน `.env` รีสตาร์ทแอป แล้วกด Sync หน้าต่าง Chrome จะเปิดค้างรอให้แก้ captcha หรือ login ได้นานสุด 5 นาที แก้เสร็จระบบจะค้นต่อเอง ทำครั้งเดียวพอ เพราะ profile ที่ `~/.4pmsave/chrome-profile` จำไว้ จากนั้นกลับไปตั้งเป็น `true` ได้
  - `#hashtag` เสถียรกว่าคำค้น
  - ถ้ามี `APIFY_TOKEN` และ Chrome หาไม่เจอ จะลอง Apify ต่อ (ปิดด้วย `TIKTOK_FALLBACK_APIFY=false`)
- **Facebook (`FACEBOOK_SOURCE=browser`, ค่าเริ่มต้น):** ค้นหน้า "โพสต์ล่าสุด" ของ Facebook ผ่าน Chrome ตัวเดียวกับ TikTok ฟรี
  - **ต้อง login ครั้งแรก:** ตั้ง `BROWSER_HEADLESS=false` รีสตาร์ท กด Sync ของ Facebook แล้ว login ในหน้าต่าง Chrome (รอได้ 5 นาที) จากนั้นกลับไปตั้ง `true`
  - **ใช้บัญชีรอง:** Facebook อาจล็อกบัญชีที่ดูเหมือนบอท ตั้ง sync ให้ห่าง (12 ชม.ขึ้นไป) และจำนวนต่อรอบน้อย
  - เก็บเฉพาะโพสต์ที่มีวิดีโอหรือรูป ถ้าเจอ 0 โพสต์ทั้งที่ login แล้ว แอปจะเก็บข้อมูลดิบไว้ที่ `~/.4pmsave/debug/` เพื่อดูว่า Facebook เปลี่ยนรูปแบบอะไร (ข้อมูลอาจมีชื่อบัญชีของคุณ ตรวจก่อนส่งให้ใคร)
  - ถ้า Chrome พังและมี `APIFY_TOKEN` จะลอง Apify actor `scraper_one~facebook-posts-search` ต่อ (ราว $2 ต่อ 1,000 โพสต์, ปิดด้วย `FACEBOOK_FALLBACK_APIFY=false`) หรือใช้ Apify ตรงๆ ด้วย `FACEBOOK_SOURCE=apify`
- **ปิด Apify ทั้งหมด:** ตั้ง `APIFY_ENABLED=false` แล้วรีสตาร์ท ระบบจะใช้ Chrome อย่างเดียว ไม่มี fallback (ใช้ร่วมกับ `*_SOURCE=apify` ไม่ได้ แอปจะไม่ยอมเริ่ม)
- **ดาวน์โหลด:** วิดีโอใช้ `yt-dlp` โพสต์รูปโหลดจากลิงก์ตรง (หรือ `gallery-dl`) ไฟล์อยู่ที่ `~/Downloads/4PMSave/<platform>/` ถ้าดาวน์โหลดเริ่มพัง ลอง `brew upgrade yt-dlp gallery-dl`
- **ดาวน์โหลดอัตโนมัติ:** เปิดได้ทีละรายการติดตาม ระวังพื้นที่ดิสก์

## ข้อควรรู้

- **ยังไม่มีระบบ login** แอปจึงผูกไว้ที่ `127.0.0.1` เท่านั้น อย่าเปลี่ยน `ADDR` เป็น `0.0.0.0`
- การ scrape ผิด ToS ของแพลตฟอร์ม ใช้ส่วนตัวเท่านั้น และเคารพลิขสิทธิ์เจ้าของผลงาน
- ยิ่ง sync ถี่ ยิ่งเสี่ยงโดน captcha หรือบล็อก ค่าเริ่มต้นคือทุก 6 ชม. ขั้นต่ำ 15 นาที

## โครงสร้าง

```
cmd/4pmsave/          main: HTTP server, scheduler, download workers, import-sqlite
internal/config/      อ่าน .env และ environment
internal/db/          PostgreSQL: migrations (embed), items, watches, sync runs, saves
internal/db/dbtest/   ให้แต่ละ test มี schema ของตัวเอง
internal/watch/       Syncer: scheduler + sync ทีละรายการ + เก็บรูปปก + auto download
internal/sources/     adapter: TikTok / Facebook ผ่าน Chrome (chromedp, browser.go) หรือ Apify
internal/downloader/  job queue ที่เรียก yt-dlp / gallery-dl / โหลดรูปตรง
internal/legacy/      นำเข้าข้อมูลจาก SQLite ของ v0.0.2
internal/server/      JSON API และหน้าเว็บ (HTML/JS ที่ embed ไว้ใน binary)
```

## API

| Method | Path | หน้าที่ |
|---|---|---|
| GET | `/api/items?q=%23cat&platform=tiktok&watch=1&status=saved&new=1&sort=oldest` | ค้นจากฐานข้อมูล (บอกด้วยว่าคำนี้ติดตามอยู่หรือไม่) |
| GET | `/api/items/{id}/thumb` | รูปปก (ไฟล์ในเครื่อง หรือ redirect ไปลิงก์เดิม) |
| POST | `/api/items/{id}/save` | สั่งบันทึกลงเครื่อง |
| GET | `/api/saves/{id}` | สถานะการบันทึก |
| GET | `/api/saves/{id}/files`, `/files/{n}` | ไฟล์ที่ดาวน์โหลดแล้ว (เฉพาะใน DOWNLOAD_DIR) |
| GET / POST | `/api/watches` | รายการติดตาม / เพิ่ม (`{"platform","query","interval_minutes","max_items","auto_download","sync_now"}`) |
| PATCH / DELETE | `/api/watches/{id}` | แก้ความถี่ จำนวน เปิดปิด / เลิกติดตาม (โพสต์ที่เก็บแล้วยังอยู่) |
| POST | `/api/watches/{id}/sync` | sync ตอนนี้ |
| GET | `/api/watches/{id}/runs` | ประวัติ sync 20 รอบล่าสุด |

## Roadmap

1. ~~ค้นหา TikTok และบันทึกลงเครื่อง~~
2. ~~Facebook (Apify → Chrome)~~
3. ~~TikTok ไม่ต้องพึ่ง Apify~~
4. ~~ติดตาม + sync ตามเวลา + PostgreSQL~~
5. Google Drive (Google OAuth, scope `drive.file`)
6. Threads / Instagram (API ทางการ), X
7. Login + ขึ้น cloud

## พัฒนา

```sh
make test   # เปิด Postgres ผ่าน docker แล้วรัน go test ./... (ไม่มี TEST_DATABASE_URL จะข้าม test ที่ใช้ DB)
```
