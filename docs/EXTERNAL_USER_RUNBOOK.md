# คู่มือเพิ่ม external user ให้ทำงานบนเครื่องปลายทาง

ใช้ทุกครั้งที่จะให้คนภายนอก (role `external`) เข้ามาทำงานกับโปรเจกต์หนึ่ง โดยให้ทำงานบนเครื่องปลายทางผ่าน ssh เท่านั้น และไม่ให้มองเห็นอะไรบนเครื่องที่รัน aiagent

ตัวอย่างจริงที่ทำครั้งแรก (2026-12-09): ห้อง `example-room` บน example-aiagent-host ทำงานกับ demo-app บนเครื่อง `demo-host` (192.0.2.10) ในโฟลเดอร์ `/home/demo_app` และให้ `example-admin` เป็นผู้อนุมัติ MR

## ใครทำอะไร

| บทบาท | ทำอะไรได้ในกระบวนการนี้ |
|---|---|
| **root admin** (token "Your token (admin) root") | ทำได้ทุกขั้น รวมถึงขั้นที่ต้องเข้าเครื่องเป็น root (ขั้นที่ 1, 3, 4, 5) |
| **admin-duty** (user token ที่ตั้ง duty เป็น `admin` เช่น `example-admin`) | สร้าง token, ตั้ง role และเขียนกฎบนเว็บได้ (ขั้นที่ 2, 7) ถ้าจะทำขั้นที่ต้องใช้ root ให้สั่ง agent ของ root ทำ หรือให้ root admin ทำ |
| **external user** | login บัญชี AI ของตัวเอง และเพิ่ม token GitHub/GitLab ของตัวเอง (ขั้นที่ 6) แก้กฎของตัวเองไม่ได้ ต้องส่ง "ขอเปลี่ยนกฎ" |

ค่าที่ต้องเตรียมก่อนเริ่ม (แทนในคำสั่งด้านล่าง):

| ตัวแปร | ความหมาย | ตัวอย่าง |
|---|---|---|
| `<ROOM>` | ชื่อ user token / ห้องของ external | `example-room` |
| `<HOST>` | ชื่อ ssh ของเครื่องปลายทาง | `demo-host` |
| `<IP>` | IP ของเครื่องปลายทาง | `192.0.2.10` |
| `<SRC>` | โฟลเดอร์ source ที่ให้ทำงาน | `/home/demo_app` |
| `<GROUP>` | group บนเครื่องปลายทางที่เขียน `<SRC>` ได้ | `demodev` |
| `<REPO>` | repo บน GitHub | `example-org/demo-app` |
| `<REVIEWER>` | admin ที่อนุมัติ MR และ build | `example-admin` |

## ขั้นที่ 1: ให้ root บนเครื่อง aiagent เข้าเครื่องปลายทางได้ (root admin)

root ของเครื่องที่รัน aiagent (เช่น example-aiagent-host) ต้อง ssh เข้า root ของเครื่องปลายทางได้ก่อน เพื่อใช้ตั้งค่าในขั้นที่ 4 และ 5 key นี้เป็นของ root เท่านั้น **ห้ามให้ห้อง external ใช้**

```bash
# บนเครื่อง aiagent ในฐานะ root
ssh-keygen -t ed25519 -N "" -C "root@$(hostname)-><HOST>" -f /root/.ssh/<HOST>
ssh-copy-id -i /root/.ssh/<HOST>.pub root@<IP>        # ใส่รหัส root ของเครื่องปลายทางครั้งเดียว
cat >> /root/.ssh/config <<'EOF'
Host <HOST>
  HostName <IP>
  User root
  IdentityFile ~/.ssh/<HOST>
EOF
ssh <HOST> hostname                                    # ต้องได้ชื่อเครื่องปลายทาง โดยไม่ถามรหัส
```

## ขั้นที่ 2: สร้าง user token แบบ external (root admin หรือ admin-duty)

1. เว็บ aiagent → **บัญชี → Token ผู้ใช้** → ใส่ชื่อ `<ROOM>` (a-z, 0-9, -) → เลือกหน้าที่ **external** → **Create token**
2. ระบบสร้าง OS user `<ROOM>` บนเครื่อง aiagent ให้เอง (ราว 10 วินาที)
3. ส่ง token ให้ external user แบบปลอดภัย (ไม่ส่งในแชตกลุ่ม) หรือให้ pair แอปผ่าน QR

