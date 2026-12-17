# 4PMSave

เว็บแอปส่วนตัวสำหรับติดตาม #hashtag หรือคำค้นบน TikTok และ Facebook ระบบจะ sync โพสต์วิดีโอและรูปที่เป็น public เก็บไว้ในฐานข้อมูลตามรอบเวลา ค้นและเรียงตามวันที่ได้ทันที แล้วบันทึกลงเครื่องพร้อมสถานะว่าชิ้นไหนโหลดแล้ว

แผนทั้งหมดดูใน [docs/plan.md](docs/plan.md)

## หลักการทำงาน

```
ติดตาม (#tag / คำค้น) ──scheduler / ปุ่ม Sync──▶ scraper ──▶ PostgreSQL ◀── หน้าค้นหา / คลัง
                                                (TikTok: Chrome บนเครื่อง, Facebook: Apify)
```

- ติดตามคำเดียวได้หลายแพลตฟอร์มพร้อมกัน (ค่าเริ่มต้น "ทั้งหมด") หน้าติดตามรวมเป็นแถวเดียวต่อคำค้น ปรับความถี่ เปิดปิด Sync หรือลบ จะทำกับทุกแพลตฟอร์มของคำนั้น
- หน้าค้นหาอ่านจากฐานข้อมูลเท่านั้น จึงตอบทันทีและไม่เสียเครดิต
- ถ้าค้นคำที่ยังไม่ได้ติดตาม จะมีปุ่ม "ติดตาม + sync ตอนนี้"
- Sync ทำทีละรายการ และเว้นช่วงแบบสุ่มเมื่อเป็นแพลตฟอร์มเดียวกัน เพื่อลดโอกาสโดนบล็อก รอบถัดไปจะสุ่มคลาดเคลื่อน ±10%
- Scheduler อยู่ในแอป ทำงานเฉพาะตอนแอปเปิดอยู่ และเมื่อเปิดแอปจะ sync รายการที่เลยเวลาไปแล้วทันที
- รูปปกถูกเก็บลงเครื่องตอน sync เพราะลิงก์ของแพลตฟอร์มหมดอายุ
- ป้าย "ใหม่" คือโพสต์ที่เจอครั้งแรกภายใน 24 ชม.

## ติดตั้งบน Mac

```sh
brew install go yt-dlp gallery-dl ffmpeg
brew install --cask docker google-chrome   # ถ้ายังไม่มี
cp .env.example .env   # แล้วตั้ง TIKTOK_ENABLED=true (ค่าเริ่มต้นปิดทุกแพลตฟอร์ม)
make run            # = docker compose up -d --wait แล้ว go run ./cmd/4pmsave
```

เปิด <http://127.0.0.1:8080> แล้วไปที่แท็บ **ติดตาม**

- **ฐานข้อมูล:** PostgreSQL 17 ผ่าน `docker-compose.yml` (เปิดเฉพาะ `127.0.0.1:5432`, ข้อมูลอยู่ใน volume `pgdata`) ส่วนตัวแอปรันบน Mac ตรงๆ เพราะต้องเปิด Chrome และใช้ IP บ้าน
- **ย้ายข้อมูลจาก v0.0.2 (SQLite):** `make import-sqlite` ครั้งเดียว รันซ้ำได้ไม่ซ้ำข้อมูล
- **TikTok (`TIKTOK_SOURCE=browser`, ค่าเริ่มต้น):** เปิด Chrome แบบซ่อนหน้าต่างแล้วอ่านข้อมูลจาก tiktok.com เอง ฟรีและไม่ต้องใช้ token
  - ต้องใช้ IP บ้าน ถ้ารันบน cloud จะโดนบล็อก
  - ถ้าเจอ captcha: ตั้ง `TIKTOK_BROWSER_HEADLESS=false` ใน `.env` รีสตาร์ทแอป แล้วกด Sync หน้าต่าง Chrome จะเปิดค้างรอให้แก้ captcha หรือ login ได้นานสุด 5 นาที แก้เสร็จระบบจะค้นต่อเอง ทำครั้งเดียวพอ เพราะ profile ที่ `~/.4pmsave/chrome-profile` จำไว้ จากนั้นกลับไปตั้งเป็น `true` ได้
  - `#hashtag` เสถียรกว่าคำค้น
  - ถ้ามี `APIFY_TOKEN` และ Chrome หาไม่เจอ จะลอง Apify ต่อ (ปิดด้วย `TIKTOK_FALLBACK_APIFY=false`)
