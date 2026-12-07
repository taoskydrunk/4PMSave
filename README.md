# 4PMSave

เว็บแอปส่วนตัวสำหรับค้นหาวิดีโอและรูป public ด้วยคำค้นหรือ #hashtag เรียงตามวันที่โพสต์ แล้วบันทึกลงเครื่อง พร้อมสถานะว่าชิ้นไหนบันทึกแล้ว

ตอนนี้รองรับ **TikTok** (ค้นเองผ่าน Chrome บนเครื่อง หรือผ่าน Apify) และ **Facebook** (ผ่าน Apify) และ **บันทึกลงเครื่อง** แผนทั้งหมดดูใน [docs/plan.md](docs/plan.md)

## ติดตั้งบน Mac

```sh
brew install go yt-dlp gallery-dl
brew install --cask google-chrome   # ถ้ายังไม่มี Chrome
cp .env.example .env   # แล้วใส่ APIFY_TOKEN
go run ./cmd/4pmsave
```

เปิด <http://127.0.0.1:8080>

- **TikTok แบบไม่ใช้ Apify (`TIKTOK_SOURCE=browser`, ค่าเริ่มต้น):** แอปเปิด Chrome แบบซ่อนหน้าต่าง เข้า tiktok.com แล้วอ่านข้อมูลที่หน้าเว็บโหลดมาเอง ไม่ต้องจ่ายเงินและไม่ต้องใช้ token
  - ต้องใช้ IP บ้าน ถ้ารันบน cloud จะโดน TikTok บล็อก
  - ถ้าเจอ captcha: ตั้ง `TIKTOK_BROWSER_HEADLESS=false` แล้วค้นใหม่ จะเห็นหน้าต่าง Chrome ให้แก้ captcha (หรือ login ถ้าค้นด้วยคำแล้วไม่เจอ) ครั้งเดียว Chrome profile ที่ `~/.4pmsave/chrome-profile` จะจำไว้
  - ค้นด้วย `#hashtag` เสถียรกว่าค้นด้วยคำ
  - ถ้ามี `APIFY_TOKEN` และ browser หาไม่เจอ จะลอง Apify ต่อให้อัตโนมัติ (ปิดได้ด้วย `TIKTOK_FALLBACK_APIFY=false`)
- `APIFY_TOKEN`: ใช้กับ Facebook และเป็นตัวสำรองของ TikTok สมัคร [Apify](https://apify.com) (มีเครดิตฟรีรายเดือน) แล้วเอา token จาก Settings → API & Integrations
- ไฟล์บันทึกไว้ที่ `~/Downloads/4PMSave/<platform>/` ส่วน database อยู่ที่ `~/.4pmsave/4pmsave.db`
- ค้นคำเดิมภายใน 6 ชม. จะใช้ cache ไม่เสียเครดิต (ติ๊ก "ไม่ใช้ cache" เพื่อดึงใหม่)
- Facebook ใช้ actor `scraper_one~facebook-posts-search` เป็นค่าเริ่มต้น (ราว $2 ต่อ 1,000 โพสต์) และเก็บเฉพาะโพสต์ที่มีวิดีโอหรือรูป เปลี่ยน actor ได้ด้วย `APIFY_FACEBOOK_ACTOR` / `APIFY_FACEBOOK_INPUT`
- วิดีโอใช้ `yt-dlp` ส่วนโพสต์รูปของ Facebook โหลดจากลิงก์รูปตรงๆ (ลิงก์หมดอายุในไม่กี่วัน ถ้าโหลดไม่ได้ให้ค้นใหม่) และโพสต์รูปของ TikTok ใช้ `gallery-dl` ถ้าดาวน์โหลดเริ่มพัง ให้ลอง `brew upgrade yt-dlp gallery-dl` ก่อน

## ข้อควรรู้

- **ยังไม่มีระบบ login** แอปจึงผูกไว้ที่ `127.0.0.1` เท่านั้น อย่าเปลี่ยน `ADDR` เป็น `0.0.0.0`
- การ scrape ผิด ToS ของแพลตฟอร์ม ใช้ส่วนตัวเท่านั้น และเคารพลิขสิทธิ์เจ้าของผลงาน
- ลิงก์รูปปกของ TikTok หมดอายุภายในไม่กี่ชั่วโมง รูปปกในคลังเก่าๆ อาจหายไป (ตัวไฟล์ที่บันทึกไว้ไม่หาย)

## โครงสร้าง

```
cmd/4pmsave/          main: HTTP server + download workers
internal/config/      อ่าน .env และ environment
internal/db/          SQLite schema และ queries (มี user_id ไว้รองรับ login ในอนาคต)
internal/sources/     adapter ค้นหา: TikTok ผ่าน Chrome (chromedp) หรือ Apify, Facebook ผ่าน Apify
internal/downloader/  job queue ที่เรียก yt-dlp / gallery-dl
internal/server/      JSON API และหน้าเว็บ (HTML/JS ที่ embed ไว้ใน binary)
```

## API

| Method | Path | หน้าที่ |
|---|---|---|
| GET | `/api/search?q=%23cat&platform=tiktok&sort=newest&refresh=1` | ค้นหา (มี cache), platform = tiktok หรือ facebook |
| GET | `/api/library?hashtag=cat&status=saved&sort=oldest` | คลัง: แสดงเฉพาะที่ดาวน์โหลดเสร็จแล้ว (`status=all` ดูทุกอย่างที่เคยค้นเจอผ่าน API) |
| POST | `/api/items/{id}/save` | สั่งบันทึกลงเครื่อง |
| GET | `/api/saves/{id}` | สถานะการบันทึก |
| GET | `/api/saves/{id}/files` | รายชื่อไฟล์ที่ดาวน์โหลดแล้ว (โพสต์รูปอาจมีหลายไฟล์) |
| GET | `/api/saves/{id}/files/{n}` | เปิดไฟล์จากเครื่อง (เฉพาะไฟล์ใน DOWNLOAD_DIR) |

## Roadmap

1. ~~ค้นหา TikTok และบันทึกลงเครื่อง~~
2. ~~Facebook (Apify)~~
3. Google Drive (Google OAuth, scope `drive.file`)
4. Threads / Instagram (API ทางการ), X (Apify)
5. Login + ขึ้น cloud (Oracle Always Free)

## พัฒนา

```sh
go test ./...
```