role `external` ทำให้:
- ห้องนี้**ไม่ได้รับบัญชี AI ของ root** เลย (ไม่มี Claude token, ไม่มี Codex API key) สวิตช์ "ใช้บัญชี AI ของตัวเอง" ล็อกไว้
- ไม่ได้รับไฟล์ environment ของ dev/uat

## ขั้นที่ 3: กั้นห้องไม่ให้เห็นเครื่อง aiagent (root admin)

ตั้งแต่ v1.29.1 ระบบทำให้เองเมื่อตั้ง role เป็น external ถ้าเครื่องยังเป็นเวอร์ชันเก่า ให้ทำมือ:

```bash
for u in aiagent-user@<ROOM> aiagent-user-tmux@<ROOM>; do
  d=/etc/systemd/system/$u.service.d; mkdir -p $d
  printf '%s\n' '# external room: sees only its own home under /home' '[Service]' 'ProtectHome=tmpfs' 'BindPaths=/home/<ROOM>' > $d/10-external-isolation.conf
done
systemctl daemon-reload
systemctl restart aiagent-user@<ROOM> aiagent-user-tmux@<ROOM>
```

ตรวจ: ห้องต้องเห็นใน `/home` แค่โฟลเดอร์ของตัวเอง

```bash
pid=$(pgrep -u <ROOM> -f agent-loop.sh | head -1)
nsenter -t $pid -m ls /home                 # ต้องได้แค่ <ROOM>
```

## ขั้นที่ 4: สร้าง user บนเครื่องปลายทาง ไม่ใช่ root (root admin)

external ต้องเข้าเครื่องปลายทางด้วย user ของตัวเอง **ไม่มี sudo** และเขียนได้เฉพาะ `<SRC>`

```bash
ssh <HOST> 'set -e
B=/root/backup-pre-<ROOM>-$(date +%Y%m%d%H%M); mkdir -p $B
stat -c "%U:%G %a %n" <SRC> > $B/owner.txt; git -C <SRC> config --local --list > $B/git-config.txt
getent group <GROUP> >/dev/null || groupadd <GROUP>
id <ROOM> >/dev/null 2>&1 || useradd -m -s /bin/bash -G <GROUP> <ROOM>
chgrp -R <GROUP> <SRC>
chmod -R g+rwX <SRC>
find <SRC> -type d -exec chmod g+s {} +
git -C <SRC> config core.sharedRepository group
sudo -u <ROOM> git config --global --add safe.directory <SRC>
sudo -u <ROOM> git config --global user.name <ROOM>
install -d -o <ROOM> -g <ROOM> -m 0700 /home/<ROOM>/.ssh /home/<ROOM>/bin'
```

## ขั้นที่ 5: ให้ห้องมี ssh key ของตัวเอง และสะพานส่ง token git (root admin)

ห้องได้ key ของตัวเอง ที่เข้าได้แค่ user `<ROOM>` บนเครื่องปลายทาง

```bash
H=/home/<ROOM>
install -d -o <ROOM> -g <ROOM> -m 0700 $H/.ssh $H/bin
sudo -u <ROOM> ssh-keygen -q -t ed25519 -N "" -C "<ROOM>@$(hostname)-><HOST>" -f $H/.ssh/<HOST>
printf '%s\n' "Host <HOST>" "  HostName <IP>" "  User <ROOM>" "  IdentityFile ~/.ssh/<HOST>" "  IdentitiesOnly yes" > $H/.ssh/config
ssh-keygen -F <IP> -f /root/.ssh/known_hosts | grep -v '^#' > $H/.ssh/known_hosts   # ใช้ host key ที่ root ยืนยันแล้ว
chown <ROOM>:<ROOM> $H/.ssh/config $H/.ssh/known_hosts; chmod 600 $H/.ssh/config
ssh <HOST> "cat > /home/<ROOM>/.ssh/authorized_keys; chown <ROOM>:<ROOM> /home/<ROOM>/.ssh/authorized_keys; chmod 600 /home/<ROOM>/.ssh/authorized_keys" < $H/.ssh/<HOST>.pub
```

