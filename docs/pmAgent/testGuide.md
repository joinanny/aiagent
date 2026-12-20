# คู่มือทดสอบ Phase A–C (ทดสอบทีเดียวทั้งชุด)

ใช้กับ branch `feat/phase-b-taskstore` (PR #5) ซึ่งรวม Phase A (PR #4) ไว้แล้ว — ถ้า merge #4 และ #5 เข้า main แล้ว ใช้ main ได้เลย
คำสั่งทุกบล็อกไม่มี comment จึง paste ใน zsh ได้ตรงๆ

## 0. สิ่งที่ต้องรู้ก่อน

- **agent จะสร้าง branch ใน checkout ของ workspace ที่ได้รับงาน** (`git switch -c aiagent/<task>/<attempt>`) ถ้า workspace ชี้ไปที่ checkout หลักที่คุณใช้อยู่ branch ของมันจะเปลี่ยน → ทดสอบด้วย workspace แยก (ข้อ 2)
- ตอนนี้ Mac mini มีแค่ `claude` — งานที่ระบุ provider `codex` หรือ `gemini` จะ dispatch ไม่ได้ (ได้ 409 "no configured … workspace has a running agent") จนกว่าจะติดตั้งและ login CLI นั้น
- ระบบงาน**ไม่ส่งอะไรเอง**: ทุกการส่งงานต้องกด "อนุมัติเริ่มงาน" และทุกงานเสร็จต้องกด "อนุมัติ — เสร็จแล้ว"

## 1. build + ติดตั้ง + restart

```
cd ~/Projects/aiagent
git fetch origin
git switch feat/phase-b-taskstore
git pull --ff-only
go test -count=1 ./...
./packaging/install.sh
launchctl kickstart -k gui/$(id -u)/com.aiagent.service
sleep 2
tail -5 ~/Library/Logs/aiagent.log 2>/dev/null; launchctl list | grep com.aiagent.service
```

ถ้า log ของ service อยู่ที่อื่น ดูจาก `StandardErrorPath` ใน `~/Library/LaunchAgents/com.aiagent.service.plist`

## 2. workspace สำหรับ agent โดยเฉพาะ (แนะนำ)

checkout แยกด้วย git worktree + tmux session ที่รัน claude ในนั้น:

```
git -C ~/Projects/aiagent worktree add ~/Projects/aiagent-agent main
tmux new-session -d -s aiagent-agent -n agent -c ~/Projects/aiagent-agent
tmux send-keys -t aiagent-agent:agent claude Enter
```

แล้วเพิ่ม entry นี้ใน `~/.local/state/aiagent/workspaces.json` (ใน array `workspaces`) — `testCommand` เป็น argv ไม่ใช่ shell string:

```json
{
  "name": "aiagent-agent",
  "tmuxSession": "aiagent-agent",
  "dir": "/home/example/projects/agent",
  "provider": "claude",
  "testCommand": ["go", "test", "-count=1", "./..."]
}
```

ถ้า workspace `aiagent` เดิมยังตั้ง `provider: claude` อยู่ ระบบอาจเลือกตัวนั้นก่อน → ระหว่างทดสอบให้ลบ `"provider"` ออกจาก workspace `aiagent` เดิม (มันจะยังใช้ส่งข้อความตามชื่อได้ แต่ไม่ถูกเลือกโดย routing) แล้ว restart:

```
launchctl kickstart -k gui/$(id -u)/com.aiagent.service
```

## 3. ทดสอบบนหน้าเว็บ (`aiagent.example.com` → แท็บ "งาน")

| ขั้น | ทำ | ผลที่ควรเห็น |
|---|---|---|
| 1 | กด **+ งานใหม่** → ชื่องาน "ทดสอบ: เพิ่มบรรทัดใน README", โปรเจกต์ `aiagent`, ให้ใครทำ **Claude**, เกณฑ์ผ่าน "README มีบรรทัด 'tested by PM'", แก้ได้เฉพาะ `README.md` | การ์ด T-0001 ในคอลัมน์ **รอคิว** |
| 2 | รอไม่เกิน 20 วินาที | ย้ายไป **พร้อมเริ่ม** |
| 3 | คลิกการ์ด → **อนุมัติเริ่มงาน** → ยืนยัน | ข้อความถูกพิมพ์เข้า session `aiagent-agent`; การ์ดไป **กำลังทำ**; attempt เป็น "agent ได้รับงานแล้ว" (ถ้า transcript ยืนยันได้) หรือ "ไม่ทราบว่า agent ได้รับหรือยัง" |
| 4 | ถ้าขึ้น "ไม่ทราบ…" ให้ดูใน tmux ว่า agent ได้งานจริง แล้วกด **ยืนยันว่า agent ได้รับงานแล้ว** | attempt เป็น "agent ได้รับงานแล้ว" |
| 5 | รอ agent ทำงาน — มันจะ commit บน branch `aiagent/T-0001/T-0001-A1` และเขียน `.aiagent/results/T-0001-A1.json` | ภายใน ~20 วินาทีหลังไฟล์ผลปรากฏ: **กำลังตรวจ** → ระบบรัน `go test` ใน worktree ชั่วคราว → **รอคุณตรวจ** |
| 6 | คลิกการ์ด → ดู **หลักฐาน** | ผลเทสต์ "passed: go test -count=1 ./...", commit, ไฟล์ที่แก้ = README.md |
| 7 | กด **ขอแก้** + เหตุผล | กลับ **รอคิว** รุ่นที่ 2 → พร้อมเริ่ม → อนุมัติอีกครั้งได้ |
| 8 | หรือกด **อนุมัติ — เสร็จแล้ว** | **เสร็จแล้ว** (ไม่มีการ merge/deploy ใดๆ — branch ยังอยู่ใน worktree ให้คุณ merge เอง) |

### กรณีที่ควรลองด้วย

| กรณี | วิธี | ผลที่ควรเห็น |
|---|---|---|
| งานที่รองานอื่น | สร้างงาน B โดยกรอก blockedBy ไม่ได้จากฟอร์ม — ใช้ API: `curl -s -H "X-Aiagent-Token: $TOKEN" -H 'Content-Type: application/json' -X POST https://aiagent.example.com/aiagent/api/tasks -d '{"projectId":"aiagent","title":"B","acceptanceCriteria":["x"],"blockedBy":["T-0001"]}'` | B ค้างที่ **รอคิว** จน T-0001 เสร็จ; ถ้ายกเลิก T-0001 → B เป็น **ติดขัด** พร้อมชื่อ T-0001 |
| แก้ไฟล์นอกขอบเขต | ให้งานแก้ได้เฉพาะ `README.md` แต่สั่งใน tmux ให้ agent แก้ไฟล์อื่นด้วย | **กลับเข้าคิว** พร้อมเหตุผล "changed files outside the allowed paths: …" |
| แตะไฟล์ test | งานที่ต้องแก้ `*_test.go` | ผ่านได้ แต่หลักฐานขึ้น "แตะไฟล์ที่ต้องให้คนดู" |
| agent ติดขัด | บอก agent ให้เขียน `{"status":"blocked","summary":"คำถาม"}` | **ล้มเหลว** พร้อมคำถาม → กด **ส่งกลับเข้าคิว** ได้ |
| restart กลางทาง | `launchctl kickstart -k …` ระหว่างที่งานกำลังทำ | งานยังอยู่ครบ; attempt ที่ยังไม่ยืนยันกลายเป็น "ไม่ทราบ…" และ**ไม่ถูกส่งซ้ำ** |
| ส่งข้อความเข้า session (Phase A) | ส่งข้อความจากแชตปกติ | toast บอก "ยืนยันจาก transcript" หรือ "ยังไม่ยืนยันว่าถึง" |

## 3b. ทดสอบ PM กลาง + แท็บรีวิว (branch `feat/pm-review-tabs`)

PM คือ `claude -p` แบบ headless บน subscription login ของเครื่อง (ไม่มี API key, ปิด tools) — หนึ่งข้อความใช้เวลาประมาณ 10–20 วินาที และกิน quota ของ Claude เหมือนใช้งานปกติ
PM **เสนอ**งานได้อย่างเดียว: ไม่มีงานใดถูกสร้างจนกว่าจะกด "ยืนยันสร้างงาน" และงานที่สร้างแล้วยังต้องกด "อนุมัติเริ่มงาน" แยกอีกครั้ง

| ขั้น | ทำ | ผลที่ควรเห็น |
|---|---|---|
| 1 | แท็บ **PM** → พิมพ์สิ่งที่อยากได้ เช่น "เพิ่ม endpoint /healthz ที่ตอบเวอร์ชัน" → Enter | ขึ้น "PM กำลังคิด…" แล้วได้คำตอบพร้อมการ์ดข้อเสนอ (ชื่องาน, โปรเจกต์, ให้ใครทำ + เหตุผล, เกณฑ์ผ่าน, ไฟล์ที่แก้ได้, ป้ายความเสี่ยง) |
| 2 | กด **แก้ไข** บนการ์ด | ฟอร์มเปิดพร้อมค่าที่ PM เสนอ แก้แล้วกด "ยืนยันสร้างงาน" ได้จากฟอร์ม |
| 3 | กด **ยืนยันสร้างงาน** | การ์ดเปลี่ยนเป็น "สร้างเป็นงาน T-xxxx แล้ว" พร้อมปุ่ม "เปิดงาน"; ตัวเลขบนแท็บ PM ลดลง; งานไปอยู่ที่แท็บ **งาน** คอลัมน์รอคิว |
| 4 | กด **ไม่เอา** บนอีกการ์ด | การ์ดขึ้น "ไม่เอาข้อเสนอนี้" ไม่มีงานถูกสร้าง |
| 5 | ถาม PM เรื่องที่มีงานอยู่แล้ว | PM อ้างเลขงานเดิมแทนการเสนอซ้ำ; ถ้าเลือก provider ที่ยังไม่พร้อม (เช่น codex) จะเตือน |
| 6 | เมื่อมีงานถึง **รอคุณตรวจ** → แท็บ **รีวิว** | รายการงานทางซ้าย; ทางขวามีผลเทสต์, ฐานของงานเทียบ mainline, "ไม่ได้สแกน" (ระบบยังไม่มี scanner), ไฟล์ที่ต้องให้คนดู, เกณฑ์ผ่าน, diff |
| 7 | กด **ขอความเห็นที่สอง** | ประมาณ 20 วินาทีกล่อง "คำแนะนำ (advisory) — ไม่ใช่ผู้ตัดสิน" มีสรุป, ข้อสังเกตรายไฟล์, และ "ลองเองก่อนตัดสินใจ" — สถานะงานไม่เปลี่ยน |
| 8 | กด **อนุมัติ — เสร็จแล้ว** | กล่องยืนยันแสดงธงที่ต้องรู้ก่อน (เช่น แตะไฟล์ test, ไม่ได้สแกน) → ยืนยันแล้วงานเป็น **เสร็จแล้ว** (ไม่มี merge/deploy) |
| 9 | หรือกด **ขอแก้ — ส่งกลับเข้าคิว** โดยไม่กรอกเหตุผล | ไม่ส่ง และบอกว่า "ขอแก้ต้องบอกเหตุผล"; กรอกแล้วงานกลับ **รอคิว** เป็นรุ่นถัดไป |
| 10 | แท็บ **หมู่บ้าน** | แผง **PM กลาง** ทางขวาพร้อมรายการงาน, ป้ายงานบนห้องของ agent ที่กำลังทำ, แถบ "งานในหมู่บ้าน" ใต้ภาพ; ช่องส่งข้อความเลือกเป้าหมาย **PM กลาง** ได้ |
| 11 | กดปุ่มภาษา (EN/ไทย) | ทุกข้อความในแท็บ PM/รีวิว/หมู่บ้านเปลี่ยนภาษา (เนื้อหางานคงภาษาที่พิมพ์ไว้) |

ข้อจำกัดที่ควรรู้: PM ยังรับรูปแนบไม่ได้; ข้อมูลการคุยอยู่ที่ `~/.local/state/aiagent/pm.jsonl` (ปุ่ม "เริ่มบทสนทนาใหม่" ล้างบริบทของ PM แต่ไม่ลบงาน); กดเขียนถี่กว่า 1 ครั้ง/วินาทีจะถูกปฏิเสธครั้งนั้น (429) แต่**ไม่**ถูก sign out

## 4. ถ้ามีปัญหา

- แท็บ PM ขึ้น "PM กลางยังไม่เปิดบนเครื่องนี้" → binary ที่รันยังเป็นตัวเก่า หรือเปิด `pm.jsonl` / `tasks.jsonl` ไม่ได้ (ดู log ของ service: "PM log unavailable")
- PM ตอบว่าเรียกไม่สำเร็จ → ไม่พบ `claude` CLI, ยังไม่ได้ login, quota หมด หรือ CLI ล้มเหลว; ข้อความจะบอกเหตุผล กดส่งใหม่ได้ (ระบบไม่ลองซ้ำเองเมื่อ CLI ล้มเหลว)
- แท็บ "งาน" ขึ้น "ระบบงานยังไม่เปิดบนเครื่องนี้" → binary ที่รันยังเป็นตัวเก่า หรือเปิด `tasks.jsonl` ไม่ได้ (ดู log ของ service: "task log unavailable")
- dispatch ได้ 409 "no configured claude workspace has a running agent" → tmux session ไม่มี window ชื่อ `agent` หรือ pane ไม่ได้รัน claude
- ข้อมูลงานทั้งหมดอยู่ที่ `~/.local/state/aiagent/tasks.jsonl` (หนึ่งบรรทัดต่อ event) — ลบไฟล์นี้ = เริ่มกระดานใหม่