- **เปิดปิด sync รายแพลตฟอร์ม:** `TIKTOK_ENABLED`, `FACEBOOK_ENABLED` และ `INSTAGRAM_ENABLED` ค่าเริ่มต้นเป็น `false` ทั้งคู่ ต้องตั้งเป็น `true` เองถึงจะ sync แก้ใน `.env` แล้วรีสตาร์ท แพลตฟอร์มที่ปิดจะไม่ sync และเพิ่มรายการติดตามใหม่ไม่ได้ แต่รายการเดิมกับโพสต์ที่เก็บไว้ยังค้นหาได้
- **ปิด Apify ทั้งหมด:** ตั้ง `APIFY_ENABLED=false` แล้วรีสตาร์ทแอป ระบบจะไม่เรียก Apify เลย
  - TikTok ใช้ Chrome อย่างเดียว ไม่มี fallback
  - Facebook จะไม่ sync และสร้างรายการติดตามใหม่ไม่ได้ แต่รายการเดิมยังอยู่ (รอไว้จนกว่าจะเปิดใหม่) และโพสต์ที่เก็บไว้ยังค้นหาได้
  - ใช้ร่วมกับ `TIKTOK_SOURCE=apify` ไม่ได้ แอปจะไม่ยอมเริ่ม
- **Facebook (ปิดอยู่โดยค่าเริ่มต้น เปิดด้วย `FACEBOOK_ENABLED=true`):** ใช้ Apify actor `scraper_one~facebook-posts-search` (ราว $2 ต่อ 1,000 โพสต์) ทุกรอบ sync เสียเครดิต จึงควรตั้ง "ครั้งละ" ให้น้อยและความถี่ให้ห่าง เปลี่ยน actor ได้ด้วย `APIFY_FACEBOOK_ACTOR` / `APIFY_FACEBOOK_INPUT`
- **ดาวน์โหลด:** วิดีโอใช้ `yt-dlp` โพสต์รูปโหลดจากลิงก์ตรง (หรือ `gallery-dl`) ไฟล์อยู่ที่ `~/Downloads/4PMSave/<platform>/` ถ้าดาวน์โหลดเริ่มพัง ลอง `brew upgrade yt-dlp gallery-dl`
- **ดาวน์โหลดอัตโนมัติ:** เปิดได้ทีละรายการติดตาม ทุกครั้งที่ sync แอปจะโหลดโพสต์ที่ตรงกฎให้เอง ระวังพื้นที่ดิสก์
  - กฎ: ประเภท (ทุกประเภท / เฉพาะวิดีโอ / เฉพาะรูป) และอายุโพสต์ (เช่น ไม่เกิน 7 วัน) โพสต์ที่ไม่มีวันที่จะถูกโหลดด้วย
  - ไฟล์ที่โหลดแล้วไม่โหลดซ้ำ ไฟล์ที่ล้มเหลวจะลองใหม่ใน sync รอบถัดไป (ได้ลิงก์ใหม่มาด้วย)
  - ประวัติ sync แสดงจำนวนที่โหลดเองในแต่ละรอบ

## Instagram (Graph API ทางการ)