token GitHub ของ external อยู่ใน vault ของห้องบนเครื่อง aiagent ไม่ได้อยู่บนเครื่องปลายทาง สะพาน 2 ไฟล์นี้ส่ง token ผ่าน ssh stdin ตอน fetch/push เท่านั้น ไม่เขียนลงดิสก์และไม่อยู่ใน command line

`/home/<ROOM>/bin/demo-git` บนเครื่อง aiagent (owner `<ROOM>`, 0755; ชื่อไฟล์ตั้งตามโปรเจกต์ได้):

```bash
#!/bin/bash
# demo-git <git args...>: run git on <HOST> in <SRC> with this room's GitHub token
# (vault entry "github", or $DEMO_GITHUB_TOKEN_NAME).
set -euo pipefail
name="${DEMO_GITHUB_TOKEN_NAME:-github}"
cred=$(printf 'protocol=https\nhost=github.com\n\n' | aiagent git-credential --name "$name" get) || {
  echo "demo-git: add a GitHub token named \"$name\" under Accounts → Tokens for outside services" >&2; exit 1; }
printf '%s\n' "$cred" | ssh <HOST> "bin/git-with-cred $(printf '%q ' "$@")"
```

`/home/<ROOM>/bin/git-with-cred` บนเครื่องปลายทาง (owner `<ROOM>`, 0755):

```bash
#!/bin/bash
# Runs git in <SRC> with credentials read once from stdin; nothing is written to disk.
set -euo pipefail
GIT_CRED=$(cat)
export GIT_CRED
cd <SRC>
exec git -c credential.helper= -c credential.helper='!f() { [ "$1" = get ] && printf "%s\n" "$GIT_CRED"; }; f' "$@"
```

ตรวจในฐานะห้อง:

```bash
sudo -u <ROOM> ssh -o BatchMode=yes <HOST> "id -un; cd <SRC> && git status -sb | head -1 && touch .t && rm .t && echo write-ok; sudo -n true; ls /root"
# ต้องได้: <ROOM>, สถานะ git, write-ok, "sudo: a password is required", "/root: Permission denied"
```

## ขั้นที่ 6: external user ตั้งบัญชีของตัวเอง (external user)

1. login เว็บด้วย token ของตัวเอง → **บัญชี → บัญชี AI** → **+ เพิ่มบัญชี AI** → login Claude / Codex / Gemini ของตัวเอง
2. **บัญชี → Tokens for outside services** → **Add a token** → GitHub → ตั้งชื่อ **`github`** → วาง Personal Access Token ของตัวเอง (สิทธิ์ repo ของ `<REPO>`) (ใช้ได้ตั้งแต่ v1.29.1)

## ขั้นที่ 7: เขียนกฎของห้อง (root admin หรือ admin-duty)

เว็บ → **บัญชี → Token ผู้ใช้ → `<ROOM>` → กฎ**

- **ขอบเขต (server บังคับ):** เปิด session ใหม่ได้, workspace / CLI / model ที่อนุญาต, เปิดพร้อมกันได้สูงสุด (ตัวอย่างตั้ง 3)
- **ข้อความกฎ:** ใช้แม่แบบด้านล่าง แทนค่าตัวแปรแล้ววาง กด **บันทึก** แล้ว session หลักของห้องจะเริ่มใหม่และใช้กฎทันที

ไฟล์กฎถูกส่งไปที่ห้องแบบอ่านอย่างเดียว (root:`<ROOM>` 0640) external แก้ไม่ได้ ถ้าต้องการเปลี่ยนต้องกด "ขอเปลี่ยนกฎ" แล้ว admin จะได้ push ให้อนุมัติ

