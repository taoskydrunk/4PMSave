# Project Plan: 4PMSave

ค้นหาวิดีโอ, reel และรูปที่เป็น public จากโซเชียลด้วยคำค้นหรือ hashtag เรียงตามวันที่ แล้วบันทึกไป Google Drive หรือลงเครื่อง พร้อมแสดงว่าชิ้นไหนดาวน์โหลดไปแล้ว

## ⚠️ ข้อจำกัดหลัก (ตรวจเมื่อ ธ.ค. 2026)

| แพลตฟอร์ม | ค้นหา hashtag ผ่าน API ทางการ | ข้อจำกัด |
|---|---|---|
| Instagram | ✅ Hashtag Search (Graph API) | ต้องเป็นบัญชี Business/Creator, ค้นได้ไม่เกิน 30 hashtag ต่อ 7 วัน, recent_media ได้เฉพาะ 24 ชม. ล่าสุด |
| Threads | ✅ Keyword & Topic Tag Search | ต้องผ่าน app review เพื่อขอ permission ค้นหาโพสต์ของคนอื่น |
| X (Twitter) | ✅ Search recent | คิดเงินตามการใช้ (pay-per-use), ค้นย้อนหลังได้ 7 วัน |
| TikTok | ❌ | Research API ให้เฉพาะงานวิจัยหรือนักวิชาการ ห้ามใช้เชิงพาณิชย์ |
| Facebook | ❌ | ไม่มี API สำหรับค้นโพสต์ public (CrowdTangle ปิดไปแล้ว) |

- ส่วนที่ไม่มี API ทางการต้องพึ่ง scraper ภายนอก เช่น Apify (เสียเงินตามจำนวนผลลัพธ์) ซึ่งผิด ToS ของแพลตฟอร์ม และพังได้ทุกเมื่อ
- **ลิขสิทธิ์:** การดาวน์โหลดคอนเทนต์ของคนอื่นควรจำกัดไว้ใช้ส่วนตัว ถ้าเปิดให้คนทั่วไปใช้ จะมีความเสี่ยงทั้งเรื่อง DMCA และการโดนแบน API key
- **Google OAuth:** ใช้ scope `drive.file` ซึ่งเป็น non-sensitive จึงไม่ต้องผ่าน security audit (ถ้าใช้ scope `drive` เต็มจะต้องผ่าน)

## Decisions (7 ธ.ค. 2026)

- ใช้คนเดียว และระยะแรกต้องฟรี
- TikTok และ Facebook ต้องค้นหาได้ด้วย (แค่วาง URL ไม่พอ)

## กลยุทธ์: รันบนเครื่องตัวเอง (local-first)

ใช้คนเดียวจึงไม่ต้องมี server ให้รันเป็นแอปบน localhost ซึ่งมีข้อดีคือ
- ฟรี
- ใช้ IP บ้าน ซึ่งโดนบล็อกน้อยกว่า IP ของ cloud
- save local เขียนไฟล์ลงโฟลเดอร์ได้ตรงๆ

| แพลตฟอร์ม | วิธีค้นหา | ค่าใช้จ่าย |
|---|---|---|
| Threads | API ทางการ (keyword/topic tag) | ฟรี |
| Instagram | Graph API hashtag search (ต้องมีบัญชี Business/Creator) | ฟรี แต่ได้ 30 hashtag ต่อสัปดาห์ |
| TikTok | Apify actor (เครดิตฟรีของ Apify ทุกเดือน) | ฟรีภายในโควตา |
| Facebook | Apify actor | ฟรีภายในโควตา (ราคาต่อผลลัพธ์แพงกว่า TikTok) |
| X | Apify actor (API ทางการไม่มีการค้นหาแบบฟรี) | ฟรีภายในโควตา |

- **ดาวน์โหลด:** ใช้ yt-dlp หรือ gallery-dl (ฟรี)
- **Adapter ทุกตัวต้องสลับได้:** ถ้า Apify เกินโควตาหรือ actor พัง ให้เปลี่ยนไปใช้ Playwright scrape เองได้ (ฟรีแต่เปราะ และเสี่ยงบัญชีโดนแบนถ้าใช้ cookie ของบัญชีจริง)
- **Cache ผลค้นหาลง DB:** เพื่อประหยัดเครดิต และให้เรียงตามวันที่ข้ามแพลตฟอร์มได้

## Stack

```
App:      Go binary ตัวเดียว (chi) เสิร์ฟทั้ง API และ UI ที่ localhost:8080
UI:       HTML + JS ธรรมดา embed เข้า Go binary (ไม่ต้องมี build step; ย้ายไป React ได้ถ้า UI โตขึ้น)
Database: SQLite (ไฟล์เดียว ไม่ต้องตั้ง server)
Queue:    goroutine worker + ตาราง jobs ใน SQLite
Download: yt-dlp / gallery-dl (เรียกผ่าน exec)
Auth:     Google OAuth (openid, email, drive.file) ใช้ login และอัปโหลดไป Drive
Deploy:   ไม่ต้อง deploy รันบนเครื่อง ถ้าอยากเปิดจากมือถือค่อยใช้ Tailscale ทีหลัง
```

- Google login ในแอปที่ใช้คนเดียวมีไว้เพื่อเชื่อม Drive เป็นหลัก ให้ทำ allowlist อีเมลตัวเองไว้กันคนอื่นเข้า
- ใช้ OAuth app แบบ Testing mode โดยใส่อีเมลตัวเองเป็น test user จะไม่ต้องรอ Google verify (refresh token หมดอายุทุก 7 วัน ต้อง login ใหม่ ให้รองรับไว้)
- จุดที่ต้องจัดการเอง: SQLite ไม่ทนการเขียนพร้อมกันจำนวนมาก ถ้าโหลดพร้อมกันเยอะให้จำกัดจำนวน worker