ฟรีและไม่เสี่ยงโดนแบน แต่มีข้อจำกัดจาก Meta:
- ค้นได้เฉพาะ `#hashtag` คำเดียว และไม่เกิน 30 แท็กต่างกันต่อ 7 วัน ถ้าติดตามคำค้นแบบ "ทั้งหมด" ระบบจะข้าม Instagram ให้เอง
- ได้เฉพาะโพสต์ที่ลงใน 24 ชม.ล่าสุด จึงควรตั้งความถี่ไม่เกินทุก 12 ชม. ระบบจะสะสมโพสต์ลง DB ทุกรอบ
- จำนวนต่อรอบตั้งที่ "ครั้งละ N โพสต์" ของรายการติดตาม (1–500, แก้ในตารางได้) ระบบดึงทีละหน้า หน้าละ 50 โพสต์ ไม่เกิน `INSTAGRAM_MAX_PAGES` หน้า (ค่าเริ่มต้น 10) เพื่อไม่ชน rate limit ของ Meta (ราว 200 ครั้ง/ชม.)
- `INSTAGRAM_MEDIA=top` ใช้โพสต์ยอดนิยมของแท็กแทน (ไม่จำกัด 24 ชม.) ส่วน `both` ดึงทั้งสองแบบ แต่ละแบบได้สูงสุด N โพสต์ (ซ้ำกันนับครั้งเดียว)
- ไม่ได้ชื่อเจ้าของโพสต์ และวิดีโอที่ใช้เพลงติดลิขสิทธิ์หรือ Reel ที่ปิดการดาวน์โหลดจะไม่มีลิงก์ไฟล์ ระบบจะลองโหลดผ่าน `yt-dlp` แทน ซึ่งอาจไม่สำเร็จ
- Graph API ไม่ส่งภาพปกของวิดีโอมา แอปจึงใช้ `ffmpeg` ดึงเฟรมที่วินาทีที่ 1 มาเป็นภาพปกตอน sync (โพสต์ที่ sync ไปแล้วจะได้ภาพปกตอน sync รอบถัดไป ถ้าลิงก์วิดีโอยังไม่หมดอายุ) วิดีโอที่ไม่มีลิงก์ไฟล์จะขึ้นเป็นไอคอน ▶ แทนจอดำ
- ลิงก์ไฟล์จาก Meta หมดอายุได้ ถ้าอยากได้ไฟล์จริง ให้เปิด "ดาวน์โหลดอัตโนมัติ" ในรายการติดตาม