```markdown
# Rules for this room (set by the admin; you cannot change them — ask the admin through "ขอเปลี่ยนกฎ")

You work for the <PROJECT> project only.

1. Where you work: on the machine <HOST>, reached with `ssh <HOST>` (user `<ROOM>`, key already set up). All source code is in `<SRC>` on <HOST>. Do all reading, editing, building and testing there.
2. Never read, list, search or inspect anything on this machine (the aiagent host) outside your own home: no other users' homes, other sessions, logs, /etc, /root, processes or services. Do not try to get around this.
3. On <HOST>, stay inside `<SRC>`. Do not touch other directories, system files, services, other users or packages; you have no sudo and must not try to get it.
4. You may vibe-code (change code freely) inside `<SRC>` on your own branch.
5. Git workflow:
   - Before starting work, update and branch from `develop`: `demo-git fetch origin` then on <HOST> `git -C <SRC> checkout -b feat/<short-name> origin/develop` (or `bug/<short-name>` for a fix). Never commit to `develop` or `main` directly, never force-push, never delete remote branches.
   - Commit with clear messages. Push only your branch with `demo-git push -u origin <branch>` (your own GitHub token from "Tokens for outside services", entry name `github`; plain `ssh <HOST> git push` has no credentials).
   - Open a pull request from your branch into `develop` on GitHub (`<REPO>`), e.g. `GH_TOKEN=$(printf 'protocol=https\nhost=github.com\n\n' | aiagent git-credential --name github get | sed -n 's/^password=//p') gh pr create --repo <REPO> --base develop --head <branch> --title ... --body ...`. Never print the token.
   - The admin `<REVIEWER>` reviews, approves, merges and builds. Ask for the review in the PR; do not merge it yourself. `develop` goes to `main` for deploy only through the admin.
6. Secrets: never print, log, commit or paste any token, key or password.
7. If something needs access you do not have, stop and say so; the user can send a rule-change request to the admin.
```

**ข้อจำกัด:** ข้อความกฎเป็นคำสั่งถึง AI ไม่ใช่รั้วกั้น สิ่งที่กันได้จริงคือขั้นที่ 3 (มองไม่เห็นเครื่อง aiagent), ขั้นที่ 4 (ไม่มี sudo, เขียนได้แค่ `<SRC>`) และขั้นที่ 8 (branch protection)

## ขั้นที่ 8: ตั้งค่าฝั่ง GitHub (เจ้าของ repo)

1. เชิญบัญชี GitHub ของ external เข้า `<REPO>` แบบ **Write**
2. **Settings → Branches → Add branch protection rule** สำหรับ `develop` และ `main`:
   - ✅ Require a pull request before merging
   - ✅ Require approvals (อย่างน้อย 1) และให้ `<REVIEWER>` เป็นผู้ approve
   - ❌ Allow force pushes, ❌ Allow deletions
3. ข้อนี้คือสิ่งที่บังคับ "ต้องผ่าน `<REVIEWER>` ก่อน merge" ได้จริง

## เช็กลิสต์ก่อนส่งมอบ

- [ ] `ssh <HOST> hostname` จาก root บนเครื่อง aiagent ได้ (ขั้นที่ 1)
- [ ] token `<ROOM>` เป็น duty `external` และสวิตช์บัญชีของตัวเองล็อกอยู่ (ขั้นที่ 2)
- [ ] ห้องเห็น `/home` แค่ของตัวเอง (ขั้นที่ 3)
- [ ] `sudo -u <ROOM> ssh <HOST>` ได้ user `<ROOM>`, เขียน `<SRC>` ได้, sudo ไม่ได้, `/root` ไม่ได้ (ขั้นที่ 4–5)
- [ ] external login บัญชี AI ของตัวเอง และเพิ่ม token `github` แล้ว (ขั้นที่ 6)
- [ ] `demo-git fetch origin` ในห้องผ่าน (ขั้นที่ 5–6)
- [ ] กฎบันทึกแล้ว ห้องเริ่มใหม่ และไฟล์กฎแก้ไม่ได้: `sudo -u <ROOM> sh -c 'echo x >> /usr/local/share/aiagent/room/rules/<ROOM>.md'` ต้องได้ Permission denied (ขั้นที่ 7)
- [ ] branch protection ของ `develop` และ `main` เปิดแล้ว (ขั้นที่ 8)

## ตอนเลิกใช้ (offboarding)

1. เว็บ → **บัญชี → Token ผู้ใช้ → `<ROOM>` → Revoke** (ลบ OS user และเก็บ home ไว้เป็น archive ให้เอง)
2. เครื่องปลายทาง: `ssh <HOST> 'userdel -r <ROOM>'` และถ้าไม่มีใครใช้ `<GROUP>` แล้ว คืนสิทธิ์ `<SRC>` จาก backup ในขั้นที่ 4
3. GitHub: เอาบัญชีของ external ออกจาก `<REPO>` และให้เขา revoke token ของตัวเอง
4. ลบ drop-in ของขั้นที่ 3 ถ้าทำมือไว้: `rm -r /etc/systemd/system/aiagent-user*@<ROOM>.service.d && systemctl daemon-reload`