## ทางเลือก: รันบน cloud ฟรี (ตรวจเมื่อ ธ.ค. 2026)

- **แนะนำ Oracle Cloud Always Free VM (ARM):** ตั้งแต่ 15 มิ.ย. 2026 ลดเหลือ 2 OCPU / 12 GB RAM
  - รัน Go binary, SQLite และ yt-dlp ตัวเดียวกับแบบ local ได้เลย
  - เปิดใช้ผ่าน Cloudflare Tunnel (ได้ HTTPS ฟรี) หรือ Tailscale (เข้าได้เฉพาะเครื่องตัวเอง)
- **ใช้ได้แต่ไม่ดี:** Google Cloud e2-micro มี RAM แค่ 1 GB และอยู่ได้เฉพาะ region ในสหรัฐฯ
- **ไม่เหมาะ:** Render free (sleep หลัง 15 นาที, disk ไม่ถาวร, Postgres หมดอายุใน 30 วัน), Railway ($1 ต่อเดือน), Fly.io (ต้องผูกบัตร และไม่มี hard cap)
- **ความเสี่ยง:**
  - IP ของ datacenter โดน TikTok, IG และ FB บล็อกตอนดาวน์โหลดบ่อยกว่า IP บ้าน (การค้นผ่าน Apify ไม่โดน)
  - ต้องผูกบัตรตอนสมัคร
  - Oracle อาจลดโควตาหรือเก็บเครื่องคืนได้ ให้ backup SQLite ไป Drive ทุกวัน
- "Save local" จาก cloud คือการให้เบราว์เซอร์ดาวน์โหลดไฟล์จาก server

## Pages & Routes

| Route | หน้าที่ | ต้อง login |
|---|---|---|
| `/` | Landing และปุ่ม login | ไม่ |
| `/search` | ค้นหาด้วยคำหรือ #hashtag, filter แพลตฟอร์มและประเภท, เรียงตามวันที่ | ใช่ |
| `/import` | วาง URL (สำรองไว้ใช้เมื่อค้นหาไม่เจอ) | ใช่ |
| `/library` | รายการที่บันทึกแล้ว, สถานะ, ปลายทาง | ใช่ |
| `/settings` | เชื่อม Drive, เลือกโฟลเดอร์ปลายทาง | ใช่ |

API: `GET /api/search`, `POST /api/import`, `POST /api/save {itemId, target: drive|local}`, `GET /api/jobs/:id`, `GET /api/library`

## Data model (ย่อ)

- `users` (google_sub, email, refresh_token แบบเข้ารหัส)
- `media_items` (platform, external_id, url, type, caption, hashtags[], posted_at, thumb_url) — unique(platform, external_id)
- `saves` (user_id, item_id, target, drive_file_id, status: queued|downloading|done|failed, saved_at)

สถานะ "ดาวน์โหลดแล้ว" ดูจากการ join ตาราง `saves` กับ `media_items` ของผู้ใช้แต่ละคน

## Features

**Core (v1)**
- Login ด้วย Google (allowlist อีเมลตัวเอง)
- ค้นหา TikTok และ Facebook ด้วยคำค้นหรือ #hashtag ผ่าน Apify, เรียงตามวันที่โพสต์
- Save ไป Drive (อัปโหลดแบบ resumable) หรือลงโฟลเดอร์ในเครื่อง
- Badge สถานะ: ยังไม่ save, กำลังโหลด, save แล้ว (บอกว่าไป Drive หรือ local)
- Library ที่ filter ได้ด้วย hashtag และเรียงตามวันที่
- หน้าแสดงเครดิต Apify ที่เหลือ

**v2**
- เพิ่ม Threads และ IG ผ่าน API ทางการ, X ผ่าน Apify
- วาง URL เป็นทางสำรอง
- เลือกหลายรายการแล้ว save พร้อมกัน

**Nice-to-have**
- ติดตาม hashtag แล้วดึงอัตโนมัติตามรอบเวลา
- ตรวจไฟล์ซ้ำ
- fallback เป็น Playwright scrape เองเมื่อเครดิต Apify หมด

## File Structure

```
backend/
  cmd/4pmsave/       # main: HTTP server + worker + embed UI
  internal/auth/     # Google OAuth, session
  internal/sources/  # adapter: threads, instagram, apify (tiktok/fb/x), ytdlp
  internal/storage/  # drive, local stream
  internal/db/       # SQLite migrations, queries (sqlc)
frontend/
  (v1 อยู่ใน internal/server/web: index.html, app.js, style.css)
  components/        # MediaCard, StatusBadge, SearchBar
```

## Build Phases

1. **Setup:** go.mod, Vite UI embed, SQLite, CI
2. **Auth:** Google OAuth + session + ตาราง users
3. **Save:** yt-dlp adapter, worker, Drive upload, local stream, ตาราง saves
4. **Library UI:** grid, status badge, filter hashtag, sort ตามวันที่
5. **Search:** adapter TikTok และ FB ผ่าน Apify ก่อน (ตรงความต้องการที่สุด) ตามด้วย Threads, IG และ X พร้อม cache และจัดการโควตา
6. **Polish:** error handling, retry, quota, monitoring

## Open Questions

1. มีบัญชี IG แบบ Business/Creator ไหม (ถ้าไม่มี ให้ใช้ Apify กับ IG แทน)
2. ใช้ Windows, Mac หรือ Linux (มีผลต่อวิธีติดตั้ง yt-dlp และการ build)