ตั้งค่าครั้งเดียว:
1. เปลี่ยนบัญชี Instagram เป็น **Business หรือ Creator** แล้วผูกกับเพจ Facebook
2. ที่ [developers.facebook.com](https://developers.facebook.com/apps) สร้าง app แล้วเพิ่ม product Instagram (แบบ Facebook Login)
3. ใน [Graph API Explorer](https://developers.facebook.com/tools/explorer/) เลือก app ของคุณ ขอสิทธิ์ `instagram_basic`, `pages_show_list` และ `pages_read_engagement` แล้วกด Generate Access Token จากนั้นแปลงเป็น long-lived token (อายุราว 60 วัน)
4. หา Instagram user id: เรียก `me/accounts?fields=instagram_business_account` ใน Explorer แล้วใช้ค่า `instagram_business_account.id`
5. ใส่ใน `.env`: `INSTAGRAM_ENABLED=true`, `INSTAGRAM_TOKEN=...`, `INSTAGRAM_USER_ID=...` แล้วรีสตาร์ท

### อายุ token

- แอปตรวจ token ตอนเปิดและทุก 6 ชม. (ผ่าน `debug_token`) ถ้าเหลือไม่ถึง `INSTAGRAM_TOKEN_WARN_DAYS` วัน (ค่าเริ่มต้น 7) หรือหมดแล้ว จะมีแถบเตือนด้านบนหน้าเว็บ ถ้า sync เจอ token ถูกปฏิเสธ แถบจะขึ้นทันที
- **ต่ออายุอัตโนมัติ:** ใส่ `INSTAGRAM_APP_ID` และ `INSTAGRAM_APP_SECRET` (App settings > Basic) เมื่อ token เหลือไม่ถึง 20 วัน แอปจะแลก token ใหม่ (`fb_exchange_token`) เก็บไว้ที่ `DATA_DIR/instagram-token.json` (สิทธิ์ 0600) โดยไม่แก้ `.env` ถ้าใส่ token ใหม่ใน `.env` เอง แอปจะใช้ตัวใน `.env`
- ข้อจำกัดของ Meta: ต่ออายุได้เฉพาะ token ที่ยังไม่หมด และ "สิทธิ์เข้าถึงข้อมูล" (data access) มีอายุ 90 วันนับจากที่ล็อกอินกด Generate token ต่ออายุอัตโนมัติไม่ได้ ใกล้ครบแอปจะเตือนให้สร้าง token ใหม่ใน Graph API Explorer

ถ้า sync แล้วเจอ error เรื่อง permission แปลว่า app ต้องได้สิทธิ์ "Instagram Public Content Access" ซึ่งเอกสาร Meta ระบุว่าต้องผ่าน App Review และยืนยันธุรกิจ ถ้า token หมดอายุ error จะบอกให้สร้างใหม่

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
internal/sources/     adapter: TikTok ผ่าน Chrome (chromedp) หรือ Apify, Facebook ผ่าน Apify, Instagram ผ่าน Graph API
internal/downloader/  job queue ที่เรียก yt-dlp / gallery-dl / โหลดรูปตรง
internal/legacy/      นำเข้าข้อมูลจาก SQLite ของ v0.0.2
internal/server/      JSON API และหน้าเว็บ (HTML/JS ที่ embed ไว้ใน binary)
```

## API

| Method | Path | หน้าที่ |
|---|---|---|
| GET | `/api/items?q=%23cat&platform=tiktok&watch=1&status=saved&new=1&sort=oldest` | ค้นจากฐานข้อมูล (บอกด้วยว่าคำนี้ติดตามอยู่หรือไม่) |
| | `&author=alice&from=2026-12-01&to=2026-12-31&label=3` | กรองผู้โพสต์ (ตรงตัว ไม่สนตัวพิมพ์), ช่วงวันที่โพสต์ (รวมวันสุดท้าย, เวลาเครื่อง), ป้าย (`label=none` = ยังไม่มีป้าย) |
| POST / DELETE | `/api/items/{id}/labels` (`{"name"}`), `/api/items/{id}/labels/{label}` | ติดป้าย (สร้างป้ายใหม่ให้ถ้ายังไม่มี) / เอาป้ายออก |
| GET / POST | `/api/labels` | ป้ายทั้งหมดพร้อมจำนวนคลิป / สร้างป้าย |
| PATCH / DELETE | `/api/labels/{id}` | เปลี่ยนชื่อ / ลบป้าย (คลิปและไฟล์ยังอยู่) |
| GET | `/api/authors?platform=&saved=1` | ชื่อผู้โพสต์สำหรับช่องกรอง |
| GET | `/api/items/{id}/thumb` | รูปปก (ไฟล์ในเครื่อง หรือ redirect ไปลิงก์เดิม) |
| POST | `/api/items/{id}/save` | สั่งบันทึกลงเครื่อง |
| GET | `/api/saves/{id}` | สถานะการบันทึก |
| GET | `/api/saves/{id}/files`, `/files/{n}` | ไฟล์ที่ดาวน์โหลดแล้ว (เฉพาะใน DOWNLOAD_DIR) |
| GET / POST | `/api/watches` | รายการติดตาม / เพิ่ม (`{"platforms":[] = ทุกแพลตฟอร์ม,"query","interval_minutes","max_items","auto_download","auto_media":"all\|video\|image","auto_max_age_days":0 = ไม่จำกัด,"sync_now"}`) |
| PATCH / DELETE | `/api/watches/{id}` | แก้ความถี่ จำนวน เปิดปิด / เลิกติดตาม (โพสต์ที่เก็บแล้วยังอยู่) |
| POST | `/api/watches/{id}/sync` | sync ตอนนี้ |
| GET | `/api/watches/{id}/runs` | ประวัติ sync 20 รอบล่าสุด |

## Roadmap

1. ~~ค้นหา TikTok และบันทึกลงเครื่อง~~
2. ~~Facebook (Apify)~~
3. ~~TikTok ไม่ต้องพึ่ง Apify~~
4. ~~ติดตาม + sync ตามเวลา + PostgreSQL~~
5. Google Drive (Google OAuth, scope `drive.file`)
6. ~~Instagram (Graph API)~~
7. Threads (API ทางการ), X
8. Login + ขึ้น cloud

## พัฒนา

```sh
make test   # เปิด Postgres ผ่าน docker แล้วรัน go test ./... (ไม่มี TEST_DATABASE_URL จะข้าม test ที่ใช้ DB)
```
