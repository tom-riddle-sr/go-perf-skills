# go-perf-skills

我的 Claude Code skill 集,clone 下來貼到不同 Go 專案用。

格式遵循 [Anthropic Skill 規範](https://github.com/anthropics/skills) — 每個 skill 一個資料夾,內含 `SKILL.md`(YAML frontmatter + 指令)以及可選的 `references/`、`scripts/`、`assets/` 三層結構(progressive disclosure)。

## 目前收錄的 skill

| 名稱 | 用途 |
| --- | --- |
| `go-perf-audit` | 對 Go 服務做 pprof profiling、Prometheus metric 收集、漸進式壓測,產出含技術瓶頸 + 業務評估的整合報告 |
| `_template` | 之後加新 skill 用的空白模板 |

## 怎麼用

### 方法 A:用 install.sh 一鍵安裝(推薦)

```bash
git clone <this-repo> ~/go-perf-skills
cd /path/to/your/go-project
~/go-perf-skills/install.sh
```

`install.sh` 會把 `skills/` 底下所有 skill 複製到目前目錄的 `.claude/skills/`(若不存在會自動建立)。已存在同名 skill 會提示是否覆蓋。

只裝特定 skill:

```bash
~/go-perf-skills/install.sh go-perf-audit
```

### 方法 B:手動複製

```bash
cp -r ~/go-perf-skills/skills/go-perf-audit /path/to/your/go-project/.claude/skills/
```

## 怎麼觸發

裝好後在專案內跟 Claude Code 說例如:

> 幫我用 go-perf-audit 跑一輪,target 是 http://localhost:8080/api/orders

Claude 會自動讀 `.claude/skills/go-perf-audit/SKILL.md` 並依步驟執行。

## 加新 skill

```bash
cp -r skills/_template skills/your-new-skill
$EDITOR skills/your-new-skill/SKILL.md
```

`SKILL.md` 必填欄位是 frontmatter 裡的 `name` 跟 `description`。`description` 是 Claude 決定要不要觸發 skill 的關鍵,寫具體一點、含使用情境(例如「當使用者提到 X、Y、Z 時用此 skill」)。

## 結構參考

```
go-perf-skills/
├── README.md
├── install.sh
├── .gitignore
└── skills/
    ├── _template/
    │   └── SKILL.md
    └── go-perf-audit/
        ├── SKILL.md
        ├── references/        # SKILL.md 進一步展開的細節文件
        ├── scripts/           # 可執行腳本
        └── assets/            # 產出時會用到的範本/片段
```
