---
name: skill-name-here
description: 一句話講這個 skill 做什麼 + 何時觸發。要寫具體一點(含關鍵字、使用情境),Claude 是靠這個 description 決定要不要載入 skill。傾向「pushy」一點,寫成「當使用者提到 X、Y、Z 時都該觸發此 skill,即使他沒明講要做 ABC」。
---

# skill-name-here

(一段話講 skill 做什麼,跟它的價值點)

## 何時用

(列幾個典型觸發句,比 frontmatter description 詳細)

- 「使用者說 X」
- 「使用者描述 Y 場景」

## 前置確認

(skill 開工前要跟使用者確認的事項清單)

1. ...
2. ...

## 工作流

### Step 1 — ...

### Step 2 — ...

### Step N — ...

## 不要做的事

- (常見誤用、邊界條件)

## 引用文件

- `references/xxx.md` — 何時讀

## 使用的 script / asset

- `scripts/xxx` — 做什麼用
- `assets/xxx` — 做什麼用


<!--
資料夾結構建議(三層 progressive disclosure):

  skill-name/
  ├── SKILL.md        ← 你正在編輯這個檔。短(< 500 行),只放主流程跟決策。
  ├── references/     ← 細節文件,SKILL.md 引用後才讀
  ├── scripts/        ← 可執行腳本(.sh/.py/.go 都可以)
  └── assets/         ← 產出時會用到的範本/片段(snippet、template、icon)

寫作小提醒:

- description 是觸發關鍵,寫具體含使用情境,不要太抽象
- SKILL.md 解釋「為什麼這樣做」勝過「一定要這樣做」(MUSTs 太多會讓模型卡)
- 大量重複的工作交給 scripts/,SKILL.md 只描述何時跑、怎麼讀結果
- 不同 framework / 變體用 references/ 分檔,SKILL.md 用一張表選擇要讀哪份
-->
